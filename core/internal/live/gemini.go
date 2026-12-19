package live

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"echo-assistant/internal/audio"
	"echo-assistant/internal/netx"
	"echo-assistant/internal/voiceprofile"
)

// Gemini: a session may talk to Google's Live Interactions API instead of GPT Live (the voice
// profile, SetProfile). The rest of the session keeps speaking GPT Live, as with the Realtime API
// (realtime.go): this file translates both ways. Two models:
//
// gemini-live-1 takes turns. It has one function, delegate, whose task runs the backend
// (Hooks.Delegate), and takes notes as text.
//
// gemini-live-duplex-1 listens while it talks: it puts in a "mhm" and interrupts. Its one function,
// ask_house, it calls for some requests only; the rest goes through its ear (duplex.go).

var (
	geminiURL     = "wss://generativelanguage.googleapis.com/v1beta/interactions/live"
	geminiTimeout = 6 * time.Second // then GPT Live takes over
	geminiAhead   = ms("GEMINI_AHEAD_MS", 250)
)

const (
	geminiRate       = 16000
	geminiKeepalive  = 100 * time.Millisecond // the stream must not pause (it ends after 60 s without)
	geminiReconnects = 5
)

const geminiDelegateNote = "\n\n# Delegating\nTo delegate means to call your function delegate with the complete task in " +
	"German. Call it at once, in the same turn, for everything to be done or looked up, also while you are in the " +
	"middle of something else. Never say that something is done, on, off or found before its result is there.\n"

type gemini struct {
	profile voiceprofile.Profile
	duplex  bool
	id      string // the interaction, for reconnecting
	done    chan struct{}
	once    sync.Once
	play    chan []int16
	reports chan report // duplex.go

	sendMu sync.Mutex // the microphone's stream: one chunk after the other
	down   audio.Downsampler
	sentAt time.Time
	inject []int16 // the report being spoken to the model (16 kHz)
	floor  int     // the microphone's quiet level, its peak
	insist bool    // the report goes on whoever speaks
	voiced int     // so long the user speaks into the report, ms

	mu          sync.Mutex
	source      map[string]string // transcript id -> "user", "model"
	reconnected int
	ear         ear // duplex.go
}

func (g *gemini) stop() { g.once.Do(func() { close(g.done) }) }

// SetProfile chooses the speech model, voice and backend for the next conversation.
func (s *Session) SetProfile(p voiceprofile.Profile) {
	s.mu.Lock()
	s.profileNext = p
	s.mu.Unlock()
}

// Profile of the running (or last) conversation.
func (s *Session) Profile() voiceprofile.Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.profile
}

// geminiFits: strangers on the phone, and calls of several people, stay with GPT Live: there a
// model that says more than it knows does harm.
func (s *Session) geminiFits(p voiceprofile.Profile, req Request) bool {
	return p.Provider == voiceprofile.Gemini && !s.realtime() && !req.Stranger && req.Conference == "" && req.Callback == ""
}

// geminiConnect opens the session; on an error nothing has begun and GPT Live can take over.
func (s *Session) geminiConnect(ctx context.Context, p voiceprofile.Profile, req Request) (*websocket.Conn, *gemini, error) {
	if s.opts.GeminiKey == "" {
		return nil, nil, errors.New("GEMINI_API_KEY missing")
	}
	g := &gemini{profile: p, duplex: p.Duplex(), done: make(chan struct{}), play: make(chan []int16, 4096),
		reports: make(chan report, 16), source: map[string]string{}}
	conn, id, err := s.geminiDial(ctx, s.geminiCreate(g, req), "interaction.created")
	if err != nil {
		return nil, nil, err
	}
	g.id = id
	return conn, g, nil
}

