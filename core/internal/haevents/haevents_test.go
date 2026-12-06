package haevents

import (
	"encoding/json"
	"testing"
)

func TestKind(t *testing.T) {
	for in, want := range map[string]string{
		"depot_move":                           "depot_move",
		" Depot-Risk ":                         "depot_risk",
		"große Bewegung":                       "groe_bewegung",
		"":                                     "home_assistant",
		"!!!":                                  "home_assistant",
		"abcdefghijklmnopqrstuvwxyz0123456789": "abcdefghijklmnopqrstuvwxyz0123",
	} {
		if got := Kind(in); got != want {
			t.Errorf("Kind(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSuggestionEvent(t *testing.T) {
	type call struct {
		key, kind, text, person string
		hours                   int
	}
	var got []call
	e := &Events{
		ByName: func(name string) string { return "id:" + name },
		Suggestion: func(key, kind, text, person string, hours int) string {
			got = append(got, call{key, kind, text, person, hours})
			return "ok"
		},
	}
	raw, _ := json.Marshal(map[string]any{"key": "move:X:2026-12-06", "kind": "Depot Move", "text": "up 7 %", "hours": 6})
	e.onEvent("jarvis_suggestion", raw)
	raw, _ = json.Marshal(map[string]any{"key": "k", "text": "for someone", "person": "Anna"})
	e.onEvent("jarvis_suggestion", raw)
	raw, _ = json.Marshal(map[string]any{"key": "empty", "text": "  "})
	e.onEvent("jarvis_suggestion", raw) // no text: ignored
	want := []call{
		{"move:X:2026-12-06", "depot_move", "up 7 %", "", 6},
		{"k", "home_assistant", "for someone", "id:Anna", 0},
	}
	if len(got) != len(want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("call %d = %v, want %v", i, got[i], want[i])
		}
	}

	none := &Events{}
	none.onEvent("jarvis_suggestion", raw) // no Suggestion: nothing happens
}
