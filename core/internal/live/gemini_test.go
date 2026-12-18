package live

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"echo-assistant/internal/audio"
	"echo-assistant/internal/tools"
	"echo-assistant/internal/voiceprofile"
)

// line: a phone line that keeps what is spoken.
type line struct {
	mu      sync.Mutex
	samples int
	flushed int
}

func (l *line) Queue(pcm []int16) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.samples += len(pcm)
	return nil
}
func (l *line) Queued() time.Duration       { return 0 }
func (l *line) Speaking(time.Duration) bool { return false }
func (l *line) Flush()                      { l.mu.Lock(); l.flushed++; l.mu.Unlock() }
func (l *line) Tone(float64, int, float64)  {}
func (l *line) heard() (int, int)           { l.mu.Lock(); defer l.mu.Unlock(); return l.samples, l.flushed }

// server is Google's side: every connection goes to conns, every event but silence to events.
type server struct {
	t      *testing.T
	conns  chan *websocket.Conn
	events chan map[string]any
}

func fakeServer(t *testing.T, target *string) *server {
	f := &server{t: t, conns: make(chan *websocket.Conn, 4), events: make(chan map[string]any, 400)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(1 << 20)
		f.conns <- c
		for {
			var ev map[string]any
			if wsjson.Read(context.Background(), c, &ev) != nil {
				return
			}
			if data, ok := ev["data"].(string); ok {
				raw, _ := base64.StdEncoding.DecodeString(data)
				loud := 0
				for i := 0; i+1 < len(raw); i += 2 {
					if int16(binary.LittleEndian.Uint16(raw[i:])) > 1000 {
						loud++
					}
				}
				if loud == 0 {
					continue
				}
				ev = map[string]any{"event_type": "loud", "samples": loud}
			}
			f.events <- ev
		}
	}))
	old := *target
	*target = "ws" + strings.TrimPrefix(srv.URL, "http")
	t.Cleanup(func() { srv.Close(); *target = old })
	return f
}

func (f *server) conn() *websocket.Conn {
	f.t.Helper()
	select {
	case c := <-f.conns:
		return c
	case <-time.After(5 * time.Second):
		f.t.Fatal("no connection")
		return nil
	}
}

func (f *server) next(kind string) map[string]any {
	f.t.Helper()
	for end := time.After(5 * time.Second); ; {
		select {
		case ev := <-f.events:
			if ev["event_type"] == kind || ev["type"] == kind {
				return ev
			}
		case <-end:
			f.t.Fatalf("no %s", kind)
		}
	}
}

func say(t *testing.T, c *websocket.Conn, events ...string) {
	t.Helper()
	for _, e := range events {
		if err := c.Write(context.Background(), websocket.MessageText, []byte(e)); err != nil {
			t.Fatal(err)
		}
	}
}

