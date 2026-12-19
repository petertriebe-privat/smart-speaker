package main

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"echo-assistant/internal/config"
	"echo-assistant/internal/live"
	"echo-assistant/internal/peer"
	"echo-assistant/internal/tools"
	"echo-assistant/internal/voiceprofile"
)

func voiceDevice(t *testing.T, room string, p *peer.Service) *device {
	d := &device{cfg: &config.Config{Settings: config.Settings{StateDir: t.TempDir(), Room: room},
		Secrets: config.Secrets{"GEMINI_API_KEY": "k"}}, registry: &tools.Registry{}, peers: p,
		session:      live.New(live.Options{Label: "speaker"}, live.Hooks{}, &tools.Registry{}, nil, nil),
		phoneSession: live.New(live.Options{Label: "phone"}, live.Hooks{}, &tools.Registry{}, nil, nil)}
	d.addVoiceTool()
	return d
}

func askVoice(d *device, args string, from *live.Session) string {
	ctx := tools.Context{Channel: tools.Voice}
	if from != nil {
		ctx.Conversation = from
	}
	return d.registry.Call("own_voice", args, ctx)
}

// A device alone.
func TestOwnVoice(t *testing.T) {
	d := voiceDevice(t, "Küche", nil)
	if out := askVoice(d, `{}`, d.session); !strings.Contains(out, "speaker: GPT Live") || !strings.Contains(out, "[duplex-tutor-5]") {
		t.Errorf("asked: %s", out)
	}
	if out := askVoice(d, `{"voice":"Duplex Butler"}`, d.phoneSession); !strings.Contains(out, "phone calls: now Gemini Duplex, Butler") ||
		d.callProfile().ID != "duplex-concierge-7" || d.voiceProfile().ID != voiceprofile.Default {
		t.Errorf("in a call: %s", out)
	}
	if out := askVoice(d, `{"voice":"ruhig"}`, d.session); !strings.Contains(out, "several fit") || d.voiceProfile().ID != voiceprofile.Default {
		t.Errorf("not clear: %s", out)
	}
	if askVoice(d, `{"voice":"gpt-live-stone","where":"phone"}`, nil); d.callProfile().ID != "gpt-live-stone" {
		t.Errorf("phone: %s", d.callProfile().ID)
	}
	if out := askVoice(d, `{"voice":"gpt-live-stone","room":"Schlafzimmer"}`, nil); !strings.HasPrefix(out, "Error") || d.voiceProfile().ID != voiceprofile.Default {
		t.Errorf("a room without a speaker: %s", out)
	}
	delete(d.cfg.Secrets, "GEMINI_API_KEY")
	if out := askVoice(d, `{"voice":"duplex-tutor-5"}`, d.session); !strings.Contains(out, "Error") || d.voiceProfile().ID != voiceprofile.Default {
		t.Errorf("without a key: %s", out)
	}
}

// Two speakers: one changes the other's voice, the phone's on both, and all of them.
func TestOwnVoiceElsewhere(t *testing.T) {
	px, py := testPort(t), testPort(t)
	x := peer.New(testPeerKey, px, []string{"127.0.0.1:" + strconv.Itoa(py)})
	y := peer.New(testPeerKey, py, []string{"127.0.0.1:" + strconv.Itoa(px)})
	x.Name, x.Room, y.Name, y.Room, y.Primary = "Jarvis Schlafzimmer", "Schlafzimmer", "Jarvis Arbeitszimmer", "Arbeitszimmer", true
	idle := func() string { return "idle" }
	x.State, y.State = idle, idle
	bed, study := voiceDevice(t, "Schlafzimmer", x), voiceDevice(t, "Arbeitszimmer", y)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go x.Run(ctx)
	go y.Run(ctx)
	for end := time.Now().Add(heartbeatTest); len(x.Alive()) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the two do not see each other")
		}
	}
	want := func(what, out, bedSpeaker, bedPhone, studySpeaker, studyPhone string) {
		t.Helper()
		got := []string{bed.voiceProfile().ID, bed.callProfile().ID, study.voiceProfile().ID, study.callProfile().ID}
		if w := []string{bedSpeaker, bedPhone, studySpeaker, studyPhone}; strings.Join(got, " ") != strings.Join(w, " ") {
			t.Errorf("%s: %v, want %v (%s)", what, got, w, out)
		}
	}
	const gpt, stone, butler, flitz = "gpt-live", "gpt-live-stone", "duplex-concierge-7", "gpt-live-flitz"
	out := askVoice(bed, `{"voice":"GPT Live Stone","room":"Arbeitszimmer","pace":"low"}`, bed.session)
	want("the other room", out, gpt, gpt, stone, gpt)
	if study.voiceProfile().Pace != "low" || !strings.Contains(out, "Jarvis Arbeitszimmer: speaker: now GPT Live, Stone") {
		t.Errorf("pace %q: %s", study.voiceProfile().Pace, out)
	}
	out = askVoice(bed, `{"voice":"Duplex Butler","where":"phone"}`, bed.session)
	want("the phone, wherever it is answered", out, gpt, butler, stone, butler)
	out = askVoice(study, `{"voice":"gpt-live-flitz","room":"all"}`, study.session)
	want("everywhere", out, flitz, flitz, flitz, flitz)
	if v := config.LoadHA(bed.cfg.Settings.StateDir); v.VoiceProfile != flitz || v.CallProfile != flitz {
		t.Errorf("not kept there: %+v", v)
	}
	out = askVoice(bed, `{"room":"all"}`, bed.session)
	if strings.Count(out, "All voices:") != 1 || !strings.Contains(out, "Jarvis Arbeitszimmer: speaker: GPT Live, Flitz") {
		t.Errorf("asked: %s", out)
	}
	want("only asked", out, flitz, flitz, flitz, flitz)
}
