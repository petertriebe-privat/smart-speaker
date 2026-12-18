package webgate

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// The hub joins the open pages (WebSockets) with the assistant (core/, JARVIS_BOARD=web), which
// connects over local TCP as it does to the phone's app (internal/audio/tv.go,
// cmd/assistant/phoneboard.go, webboard.go): "mic", "play" and "keys" connections.
//
// Page -> gateway, JSON texts by "t":
//
//	chat   {"op", …}   webchat.Request; person and client are set here
//	voice  {"line"}    the button: hold 1, hold 0, free, tap, barge, end
//	profile {"id"}     the voice profile from the next conversation on
//	pace {"pace"}      low, medium, high: how soon the model answers or chimes in, likewise
//	approve {"id", "yes"} the click on a question; the person is set here
//	binary             the microphone, 16 kHz s16le mono
//
// Gateway -> page:
//
//	hello  {"assistant", "core"}      the name; whether the assistant is there
//	chat   {"event": webchat.Event}
//	profiles {"profiles": {"list", "chosen"}} the voice profiles to choose from
//	note   {"note": {"text"}}         something to tell whoever talks
//	ask    {"ask": approval.Question} something waits for a click; done: it is over
//	mic    {"on"}                     a conversation wants the microphone
//	card   {"card"}                   the assistant's state and words
//	show   {"card"}                   show_on_screen, null clears it
//	play   {"id", "rate", "channels"} a playback stream begins; stop {"id"} ends it at once
//	taken                             another page has the conversation now
//	binary                            one byte stream id, then s16le samples

const (
	wsReadLimit  = 12 << 20
	coreLineMax  = 16 << 20
	playLead     = 400 * time.Millisecond // audio sent ahead of its time, against the network's jitter
	playChunk    = 40 * time.Millisecond
	micChunk     = 20 * time.Millisecond
	micGap       = 300 * time.Millisecond // so long without a page's sound is silence, not a slow network
	pingEvery    = 30 * time.Second
	writeTimeout = 15 * time.Second
	maxClients   = 40
)

type frame struct {
	binary bool
	data   []byte
}

type client struct {
	id      string
	person  string
	session string // the session's hash
	out     chan frame
	cancel  context.CancelFunc
}

// send queues a message; a page that does not take them any more is closed.
func (c *client) send(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	select {
	case c.out <- frame{data: data}:
	default:
		c.cancel()
	}
}

type msg map[string]any

type hub struct {
	mu      sync.Mutex
	clients map[string]*client
	voice   *client // the page that has the button, microphone and speaker
	micOn   bool    // the assistant wants the microphone
	hello   helloLine
	voices  json.RawMessage // the last "profiles", nil = none yet
	core    net.Conn        // the keys connection, nil without the assistant
	streams uint8
	codes   map[string]chan string // sign-in codes on their way: the result

	coreMu sync.Mutex  // writes to core
	mic    chan []byte // what the page's microphone heard
}

type helloLine struct {
	Person    string `json:"person"`
	Name      string `json:"name"`
	Assistant string `json:"assistant"`
}

func newHub() *hub {
	return &hub{clients: map[string]*client{}, codes: map[string]chan string{}, mic: make(chan []byte, 100)}
}

// --- The assistant's side ----------------------------------------------------------------------

func (h *hub) serveCore(l net.Listener) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			if err := h.coreConn(conn); err != nil && !errors.Is(err, io.EOF) {
				log.Printf("[Gate] the assistant's connection: %v", err)
			}
		}()
	}
}

func (h *hub) coreConn(conn net.Conn) error {
	r := bufio.NewReaderSize(conn, 64<<10)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	head, err := r.ReadString('\n')
	if err != nil {
		return err
	}
	conn.SetReadDeadline(time.Time{})
	f := strings.Fields(head)
	switch {
	case len(f) == 1 && f[0] == "mic":
		return h.coreMic(conn)
	case len(f) == 1 && f[0] == "keys":
		return h.coreKeys(conn, r)
	case len(f) >= 3 && f[0] == "play":
		rate, err1 := strconv.Atoi(f[1])
		channels, err2 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil || rate < 8000 || rate > 96000 || channels < 1 || channels > 2 {
			return fmt.Errorf("play: %q", strings.TrimSpace(head))
		}
		return h.corePlay(r, rate, channels)
	}
	return fmt.Errorf("unknown: %.40q", head)
}

