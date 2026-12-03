package mailwatch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"echo-assistant/internal/google"
	"echo-assistant/internal/store"
)

// gmailFake is the Gmail MCP server and Google's token endpoint in one.
type gmailFake struct {
	mu    sync.Mutex
	calls []string
	args  map[string][]map[string]any
}

func (f *gmailFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/token" {
		json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": 3600})
		return
	}
	var req struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	if req.ID == nil {
		w.WriteHeader(202)
		return
	}
	var out any = map[string]any{"protocolVersion": "2025-06-18"}
	if req.Method == "tools/call" {
		f.mu.Lock()
		f.calls = append(f.calls, req.Params.Name)
		f.args[req.Params.Name] = append(f.args[req.Params.Name], req.Params.Arguments)
		f.mu.Unlock()
		var result any = map[string]any{}
		switch req.Params.Name {
		case "search_threads":
			result = map[string]any{"threads": []any{
				map[string]any{"id": "t1", "messages": []any{map[string]any{"id": "m1"}, map[string]any{"id": "m2", "labelIds": []any{"DRAFT"}}}},
				map[string]any{"id": "t2", "messages": []any{map[string]any{"id": "m3"}}}}}
		case "get_message":
			id := req.Params.Arguments["messageId"]
			result = map[string]any{"id": id, "sender": "Anna <anna@example.com>", "toRecipients": []any{"me@example.com"},
				"subject": "Rechnung " + id.(string), "snippet": "Ihre Rechnung", "date": "2026-11-20T10:00:00Z",
				"labelIds": []any{"INBOX", "CATEGORY_UPDATES"}, "plaintextBody": "Betrag: 12 Euro",
				"attachments": []any{map[string]any{"filename": "rechnung.pdf", "mimeType": "application/pdf"}}}
		case "list_labels":
			result = map[string]any{"labels": []any{map[string]any{"id": "INBOX", "name": "INBOX"},
				map[string]any{"id": "Label_7", "name": "Rechnungen"}}}
		}
		text, _ := json.Marshal(result)
		out = map[string]any{"content": []any{map[string]any{"type": "text", "text": string(text)}}}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": out})
}

func gmailService(t *testing.T) (*Service, *gmailFake) {
	store.Dir = t.TempDir()
	f := &gmailFake{args: map[string][]map[string]any{}}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	a := google.New(google.Credentials{Agent: google.AgentCredentials{ClientID: "id", ClientSecret: "secret", RefreshToken: "r"}})
	a.SetMCPEndpoints(server.URL+"/mcp", server.URL+"/token")
	return &Service{Google: a}, f
}

// Search and reading stay on REST: Google's Gmail MCP server withholds mail content from a client
// without form elicitation (gmailReadOverMCP).
func TestGmailReadStaysOnREST(t *testing.T) {
	s, f := gmailService(t)
	box := Mailbox{Label: "Gmail", Host: "gmail"}
	ctx := context.Background()
	s.gmailSearch(ctx, box, "rechnung", 30)
	s.gmailMessage(ctx, box, "m1", 1000)
	if n := len(f.args["search_threads"]) + len(f.args["get_message"]); n != 0 {
		t.Errorf("reading went to the MCP server: %v", f.calls)
	}
	if _, err := s.gmailModify(ctx, box, []string{"m1"}, "Label_7", "INBOX"); err != nil {
		t.Fatal(err)
	}
	if len(f.args["update_message_labels"]) != 1 {
		t.Errorf("labels not over MCP: %v", f.calls)
	}
}

// The admin's Gmail: search, reading and labels over the MCP server, in the REST shape.
func TestGmailOverMCP(t *testing.T) {
	gmailReadOverMCP = true
	t.Cleanup(func() { gmailReadOverMCP = false })
	s, f := gmailService(t)
	box := Mailbox{Label: "Gmail", Host: "gmail"}
	ctx := context.Background()
	mails, err := s.gmailSearch(ctx, box, "rechnung", 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(mails) != 2 || mails[0].Ref != "m1" || mails[1].Ref != "m3" {
		t.Fatalf("mails %+v (drafts left out, one per message)", mails)
	}
	if q := f.args["search_threads"][0]["query"]; q != "rechnung newer_than:30d" {
		t.Errorf("query %q", q)
	}
	if mails[0].From != "Anna <anna@example.com>" || mails[0].Subject != "Rechnung m1" || mails[0].Date == "" {
		t.Errorf("preview %+v", mails[0])
	}
	m, status, err := s.gmailMessage(ctx, box, "m1", 1000)
	if err != nil || status != 200 {
		t.Fatal(status, err)
	}
	if !strings.Contains(m.Text, "Betrag: 12 Euro") || !strings.Contains(m.Attachments, "rechnung.pdf") ||
		!strings.Contains(m.Hints, "CATEGORY_UPDATES") {
		t.Errorf("message %+v", m)
	}
	if got := f.args["get_message"][len(f.args["get_message"])-1]["messageFormat"]; got != "PLAIN_TEXT" {
		t.Errorf("format %v", got)
	}
	var labels gLabels
	if _, err := s.gmailDo(ctx, box, "GET", "labels?fields=labels(id,name,type)", nil, &labels); err != nil {
		t.Fatal(err)
	}
	if len(labels.Labels) != 2 || labels.Labels[0].Type != "system" || labels.Labels[1].Type != "user" {
		t.Errorf("labels %+v", labels)
	}
	if _, err := s.gmailModify(ctx, box, []string{"m1", "m3"}, "Label_7", "INBOX"); err != nil {
		t.Fatal(err)
	}
	if mods := f.args["update_message_labels"]; len(mods) != 2 || mods[1]["messageId"] != "m3" {
		t.Errorf("label changes %v", mods)
	}
	// The history (new-mail watcher) has no MCP tool: REST, never the MCP server.
	before := len(f.calls)
	s.gmailDo(ctx, box, "GET", "profile?fields=historyId", nil, nil)
	if len(f.calls) != before {
		t.Errorf("profile went to the MCP server: %v", f.calls[before:])
	}
}
