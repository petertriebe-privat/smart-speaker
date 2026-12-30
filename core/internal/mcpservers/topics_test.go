package mcpservers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"echo-assistant/internal/store"
)

func TestTopics(t *testing.T) {
	var list []offeredTool
	add := func(changes bool, names ...string) {
		for _, n := range names {
			list = append(list, offeredTool{Tool: n, Changes: changes})
		}
	}
	add(false, "search_workflows", "get_workflow_details", "get_workflow_execution", "get_workflow_history", "get_workflow_version",
		"list_workflow_tags", "execute_workflow")
	add(true, "update_workflow", "publish_workflow", "archive_workflow", "create_workflow_from_code", "restore_workflow_version")
	add(true, "create_folder", "update_folder")
	add(false, "search_folders", "ping")
	setTopics(list)
	want := map[string]string{"search_workflows": "workflow_read", "execute_workflow": "workflow_read",
		"publish_workflow": "workflow_change", "update_folder": "folder", "search_folders": "folder", "ping": "other"}
	for _, tool := range list {
		if w := want[tool.Tool]; w != "" && w != tool.Topic {
			t.Errorf("%s: %s, want %s", tool.Tool, tool.Topic, w)
		}
	}
}

// What the server itself marks as changing waits for a yes; without a mark nothing does, and a flow
// the user has released may be started right away.
func TestChanges(t *testing.T) {
	store.Dir = t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		result := `{}`
		if req.Method == "tools/list" {
			result = `{"tools":[{"name":"list_things","annotations":{"readOnlyHint":true}},{"name":"plain"},` +
				`{"name":"delete_thing","annotations":{"readOnlyHint":false}},` +
				`{"name":"execute_workflow","annotations":{"readOnlyHint":false}}]}`
		}
		if len(req.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":`+result+`}`)
	}))
	defer srv.Close()
	s := &Service{}
	sv := s.newServer(config{Name: "x", URL: srv.URL})
	s.servers = append(s.servers, sv)
	if err := s.refresh(sv); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"x_list_things": false, "x_plain": false, "x_delete_thing": true,
		"x_execute_workflow": false, "y_delete_thing": false} {
		if s.changes(name) != want {
			t.Errorf("%s: changes %v", name, !want)
		}
	}
}
