package main

import (
	"testing"

	"echo-assistant/internal/config"
	"echo-assistant/internal/live"
	"echo-assistant/internal/people"
	"echo-assistant/internal/store"
	"echo-assistant/internal/tools"
	"echo-assistant/internal/voiceprofile"
	"echo-assistant/internal/webchat"
)

// The gateway's lines: without a person who is in the register the button and the chat do nothing.
func TestWebKey(t *testing.T) {
	old := store.Dir
	store.Dir = t.TempDir()
	defer func() { store.Dir = old }()
	d := &device{session: live.New(live.Options{}, live.Hooks{}, &tools.Registry{}, nil, nil)}
	d.svc.people = people.New(config.Secrets{"OWNER_NAME": "Anna"})
	events := make(chan webchat.Event, 10)
	d.web.chat = webchat.New()
	d.web.approvals = d.newApprovals()
	d.web.chat.Emit = func(e webchat.Event) { events <- e }
	admin := d.svc.people.Admin()

	ignored := func(lines ...string) {
		t.Helper()
		for _, l := range lines {
			if !d.webKey(l) {
				t.Errorf("%q went on to the button", l)
			}
		}
	}
	ignored("tap", "hold 1", "hold 0", "free", "person nobody", "tap", "person", "tap")
	d.webKey("person " + admin)
	if d.web.talking() != admin {
		t.Fatalf("talking %q", d.web.talking())
	}
	if d.webKey("hold 1") || d.webKey("tap") {
		t.Error("the owner's button does nothing")
	}
	d.webKey(`chat {"op":"list","person":"nobody"}`)
	d.webKey(`chat {broken`)
	if len(events) != 0 {
		t.Errorf("answered %+v", <-events)
	}
	d.webKey(`chat {"op":"list","person":"` + admin + `"}`)
	if e := <-events; e.Event != "list" || e.Person != admin {
		t.Errorf("event %+v", e)
	}
	d.webKey("console 1")
	if !d.web.open() {
		t.Error("no page open")
	}
	d.webGone()
	if d.web.open() || d.web.talking() != "" {
		t.Error("the gateway is gone, the person is still there")
	}
}

func TestSetProfile(t *testing.T) {
	dir := t.TempDir()
	d := &device{cfg: &config.Config{Settings: config.Settings{StateDir: dir}},
		session:      live.New(live.Options{}, live.Hooks{}, &tools.Registry{}, nil, nil),
		phoneSession: live.New(live.Options{}, live.Hooks{}, &tools.Registry{}, nil, nil)}
	if id := d.voiceProfile().ID; id != voiceprofile.Default {
		t.Errorf("nothing chosen: %s", id)
	}
	d.webKey("profile duplex-tutor-5")
	d.webKey("profile unknown")
	d.webKey("pace low")
	d.webKey("pace fast")
	for _, e := range d.profileEntities() {
		if e.Key == "voice_pace" {
			if s := e.State(); s != "Zurückhaltend" {
				t.Errorf("Home Assistant shows %q", s)
			}
			e.Command("Lebhaft")
			if p := d.voiceProfile().Pace; p != "high" {
				t.Errorf("set by Home Assistant: %q", p)
			}
			e.Command("Zurückhaltend")
		}
	}
	if p := d.voiceProfile(); p.Pace != "low" || d.callProfile().Pace != "" {
		t.Errorf("pace %q, phone %q", p.Pace, d.callProfile().Pace)
	}
	d.setProfile(true, "Gemini Live: Berater, ruhig und besonnen") // Home Assistant sends the name
	if v, c := d.voiceProfile().ID, d.callProfile().ID; v != "duplex-tutor-5" || c != "live1-advisor-11" {
		t.Errorf("speaker %s, phone %s", v, c)
	}
	if v := config.LoadHA(dir); v.VoiceProfile != "duplex-tutor-5" || v.VoicePace != "low" || v.CallProfile != "live1-advisor-11" {
		t.Errorf("kept: %+v", v)
	}
}

// Without PEER_KEY there are no other speakers: the prompt says nothing about them.
func TestSpeakersAlone(t *testing.T) {
	if s := (&device{}).speakersText(); s != "" {
		t.Errorf("speakers %q", s)
	}
}

func TestWebSecrets(t *testing.T) {
	c := &config.Config{Secrets: config.Secrets{"SIP_USER": "x", "SIP_PASSWORD": "y", "OPENAI_API_KEY": "k"}}
	webSecrets(c)
	if len(c.Secrets) != 1 || c.Secrets.String("OPENAI_API_KEY") == "" {
		t.Errorf("%d secrets left", len(c.Secrets))
	}
}

// A door, also asked for in a conversation, never opens without a page; the console goes without.
func TestWebApprove(t *testing.T) {
	old := store.Dir
	store.Dir = t.TempDir()
	defer func() { store.Dir = old }()
	d := &device{session: live.New(live.Options{}, live.Hooks{}, &tools.Registry{}, nil, nil)}
	d.svc.people = people.New(config.Secrets{"OWNER_NAME": "Anna"})
	d.web.approvals = d.newApprovals()
	admin := d.svc.people.Admin()
	door := map[string]any{"name": "Haustür", "domain": []any{"lock"}}
	for _, ctx := range []tools.Context{{Channel: tools.Agent, Person: admin}, {Channel: tools.Voice, Person: admin, Conversation: d.session},
		{Channel: tools.Stranger}} {
		if d.webApprove("HassTurnOff", door, ctx) == "" {
			t.Errorf("opened for %+v", ctx)
		}
	}
	if out := d.webApprove("HassTurnOff", door, tools.Context{Channel: tools.Console}); out != "" {
		t.Errorf("console: %s", out)
	}
	if out := d.webApprove("send_telegram", map[string]any{"to": "Anna", "text": "x"}, tools.Context{Channel: tools.Agent, Person: admin}); out != "" {
		t.Errorf("a message to oneself: %s", out)
	}
}
