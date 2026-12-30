package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

// Formats JSON Schema does not know go, wherever they stand; everything else stays as it is.
func TestCleanSchema(t *testing.T) {
	got := string(CleanSchema(json.RawMessage(`{"type":"object","properties":{
		"level":{"type":"string","format":"lower","enum":["error","critical"]},
		"list":{"type":"array","items":{"anyOf":[{"type":"string","format":"lower"},{"type":"string","format":"date-time"}]}},
		"format":{"type":"string","default":{"format":"lower"}}}}`)))
	want := `{"properties":{"format":{"default":{"format":"lower"},"type":"string"},` +
		`"level":{"enum":["error","critical"],"type":"string"},` +
		`"list":{"items":{"anyOf":[{"type":"string"},{"format":"date-time","type":"string"}]},"type":"array"}},"type":"object"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	for _, same := range []string{`{"type": "object",  "properties": {}}`, `not json`, ``} {
		if got := string(CleanSchema(json.RawMessage(same))); got != same {
			t.Errorf("%q became %q", same, got)
		}
	}
}

// Grouped tools go into namespaces, loaded by the search; the others stay in every request.
func TestToolSearch(t *testing.T) {
	var r Registry
	r.Add(Tool{Name: "weather", Parameters: `{"type":"object"}`, Run: func(map[string]any, Context) string { return "" }})
	r.AddProvider(Provider{Name: "p",
		Describe: func(Context) []any {
			var out []any
			for _, name := range []string{"light", "logs__a", "logs__b"} {
				out = append(out, Function(name, "d", json.RawMessage(`{"type":"object"}`)))
			}
			return out
		},
		Has:  func(name string) bool { return strings.HasPrefix(name, "logs__") },
		Call: func(name string, _ map[string]any, _ Context) string { return "ran " + name },
		Group: func(name string) (string, string) {
			if strings.HasPrefix(name, "logs__") {
				return "logs", "The logs."
			}
			return "", ""
		}})
	list := r.Describe(Context{})
	data, _ := json.Marshal(list[2:])
	want := `[{"description":"The logs. Tools: logs__a, logs__b","name":"logs","tools":[` +
		`{"defer_loading":true,"description":"d","name":"logs__a","parameters":{"type":"object"},"type":"function"},` +
		`{"defer_loading":true,"description":"d","name":"logs__b","parameters":{"type":"object"},"type":"function"}],` +
		`"type":"namespace"},{"type":"tool_search"}]`
	if len(list) != 4 || string(data) != want {
		t.Errorf("%d entries, got %s", len(list), data)
	}
	if n := Count(list); n != 4 {
		t.Errorf("%d tools counted", n)
	}
	if got := r.Call("logs__b", `{}`, Context{}); got != "ran logs__b" {
		t.Errorf("call: %q", got)
	}
	r = Registry{}
	r.Add(Tool{Name: "weather", Parameters: `{"type":"object"}`, Run: func(map[string]any, Context) string { return "" }})
	if list := r.Describe(Context{}); len(list) != 1 {
		t.Errorf("a search with nothing to find: %v", list)
	}
}
