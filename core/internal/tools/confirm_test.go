package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestConfirm(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	ran := ""
	setup := func() *Registry {
		r := &Registry{}
		r.held.now = func() time.Time { return now }
		r.AddConfirm()
		r.AddProvider(Provider{Name: "p",
			Describe: func(Context) []any {
				return []any{Function("look", "Looks.", json.RawMessage(`{"type":"object"}`)),
					Function("delete", "Deletes.", json.RawMessage(`{"type":"object"}`))}
			},
			Has:     func(name string) bool { return name == "look" || name == "delete" },
			Confirm: func(name string) bool { return name == "delete" },
			Call: func(name string, args map[string]any, _ Context) string {
				ran = name + " " + String(args, "what")
				return "ran"
			}})
		ran = ""
		return r
	}
	asked := Context{Person: "a", Asked: now.Add(-time.Second)}
	later := Context{Person: "a", Asked: now.Add(time.Minute)}
	ask := func(r *Registry) {
		t.Helper()
		if out := r.Call("delete", `{"what":"x"}`, asked); !strings.Contains(out, "number 1") || ran != "" {
			t.Fatalf("%q, ran %q", out, ran)
		}
	}

	r := setup()
	if r.Call("look", `{}`, Context{}) != "ran" {
		t.Error("a tool that only looks waited")
	}
	r = setup()
	ask(r)
	for name, c := range map[string]Context{"the same words": asked, "a task": {Person: "a"}, "another person": {Person: "b", Asked: later.Asked}} {
		if out := r.Call(ConfirmTool, `{"id":1}`, c); !strings.HasPrefix(out, "Error") || ran != "" {
			t.Errorf("%s: %q, ran %q", name, out, ran)
		}
	}
	if out := r.Call(ConfirmTool, `{"id":2}`, later); !strings.HasPrefix(out, "Error") {
		t.Errorf("unknown number: %q", out)
	}
	if out := r.Call(ConfirmTool, `{"id":1}`, later); out != "ran" || ran != "delete x" {
		t.Errorf("after the yes: %q, ran %q", out, ran)
	}
	ran = ""
	if out := r.Call(ConfirmTool, `{"id":1}`, later); !strings.HasPrefix(out, "Error") || ran != "" {
		t.Errorf("a second time: %q", out)
	}

	r = setup()
	if out := r.Call("delete", `{}`, Context{Person: "a"}); !strings.HasPrefix(out, "Error") || len(r.held.list) != 0 {
		t.Errorf("a run on its own: %q", out)
	}
	ask(r)
	now = now.Add(confirmFor + time.Second)
	if out := r.Call(ConfirmTool, `{"id":1}`, Context{Person: "a", Asked: now}); !strings.HasPrefix(out, "Error") || ran != "" {
		t.Errorf("too late: %q", out)
	}
	r = setup()
	if r.Call("delete", `{}`, Context{Channel: Console}) != "ran" {
		t.Error("ctl was asked")
	}
	r.Approve = func(string, map[string]any, Context) string { return "" } // the click
	if r.Call("delete", `{}`, Context{Channel: Agent}) != "ran" {
		t.Error("asked again after the click")
	}
}

// Only the admin gets what needs a yes, and may give it.
func TestConfirmAdminOnly(t *testing.T) {
	Denied = func(person, _ string, private bool) string {
		if private && person != "admin" {
			return "Error: only the admin"
		}
		return ""
	}
	defer func() { Denied = nil }()
	r := &Registry{}
	r.AddConfirm()
	r.AddProvider(Provider{Name: "p",
		Describe: func(Context) []any {
			return []any{Function("delete", "Deletes.", json.RawMessage(`{"type":"object"}`))}
		},
		Has: func(name string) bool { return name == "delete" }, Confirm: func(string) bool { return true },
		Call: func(string, map[string]any, Context) string { return "ran" }})
	if n := len(r.Describe(Context{Person: "guest"})); n != 1 {
		t.Errorf("%d tools for another person", n)
	}
	list := r.Describe(Context{Person: "admin"})
	if data, _ := json.Marshal(list[1]); !strings.Contains(string(data), ConfirmTool) {
		t.Errorf("the description does not say it: %s", data)
	}
	now := time.Now()
	r.Call("delete", `{}`, Context{Asked: now.Add(-time.Second)}) // nobody recognized
	later := now.Add(time.Minute)
	if out := r.Call(ConfirmTool, `{"id":1}`, Context{Person: "guest", Asked: later}); out == "ran" {
		t.Error("another person's yes counted")
	}
}
