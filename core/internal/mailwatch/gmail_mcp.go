package mailwatch

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"echo-assistant/internal/google"
)

// The admin's own Gmail over Google's Gmail MCP server (google/workspace.go). gmailDo's REST calls
// for that mailbox are mapped here to the MCP tools and their answers given back in the REST
// shape, so search, reading, labels, sorting and the trash work as before:
//
//	GET  messages?q=...          search_threads (the messages of the matching threads, at most 5 each)
//	GET  messages/<id>?format=   get_message (MINIMAL for the preview, PLAIN_TEXT for the text)
//	                             (these two only with gmailReadOverMCP: off, they stay on REST)
//	GET  labels                  list_labels
//	POST labels                  create_label
//	POST messages/batchModify    update_message_labels, one call per message
//	POST messages/<id>/trash     trash_message / untrash_message
//
// Left on REST (the REST client): profile and history (the new-mail watcher's starting point and
// its changes: no MCP tool), attachments (no download tool), and every other person's mailbox
// (their own refresh token from tools/google_auth.py --gmail-only). Lost over MCP: the headers
// List-Unsubscribe, List-Id, Precedence and Auto-Submitted (get_message gives no headers but
// From, To, Subject and the date), so mails read this way have no "mailing list" or "automatic"
// hint.

// errNotMapped: the call has no MCP tool; it goes over REST. errNeedsMCP: it has one, but there is
// no agent login and REST is no longer allowed for it (google.MCP).
var (
	errNotMapped = errors.New("not mapped")
	errNeedsMCP  = errors.New("needs the MCP server")
)

// gmailReadOverMCP: search and reading go over the MCP server too. Off: Google's Gmail MCP server
// gives mail content only to a client with form elicitation, an approval by the user for each
// read (2026-12-03: on /mcp/v1self search_threads moves every thread into omittedContent with
// DATA_PROTECTION_POLICY, get_message and get_thread answer -32021 "requires user confirmation"
// with requiredCapabilities elicitation.form). A spoken search cannot ask for that, so they stay
// on REST; labels, sorting and the trash go over MCP. A variable for the tests.
var gmailReadOverMCP = false

// gmailKind: which MCP tool serves the REST call ("" = none).
func gmailKind(method, route string, params url.Values) string {
	id, verb, nested := strings.Cut(strings.TrimPrefix(route, "messages/"), "/")
	isMessage := strings.HasPrefix(route, "messages/") && id != ""
	switch {
	case route == "labels" && method == "GET":
		return "labels"
	case route == "labels" && method == "POST":
		return "create_label"
	case route == "messages/batchModify" && method == "POST":
		return "modify"
	case isMessage && nested && method == "POST" && (verb == "trash" || verb == "untrash"):
		return "trash"
	case !gmailReadOverMCP:
		return ""
	case route == "messages" && method == "GET":
		return "search"
	case isMessage && !nested && method == "GET" &&
		(params.Get("format") == "metadata" || params.Get("fields") == "id,labelIds,internalDate,payload"):
		return "message"
	}
	return ""
}

// gmailMCP answers one REST call of the admin's mailbox over MCP into out (the REST shape).
func gmailMCP(ctx context.Context, ws *google.Workspace, method, path string, in, out any) error {
	route, query, _ := strings.Cut(path, "?")
	params, _ := url.ParseQuery(query)
	kind := gmailKind(method, route, params)
	if kind == "" {
		return errNotMapped
	}
	if ws == nil {
		return errNeedsMCP
	}
	var answer any
	var err error
	switch kind {
	case "labels":
		answer, err = mcpLabels(ctx, ws)
	case "create_label":
		name, _ := in.(map[string]any)["name"].(string)
		var m map[string]any
		m, err = ws.Call(ctx, "gmail", "create_label", map[string]any{"name": name})
		answer = map[string]any{"id": firstString(m, "id", "labelId")}
	case "modify":
		body, _ := in.(map[string]any)
		ids, _ := body["ids"].([]string)
		for _, id := range ids {
			args := map[string]any{"messageId": id}
			if add, ok := body["addLabelIds"].([]string); ok {
				args["addLabelIds"] = add
			}
			if remove, ok := body["removeLabelIds"].([]string); ok {
				args["removeLabelIds"] = remove
			}
			if _, err = ws.Call(ctx, "gmail", "update_message_labels", args); err != nil {
				break
			}
		}
	case "trash":
		id, verb, _ := strings.Cut(strings.TrimPrefix(route, "messages/"), "/")
		_, err = ws.Call(ctx, "gmail", verb+"_message", map[string]any{"messageId": id})
	case "search":
		answer, err = mcpSearch(ctx, ws, params)
	case "message":
		format := "MINIMAL"
		if params.Get("format") == "full" {
			format = "PLAIN_TEXT"
		}
		var m map[string]any
		m, err = ws.Call(ctx, "gmail", "get_message", map[string]any{"messageId": strings.TrimPrefix(route, "messages/"), "messageFormat": format})
		answer = restMessage(m)
	}
	if err != nil {
		return err
	}
	if out != nil && answer != nil {
		data, _ := json.Marshal(answer)
		if json.Unmarshal(data, out) != nil {
			return errors.New("Error: Gmail answer not readable")
		}
	}
	return nil
}

