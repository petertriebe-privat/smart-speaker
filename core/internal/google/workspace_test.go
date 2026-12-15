package google

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"echo-assistant/internal/prompts"
	"echo-assistant/internal/store"
	"echo-assistant/internal/tools"
)

// fakeMCP is a Workspace MCP server: tools answer from handlers; every call is recorded. A token
// in reject is refused once with HTTP 401.
type fakeMCP struct {
	mu       sync.Mutex
	handlers map[string]func(args map[string]any) any
	calls    []fakeCall
	reject   map[string]bool
	bearers  []string
	approval map[string]bool   // tools answered as Google does when it wants the user's approval
	refused  map[string]string // tools answered with this tool error (isError)
	limited  string            // this tool's answer: the daily limit is used up
	policy   string            // list_events of this calendar is refused by a policy
}

type fakeCall struct {
	tool string
	args map[string]any
}

func (f *fakeMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	f.bearers = append(f.bearers, bearer)
	if f.reject[bearer] {
		delete(f.reject, bearer)
		f.mu.Unlock()
		w.WriteHeader(401)
		return
	}
	f.mu.Unlock()
	var result any
	switch req.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": "2025-06-18", "serverInfo": map[string]any{"name": "fake"}}
	case "tools/call":
		f.mu.Lock()
		f.calls = append(f.calls, fakeCall{req.Params.Name, req.Params.Arguments})
		h := f.handlers[req.Params.Name]
		approval := f.approval[req.Params.Name]
		refused := f.refused[req.Params.Name]
		limited := f.limited == req.Params.Name
		if id, _ := req.Params.Arguments["calendarId"].(string); f.policy != "" && id == f.policy {
			refused = "Cannot complete request because one or more calendars are restricted by DLP or grounding policies."
		}
		f.mu.Unlock()
		if limited { // as calendarmcp answered on 2026-12-15
			w.WriteHeader(429)
			w.Write([]byte(`{"id":1,"jsonrpc":"2.0","result":{"content":[{"text":"Quota exceeded for quota metric ` +
				`'Daily Free Requests' and limit 'Requests per day' of service 'calendarmcp.googleapis.com' for consumer ` +
				`'project_number:1'.","type":"text"}],"isError":true}}`))
			return
		}
		if refused != "" {
			result = map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": refused}}}
			break
		}
		if approval { // as calendarmcp's v1self answered create_event on 2026-12-03
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			w.Write([]byte(`{"error":{"code":-32021,"data":{"requiredCapabilities":{"elicitation":{"form":{}}}},` +
				`"message":"Action could not be completed. This action requires user confirmation, which this client does not support."},` +
				`"id":1,"jsonrpc":"2.0"}`))
			return
		}
		if h == nil {
			result = map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "unknown tool"}}}
			break
		}
		out := h(req.Params.Arguments)
		text, _ := json.Marshal(out)
		result = map[string]any{"content": []any{map[string]any{"type": "text", "text": string(text)}}, "structuredContent": out}
	default: // notifications
		w.WriteHeader(202)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func (f *fakeMCP) last(tool string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].tool == tool {
			return f.calls[i].args
		}
	}
	return nil
}

// fakeTokens is Google's token endpoint: every refresh gives the next token "tok<n>".
type fakeTokens struct {
	mu sync.Mutex
	n  int
}

func (f *fakeTokens) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	f.mu.Lock()
	f.n++
	n := f.n
	f.mu.Unlock()
	if r.Form.Get("refresh_token") != "agent-refresh" || r.Form.Get("client_id") != "agent-id" {
		w.WriteHeader(400)
		w.Write([]byte(`{"error": "invalid_grant"}`))
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"access_token": "tok" + string(rune('0'+n)), "expires_in": 3600})
}