// coreMic: what the page's microphone hears; nothing while it is closed.
func (h *hub) coreMic(conn net.Conn) error {
	gone := make(chan struct{})
	go func() { // it never writes: a read ends when it goes
		io.Copy(io.Discard, conn)
		close(gone)
	}()
	// A microphone never pauses: without a page's sound it is silence, in real time. The assistant
	// hears by it that the user is done.
	tick := time.NewTicker(micChunk)
	defer tick.Stop()
	silence := make([]byte, int(micChunk*16000/time.Second)*2)
	var heard time.Time
	for {
		var pcm []byte
		select {
		case <-gone:
			return nil
		case pcm = <-h.mic:
			heard = time.Now()
		case <-tick.C:
			if time.Since(heard) > micGap {
				pcm = silence
			}
		}
		if pcm != nil {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := conn.Write(pcm); err != nil {
				return err
			}
		}
	}
}

func (h *hub) coreKeys(conn net.Conn, r io.Reader) error {
	h.mu.Lock()
	old := h.core
	h.core, h.micOn = conn, false
	open := len(h.clients) > 0
	voice := h.voice
	h.mu.Unlock()
	if old != nil {
		old.Close()
	}
	log.Print("[Gate] the assistant is here")
	if open {
		h.toCore("console 1")
	}
	if voice != nil {
		h.toCore("person " + voice.person)
	}
	defer func() {
		h.mu.Lock()
		if h.core != conn {
			h.mu.Unlock()
			return
		}
		h.core, h.micOn = nil, false
		h.mu.Unlock()
		log.Print("[Gate] the assistant is gone")
		h.all(msg{"t": "mic", "on": false})
		h.all(h.helloMsg())
	}()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), coreLineMax)
	for sc.Scan() {
		h.coreLine(sc.Text())
	}
	return sc.Err()
}

func (h *hub) coreLine(line string) {
	kind, rest, _ := strings.Cut(line, " ")
	switch kind {
	case "hello":
		var v helloLine
		if json.Unmarshal([]byte(rest), &v) != nil {
			return
		}
		h.mu.Lock()
		h.hello = v
		h.mu.Unlock()
		h.all(h.helloMsg())
	case "profiles":
		if !json.Valid([]byte(rest)) {
			return
		}
		h.mu.Lock()
		h.voices = json.RawMessage(rest)
		h.mu.Unlock()
		h.all(msg{"t": "profiles", "profiles": json.RawMessage(rest)})
	case "note":
		h.toVoice(msg{"t": "note", "note": json.RawMessage(rest)})
	case "mic":
		on := rest == "1"
		h.mu.Lock()
		h.micOn = on
		h.mu.Unlock()
		h.toVoice(msg{"t": "mic", "on": on})
	case "card":
		h.toVoice(msg{"t": "card", "card": json.RawMessage(rest)})
	case "show":
		m := msg{"t": "show", "card": json.RawMessage(rest)}
		if !h.toVoice(m) {
			h.all(m) // asked for in the chat
		}
	case "chat":
		var to struct{ Person, Client string }
		if json.Unmarshal([]byte(rest), &to) != nil || to.Person == "" {
			return
		}
		m := msg{"t": "chat", "event": json.RawMessage(rest)}
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, c := range h.clients {
			if c.person == to.Person && (to.Client == "" || to.Client == c.id) {
				c.send(m)
			}
		}
	case "ask":
		var to struct{ Person string }
		if json.Unmarshal([]byte(rest), &to) != nil || to.Person == "" {
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, c := range h.clients {
			if c.person == to.Person {
				c.send(msg{"t": "ask", "ask": json.RawMessage(rest)})
			}
		}
	case "code":
		var v struct{ ID, Error string }
		if json.Unmarshal([]byte(rest), &v) != nil {
			return
		}
		h.mu.Lock()
		ch := h.codes[v.ID]
		delete(h.codes, v.ID)
		h.mu.Unlock()
		if ch != nil {
			ch <- v.Error
		}
	case "tool": // the phone's tools: none here
		id, _, _ := strings.Cut(rest, " ")
		h.toCore("result " + id + ` "Error: not possible in the browser"`)
	}
}

// corePlay passes a playback stream on to the page that has the conversation, at the speed it is
// played: the assistant's writes block meanwhile, as with a sound card. When the assistant
// closes the connection, the rest is dropped there too.
func (h *hub) corePlay(r io.Reader, rate, channels int) error {
	h.mu.Lock()
	h.streams++
	id := h.streams
	h.mu.Unlock()
	var told *client
	defer func() {
		if told != nil {
			told.send(msg{"t": "stop", "id": id})
		}
	}()
	size := int(time.Duration(rate)*playChunk/time.Second) * channels * 2
	buf := make([]byte, size)
	ends := time.Now()
	for {
		// what is there, not a full chunk: the end of a word must not wait for the next one
		n, err := io.ReadAtLeast(r, buf, channels*2)
		for err == nil && n%(channels*2) != 0 {
			var b [1]byte
			if _, err = io.ReadFull(r, b[:]); err == nil {
				buf[n] = b[0]
				n++
			}
		}
		if err != nil {
			return nil
		}
		h.mu.Lock()
		v := h.voice
		h.mu.Unlock()
		if v != told {
			if told != nil {
				told.send(msg{"t": "stop", "id": id})
			}
			if told = v; v != nil {
				v.send(msg{"t": "play", "id": id, "rate": rate, "channels": channels})
			}
		}
		if v != nil {
			select {
			case v.out <- frame{binary: true, data: append([]byte{id}, buf[:n]...)}:
			default: // the page is behind: this piece is lost, not the page
			}
		}
		if now := time.Now(); ends.Before(now) {
			ends = now
		}
		ends = ends.Add(time.Duration(n/(channels*2)) * time.Second / time.Duration(rate))
		time.Sleep(time.Until(ends) - playLead)
	}
}

// toCore writes a line to the assistant; false without it.
func (h *hub) toCore(line string) bool {
	h.mu.Lock()
	conn := h.core
	h.mu.Unlock()
	if conn == nil {
		return false
	}
	h.coreMu.Lock()
	defer h.coreMu.Unlock()
	conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, line+"\n"); err != nil {
		conn.Close() // half a line may have gone out
		return false
	}
	return true
}