func mcpLabels(ctx context.Context, ws *google.Workspace) (any, error) {
	m, err := ws.Call(ctx, "gmail", "list_labels", map[string]any{})
	if err != nil {
		return nil, err
	}
	var labels []map[string]any
	for _, l := range list(m, "labels") {
		id := firstString(l, "id", "labelId")
		kind := strings.ToLower(firstString(l, "type"))
		if kind == "" { // system labels have upper-case ids (INBOX, CATEGORY_UPDATES), own ones Label_...
			kind = "user"
			if id == strings.ToUpper(id) {
				kind = "system"
			}
		}
		if strings.HasSuffix(kind, "system") {
			kind = "system"
		} else if strings.HasSuffix(kind, "user") {
			kind = "user"
		}
		labels = append(labels, map[string]any{"id": id, "name": firstString(l, "name", "displayName"), "type": kind})
	}
	return map[string]any{"labels": labels}, nil
}

// mcpSearch: messages.list as search_threads: the ids of the messages of the matching threads.
func mcpSearch(ctx context.Context, ws *google.Workspace, params url.Values) (any, error) {
	size, _ := strconv.Atoi(params.Get("maxResults"))
	args := map[string]any{"query": params.Get("q"), "pageSize": min(max(size, 1), 50), "view": "THREAD_VIEW_MINIMAL"}
	if token := params.Get("pageToken"); token != "" {
		args["pageToken"] = token
	}
	m, err := ws.Call(ctx, "gmail", "search_threads", args)
	if err != nil {
		return nil, err
	}
	var messages []map[string]any
	seen := map[string]bool{}
	for _, thread := range list(m, "threads") {
		for _, msg := range list(asMap(thread), "messages") {
			id := firstString(msg, "id")
			labels := strings.Join(idList(asMap(msg)["labelIds"]), " ")
			if id == "" || seen[id] || strings.Contains(labels, "DRAFT") {
				continue
			}
			seen[id] = true
			messages = append(messages, map[string]any{"id": id})
		}
	}
	return map[string]any{"messages": messages, "nextPageToken": firstString(m, "nextPageToken")}, nil
}

// restMessage: get_message's answer as messages.get's (gMessage): headers From, To, Subject,
// the date as internalDate, the plain text as one text/plain part, the attachments by name.
func restMessage(m map[string]any) map[string]any {
	headers := []map[string]any{
		{"name": "From", "value": address(m["sender"])},
		{"name": "To", "value": addresses(m["toRecipients"])},
		{"name": "Subject", "value": firstString(m, "subject")},
	}
	if d := firstString(m, "date"); d != "" {
		headers = append(headers, map[string]any{"name": "Date", "value": d})
	}
	payload := map[string]any{"mimeType": "multipart/mixed", "headers": headers}
	var parts []map[string]any
	if text := firstString(m, "plaintextBody"); text != "" {
		parts = append(parts, map[string]any{"mimeType": "text/plain",
			"body": map[string]any{"data": base64.RawURLEncoding.EncodeToString([]byte(text))}})
	}
	for _, a := range list(m, "attachments") {
		name, kind := firstString(a, "filename", "name", "title"), firstString(a, "mimeType", "contentType")
		if name != "" {
			parts = append(parts, map[string]any{"filename": name, "mimeType": kind,
				"body": map[string]any{"attachmentId": firstString(a, "attachmentId", "id")}})
		}
	}
	payload["parts"] = parts
	out := map[string]any{"id": firstString(m, "id"), "labelIds": idList(m["labelIds"]), "snippet": firstString(m, "snippet"),
		"payload": payload}
	if at := messageTime(m); !at.IsZero() {
		out["internalDate"] = strconv.FormatInt(at.UnixMilli(), 10)
	}
	return out
}

// messageTime: the date of get_message (RFC 3339, RFC 5322 or milliseconds; unverified which).
func messageTime(m map[string]any) time.Time {
	switch d := m["date"].(type) {
	case float64:
		return time.UnixMilli(int64(d))
	case string:
		for _, layout := range []string{time.RFC3339, time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700"} {
			if t, err := time.Parse(layout, d); err == nil {
				return t
			}
		}
		if ms, err := strconv.ParseInt(d, 10, 64); err == nil {
			return time.UnixMilli(ms)
		}
	}
	if ms, err := strconv.ParseInt(firstString(m, "internalDate"), 10, 64); err == nil {
		return time.UnixMilli(ms)
	}
	return time.Time{}
}

// address: a sender as "Name <address>" (a text, or an object with email/emailAddress and name).
func address(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		mail, name := firstString(x, "email", "emailAddress", "address"), firstString(x, "displayName", "name")
		if name != "" && mail != "" {
			return name + " <" + mail + ">"
		}
		return mail + name
	}
	return ""
}

func addresses(v any) string {
	l, _ := v.([]any)
	var out []string
	for _, x := range l {
		if s := address(x); s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return address(v)
	}
	return strings.Join(out, ", ")
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func list(m map[string]any, key string) []map[string]any {
	l, _ := m[key].([]any)
	var out []map[string]any
	for _, x := range l {
		if mm, ok := x.(map[string]any); ok {
			out = append(out, mm)
		}
	}
	return out
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func idList(v any) []string {
	l, _ := v.([]any)
	var out []string
	for _, x := range l {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
