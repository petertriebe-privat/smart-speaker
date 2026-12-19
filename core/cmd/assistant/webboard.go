package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"echo-assistant/internal/approval"
	"echo-assistant/internal/board"
	"echo-assistant/internal/config"
	"echo-assistant/internal/prompts"
	"echo-assistant/internal/tools"
	"echo-assistant/internal/webchat"
)

// The browser (board.Web, devices/web): the gateway (internal/webgate) is the app's side of the
// phone's protocol (phoneboard.go) and adds a few lines to the button connection:
//
//	gateway -> the assistant  "person <id>"   who presses the button from now on (signed in with a
//	                           passkey); without one the button does nothing
//	               "end"       the conversation ends, if one runs (the page was closed)
//	               "console 1" a page is open, "console 0" none is: whether show_on_screen works
//	               "profile <id>" the voice profile from the next conversation on
//	               "pace <low|medium|high>" how soon the model answers or chimes in, likewise
//	               "chat {…}"  a request of the written chat (webchat.Request)
//	               "code {…}"  {"id", "code", "device"}: send the owner this sign-in code
//	               "approve {…}" {"person", "id", "yes"}: the click on a question
//	The assistant -> gateway  "hello {…}"     {"person", "name", "assistant"}: the owner, the assistant's name
//	               "profiles {…}" the voice profiles and the chosen one (voiceprofile.go)
//	               "note {…}"  {"text"}: something to tell whoever talks
//	               "chat {…}"  webchat.Event
//	               "show {…}"  a card of show_on_screen, "show null" clears it
//	               "ask {…}"   approval.Question: something waits for the person's click
//	               "code {…}"  {"id", "error"}: the code went out, or why not
//
// The gateway holds no keys of the household, only passkeys and sessions.

// webLineMax: a chat request with a file of webchat's limit in base64, and some.
const webLineMax = 13 << 20

type webDevice struct {
	chat      *webchat.Service
	approvals *approval.Service // doors, messages …: only after a click

	mu     sync.Mutex
	person string // who uses the button ("" = nobody)
	online bool   // a page is open
}

// talking: the person at the browser's button, "" on every other board (at home nobody is known
// before they say so).
func (w *webDevice) talking() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.person
}

func (w *webDevice) open() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.online
}

// webSecrets leaves out what has no place on a server: the landline rings at home only.
func webSecrets(cfg *config.Config) {
	for name := range cfg.Secrets {
		if strings.HasPrefix(name, "SIP_") {
			delete(cfg.Secrets, name)
		}
	}
}

// setupWeb: the written chat, before the gateway connects.
func (d *device) setupWeb() {
	if !board.Web {
		return
	}
	d.web.approvals = d.newApprovals()
	d.registry.Approve = d.webApprove
	c := webchat.New()
	c.Ask = d.svc.agent.Run
	c.Emit = func(e webchat.Event) { webSend("chat", e) }
	c.Remember = func(transcript string, started time.Time, person, channel string) {
		s := sharedConversation{Text: transcript, Started: started, Person: person, Channel: channel, Conv: "web",
			Transcript: transcript}
		if !d.shareConversation(s) {
			d.conversationOver(s)
		}
	}
	d.web.chat = c
	go c.Run(context.Background())
}

// devicesFor: the list of the house's devices is asked for again after this time.
const devicesFor = 5 * time.Minute

func (d *device) newApprovals() *approval.Service {
	var mu sync.Mutex
	var devices []approval.Device
	var at time.Time
	return &approval.Service{
		Emit: func(q approval.Question) { webSend("ask", q) },
		Open: func(string) bool { return d.web.open() },
		Rules: approval.Rules{
			Self:       func(name, person string) bool { return person != "" && d.svc.people.ByName(name) == person },
			OwnAddress: func(address, person string) bool { return person != "" && d.svc.people.ByEmail(address) == person },
			Devices: func() ([]approval.Device, error) {
				mu.Lock()
				defer mu.Unlock()
				if devices != nil && time.Since(at) < devicesFor {
					return devices, nil
				}
				if d.svc.ha == nil {
					return nil, errors.New("no Home Assistant")
				}
				list, err := d.svc.ha.Switchables()
				if err != nil {
					log.Printf("[Approval] the house's devices: %v", err)
					return nil, err
				}
				devices, at = make([]approval.Device, 0, len(list)), time.Now()
				for _, s := range list {
					devices = append(devices, approval.Device(s))
				}
				return devices, nil
			},
		},
	}
}