// agentAccount: an account whose REST client is the fake Drive and whose agentic client talks to
// a fake MCP server and token endpoint.
func agentAccount(t *testing.T, handlers map[string]func(map[string]any) any) (*Account, *fakeMCP, *fakeTokens, *fakeDrive) {
	a, drive := fakeAccount(t)
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no time zone data")
	}
	oldLocal := time.Local
	time.Local = berlin
	f := &fakeMCP{handlers: handlers, reject: map[string]bool{}, approval: map[string]bool{}, refused: map[string]string{}}
	tokens := &fakeTokens{}
	mcpServer, tokenServer := httptest.NewServer(f), httptest.NewServer(tokens)
	oldTokenURL := tokenURL
	t.Cleanup(func() {
		mcpServer.Close()
		tokenServer.Close()
		tokenURL = oldTokenURL
		time.Local = oldLocal
	})
	a.agent = newAccount(Credentials{ClientID: "agent-id", ClientSecret: "agent-secret", RefreshToken: "agent-refresh"},
		agentSavedFile, agentPendingFile, AgentScopes, true)
	a.ws = newWorkspace(a.agent)
	a.SetMCPEndpoints(mcpServer.URL, tokenServer.URL)
	return a, f, tokens, drive
}

// The access token is fetched once for all products, and a refused one is renewed once.
func TestWorkspaceToken(t *testing.T) {
	a, f, tokens, _ := agentAccount(t, map[string]func(map[string]any) any{
		"list_task_lists": func(map[string]any) any { return map[string]any{"taskLists": []any{}} },
		"list_calendars":  func(map[string]any) any { return map[string]any{"calendars": []any{}} },
	})
	f.reject["tok1"] = true
	if _, err := a.ws.mcpCall("tasks", "list_task_lists", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ws.mcpCall("calendar", "list_calendars", nil); err != nil {
		t.Fatal(err)
	}
	if tokens.n != 2 {
		t.Errorf("%d token requests, want 2 (the first refused)", tokens.n)
	}
	for _, b := range f.bearers[1:] {
		if b != "tok2" {
			t.Errorf("bearer %q after the renewal, want tok2 (%v)", b, f.bearers)
		}
	}
	if !a.Agentic() {
		t.Error("Agentic() = false with an agent login")
	}
}

// A refused refresh token: the agent login needs a renewal; nothing falls back to REST.
func TestWorkspaceLoginRefused(t *testing.T) {
	a, _, _, _ := agentAccount(t, nil)
	a.agent.creds.RefreshToken = "revoked"
	_, err := a.ws.mcpCall("tasks", "list_task_lists", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "Error:") || !a.agent.loginNeeded() {
		t.Errorf("err %v, login needed %v", err, a.agent.loginNeeded())
	}
}

func TestCalendarMCP(t *testing.T) {
	a, f, _, _ := agentAccount(t, map[string]func(map[string]any) any{
		"list_calendars": func(map[string]any) any {
			return map[string]any{"calendars": []any{map[string]any{"id": "family@group.calendar.google.com", "summary": "Familie"},
				map[string]any{"id": "me@example.com", "summary": "me@example.com"}}}
		},
		"list_events": func(args map[string]any) any {
			dentist := map[string]any{"id": "e1", "summary": "Zahnarzt", "start": map[string]any{"dateTime": "2026-12-01T08:00:00Z"},
				"end": map[string]any{"dateTime": "2026-12-01T09:00:00Z"}}
			switch args["calendarId"] {
			case nil:
				return map[string]any{"accessRole": "owner", "events": []any{dentist}}
			case "me@example.com": // the main calendar again under its address
				return map[string]any{"accessRole": "owner", "events": []any{dentist}}
			}
			return map[string]any{"accessRole": "reader", "events": []any{map[string]any{"id": "e2", "summary": "Ferien",
				"start": map[string]any{"date": "2026-12-01"}, "end": map[string]any{"date": "2026-12-02"}}}}
		},
		"create_event": func(args map[string]any) any { return map[string]any{"id": "new1", "summary": args["summary"]} },
	})
	text := a.listEvents(map[string]any{"from": "2026-12-01", "to": "2026-12-01"}, tools.Context{})
	for _, want := range []string{"Di 01.12.2026 09:00–10:00: Zahnarzt [id e1]", "Ferien | calendar: Familie | info\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if strings.Count(text, "Zahnarzt") != 1 {
		t.Errorf("the main calendar's event twice:\n%s", text)
	}
	args := f.last("list_events")
	if args["startTime"] != "2026-12-01T00:00:00" || args["endTime"] != "2026-12-02T00:00:00" ||
		args["timeZone"] != prompts.Text("CALENDAR_TIMEZONE") {
		t.Errorf("list_events args %v", args)
	}

	out := a.createEvent(map[string]any{"title": "Urlaub", "date": "2026-12-03", "time": "", "end_date": "2026-12-04"}, tools.Context{})
	args = f.last("create_event")
	if args["allDay"] != true || args["startTime"] != "2026-12-03T00:00:00" || args["endTime"] != "2026-12-05T00:00:00" {
		t.Errorf("all-day create_event args %v", args)
	}
	if !strings.Contains(out, "[id new1]") {
		t.Errorf("created: %s", out)
	}
	a.createEvent(map[string]any{"title": "Friseur", "date": "2026-12-03", "time": "10:00", "duration_minutes": 30.0}, tools.Context{})
	args = f.last("create_event")
	if args["allDay"] != false || args["startTime"] != "2026-12-03T10:00:00" || args["endTime"] != "2026-12-03T10:30:00" {
		t.Errorf("timed create_event args %v", args)
	}
}

// A calendar under a DLP or grounding policy makes Google refuse list_calendars (seen 2026-12-06)
// while the main calendar's events still come: the calendar keeps working (the list over REST
// while allowed; here the fake REST list is empty, so the main calendar alone).
func TestCalendarListRefusedByPolicy(t *testing.T) {
	a, f, _, _ := agentAccount(t, map[string]func(map[string]any) any{
		"list_events": func(args map[string]any) any {
			return map[string]any{"accessRole": "owner", "events": []any{map[string]any{"id": "e1", "summary": "Zahnarzt",
				"start": map[string]any{"dateTime": "2026-12-01T08:00:00Z"}, "end": map[string]any{"dateTime": "2026-12-01T09:00:00Z"}}}}
		},
	})
	f.refused["list_calendars"] = "Cannot complete request because one or more calendars are restricted by DLP or grounding policies."
	text := a.listEvents(map[string]any{"from": "2026-12-01", "to": "2026-12-01"}, tools.Context{})
	if !strings.Contains(text, "Zahnarzt [id e1]") {
		t.Errorf("main calendar's events missing:\n%s", text)
	}
	if args := f.last("list_events"); args == nil || args["calendarId"] != nil {
		t.Errorf("list_events args %v", args)
	}
	if policyRefusal(errors.New("Error: Google calendar: HTTP 403")) {
		t.Error("an ordinary error taken for a policy refusal")
	}
}

// The daily limit of Google's MCP server: told once, then the calendar is read over REST without
// asking the server again; after GOOGLE_REST_UNTIL the error names the limit.
func TestDailyLimit(t *testing.T) {
	if !restAllowed(time.Now()) {
		t.Skip("after GOOGLE_REST_UNTIL")
	}
	a, f, _, drive := agentAccount(t, map[string]func(map[string]any) any{
		"list_calendars": func(map[string]any) any { return map[string]any{"calendars": []any{}} },
	})
	f.limited = "list_events"
	for range 2 {
		if _, err := a.Events(time.Now(), time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.calls) != 2 { // list_calendars and one list_events
		t.Errorf("calls %v", f.calls)
	}
	if got := strings.Join(drive.other, ", "); strings.Count(got, "/calendar/v3/calendars/primary/events") != 2 {
		t.Errorf("REST calls %s", got)
	}
	if err := a.ws.limitReached("calendar"); !errors.Is(err, ErrDailyLimit) {
		t.Errorf("limit: %v", err)
	}
	if a.ws.limitReached("tasks") != nil {
		t.Error("the limit is per product")
	}
	if dailyLimit("Quota exceeded for quota metric 'Queries' and limit 'Queries per minute per user'") {
		t.Error("a limit per minute taken for the daily one")
	}
	reset := quotaReset(time.Date(2026, 12, 15, 15, 22, 0, 0, time.UTC))
	if !reset.Equal(time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("reset %v", reset)
	}
}

// A calendar a policy keeps from AI agents is asked once, not at every fetch.
func TestRefusedCalendarLeftOut(t *testing.T) {
	a, f, _, _ := agentAccount(t, map[string]func(map[string]any) any{
		"list_calendars": func(map[string]any) any {
			return map[string]any{"calendars": []any{map[string]any{"id": "school", "summary": "Schule"}}}
		},
		"list_events": func(map[string]any) any { return map[string]any{"events": []any{}} },
	})
	f.policy = "school"
	for range 3 {
		if _, err := a.Events(time.Now(), time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.calls) != 5 { // the list, the main calendar three times, the refused one once
		t.Errorf("calls %v", f.calls)
	}
}

func TestTodosMCP(t *testing.T) {
	a, f, _, _ := agentAccount(t, map[string]func(map[string]any) any{
		"list_task_lists": func(map[string]any) any {
			return map[string]any{"taskLists": []any{map[string]any{"id": "L1", "title": "Meine Aufgaben"}}}
		},
		"create_task": func(args map[string]any) any {
			return map[string]any{"id": "T1", "taskListId": "L1", "title": args["title"], "scheduledDate": args["scheduledDate"]}
		},
		"complete_task": func(args map[string]any) any {
			return map[string]any{"id": args["taskId"], "title": "Milch", "completed": true}
		},
		"list_tasks": func(args map[string]any) any {
			return map[string]any{"tasks": []any{map[string]any{"id": "T1", "taskListId": "L1", "title": "Milch", "scheduledDate": "2026-12-05"}}}
		},
	})
	out := a.addTodo(map[string]any{"title": "Milch", "due": "2026-12-05"}, tools.Context{})
	if !strings.Contains(out, "Milch | due 05.12.2026 [id mcp:L1/T1]") {
		t.Errorf("add_todo: %s", out)
	}
	if args := f.last("create_task"); args["taskListId"] != "L1" || args["scheduledDate"] != "2026-12-05" {
		t.Errorf("create_task args %v", args)
	}
	out = a.changeTodo(map[string]any{"id": "mcp:L1/T1", "action": "complete"}, tools.Context{})
	if !strings.HasPrefix(out, "Done:") || f.last("complete_task")["taskId"] != "T1" {
		t.Errorf("complete: %s", out)
	}
	due, err := a.DueTodos("2026-12-06")
	if err != nil || len(due) != 1 || due[0].ID != "mcp:L1/T1" || due[0].Due != "2026-12-05" {
		t.Errorf("DueTodos %v %v", due, err)
	}
	filter, _ := f.last("list_tasks")["filter"].(map[string]any)
	if filter["state"] != "UNCOMPLETED" || dig(filter, "timeFilter", "endDate") != "2026-12-06" {
		t.Errorf("list_tasks filter %v", filter)
	}
	if !a.TodoRefCurrent("mcp:L1/T1") || a.TodoRefCurrent("L1/T1") {
		t.Error("TodoRefCurrent does not tell the two kinds of ids apart")
	}
}

// The sheet is found in the Drive folder (REST), its values go over MCP.
func TestSheetsMCP(t *testing.T) {
	a, f, _, drive := agentAccount(t, map[string]func(map[string]any) any{
		"append_values": func(map[string]any) any {
			return map[string]any{"updates": map[string]any{"updatedRange": "Tabellenblatt1!A7:C7"}}
		},
	})
	root := drive.add(prompts.Name(), folderMIME, "root", "", map[string]string{"assistant": "root"})
	tables := drive.add(sheetsFolder, folderMIME, root.id, "", nil)
	sheet := drive.add("Ausgaben", sheetMIME, tables.id, "", nil)
	out := a.addSheetRow(map[string]any{"sheet": "Ausgaben", "values": []any{"2026-12-01", "Brot", 3.5}}, tools.Context{})
	if !strings.HasPrefix(out, "Row 7 added") {
		t.Errorf("add_sheet_row: %s", out)
	}
	args := f.last("append_values")
	if args["spreadsheetId"] != sheet.id || args["range"] != "A1" {
		t.Errorf("append_values args %v", args)
	}
	if rows, _ := args["values"].([]any); len(rows) != 1 {
		t.Errorf("append_values values %v", args["values"])
	}
}

// Without an agent login everything stays on REST until GOOGLE_REST_UNTIL; after it, not.
// A tool that wants the user's approval (-32021) did nothing: the feature goes over REST while
// that is allowed, and the tool is not asked again.
func TestApprovalGoesToREST(t *testing.T) {
	if !restAllowed(time.Now()) {
		t.Skip("after GOOGLE_REST_UNTIL")
	}
	a, f, _, drive := agentAccount(t, map[string]func(map[string]any) any{
		"get_event": func(args map[string]any) any {
			return map[string]any{"id": args["eventId"], "summary": "Friseur",
				"start": map[string]any{"dateTime": "2026-12-03T10:00:00+01:00"}, "end": map[string]any{"dateTime": "2026-12-03T10:30:00+01:00"}}
		},
	})
	f.approval["create_event"], f.approval["update_event"], f.approval["append_values"] = true, true, true
	count := func(tool string) (n int) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, c := range f.calls {
			if c.tool == tool {
				n++
			}
		}
		return n
	}
	restCalls := func() string {
		drive.mu.Lock()
		defer drive.mu.Unlock()
		return strings.Join(drive.other, ", ")
	}

	for range 2 {
		out := a.createEvent(map[string]any{"title": "Friseur", "date": "2026-12-03", "time": "10:00", "duration_minutes": 30.0}, tools.Context{})
		if !strings.Contains(out, "Created:") || !strings.Contains(out, "[id rest1]") {
			t.Fatalf("create: %s", out)
		}
	}
	if n := count("create_event"); n != 1 {
		t.Errorf("create_event asked %d times, want once", n)
	}
	if got := restCalls(); strings.Count(got, "POST /calendar/v3/calendars/primary/events") != 2 {
		t.Errorf("REST calls %s", got)
	}

	out := a.updateEvent(map[string]any{"id": "e1", "title": "Zahnarzt"}, tools.Context{})
	if !strings.Contains(out, "Changed:") || !strings.Contains(out, "Zahnarzt") {
		t.Fatalf("update: %s", out)
	}
	if got := restCalls(); !strings.Contains(got, "PUT /calendar/v3/calendars/primary/events/e1") {
		t.Errorf("update not over REST: %s", got)
	}

	if err := a.sheets("POST", "s1/values/A1:append?valueInputOption=USER_ENTERED", map[string]any{"values": [][]any{{"x"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if got := restCalls(); !strings.Contains(got, "POST /v4/spreadsheets/s1/values/A1:append") {
		t.Errorf("append not over REST: %s", got)
	}
	if !RESTInstead(ErrNeedsApproval) || RESTInstead(nil) {
		t.Error("RESTInstead")
	}
}

// The People MCP server's search gives names only: find_contact stays on REST while allowed;
// the MCP answer as seen (results[].name) is read.
func TestContactSearchMCP(t *testing.T) {
	a, f, _, _ := agentAccount(t, map[string]func(map[string]any) any{
		"search_contacts": func(map[string]any) any {
			return map[string]any{"results": []any{map[string]any{"name": "Anna Beispiel"}}}
		},
	})
	if restAllowed(time.Now()) {
		a.findContact(map[string]any{"name": "Anna"}, tools.Context{})
		if f.last("search_contacts") != nil {
			t.Error("find_contact went to the MCP server while REST is allowed")
		}
	}
	text, err := mcpFindContact(a.ws, "Anna")
	if err != nil || !strings.Contains(text, "- Anna Beispiel") {
		t.Errorf("%q %v", text, err)
	}
	if args := f.last("search_contacts"); args["query"] != "Anna" || args["maxResults"] != 10.0 {
		t.Errorf("args %v", args)
	}
}

func TestRESTFallback(t *testing.T) {
	store.Dir = t.TempDir()
	a := New(Credentials{ClientID: "c", ClientSecret: "s", RefreshToken: "r",
		Agent: AgentCredentials{WebClientID: "w", WebClientSecret: "ws"}}) // agentic client, never logged in
	if a.ws == nil || a.Agentic() {
		t.Fatal("agentic client not set up as expected")
	}
	if ws, err := a.workspace(); restAllowed(time.Now()) && (ws != nil || err != nil) {
		t.Errorf("before the cutoff: ws %v err %v, want REST", ws, err)
	}
	if !restAllowed(time.Date(2027, 1, 31, 23, 0, 0, 0, time.UTC)) || restAllowed(time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)) {
		t.Error("GOOGLE_REST_UNTIL is not 2027-02-01")
	}
	if !restAllowed(time.Unix(0, 0)) {
		t.Error("before the clock is set REST must be allowed")
	}
	if !IsWorkspaceMCP("https://calendarmcp.googleapis.com/mcp/v1self") || IsWorkspaceMCP("https://evil.example/x.googleapis.com") ||
		IsWorkspaceMCP("http://calendarmcp.googleapis.com/mcp/v1") || IsWorkspaceMCP("https://googleapis.com.evil.example/mcp") {
		t.Error("IsWorkspaceMCP")
	}
}