// sendCode asks the assistant to send the owner a sign-in code.
func (h *hub) sendCode(ctx context.Context, code, device string) error {
	id := newToken()
	ch := make(chan string, 1)
	h.mu.Lock()
	h.codes[id] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.codes, id)
		h.mu.Unlock()
	}()
	q, _ := json.Marshal(map[string]string{"id": id, "code": code, "device": device})
	if !h.toCore("code " + string(q)) {
		return errors.New("the assistant is not connected")
	}
	select {
	case e := <-ch:
		if e != "" {
			return errors.New(e)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// owner: who may sign up, as the assistant says.
func (h *hub) owner() helloLine {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hello
}

// --- The pages' side ---------------------------------------------------------------------------

func (h *hub) helloMsg() msg {
	h.mu.Lock()
	defer h.mu.Unlock()
	return msg{"t": "hello", "assistant": h.hello.Assistant, "core": h.core != nil}
}

func (h *hub) all(v any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.clients {
		c.send(v)
	}
}

// toVoice sends to the page that has the conversation; false without one.
func (h *hub) toVoice(v any) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.voice == nil {
		return false
	}
	h.voice.send(v)
	return true
}

// dropSessions closes the pages whose session is over.
func (h *hub) dropSessions(valid func(hash string) bool) {
	h.mu.Lock()
	var list []*client
	for _, c := range h.clients {
		list = append(list, c)
	}
	h.mu.Unlock()
	for _, c := range list {
		if !valid(c.session) {
			c.cancel()
		}
	}
}

// serve runs a page's connection until it ends.
func (h *hub) serve(ctx context.Context, ws *websocket.Conn, person, session string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &client{id: newToken(), person: person, session: session, out: make(chan frame, 256), cancel: cancel}
	h.mu.Lock()
	if len(h.clients) >= maxClients {
		h.mu.Unlock()
		ws.Close(websocket.StatusTryAgainLater, "too many pages")
		return
	}
	h.clients[c.id] = c
	first := len(h.clients) == 1
	h.mu.Unlock()
	defer h.leave(c)
	if first {
		h.toCore("console 1")
	}
	c.send(h.helloMsg())
	h.mu.Lock()
	voices := h.voices
	h.mu.Unlock()
	if voices != nil {
		c.send(msg{"t": "profiles", "profiles": voices})
	}

	ws.SetReadLimit(wsReadLimit)
	go h.write(ctx, ws, c)
	for {
		kind, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if kind == websocket.MessageBinary {
			h.heard(c, data)
			continue
		}
		h.page(c, data)
	}
}

func (h *hub) write(ctx context.Context, ws *websocket.Conn, c *client) {
	defer ws.CloseNow()
	defer c.cancel()
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		var err error
		select {
		case <-ctx.Done():
			return
		case f := <-c.out:
			kind := websocket.MessageText
			if f.binary {
				kind = websocket.MessageBinary
			}
			wctx, done := context.WithTimeout(ctx, writeTimeout)
			err = ws.Write(wctx, kind, f.data)
			done()
		case <-ping.C:
			pctx, done := context.WithTimeout(ctx, writeTimeout)
			err = ws.Ping(pctx)
			done()
		}
		if err != nil {
			return
		}
	}
}

