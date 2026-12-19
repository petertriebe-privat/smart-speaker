package voiceprofile

import "testing"

func TestMatch(t *testing.T) {
	list := List(nil)
	now := func(id string) Profile { p, _ := Find(list, id); return p }
	for _, c := range []struct{ now, words, want string }{
		{"duplex-csagent-5", "duplex-tutor-5", "duplex-tutor-5"},
		{"duplex-csagent-5", "Butler", "duplex-concierge-7"}, // the same speech model
		{"live1-csagent-5", "der Butler", "live1-concierge-7"},
		{"duplex-csagent-5", "GPT Live mit der Stimme Stone", "gpt-live-stone"},
		{"duplex-csagent-5", "eine Stimme", ""},
		{"gpt-live", "Duplex Butler", "duplex-concierge-7"},      //
		{"duplex-csagent-5", "Gemini Live", "live1-csagent-5"},   // the same voice
		{"duplex-csagent-5", "GPT Live", "gpt-live"},             //
		{"duplex-csagent-5", "GPT Live Stone", "gpt-live-stone"}, //
		{"gpt-live", "Älterer Herr", "duplex-csagent-5"},         // from two speech models
		{"duplex-csagent-5", "Frau", "duplex-assistant-4"},
		{"live1-csagent-5", "Professor", "live1-tutor-6"},
		{"live1-csagent-5", "Butler (Gemini Live)", "live1-concierge-7"},
		{"duplex-csagent-5", "ruhig", ""},       // several
		{"duplex-csagent-5", "Opernsänger", ""}, //
		{"duplex-csagent-5", "Gemini Live: Techniker, gelassen", "live1-techagent-3"},
	} {
		p, fits, ok := Match(list, c.words, now(c.now))
		if ok != (c.want != "") || ok && p.ID != c.want {
			t.Errorf("%s from %s: %s %v, %d in question; want %q", c.words, c.now, p.ID, ok, len(fits), c.want)
		}
	}
}
