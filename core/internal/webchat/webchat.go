// Package webchat: the written conversations in the browser (board.Web, docs in devices/web). Unlike
// Telegram and WhatsApp (chatcore) a person has several, with titles, and finds them again on
// every browser; an answer is shown while it is written and can be stopped. A conversation that
// has been quiet for a while goes to the memory like any other, and can still be continued.
//
// The gateway (internal/webgate) hands in requests with the person it has authenticated; what
// happens goes out as events through Service.Emit.
package webchat

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"echo-assistant/internal/agent"
	"echo-assistant/internal/prompts"
	"echo-assistant/internal/store"
	"echo-assistant/internal/textutil"
)

const (
	dir         = "webchat"
	maxChats    = 300     // per person; the oldest go
	maxText     = 32000   // characters of a message
	maxFile     = 8 << 20 // an attachment
	maxThumb    = 80 << 10
	maxRunning  = 3    // answers being written at once
	recapChars  = 8000 // earlier messages for a thread OpenAI no longer has
	titleRunes  = 60
	sweepEvery  = time.Minute
	textEvery   = 60 * time.Millisecond // the answer's text goes out in pieces of this length
	channelName = "web"                 // the memory's channel
)

// Message: one entry of a conversation.
type Message struct {
	Role    string    `json:"role"` // "user" or "assistant"
	Text    string    `json:"text"`
	At      time.Time `json:"at"`
	File    string    `json:"file,omitempty"`    // an attachment's name
	Thumb   string    `json:"thumb,omitempty"`   // a small preview of a picture, as data URL
	Failed  bool      `json:"failed,omitempty"`  // Text is the error
	Stopped bool      `json:"stopped,omitempty"` // the user stopped the answer
}

// Chat: one conversation, a file in the store.
type Chat struct {
	ID       string    `json:"id"`
	Person   string    `json:"person"`
	Title    string    `json:"title"`
	Thread   string    `json:"thread,omitempty"` // previous_response_id, "" = none
	Updated  time.Time `json:"updated"`
	Archived int       `json:"archived"` // so many messages are in the memory already
	Messages []Message `json:"messages"`
}

// Summary: a conversation in the list.
type Summary struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Updated time.Time `json:"updated"`
	Running bool      `json:"running,omitempty"`
}

// Upload: a file sent along with a message.
type Upload struct {
	Name  string `json:"name"`
	MIME  string `json:"mime"`
	Data  string `json:"data"`            // base64
	Thumb string `json:"thumb,omitempty"` // a picture's preview as data URL
}

// Request from a browser. Person and Client are set by the gateway, never by the browser.
type Request struct {
	Op     string  `json:"op"` // list, open, send, stop, rename, delete
	Person string  `json:"person"`
	Client string  `json:"client"`
	Chat   string  `json:"chat,omitempty"` // "" with send: a new conversation
	Text   string  `json:"text,omitempty"`
	Ref    string  `json:"ref,omitempty"` // send: the browser's mark, comes back in "started"
	File   *Upload `json:"file,omitempty"`
}

// Event to the browsers of Person, or to Client alone (an answer to its question).
//
//	list     the conversations
//	opened   one with its messages (and Draft, when an answer is being written)
//	started  a message was taken (Message), the answer begins; Ref from the request
//	delta    more of the answer's text
//	tool     a tool runs (Text: its name); what was written so far was not the answer
//	done     the answer (Message)
//	renamed, deleted
//	error    Text
type Event struct {
	Event   string    `json:"event"`
	Person  string    `json:"person"`
	Client  string    `json:"client,omitempty"`
	Chat    string    `json:"chat,omitempty"`
	Ref     string    `json:"ref,omitempty"`
	Title   string    `json:"title,omitempty"`
	Text    string    `json:"text,omitempty"`
	Message *Message  `json:"message,omitempty"`
	Chats   []Summary `json:"chats,omitempty"`
	History []Message `json:"history,omitempty"`
	Running bool      `json:"running,omitempty"`
	Draft   string    `json:"draft,omitempty"`
}

type run struct {
	cancel context.CancelFunc
	draft  string // the answer so far
}