func (s *Session) geminiCreate(g *gemini, req Request) map[string]any {
	p := g.profile
	create := map[string]any{"event_type": "interaction.create", "model": p.Model, "store": false,
		"generation_config": map[string]any{"thinking_level": cmp.Or(p.Thinking, "low"),
			"speech_config": []any{map[string]any{"voice": p.Voice, "language": cmp.Or(p.Language, "de-DE")}},
			"audio_config":  map[string]any{"input_stream": fmt.Sprintf("audio/pcm;rate=%d", geminiRate)}}}
	instructions := s.hooks.Instructions(req) + s.voiceNote(p, req) + switchNote(req)
	if g.duplex {
		instructions += duplexInstructions(p, req)
		create["tools"] = []any{askHouseTool()}
	} else {
		instructions += geminiDelegateNote
		create["tools"] = []any{delegateTool()}
	}
	create["system_instruction"] = instructions + characterNote
	return create
}

type geminiEvent struct {
	Type          string `json:"event_type"`
	ID            string `json:"id"`
	InteractionID string `json:"interaction_id"`
	Interaction   struct {
		ID string `json:"id"`
	} `json:"interaction"`
	Data         string          `json:"data"`
	TranscriptID string          `json:"transcript_id"`
	Source       string          `json:"source"`
	Kind         string          `json:"transcription_type"`
	Text         string          `json:"text"`
	CallID       string          `json:"call_id"`
	Name         string          `json:"name"`
	Arguments    json.RawMessage `json:"arguments"`
	Usage        struct {
		AudioSeconds float64 `json:"total_audio_seconds"`
		Input        int     `json:"total_input_tokens"`
		Output       int     `json:"total_output_tokens"`
	} `json:"usage"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// geminiDial connects, sends the first event and waits for its answer (want).
func (s *Session) geminiDial(ctx context.Context, first map[string]any, want string) (*websocket.Conn, string, error) {
	ctx, cancel := context.WithTimeout(ctx, geminiTimeout)
	defer cancel()
	header := http.Header{}
	header.Set("x-goog-api-key", s.opts.GeminiKey)
	conn, resp, err := websocket.Dial(ctx, geminiURL, &websocket.DialOptions{
		HTTPClient: netx.Client(0), HTTPHeader: header, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		if resp != nil {
			err = fmt.Errorf("%w (HTTP %d)", err, resp.StatusCode)
		}
		return nil, "", err
	}
	conn.SetReadLimit(16 << 20)
	data, err := json.Marshal(first)
	if err == nil {
		err = conn.Write(ctx, websocket.MessageText, data)
	}
	for err == nil {
		if _, data, err = conn.Read(ctx); err != nil {
			break
		}
		var ev geminiEvent
		if json.Unmarshal(data, &ev) != nil {
			continue
		}
		switch ev.Type {
		case want:
			return conn, cmp.Or(ev.Interaction.ID, ev.InteractionID, ev.ID), nil
		case "error":
			err = errors.New(ev.Error.Message)
		}
	}
	conn.CloseNow()
	return nil, "", err
}

// geminiTasks run beside the reader as long as the model talks here.
func (s *Session) geminiTasks(g *gemini) {
	go s.geminiPlay(g)
	go s.geminiKeepalive(g)
	if g.duplex {
		go s.duplexReports(g)
		go s.duplexListen(g)
	}
}

// geminiRun: the session is up.
func (s *Session) geminiRun(g *gemini) {
	s.geminiTasks(g)
	data, _ := json.Marshal(map[string]any{"type": "session.started", "session": map[string]any{"id": g.id}})
	s.onEvent(data)
	if g.duplex && duplexGreeting(s.Request()) != "" {
		s.mu.Lock()
		s.greetAt = time.Time{} // it greets by its instructions
		s.mu.Unlock()
	}
}

// geminiResume: Google closes connections for maintenance; the conversation goes on over a new one.
func (s *Session) geminiResume(ctx context.Context, g *gemini, old *websocket.Conn, why error) bool {
	if s.State() != Live || g.id == "" || g.reconnected >= geminiReconnects {
		return false
	}
	g.reconnected++
	conn, _, err := s.geminiDial(ctx, map[string]any{"event_type": "interaction.connect", "id": g.id}, "interaction.connected")
	if err != nil {
		log.Printf("[Gemini] connection lost (%v), not resumed: %v", why, err)
		return false
	}
	s.mu.Lock()
	ok := s.conn == old && s.state == Live
	if ok {
		s.conn = conn
	}
	s.mu.Unlock()
	if !ok {
		conn.CloseNow()
		return true // closed meanwhile
	}
	log.Printf("[Gemini] resumed on a new connection (%v)", why)
	go s.read(ctx, conn)
	return true
}

func (s *Session) geminiSend(event map[string]any) bool {
	data, err := json.Marshal(event)
	return err == nil && s.sendRaw(data)
}

// geminiOut translates what the session sends in GPT Live's protocol.
func (s *Session) geminiOut(g *gemini, event any) {
	m, ok := event.(map[string]any)
	if !ok {
		return
	}
	switch m["type"] {
	case "session.commentary.append":
		text, _ := m["content"].(string)
		if strings.TrimSpace(text) == "" {
			return
		}
		if g.duplex {
			g.report(text)
			return
		}
		s.geminiSend(map[string]any{"event_type": "input", "content": []any{map[string]any{"type": "text", "text": text}}})
	case "session.close":
		s.geminiSend(map[string]any{"event_type": "interaction.complete"})
	default:
		log.Printf("[Gemini] not translated: %v", m["type"])
	}
}

// geminiMic: 24 kHz microphone audio, as the session has it.
func (s *Session) geminiMic(g *gemini, pcm []int16) {
	g.sendMu.Lock()
	defer g.sendMu.Unlock()
	if g.duplex {
		g.userFirst(peakOf(pcm), len(pcm)*1000/audio.SpeakerRate)
	}
	s.geminiAppend(g, g.down.Process(pcm, nil))
}

// geminiAppend sends 16 kHz audio with the report mixed in. Called with g.sendMu held.
func (s *Session) geminiAppend(g *gemini, pcm []int16) {
	n := min(len(pcm), len(g.inject))
	for i := range n {
		pcm[i] = int16(max(-32768, min(32767, int(pcm[i])+int(g.inject[i]))))
	}
	g.inject = g.inject[n:]
	raw := make([]byte, len(pcm)*2)
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(raw[i*2:], uint16(v))
	}
	g.sentAt = time.Now()
	s.geminiSend(map[string]any{"event_type": "input.audio.append", "data": base64.StdEncoding.EncodeToString(raw)})
}

// geminiKeepalive: silence while no microphone audio comes (muted, a quiet line, "Ja, Sir?").
func (s *Session) geminiKeepalive(g *gemini) {
	t := time.NewTicker(geminiKeepalive)
	defer t.Stop()
	for {
		select {
		case <-g.done:
			return
		case <-t.C:
		}
		if s.State() != Live {
			continue
		}
		g.sendMu.Lock()
		if time.Since(g.sentAt) > geminiKeepalive*3/2 {
			s.geminiAppend(g, make([]int16, geminiKeepalive*geminiRate/time.Second))
		}
		g.sendMu.Unlock()
	}
}

// geminiPlay hands the voice to the speaker shortly before it is due: it can come faster than it
// is spoken, and a full speaker would hold up the reader. Silence is left out while it is behind.
func (s *Session) geminiPlay(g *gemini) {
	for {
		var pcm []int16
		select {
		case <-g.done:
			return
		case pcm = <-g.play:
		}
		if len(g.play)*len(pcm) > audio.SpeakerRate && peakOf(pcm) < silencePeak {
			continue
		}
		for s.out().Queued() > geminiAhead {
			select {
			case <-g.done:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		if err := s.out().Queue(pcm); err != nil {
			log.Printf("[Warning] speaker: %v", err)
		}
		if peakOf(pcm) >= silencePeak {
			g.spoken(s.out().Queued())
		}
	}
}

func (g *gemini) queue(pcm []int16) {
	select {
	case g.play <- pcm:
	default:
		log.Print("[Gemini] more than the player can hold, audio dropped")
	}
}

// drop: what is not spoken yet is not spoken any more.
func (g *gemini) drop() {
	for {
		select {
		case <-g.play:
		default:
			return
		}
	}
}

// geminiEvent translates an event of the Live Interactions API into GPT Live's for onEvent.
func (s *Session) geminiEvent(g *gemini, data []byte) {
	var ev geminiEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		log.Printf("[Gemini] not readable (%v): %.120s", err, data)
		return
	}
	live := func(m map[string]any) {
		out, _ := json.Marshal(m)
		s.onEvent(out)
	}
	switch ev.Type {
	case "output.audio.append":
		s.onAudio(ev.Data)
	case "output.transcript.start":
		g.mu.Lock()
		g.source[ev.TranscriptID] = ev.Source
		g.mu.Unlock()
	case "output.transcript.delta":
		if ev.Kind == "interim" || ev.Text == "" {
			return
		}
		g.mu.Lock()
		user := g.source[ev.TranscriptID] == "user"
		g.mu.Unlock()
		if g.duplex && !g.heard(user, ev.Text, time.Now()) {
			return // the report's own words
		}
		kind := "session.output_transcript.delta"
		if user {
			kind = "session.input_transcript.delta"
		}
		live(map[string]any{"type": kind, "delta": ev.Text})
	case "output.transcript.stop":
		g.mu.Lock()
		delete(g.source, ev.TranscriptID)
		g.mu.Unlock()
	case "output.interrupted":
		g.drop()
		s.out().Flush()
	case "output.audio.stop":
		s.stall.idle()
	case "function_call":
		switch ev.Name {
		case "delegate":
			s.geminiDelegate(ev.CallID, ev.Arguments)
		case askHouse:
			var args struct {
				Task string `json:"task"`
			}
			json.Unmarshal(ev.Arguments, &args)
			log.Printf("[Delegation] %s: %.160q", askHouse, args.Task)
			if answer := g.asked(ev.CallID, args.Task, time.Now()); answer != "" {
				s.houseResult(ev.CallID, answer)
			}
		}
	case "interaction.status_update":
		if u := ev.Usage; u.AudioSeconds > 0 { // every 15 s
			live(map[string]any{"type": "session.usage.updated", "usage": map[string]any{"seconds": u.AudioSeconds}})
		}
	case "interaction.completed", "interaction.cancelled":
		u := ev.Usage
		log.Printf("[Gemini] %s, %s: %.0f s, tokens in %d, out %d", g.profile.Model, g.profile.Voice, u.AudioSeconds, u.Input, u.Output)
		reason := "close_requested"
		if s.State() != Closing {
			reason = strings.TrimPrefix(ev.Type, "interaction.")
		}
		live(map[string]any{"type": "session.closed", "reason": reason, "usage": map[string]any{"seconds": u.AudioSeconds}})
	case "error":
		live(map[string]any{"type": "error", "error": map[string]any{"message": ev.Error.Message}})
	case "interaction.requires_reconnection", "output.audio.start", "usage_update", "interaction.created",
		"interaction.connected", "interaction.updated", "step.start", "step.delta", "step.stop":
	default:
		if _, seen := seenTypes.LoadOrStore("gemini:"+ev.Type, true); !seen {
			log.Printf("[Gemini] %s: %.300s", ev.Type, data)
		}
	}
}

// geminiDelegate: gemini-live-1's function: the backend's answer goes back as its result.
func (s *Session) geminiDelegate(callID string, arguments json.RawMessage) {
	var args struct {
		Task string `json:"task"`
	}
	json.Unmarshal(arguments, &args)
	g := s.gem.Load()
	s.runDelegate(args.Task, func(out string) {
		if s.gem.Load() != g { // another voice has taken over (switch.go)
			s.Notice("Result of what the user asked for before your voice changed: "+out, false)
			return
		}
		s.geminiSend(map[string]any{"event_type": "function_result", "call_id": callID, "name": "delegate",
			"is_error": strings.HasPrefix(out, "Error"), "result": map[string]any{"result": out}})
	})
}
