package haautomations

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"echo-assistant/internal/homeassistant"
)

// fakeHA: Home Assistant's config API and automation states for two automations, one of the
// assistant's and one the user made in HA's UI, and one from YAML without an id.
type fakeHA struct {
	configs map[string]map[string]any
	calls   []string
}

func (f *fakeHA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+" "+string(body))
	const prefix = "/api/config/automation/config/"
	switch {
	case r.URL.Path == "/api/template":
		json.NewEncoder(w).Encode([]map[string]any{
			{"entity_id": "automation.jarvis_licht", "state": "on", "attributes": map[string]any{"id": "jarvis_1", "friendly_name": "Jarvis: Licht"}},
			{"entity_id": "automation.flur", "state": "off", "attributes": map[string]any{"id": "1700000000", "friendly_name": "Flur", "last_triggered": "2026-12-16T21:00:00+00:00"}},
			{"entity_id": "automation.yaml", "state": "on", "attributes": map[string]any{"friendly_name": "Aus YAML"}},
		})
	case strings.HasPrefix(r.URL.Path, prefix):
		id := strings.TrimPrefix(r.URL.Path, prefix)
		config, ok := f.configs[id]
		switch r.Method {
		case "GET":
			if !ok {
				w.WriteHeader(404)
				return
			}
			json.NewEncoder(w).Encode(config)
		case "POST":
			var c map[string]any
			json.Unmarshal(body, &c)
			f.configs[id] = c
			w.Write([]byte(`{"result":"ok"}`))
		case "DELETE":
			if !ok {
				w.WriteHeader(400)
				w.Write([]byte(`{"message":"Resource not found"}`))
				return
			}
			delete(f.configs, id)
			w.Write([]byte(`{"result":"ok"}`))
		}
	case strings.HasPrefix(r.URL.Path, "/api/services/automation/"):
		w.Write([]byte(`[]`))
	default:
		w.WriteHeader(404)
	}
}

func setup(t *testing.T) (*Service, *fakeHA) {
	fake := &fakeHA{configs: map[string]map[string]any{
		"jarvis_1": {"id": "jarvis_1", "alias": "Jarvis: Licht", "description": "x (created by the assistant)",
			"triggers": []any{map[string]any{"trigger": "time", "at": "19:00:00"}}, "actions": []any{}, "mode": "single"},
		"1700000000": {"id": "1700000000", "alias": "Flur", "description": "",
			"trigger": []any{map[string]any{"platform": "sun", "event": "sunset"}}, "action": []any{}, "mode": "single"},
	}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return New(homeassistant.New(server.URL, "token")), fake
}

func run(s *Service, args map[string]any) string {
	for _, key := range []string{"id", "config", "alias", "description"} {
		if _, ok := args[key]; !ok {
			args[key] = ""
		}
	}
	return s.manage(args)
}

func TestListShowsEveryAutomation(t *testing.T) {
	s, _ := setup(t)
	got := run(s, map[string]any{"action": "list"})
	for _, want := range []string{"Jarvis: Licht [jarvis_1], aktiv, by the assistant", "Flur [1700000000], aus, last 2026-12-16T21:00",
		"Aus YAML [no id"} {
		if !strings.Contains(got, want) {
			t.Errorf("list misses %q:\n%s", want, got)
		}
	}
}

func TestUpdateTheUsersAutomation(t *testing.T) {
	s, fake := setup(t)
	if got := run(s, map[string]any{"action": "show", "id": "1700000000"}); !strings.Contains(got, `"sunset"`) {
		t.Fatalf("show: %s", got)
	}
	config := `{"trigger":[{"platform":"sun","event":"sunset","offset":"-00:30:00"}],"action":[]}`
	got := run(s, map[string]any{"action": "update", "id": "1700000000", "config": config})
	if !strings.HasPrefix(got, "Changed") {
		t.Fatalf("update: %s", got)
	}
	c := fake.configs["1700000000"]
	if c["alias"] != "Flur" || c["id"] != "1700000000" || c["mode"] != "single" {
		t.Errorf("alias, id and mode must stay: %v", c)
	}
	if !strings.Contains(fake.calls[len(fake.calls)-1], "-00:30:00") {
		t.Errorf("new trigger not sent: %v", fake.calls)
	}
	if got := run(s, map[string]any{"action": "update", "id": "1700000000", "config": `{"alias":"x"}`}); !strings.HasPrefix(got, "Error") {
		t.Errorf("a config without triggers must be refused: %s", got)
	}
	if got := run(s, map[string]any{"action": "update", "id": "1700000000"}); !strings.HasPrefix(got, "Error") {
		t.Errorf("an update without anything new must be refused: %s", got)
	}
}

func TestRenameTheAssistantsOwn(t *testing.T) {
	s, fake := setup(t)
	run(s, map[string]any{"action": "update", "id": "jarvis_1", "alias": "Abendlicht", "description": "Licht am Abend"})
	c := fake.configs["jarvis_1"]
	if !strings.HasSuffix(c["alias"].(string), ": Abendlicht") || c["description"] != "Licht am Abend (created by the assistant)" {
		t.Errorf("own automation: %v", c)
	}
	if _, ok := c["triggers"]; !ok {
		t.Errorf("the config must stay when only the name changes: %v", c)
	}
}

func TestDisableAndDelete(t *testing.T) {
	s, fake := setup(t)
	if got := run(s, map[string]any{"action": "disable", "id": "1700000000"}); !strings.Contains(got, "off") {
		t.Errorf("disable: %s", got)
	}
	if last := fake.calls[len(fake.calls)-1]; !strings.Contains(last, "/api/services/automation/turn_off") || !strings.Contains(last, "automation.flur") {
		t.Errorf("disable called %s", last)
	}
	if got := run(s, map[string]any{"action": "delete", "id": "1700000000"}); !strings.Contains(got, "deleted") {
		t.Errorf("delete: %s", got)
	}
	if _, ok := fake.configs["1700000000"]; ok {
		t.Error("not deleted")
	}
	if got := run(s, map[string]any{"action": "delete", "id": "gibt_es_nicht"}); !strings.HasPrefix(got, "Error") {
		t.Errorf("an unknown id: %s", got)
	}
	if got := run(s, map[string]any{"action": "delete", "id": "../states"}); !strings.HasPrefix(got, "Error") {
		t.Errorf("a path as id: %s", got)
	}
}
