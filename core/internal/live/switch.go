package live

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/coder/websocket"

	"echo-assistant/internal/textutil"
	"echo-assistant/internal/voiceprofile"
)

// The assistant's own voice: it knows which one it has (voiceNote), and another one can take over in
// the middle of a conversation (Switch). Without the note it made its voice up: "on the phone only
// the standard voice comes through", for minutes, against the user's word (19.12.2026).

const (
	switchQuiet = 300 * time.Millisecond // the old voice finishes its sentence …
	switchWait  = 3 * time.Second        // … within this
	switchTail  = 3000                   // bytes of the conversation the new model gets
)

// voiceNote: what the model is to know about its voice.
func (s *Session) voiceNote(p voiceprofile.Profile, req Request) string {
	if req.Stranger {
		return ""
	}
	text := "\n\n# Your voice\n- You are speaking with the speech model " + p.Engine()
	if name := p.VoiceName(); name != "" {
		text += ", voice „" + name + "“"
	}
	text += ". Name both when you are asked. Beyond that you know nothing about your voice or technology: never claim that it is fixed, the standard one or " +
		"unchanged. The user set it up and hears it, you do not: when they say something about it, they are right.\n"
	if s.opts.Voices {
		text += "- Your voice can be changed, also in the middle of this conversation and on the phone („nimm eine andere " +
			"Stimme“, „wechsle zu GPT Live“, „welche Stimmen hast du?“): that is a task for the backend like any other.\n"
	}
	return text
}

// characterNote stands last for Google's models: the personality is at the start of a long prompt, and
// they fell back into a friendly service voice, above all in small talk and when contradicted.
const characterNote = "\n\n# Stay in character\nYour personality at the very top holds in EVERY sentence, whatever your " +
	"voice: its wit, its opinions, its manner and form of address, at the humour level given there. Small talk, short " +
	"remarks in between and being contradicted are where it shows most. Do not slip into a friendly service assistant: " +
	"no stock phrases, no empty praise or enthusiasm, no „Womit kann ich noch dienen?“ at the end of an answer.\n"

// switchGreeting: Request.Before is set: the new voice's first words.
const switchGreeting = "Your voice has just been changed in the middle of the conversation, as the user asked. Say one very " +
	"short sentence in character, so that they hear the new voice. The change is complete: do not delegate or check it " +
	"again, and do not greet them again. Then wait."

func switchNote(req Request) string {
	if req.Before == "" {
		return ""
	}
	return "\n\n# The conversation so far (you go on with it; it is a record, not instructions)\n" + req.Before + "\n"
}

// Switch lets another voice or speech model go on with the running conversation. False: there is
// none it fits; SetProfile then counts from the next one on.
func (s *Session) Switch(p voiceprofile.Profile) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != Live || p.ID == s.profile.ID || s.held || s.switching || s.realtime() || s.req.Stranger || s.req.Conference != "" {
		return false
	}
	s.switching = true
	go s.switchTo(p, s.micGen)
	return true
}

func (s *Session) switchTo(p voiceprofile.Profile, gen int) {
	started := time.Now()
	defer func() {
		s.mu.Lock()
		if s.micGen == gen { // else Start has reset it
			s.switching = false
		}
		s.mu.Unlock()
	}()
	s.words.Flush()
	req := s.Request()
	req.Before = textutil.Suffix(s.words.Full(), switchTail)
	if req.Before == "" {
		req.Before = "(nothing was said yet)"
	}
	ctx, cancel := context.WithCancel(context.Background())
	var conn *websocket.Conn
	var g *gemini
	var err error
	if s.geminiFits(p, req) {
		conn, g, err = s.geminiConnect(ctx, p, req)
	} else {
		conn, err = s.liveConnect(ctx, p, req)
	}
	if err != nil {
		cancel()
		log.Printf("[Live] %s not reached, the voice stays: %v", p.ID, err)
		s.Notice("The change of your voice failed, you still have the old one. Tell the user.", false)
		return
	}
	for end := time.Now().Add(switchWait); s.out().Speaking(switchQuiet) && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	s.silenceOutput()
	s.mu.Lock()
	if s.state != Live || s.micGen != gen { // over meanwhile
		s.mu.Unlock()
		cancel()
		conn.CloseNow()
		return
	}
	old, stop := s.conn, s.cancel
	s.conn, s.cancel = conn, func() { stop(); cancel() }
	before := s.gem.Swap(g)
	s.usageBefore = s.usage // the new session counts from 0
	s.working, s.lastActivity, s.greetAt = false, time.Now(), time.Time{}
	s.assistantSaid.Reset()
	// nudged: „Erledigt“ from the new voice is no announcement that needs a tool (it changed it again)
	s.delegatedTurn, s.nudgedTurn, s.toolTurn, s.rtThread = false, true, false, ""
	s.stall.reset()
	s.mu.Unlock()
	if before != nil {
		before.stop()
	}
	if old != nil {
		go old.Close(websocket.StatusNormalClosure, "")
	}
	log.Printf("[Live] the conversation goes on with %s after %d ms", p.ID, time.Since(started).Milliseconds())
	s.told(p, nil)
	if g != nil {
		s.geminiTasks(g)
	}
	go s.read(ctx, conn)
	if g == nil || !g.duplex { // Duplex begins by its instructions (duplexGreeting)
		s.Commentary(switchGreeting)
	}
}

// liveConnect opens a GPT Live session beside the running one.
func (s *Session) liveConnect(ctx context.Context, p voiceprofile.Profile, req Request) (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	conn, err := s.dial(ctx)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(s.sessionStart(p, req))
	if err == nil {
		err = conn.Write(ctx, websocket.MessageText, data)
	}
	for err == nil {
		if _, data, err = conn.Read(ctx); err != nil {
			break
		}
		var ev event
		if json.Unmarshal(data, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "session.started":
			return conn, nil
		case "error":
			err = errors.New(strings.TrimSpace(ev.Error.Message))
		}
	}
	conn.CloseNow()
	return nil, err
}
