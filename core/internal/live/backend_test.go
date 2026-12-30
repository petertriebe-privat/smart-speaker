package live

import (
	"testing"
	"time"

	"echo-assistant/internal/audio"
	"echo-assistant/internal/prompts"
	"echo-assistant/internal/tools"
	"echo-assistant/internal/voiceprofile"
)

// The backend breaks off: the session no longer counts as working and the model tells the user, once.
func TestBackendFails(t *testing.T) {
	f := fakeServer(t, &liveURL)
	s := New(Options{APIKey: "key", Label: "test", Profile: voiceprofile.Profile{ID: "p", Provider: voiceprofile.OpenAI}},
		Hooks{Instructions: func(Request) string { return "" }, Backend: func(Request) string { return "" }},
		&tools.Registry{}, audio.NewSpeaker(300), nil)
	s.Start(Request{Phone: true, Line: &line{}})
	c := f.conn()
	f.next("session.start")
	say(t, c, `{"type":"session.started","session":{"id":"s"}}`)
	if !s.WaitLive(5 * time.Second) {
		t.Fatal("not live")
	}
	state := func() (working, due bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.working, s.backendDue
	}
	const delegated = `{"type":"session.delegation.created","delegation":{"id":"d","target":"responses"}}`
	const created = `{"type":"response.event","event":{"type":"response.created"}}`
	for _, failure := range []string{
		`{"type":"error","error":{"type":"server_error","message":"An error occurred while processing your request."}}`,
		`{"type":"response.event","event":{"type":"response.failed","response":{"error":{"code":"server_error","message":"x"}}}}`,
	} {
		say(t, c, delegated, created)
		eventually(t, "not working", func() bool { w, due := state(); return w && due })
		say(t, c, failure)
		if note := f.next("session.commentary.append"); note["content"] != prompts.Text("LIVE_BACKEND_FAILED") {
			t.Errorf("note: %v", note)
		}
		if w, due := state(); w || due {
			t.Errorf("after the failure: working %v, due %v", w, due)
		}
	}

	// An error once the result is there (a rejected note) is only logged.
	say(t, c, delegated, created, `{"type":"response.event","event":{"type":"response.completed"}}`,
		`{"type":"error","error":{"message":"note too long"}}`, `{"type":"session.usage.updated","usage":{"seconds":7}}`)
	eventually(t, "events not read", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.usage == 7 })
	select {
	case ev := <-f.events:
		if ev["type"] == "session.commentary.append" {
			t.Errorf("told although nothing was due: %v", ev)
		}
	case <-time.After(200 * time.Millisecond):
	}
	s.finish()
}
