package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"echo-assistant/internal/audio"
	"echo-assistant/internal/live"
	"echo-assistant/internal/openai"
	"echo-assistant/internal/store"
)

// No words in the first utterance after the wake word (music or noise set it off): the device
// listens on and ends unnoticed, GPT Live is not opened (it greeted every false start in the car,
// #75).
func TestNoWordsAfterWakeWordListensOn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"text": ""}`))
	}))
	defer srv.Close()
	openai.SetBase(srv.URL)
	defer openai.SetBase("https://api.openai.com")
	dir := store.Dir
	store.Dir = t.TempDir()
	defer func() { store.Dir = dir }()
	defer quickWrites.Wait() // the clip is written in the background: before TempDir is removed

	d := &device{}
	d.capture.active, d.capture.req, d.capture.gen, d.capture.deciding = true, live.Request{Wake: true}, 1, 1
	d.transcribeCommand(make([]int16, audio.MicRate), 1)
	if !d.capture.active || d.capture.gen != 1 {
		t.Fatalf("the start was decided (active %v, gen %d); want it listening on", d.capture.active, d.capture.gen)
	}
	if d.capture.deciding != 0 {
		t.Fatalf("deciding = %d, want 0", d.capture.deciding)
	}
}

// voices: a packet of the microphone (20 ms) loud enough to count as voice.
func voices() []int16 {
	pcm := make([]int16, audio.MicRate/50)
	for i := range pcm {
		pcm[i] = 2000
	}
	return pcm
}

// listeningDevice: the device listening since d, voice without words until now.
func listeningDevice(t *testing.T, since time.Duration, wake bool) *device {
	t.Helper()
	dir := store.Dir
	store.Dir = t.TempDir()
	t.Cleanup(func() { store.Dir = dir })
	d := &device{speaker: &audio.Speaker{}, session: live.New(live.Options{}, live.Hooks{}, nil, nil, nil)}
	now := time.Now()
	c := &d.capture
	c.active, c.req, c.gen, c.floor = true, live.Request{Wake: wake}, 1, 10
	c.started, c.voiceStart, c.lastVoice = now.Add(-since), now.Add(-time.Second), now
	c.firstVoice, c.totalMs = 0, 8000
	return d
}

// The TV talks on after a false start: the device stops listening in time, without "Wie bitte,
// Sir?" minutes later (27.12.2026).
func TestVoicesWithoutWordsEndInTime(t *testing.T) {
	d := listeningDevice(t, captureWakeMax+time.Second, true)
	d.feedCapture(voices())
	if d.capture.active || d.capture.again {
		t.Fatalf("active %v, asked again %v; want it ended silently", d.capture.active, d.capture.again)
	}
}

func TestListeningGoesOn(t *testing.T) {
	for name, set := range map[string]func(d *device){
		"in time":                 func(d *device) { d.capture.started = time.Now().Add(-captureWakeMax + 2*time.Second) },
		"a transcription is out":  func(d *device) { d.capture.deciding = 1 },
		"a quick command is busy": func(d *device) { d.capture.used = true },
	} {
		d := listeningDevice(t, captureWakeMax+time.Second, true)
		set(d)
		d.feedCapture(voices())
		if !d.capture.active {
			t.Errorf("%s: ended", name)
		}
	}
}
