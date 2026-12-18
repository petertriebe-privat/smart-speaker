package voiceprofile

import (
	"os"
	"testing"
)

func TestList(t *testing.T) {
	list := List([]Profile{
		{ID: "duplex-tutor-5", Name: "Mine", Provider: Gemini, Model: Live1Model, Voice: "x"},
		{ID: "slow", Backend: "other", Effort: "high"},
		{ID: "no-voice", Provider: Gemini, Model: Live1Model},
		{ID: "unknown", Provider: "other"},
		{Name: "no id"},
	})
	if len(list) != len(builtin)+1 {
		t.Fatalf("%d profiles, want %d", len(list), len(builtin)+1)
	}
	if p, ok := Find(list, "Mine"); !ok || p.ID != "duplex-tutor-5" || p.Duplex() {
		t.Errorf("replaced profile: %+v %v", p, ok)
	}
	if p, ok := Find(list, "slow"); !ok || p.Provider != OpenAI || p.Name != "slow" {
		t.Errorf("own profile: %+v %v", p, ok)
	}
	for _, key := range []string{"", "gone"} {
		if p, ok := Find(list, key); ok || p.ID != Default {
			t.Errorf("Find(%q) = %+v %v, want the default", key, p, ok)
		}
	}
}

func TestBuiltinUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range builtin {
		if _, err := os.Stat("../../../devices/web/static/voices/" + p.Voice + ".mp3"); p.Voice != "" && err != nil {
			t.Error(err)
		}
		// Home Assistant's select knows the names only
		if seen[p.ID] || seen[p.Name] {
			t.Errorf("%s: id or name twice", p.ID)
		}
		seen[p.ID], seen[p.Name] = true, true
	}
}