// Service keeps the conversations. Set the functions before the first Handle.
type Service struct {
	// Ask answers a message (agent.Agent.Run).
	Ask func(task string, o agent.Options) string
	// Emit sends an event to the browsers; it keeps the order and may block for a moment.
	Emit func(Event)
	// Remember hands a conversation that went quiet to the memory.
	Remember func(transcript string, started time.Time, person, channel string)
	// Quiet: so long without a message ends a conversation for the memory.
	Quiet time.Duration

	mu      sync.Mutex
	chats   map[string]*Chat
	running map[string]*run
}

// New loads the conversations kept in the store.
func New() *Service {
	s := &Service{chats: map[string]*Chat{}, running: map[string]*run{},
		Quiet: time.Duration(prompts.Int("TELEGRAM_THREAD_MS", 30*60*1000)) * time.Millisecond}
	files, _ := filepath.Glob(store.Path(dir + "/*.json"))
	for _, f := range files {
		var c Chat
		if store.LoadJSON(dir+"/"+filepath.Base(f), &c) && validID.MatchString(c.ID) && c.Person != "" {
			s.chats[c.ID] = &c
		} else {
			log.Printf("[Web chat] %s is not readable, left alone", filepath.Base(f))
		}
	}
	return s
}

// Run hands quiet conversations to the memory until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.sweep(time.Now())
		}
	}
}

var validID = regexp.MustCompile(`^[a-z2-7]{16}$`)

func newID() string { return strings.ToLower(rand.Text()[:16]) }

func fileOf(id string) string { return dir + "/" + id + ".json" }

// saveLocked writes a conversation to the store.
func (s *Service) saveLocked(c *Chat) {
	if err := store.SaveJSON(fileOf(c.ID), c); err != nil {
		log.Printf("[Web chat] could not be saved: %v", err)
	}
}