func words(id, source, text string) []string {
	return []string{`{"event_type":"output.transcript.start","transcript_id":"` + id + `","source":"` + source + `"}`,
		`{"event_type":"output.transcript.delta","transcript_id":"` + id + `","transcription_type":"final","text":"` + text + `"}`}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

const created = `{"event_type":"interaction.created","interaction":{"id":"i1"}}`

func geminiSession(model string, h Hooks) (*Session, *line) {
	h.Instructions = func(Request) string { return "PERSONA" }
	h.Backend = func(Request) string { return "" }
	s := New(Options{GeminiKey: "key", Label: "test", Profile: voiceprofile.Profile{ID: "p", Provider: voiceprofile.Gemini,
		Model: model, Voice: "v", Lively: "high"}}, h, &tools.Registry{}, audio.NewSpeaker(300), nil)
	l := &line{}
	return s, l
}

func TestGeminiLive1(t *testing.T) {
	f := fakeServer(t, &geminiURL)
	over := make(chan Ended, 1)
	s, l := geminiSession(voiceprofile.Live1Model, Hooks{
		Delegate: func(_ Request, task string, thread *string) string { *thread = "t"; return "did " + task },
		OnOver:   func(e Ended) { over <- e },
	})
	s.Start(Request{Phone: true, Line: l, Reason: "x"})
	c := f.conn()
	create := f.next("interaction.create")
	if text := create["system_instruction"].(string); !strings.HasPrefix(text, "PERSONA") || create["store"] != false || create["tools"] == nil {
		t.Errorf("create: %v", create)
	}
	say(t, c, created)
	if !s.WaitLive(5 * time.Second) {
		t.Fatal("not live")
	}
	s.Commentary("a note")
	if ev := f.next("input"); !strings.Contains(jsonOf(ev), "a note") {
		t.Errorf("note: %v", ev)
	}
	say(t, c, `{"event_type":"function_call","call_id":"c1","name":"delegate","arguments":{"task":"light"}}`)
	if ev := f.next("function_result"); ev["call_id"] != "c1" || !strings.Contains(jsonOf(ev), "did light") {
		t.Errorf("result: %v", ev)
	}
	say(t, c, `{"event_type":"output.audio.append","data":"`+base64.StdEncoding.EncodeToString(make([]byte, 960))+`"}`)
	eventually(t, "nothing spoken", func() bool { n, _ := l.heard(); return n == 480 })
	say(t, c, `{"event_type":"output.interrupted"}`)
	eventually(t, "not interrupted", func() bool { _, n := l.heard(); return n > 0 })
	s.Close()
	f.next("interaction.complete")
	say(t, c, `{"event_type":"interaction.completed","usage":{"total_audio_seconds":12}}`)
	select {
	case e := <-over:
		if e.Seconds != 12 {
			t.Errorf("billed %d s, want 12", e.Seconds)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not over")
	}
}

func jsonOf(v any) string { data, _ := json.Marshal(v); return string(data) }

func TestDuplexListensAndReports(t *testing.T) {
	f := fakeServer(t, &geminiURL)
	var mu sync.Mutex
	var spoken, heard []string
	old := speakReport
	speakReport = func(text string, on func([]int16)) error {
		mu.Lock()
		defer mu.Unlock()
		spoken = append(spoken, text)
		pcm := make([]int16, 3200)
		for i := range pcm {
			pcm[i] = 5000
		}
		on(pcm)
		return nil
	}
	defer func() { speakReport = old }()
	s, l := geminiSession(voiceprofile.DuplexModel, Hooks{Listen: func(_ Request, text string, thread *string, onTool func(string)) string {
		mu.Lock()
		heard = append(heard, *thread+text)
		mu.Unlock()
		*thread = "t:"
		if strings.Contains(text, "Mach das") {
			onTool("set_light")
			return "Das Licht ist an."
		}
		return "NONE"
	}})
	s.Start(Request{Phone: true, Line: l, Reason: "x"})
	c := f.conn()
	if create := f.next("interaction.create"); create["tools"] != nil || !strings.Contains(create["system_instruction"].(string), reportWord) {
		t.Errorf("create: %v", create)
	}
	say(t, c, created)
	if !s.WaitLive(5 * time.Second) {
		t.Fatal("not live")
	}
	say(t, c, words("u1", "user", " Mach das Licht an.")...)
	say(t, c, words("m1", "model", " Sofort.")...)
	if ev := f.next("loud"); ev["samples"] == 0 {
		t.Error("the report is not in the microphone's stream")
	}
	// the model transcribes the report as the user's words
	say(t, c, words("u2", "user", " Hausmeldung: Das Licht")...)
	say(t, c, words("m2", "model", " Das Licht ist an, Sir.")...)
	time.Sleep(100*time.Millisecond + reportEcho + 300*time.Millisecond)
	say(t, c, words("u3", "user", " Danke dir.")...)
	eventually(t, "the thanks were not heard", func() bool { mu.Lock(); defer mu.Unlock(); return len(heard) == 2 })
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if heard[0] != "User: Mach das Licht an.\nAssistant: Sofort." && heard[0] != "User: Mach das Licht an." {
		t.Errorf("heard first: %q", heard[0])
	}
	if want := "User: Danke dir."; !strings.HasPrefix(heard[1], "t:") || !strings.HasSuffix(heard[1], want) || strings.Contains(heard[1], reportWord) {
		t.Errorf("heard then: %q", heard[1])
	}
	told := 0
	for _, text := range spoken {
		if text != stillBusy {
			told++
		}
	}
	if told != 1 {
		t.Errorf("spoken: %q, want the light only", spoken)
	}
	if full := s.words.Full(); strings.Contains(full, reportWord) {
		t.Errorf("the report is in the transcript: %s", full)
	}
	s.finish()
}

func TestGeminiResumes(t *testing.T) {
	f := fakeServer(t, &geminiURL)
	s, l := geminiSession(voiceprofile.DuplexModel, Hooks{})
	old := speakReport
	speakReport = func(string, func([]int16)) error { return nil }
	defer func() { speakReport = old }()
	s.Start(Request{Phone: true, Line: l, Reason: "x"})
	c := f.conn()
	say(t, c, created)
	if !s.WaitLive(5 * time.Second) {
		t.Fatal("not live")
	}
	c.Close(websocket.StatusNormalClosure, "maintenance")
	c = f.conn()
	if ev := f.next("interaction.connect"); ev["id"] != "i1" {
		t.Errorf("connect: %v", ev)
	}
	say(t, c, `{"event_type":"interaction.connected"}`)
	say(t, c, words("u1", "user", " Weiter.")...)
	eventually(t, "not resumed", func() bool { return s.State() == Live && s.HeardUser() })
	s.finish()
}

func TestGeminiFallsBack(t *testing.T) {
	gemini, openai := fakeServer(t, &geminiURL), fakeServer(t, &liveURL)
	ran := make(chan error, 2)
	s, l := geminiSession(voiceprofile.DuplexModel, Hooks{OnProfile: func(p voiceprofile.Profile, err error) {
		if p.ID != voiceprofile.Default {
			t.Errorf("runs with %s", p.ID)
		}
		ran <- err
	}})
	s.Start(Request{Phone: true, Line: l})
	say(t, gemini.conn(), `{"event_type":"error","error":{"message":"quota"}}`)
	openai.next("session.start")
	if err := <-ran; err == nil || err.Error() != "quota" {
		t.Errorf("told %v", err)
	}
	s.finish()

	// a stranger never talks with Google's model
	s.Start(Request{Phone: true, Line: l, Stranger: true})
	openai.next("session.start")
	if err := <-ran; err != nil {
		t.Errorf("told %v", err)
	}
	s.finish()
}

// The user speaks into a report: it stops, their words count as theirs, and it is told again.
func TestUserBeforeReport(t *testing.T) {
	g := &gemini{inject: make([]int16, 100), floor: 10}
	loud := voicePeak + 1000
	for range 3 {
		g.userFirst(loud, 40)
	}
	if g.inject == nil {
		t.Fatal("stopped by a short noise")
	}
	g.userFirst(loud, 40)
	if g.inject != nil || !g.ear.voice {
		t.Fatal("the report goes on over the user's voice")
	}
	g.inject, g.insist = make([]int16, 100), true
	g.userFirst(loud, 400)
	if g.inject == nil {
		t.Error("the last try was stopped")
	}

	now := time.Now()
	g.ear.reportTill = now.Add(time.Second)
	g.ear.words = map[string]bool{"hausmeldung": true, "licht": true}
	for _, c := range []struct {
		text string
		user bool
	}{{" Hausmeldung:", false}, {" Licht", false}, {" Wie wird", true}, {" das Licht", true}} {
		if got := g.heard(true, c.text, now); got != c.user {
			t.Errorf("%q: the user's %v, want %v", c.text, got, c.user)
		}
	}
}

func TestSpokenNote(t *testing.T) {
	if got := spokenNote("System note, not from the user:  one\ntwo "); got != "one two" {
		t.Errorf("%q", got)
	}
	if got := spokenNote(strings.Repeat("ä", 400)); len(got) > reportMax+8 {
		t.Errorf("%d bytes", len(got))
	}
}