// webApprove: what needs the user's click waits for it (internal/approval). Only the server's own
// console (jarvis ctl) goes without.
func (d *device) webApprove(name string, args map[string]any, ctx tools.Context) string {
	if ctx.Channel == tools.Console {
		return ""
	}
	person := ctx.Person
	if ctx.Conversation != nil { // whoever is signed in, not whom the voice sounds like
		person = d.web.talking()
	}
	return d.web.approvals.Ask(name, args, person, ctx.Stop)
}

// webSend writes a line to the gateway; without one it is dropped (a page asks again when it opens).
func webSend(kind string, v any) {
	p := phoneLink.Load()
	if p == nil {
		return
	}
	data, err := json.Marshal(v)
	if err != nil {
		log.Printf("[Web] %v", err)
		return
	}
	if err := p.write([]byte(kind + " " + string(data) + "\n")); err != nil {
		log.Printf("[Web] gateway: %v", err)
		p.conn.Close() // half a line may have gone out
	}
}

func (d *device) webConnected() {
	admin := d.svc.people.Admin()
	webSend("hello", map[string]string{"person": admin, "name": d.svc.people.Name(admin), "assistant": prompts.Name()})
	d.webProfiles()
}

func (d *device) webGone() {
	d.web.mu.Lock()
	d.web.person, d.web.online = "", false
	d.web.mu.Unlock()
	d.svc.screens.LocalOn(false)
	d.webEnd()
}

// webEnd ends the first words or the conversation, never starts one (as the button would).
func (d *device) webEnd() {
	switch {
	case d.listening():
		d.stopListening("the browser is gone", true)
	case d.session.Open():
		d.session.Close()
	}
}

// webShow: a card of show_on_screen to the page; false when none is open.
func (d *device) webShow(payload []byte) bool {
	if !d.web.open() {
		return false
	}
	webSend("show", json.RawMessage(payload)) // nil becomes null
	return true
}

// webKey takes the gateway's own lines; false: one of the phone's.
func (d *device) webKey(line string) bool {
	kind, rest, _ := strings.Cut(line, " ")
	switch kind {
	case "tap", "hold", "free":
		if d.web.talking() == "" {
			log.Print("[Web] button without a person: ignored")
			return true
		}
		return false
	case "person":
		if _, ok := d.svc.people.Find(rest); !ok && rest != "" {
			log.Print("[Web] a person who is not in the register: the button is off")
			rest = ""
		}
		d.web.mu.Lock()
		d.web.person = rest
		d.web.mu.Unlock()
	case "end":
		d.webEnd()
	case "profile":
		d.setProfile(false, rest)
	case "pace":
		d.setPace(rest)
	case "console":
		on := rest == "1"
		d.web.mu.Lock()
		d.web.online = on
		d.web.mu.Unlock()
		d.svc.screens.LocalOn(on)
	case "chat":
		r, err := webchat.Parse(rest)
		if err != nil {
			log.Printf("[Web] chat request: %v", err)
			return true
		}
		if _, ok := d.svc.people.Find(r.Person); !ok {
			log.Print("[Web] chat of a person who is not in the register: ignored")
			return true
		}
		d.web.chat.Handle(r)
		if r.Op == "list" { // a page has just connected
			d.web.approvals.Repeat(r.Person)
		}
	case "approve":
		var a struct {
			Person, ID string
			Yes        bool
		}
		if json.Unmarshal([]byte(rest), &a) == nil {
			d.web.approvals.Answer(a.ID, a.Person, a.Yes)
		}
	case "code":
		var q struct{ ID, Code, Device string }
		if json.Unmarshal([]byte(rest), &q) == nil && q.ID != "" {
			go d.webCode(q.ID, q.Code, q.Device) // Telegram takes a moment
		}
	default:
		return false
	}
	return true
}

// webCode sends the owner the code for signing in with a new device.
func (d *device) webCode(id, code, device string) {
	text := "Code für " + prompts.Name() + " im Browser: " + code + "\n\n" +
		"Damit wird ein neues Gerät freigeschaltet (" + device + "). Er gilt 10 Minuten. " +
		"Hast du das nicht selbst angefordert, gib den Code niemandem und ignoriere diese Nachricht."
	out := d.svc.people.Message("", text)
	answer := map[string]string{"id": id}
	if strings.HasPrefix(out, "Error") {
		log.Printf("[Web] sign-in code: %s", out)
		answer["error"] = out
	} else {
		log.Printf("[Web] sign-in code sent (%s)", out)
	}
	webSend("code", answer)
}
