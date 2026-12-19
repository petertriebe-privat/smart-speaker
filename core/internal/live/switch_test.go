package live

import (
	"strings"
	"testing"
	"time"

	"echo-assistant/internal/voiceprofile"
)

// Another voice goes on with the conversation: Duplex to GPT Live and back.
func TestSwitch(t *testing.T) {
	google, openai := fakeServer(t, &geminiURL), fakeServer(t, &liveURL)
	over := make(chan Ended, 1)
	s, l := geminiSession(voiceprofile.DuplexModel, Hooks{OnOver: func(e Ended) { over <- e }})
	s.opts.Voices = true
	duplex := s.profileNext
	s.Start(Request{Phone: true, Line: l, Reason: "x"})
	first := google.conn()
	if text := google.next("interaction.create")["system_instruction"].(string); !strings.Contains(text, "# Your voice\n- Now: Gemini Duplex") ||
		!strings.Contains(text, "You can change it") || !strings.HasPrefix(text, "PERSONA\n") {
		t.Errorf("the model does not know its voice: %s", text)
	}
	say(t, first, created)
	if !s.WaitLive(5 * time.Second) {
		t.Fatal("not live")
	}
	say(t, first, words("u", "user", "Der Schlüssel liegt im Flur.")...)
	say(t, first, `{"event_type":"interaction.status_update","usage":{"total_audio_seconds":15}}`)
	eventually(t, "nothing heard", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.heardUser && s.usage == 15 })

	stone := voiceprofile.Profile{ID: "gpt-live-stone", Name: "GPT Live: Stone", Provider: voiceprofile.OpenAI, Voice: "stone"}
	if !s.Switch(stone) || s.Switch(stone) {
		t.Fatal("want one change at a time")
	}
	second := openai.conn()
	if start := jsonOf(openai.next("session.start")); !strings.Contains(start, "liegt im Flur") || !strings.Contains(start, `"voice":"stone"`) {
		t.Errorf("start: %s", start)
	}
	say(t, second, `{"type":"session.started","session":{"id":"s2"}}`)
	if note := openai.next("session.commentary.append"); note["content"] != switchGreeting {
		t.Errorf("note: %v", note)
	}
	if p := s.Profile(); p.ID != stone.ID || s.State() != Live {
		t.Errorf("%s, state %v", p.ID, s.State())
	}
	say(t, second, `{"type":"session.usage.updated","usage":{"seconds":5}}`)
	eventually(t, "the seconds do not add up", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.usage == 20 })

	eventually(t, "still changing", func() bool { return s.Switch(duplex) })
	third := google.conn()
	if text := google.next("interaction.create")["system_instruction"].(string); !strings.Contains(text, switchGreeting) {
		t.Error("Duplex is not told to speak up")
	}
	say(t, third, created)
	eventually(t, "not back", func() bool { return s.duplex() != nil })
	s.Close()
	google.next("interaction.complete")
	say(t, third, `{"event_type":"interaction.completed","usage":{"total_audio_seconds":3}}`)
	select {
	case e := <-over:
		if e.Seconds != 23 || !strings.Contains(e.Transcript, "Flur") {
			t.Errorf("%d s billed, want 23; transcript %q", e.Seconds, e.Transcript)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not over")
	}
}

// The new voice cannot be reached: the old one goes on.
func TestSwitchFails(t *testing.T) {
	google, openai := fakeServer(t, &geminiURL), fakeServer(t, &liveURL)
	s, l := geminiSession(voiceprofile.Live1Model, Hooks{})
	if s.Switch(s.profileNext) {
		t.Error("changed without a conversation")
	}
	s.Start(Request{Phone: true, Line: l, Reason: "x"})
	c := google.conn()
	say(t, c, created)
	if !s.WaitLive(5 * time.Second) {
		t.Fatal("not live")
	}
	s.Switch(voiceprofile.Profile{ID: "gpt-live", Provider: voiceprofile.OpenAI})
	say(t, openai.conn(), `{"type":"error","error":{"message":"quota"}}`)
	eventually(t, "not given up", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return !s.switching })
	if s.State() != Live || s.gem.Load() == nil {
		t.Error("the old voice is gone")
	}
	s.finish()
}