// Handle takes a request; the answer to a message is written in the background.
func (s *Service) Handle(r Request) {
	if r.Person == "" {
		return // nobody: the gateway always names one
	}
	fail := func(text string) {
		s.Emit(Event{Event: "error", Person: r.Person, Client: r.Client, Chat: r.Chat, Ref: r.Ref, Text: text})
	}
	s.mu.Lock()
	var c *Chat
	if r.Chat != "" {
		// Somebody else's conversation is as unknown as one that does not exist.
		if c = s.chats[r.Chat]; c == nil || c.Person != r.Person {
			s.mu.Unlock()
			fail("Diese Unterhaltung gibt es nicht mehr.")
			return
		}
	}
	if c == nil && r.Op != "list" && r.Op != "send" {
		s.mu.Unlock()
		return
	}
	var out Event
	switch r.Op {
	case "list":
		out = Event{Event: "list", Client: r.Client, Chats: s.listLocked(r.Person)}
	case "open":
		out = Event{Event: "opened", Client: r.Client, Chat: c.ID, Title: c.Title, History: slices.Clone(c.Messages)}
		if w := s.running[c.ID]; w != nil {
			out.Running, out.Draft = true, w.draft
		}
	case "stop":
		if w := s.running[c.ID]; w != nil {
			w.cancel()
		}
		s.mu.Unlock()
		return
	case "rename":
		title := shortTitle(r.Text)
		if title == "" {
			s.mu.Unlock()
			return
		}
		c.Title = title
		s.saveLocked(c)
		out = Event{Event: "renamed", Chat: c.ID, Title: title}
	case "delete":
		if w := s.running[c.ID]; w != nil {
			w.cancel()
		}
		// What was said still goes to the memory, as with every other channel.
		s.rememberLocked(c)
		delete(s.chats, c.ID)
		store.Remove(fileOf(c.ID))
		out = Event{Event: "deleted", Chat: c.ID}
	case "send":
		s.mu.Unlock()
		if text := s.send(r); text != "" {
			fail(text)
		}
		return
	default:
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	out.Person = r.Person
	s.Emit(out)
}

func (s *Service) listLocked(person string) []Summary {
	list := []Summary{}
	for _, c := range s.chats {
		if c.Person == person {
			list = append(list, Summary{ID: c.ID, Title: c.Title, Updated: c.Updated, Running: s.running[c.ID] != nil})
		}
	}
	slices.SortFunc(list, func(a, b Summary) int { return b.Updated.Compare(a.Updated) })
	return list
}

func shortTitle(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > titleRunes {
		line = strings.TrimSpace(string(r[:titleRunes])) + "…"
	}
	return line
}

// attachment checks an upload; the error is for the user.
func attachment(u *Upload) (*agent.File, string) {
	data, err := base64.StdEncoding.DecodeString(u.Data)
	if err != nil || len(data) == 0 {
		return nil, "Die Datei kam nicht vollständig an."
	}
	if len(data) > maxFile {
		return nil, fmt.Sprintf("Die Datei ist zu groß (höchstens %d MB).", maxFile>>20)
	}
	name := filepath.Base(strings.ReplaceAll(strings.TrimSpace(u.Name), `\`, "/"))
	if !agent.Readable(u.MIME, name) {
		return nil, "Diese Dateiart kann ich nicht lesen: Bilder, PDF und Text gehen."
	}
	return &agent.File{Name: name, Type: u.MIME, Data: data}, ""
}

// send takes a message and starts the answer; it returns an error for the user.
func (s *Service) send(r Request) string {
	text := strings.TrimSpace(r.Text)
	if len([]rune(text)) > maxText {
		return "Die Nachricht ist zu lang."
	}
	msg := Message{Role: "user", Text: text, At: time.Now()}
	var file *agent.File
	if r.File != nil {
		f, errText := attachment(r.File)
		if errText != "" {
			return errText
		}
		file, msg.File = f, f.Name
		if strings.HasPrefix(r.File.Thumb, "data:image/jpeg;base64,") && len(r.File.Thumb) <= maxThumb {
			msg.Thumb = r.File.Thumb
		}
	}
	if text == "" && file == nil {
		return "Die Nachricht ist leer."
	}

	s.mu.Lock()
	c := s.chats[r.Chat]
	switch {
	case r.Chat != "" && c == nil: // deleted meanwhile
		s.mu.Unlock()
		return "Diese Unterhaltung gibt es nicht mehr."
	case c != nil && s.running[c.ID] != nil:
		s.mu.Unlock()
		return "Die letzte Antwort läuft noch."
	case len(s.running) >= maxRunning:
		s.mu.Unlock()
		return "Es laufen schon mehrere Antworten. Bitte einen Moment warten."
	}
	if c == nil {
		c = &Chat{ID: newID(), Person: r.Person, Title: shortTitle(text)}
		if c.Title == "" {
			c.Title = shortTitle(msg.File)
		}
		s.chats[c.ID] = c
		s.pruneLocked(r.Person, c.ID)
	}
	task := text
	if task == "" {
		task = "(The user sent the attached file without a word.)"
	}
	thread, earlier := c.Thread, recap(c.Messages)
	c.Thread = "" // until a clean end
	c.Messages = append(c.Messages, msg)
	c.Updated = msg.At
	ctx, cancel := context.WithCancel(context.Background())
	w := &run{cancel: cancel}
	s.running[c.ID] = w
	s.saveLocked(c)
	started := Event{Event: "started", Person: r.Person, Chat: c.ID, Ref: r.Ref, Title: c.Title, Message: &msg}
	id := c.ID
	s.mu.Unlock()

	s.Emit(started)
	go s.answer(ctx, id, r.Person, task, thread, earlier, file, w)
	return ""
}

// recap: the end of the earlier messages, for an answer without OpenAI's thread.
func recap(messages []Message) string {
	if len(messages) == 0 {
		return ""
	}
	text := transcript(messages)
	if len(text) > recapChars {
		text = "…\n" + textutil.Repair(text[len(text)-recapChars:])
	}
	return "(System note: this conversation so far, the newest last:\n" + text + ")\n\n"
}

// transcript as the memory takes it (chatcore.Manager.Record).
func transcript(messages []Message) string {
	var b strings.Builder
	for _, m := range messages {
		switch {
		case m.Role == "user" && m.File != "":
			fmt.Fprintf(&b, "Du (im Browser, mit Datei %s): %s\n", m.File, m.Text)
		case m.Role == "user":
			b.WriteString("Du (im Browser): " + m.Text + "\n")
		case m.Failed:
			b.WriteString("(no answer: an error)\n")
		default:
			b.WriteString(prompts.Name() + ": " + m.Text + "\n")
			if m.Stopped {
				b.WriteString("(the user stopped this answer)\n")
			}
		}
	}
	return b.String()
}

// answer runs the agent and sends what it writes.
func (s *Service) answer(ctx context.Context, id, person, task, thread, earlier string, file *agent.File, w *run) {
	defer w.cancel()
	var pending strings.Builder // text not sent yet
	var sent time.Time
	toolRan := false
	flush := func() {
		if pending.Len() == 0 {
			return
		}
		s.Emit(Event{Event: "delta", Person: person, Chat: id, Text: pending.String()})
		pending.Reset()
		sent = time.Now()
	}
	ask := func(task string) string {
		return s.Ask(task, agent.Options{Instructions: prompts.Text("WEB_CHAT_INSTRUCTIONS"), Thread: &thread,
			Person: person, Origin: "Browser", File: file, Ctx: ctx, Asked: time.Now(),
			OnText: func(delta string) {
				s.mu.Lock()
				w.draft += delta
				s.mu.Unlock()
				pending.WriteString(delta)
				if time.Since(sent) >= textEvery {
					flush()
				}
			},
			OnTool: func(name string) {
				toolRan = true
				pending.Reset()
				s.mu.Lock()
				w.draft = ""
				s.mu.Unlock()
				s.Emit(Event{Event: "tool", Person: person, Chat: id, Text: name})
			}})
	}
	began := time.Now()
	full := task
	if thread == "" {
		full = earlier + task
	}
	hadThread := thread != ""
	text := ask(full)
	// OpenAI keeps a thread for some weeks only: then the conversation goes on from our own copy.
	// Only when nothing was done yet, so that no tool runs twice.
	if hadThread && !toolRan && ctx.Err() == nil && strings.HasPrefix(text, "Error") && strings.Contains(strings.ToLower(text), "previous") {
		log.Print("[Web chat] the thread is gone, going on from the messages")
		thread = ""
		text = ask(earlier + task)
	}
	flush()

	s.mu.Lock()
	m := Message{Role: "assistant", Text: text, At: time.Now()}
	switch {
	case ctx.Err() != nil:
		m.Text, m.Stopped = w.draft, true
		thread = ""
	case strings.HasPrefix(text, "Error"):
		log.Printf("[Web chat] %.300s", text)
		m.Failed = true
	}
	delete(s.running, id)
	c := s.chats[id]
	if c == nil { // deleted while the answer was written
		s.mu.Unlock()
		return
	}
	c.Thread = thread
	c.Messages = append(c.Messages, m)
	c.Updated = m.At
	s.saveLocked(c)
	s.mu.Unlock()
	log.Printf("[Web chat] answer after %.1f s (%d characters)", time.Since(began).Seconds(), len(m.Text))
	s.Emit(Event{Event: "done", Person: person, Chat: id, Message: &m})
}

// pruneLocked keeps the newest maxChats conversations of a person.
func (s *Service) pruneLocked(person, keep string) {
	list := s.listLocked(person)
	for i := len(list) - 1; i >= 0 && len(list) > maxChats; i-- {
		if id := list[i].ID; id != keep && s.running[id] == nil {
			s.rememberLocked(s.chats[id])
			delete(s.chats, id)
			if err := store.Remove(fileOf(id)); err != nil && !os.IsNotExist(err) {
				log.Printf("[Web chat] %v", err)
			}
			list = slices.Delete(list, i, i+1)
		}
	}
}

// rememberLocked hands what the memory does not have yet over to it.
func (s *Service) rememberLocked(c *Chat) {
	if c.Archived >= len(c.Messages) {
		return
	}
	part := c.Messages[c.Archived:]
	c.Archived = len(c.Messages)
	if s.Remember != nil {
		limit := prompts.Int("MEMORY_TRANSCRIPT_CHARS", 16000)
		text := transcript(part)
		if len(text) > limit {
			text = textutil.Prefix(text, limit/2) + "\n…\n" + textutil.Repair(text[len(text)-limit/2:])
		}
		go s.Remember(text, part[0].At, c.Person, channelName) // the primary may take a while
	}
}

func (s *Service) sweep(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.chats {
		if s.running[c.ID] == nil && c.Archived < len(c.Messages) && now.Sub(c.Updated) > s.Quiet {
			s.rememberLocked(c)
			s.saveLocked(c)
		}
	}
}

// Parse reads a request line from the gateway.
func Parse(line string) (Request, error) {
	var r Request
	err := json.Unmarshal([]byte(line), &r)
	return r, err
}