func (h *hub) leave(c *client) {
	h.mu.Lock()
	delete(h.clients, c.id)
	last := len(h.clients) == 0
	had := h.voice == c
	if had {
		h.voice = nil
	}
	h.mu.Unlock()
	if had { // the open conversation costs by the minute
		h.toCore("end")
		h.toCore("person")
	}
	if last {
		h.toCore("console 0")
	}
}

// heard: the microphone of the page that has the conversation.
func (h *hub) heard(c *client, pcm []byte) {
	h.mu.Lock()
	mine := h.voice == c
	h.mu.Unlock()
	if !mine || len(pcm) == 0 || len(pcm)%2 != 0 || len(pcm) > 32000 {
		return
	}
	select {
	case h.mic <- pcm:
	default: // the assistant is not reading: old sound is of no use
	}
}

var voiceLines = map[string]bool{"tap": true, "hold 1": true, "hold 0": true, "free": true, "barge": true, "end": true}

// page: a message of a page.
func (h *hub) page(c *client, data []byte) {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil {
		return
	}
	var kind string
	json.Unmarshal(m["t"], &kind)
	switch kind {
	case "chat":
		delete(m, "t")
		// Who asks is decided here, whatever the page wrote. Every spelling goes: Go's decoder on
		// the other side does not mind upper and lower case.
		for k := range m {
			if strings.EqualFold(k, "person") || strings.EqualFold(k, "client") {
				delete(m, k)
			}
		}
		m["person"], _ = json.Marshal(c.person)
		m["client"], _ = json.Marshal(c.id)
		line, err := json.Marshal(m)
		if err != nil || !h.toCore("chat "+string(line)) {
			e := msg{"event": "error", "text": "Der Assistent ist gerade nicht erreichbar.", "chat": m["chat"], "ref": m["ref"]}
			c.send(msg{"t": "chat", "event": e})
		}
	case "approve":
		var id string
		var yes bool
		if json.Unmarshal(m["id"], &id) != nil || json.Unmarshal(m["yes"], &yes) != nil {
			return
		}
		line, _ := json.Marshal(map[string]any{"person": c.person, "id": id, "yes": yes})
		h.toCore("approve " + string(line))
	case "profile":
		var id string
		if json.Unmarshal(m["id"], &id) == nil && id != "" && !strings.ContainsAny(id, "\r\n") && len(id) < 100 {
			h.toCore("profile " + id)
		}
	case "pace":
		var pace string
		if json.Unmarshal(m["pace"], &pace) == nil && (pace == "low" || pace == "medium" || pace == "high") {
			h.toCore("pace " + pace)
		}
	case "voice":
		var line string
		json.Unmarshal(m["line"], &line)
		if voiceLines[line] {
			h.button(c, line)
		}
	}
}

// button: the page that presses it takes the conversation over.
func (h *hub) button(c *client, line string) {
	starts := line == "tap" || line == "hold 1"
	h.mu.Lock()
	old := h.voice
	if old != c {
		if !starts {
			h.mu.Unlock()
			return
		}
		if old != nil && h.micOn && old.person != c.person {
			h.mu.Unlock()
			c.send(msg{"t": "taken"})
			return
		}
		h.voice = c
		if h.micOn {
			c.send(msg{"t": "mic", "on": true}) // the conversation goes on here
		}
	}
	h.mu.Unlock()
	if old != c {
		if old != nil {
			old.send(msg{"t": "taken"})
		}
		if !h.toCore("person " + c.person) {
			return
		}
	}
	h.toCore(line)
}
