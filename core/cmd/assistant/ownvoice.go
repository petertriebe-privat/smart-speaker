package main

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"echo-assistant/internal/board"
	"echo-assistant/internal/live"
	"echo-assistant/internal/peer"
	"echo-assistant/internal/tools"
	"echo-assistant/internal/voiceprofile"
)

// own_voice: the assistant tells which voice it has and takes another one, here, at another speaker, on
// the phone or everywhere (over the peer link, rooms.go). Each device keeps its choice as if it were
// made in Home Assistant, whose selects show it. The apps and the browser pass what concerns the
// speakers to the primary device; the apps' own talk is push to talk, whose voice is fixed.

// voiceAsk: empty Voice and Pace only ask. Room "" = the device that gets it.
type voiceAsk struct {
	Room  string `json:"room,omitempty"`
	Where string `json:"where,omitempty"` // speaker, phone, "" = speaker, and with every room the phone too
	Voice string `json:"voice,omitempty"`
	Pace  string `json:"pace,omitempty"`
	Only  bool   `json:"only,omitempty"` // for the device that gets it alone: it passes nothing on
}

var everywhere = []string{"all", "alle", "überall", "everywhere"}

func (q voiceAsk) all() bool {
	return slices.Contains(everywhere, strings.ToLower(strings.TrimSpace(q.Room)))
}
func (q voiceAsk) changes() bool { return q.Voice != "" || q.Pace != "" }

func (d *device) addVoiceTool() {
	here := "this device, the default"
	if board.Android {
		here = "not possible on this device, its voice is fixed: name a room"
	}
	d.registry.Add(tools.Tool{
		Name:        "own_voice",
		Description: voiceprofile.ToolDescription(),
		Parameters: `{"type": "object", "additionalProperties": false, "properties": {
			"voice": {"type": "string", "description": "id or name from the list, or what the user called it"},
			"pace": {"type": "string", "enum": ["low", "medium", "high"], "description": "how soon it answers or chimes in; not for phone calls"},
			"room": {"type": "string", "description": "the assistant's speaker in that room; 'all' = every speaker and the phone; empty = ` + here + `"},
			"where": {"type": "string", "enum": ["speaker", "phone"], "description": "phone: the phone calls, whichever speaker takes them. Leave out: during a call the phone, else the speaker"}},
			"required": []}`,
		Run: d.ownVoice,
	})
	if d.peers != nil && !board.Android {
		d.peers.Handle("/voice", d.serveVoice)
	}
}

func (d *device) ownVoice(args map[string]any, ctx tools.Context) string {
	text := func(key string) string { v, _ := args[key].(string); return strings.TrimSpace(v) }
	q := voiceAsk{Room: text("room"), Where: text("where"), Voice: text("voice"), Pace: text("pace")}
	if r := strings.ToLower(q.Room); r == "here" || r == "hier" {
		q.Room = ""
	}
	if q.Where == "" && q.Room == "" && ctx.Conversation != nil && ctx.Conversation.Label() == "phone" {
		q.Where = "phone"
	}
	if q.Where == "phone" {
		q.Pace = "" // calls have none: "which voices are there" with a pace was taken for a change
	}
	return d.voices(q, ctx.Conversation)
}

// serveVoice: another device asks.
func (d *device) serveVoice(body []byte) ([]byte, error) {
	var q voiceAsk
	if err := json.Unmarshal(body, &q); err != nil {
		return nil, err
	}
	if q.Only { // else two speakers pass the phone's voice to each other for ever
		return json.Marshal(sharedText{Text: d.voiceHere(q, nil)})
	}
	return json.Marshal(sharedText{Text: d.voices(q, nil)})
}

// voices does what q asks, here and at the other devices it means. from: the conversation that asks.
func (d *device) voices(q voiceAsk, from tools.Conversation) string {
	if q.Pace != "" && !slices.Contains(voiceprofile.Paces, q.Pace) {
		return "Error: pace is low, medium or high."
	}
	alike := ""
	if q.Voice != "" {
		p, others, problem := d.meant(q)
		if problem != "" {
			return problem
		}
		if len(others) > 0 {
			alike = "\nCalled the same, if the user wants another one:\n" + voiceLines(others)
		}
		q.Voice = p.ID
	}
	here, others, errText := true, []peer.Peer(nil), ""
	switch {
	case board.App && (q.Room != "" || q.Where == "phone"):
		return d.voicesFromApp(q, from) + alike
	case board.Android:
		return "Error: the voice of this device is fixed (push to talk). Name the room of a speaker, 'all', or the phone."
	case d.peers == nil:
		if q.Room != "" && !q.all() && !roomMatches(q.Room, d.cfg.Settings.Room, true) {
			return "Error: no other assistant speaker is linked with this one."
		}
	case q.Where == "phone":
		// every speaker: the calls go to another one when the primary is off (failover.go)
		others = d.peers.Alive()
	default:
		if here, others, errText = d.speakersIn(q.Room); errText != "" {
			return errText
		}
	}
	if q.all() && q.Where == "" {
		q.Where = "both"
	}
	q.Room = ""
	others = slices.DeleteFunc(slices.Clone(others), func(p peer.Peer) bool { return p.Mobile }) // apps: push to talk
	if q.Where == "phone" && !q.changes() {
		// one answer is enough: the one of the device that takes the calls
		if i := slices.IndexFunc(others, func(p peer.Peer) bool { return p.Primary }); i >= 0 {
			here, others = false, others[i:i+1]
		} else {
			others = nil
		}
	}
	lines := d.voiceAtPeers(others, q)
	if here {
		lines = append([]string{d.voiceHere(q, from)}, lines...)
	}
	out := strings.Join(lines, "\n")
	if !q.changes() {
		out += "\nAll voices:\n" + voiceLines(d.profiles())
	}
	return out + alike
}

// meant: the profile q names. Where several have the name, the voice and speech model of now decide.
func (d *device) meant(q voiceAsk) (p voiceprofile.Profile, alike []voiceprofile.Profile, problem string) {
	now := d.voiceProfile()
	if q.Where == "phone" {
		now = d.callProfile()
	}
	p, fits, ok := voiceprofile.Match(d.profiles(), q.Voice, now)
	switch {
	case ok:
		return p, fits, ""
	case len(fits) > 0:
		return p, nil, "Not changed, several fit. Ask the user which one:\n" + voiceLines(fits)
	}
	return p, nil, "Not changed, there is no such voice. All:\n" + voiceLines(d.profiles())
}

// voicesFromApp: the app or the browser asks for speakers: the primary device does it.
func (d *device) voicesFromApp(q voiceAsk, from tools.Conversation) string {
	if d.peers == nil {
		return "Error: this device is not linked with the speakers."
	}
	body, _ := json.Marshal(q)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var a sharedText
	data, err := d.peers.CallPrimary(ctx, "/voice", body)
	if err == nil {
		err = json.Unmarshal(data, &a)
	}
	if err != nil {
		a.Text = "Error: the speakers were not reached: " + err.Error()
	}
	if board.Web && q.all() && q.changes() && q.Where != "phone" {
		a.Text += "\n" + d.voiceHere(voiceAsk{Voice: q.Voice, Pace: q.Pace}, from)
	}
	return a.Text
}

func (d *device) voiceAtPeers(peers []peer.Peer, q voiceAsk) []string {
	q.Only = true
	body, _ := json.Marshal(q)
	lines := make([]string, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var a sharedText
			data, err := d.peers.CallPeer(ctx, p, "/voice", body)
			if err == nil {
				err = json.Unmarshal(data, &a)
			}
			switch {
			case err != nil && strings.Contains(err.Error(), " 404 "):
				if q.Where != "phone" {
					lines[i] = p.Name + ": its voice cannot be changed, it has only one."
				}
			case err != nil:
				log.Printf("[Profile] %s: %v", p.Name, err)
				lines[i] = p.Name + ": Error: not changed, not reached."
			default:
				lines[i] = a.Text
			}
		})
	}
	wg.Wait()
	return slices.DeleteFunc(lines, func(l string) bool { return l == "" })
}

// voiceHere: this device's part; Voice is an id.
func (d *device) voiceHere(q voiceAsk, from tools.Conversation) string {
	name := "This device"
	if d.peers != nil {
		name = d.peers.Name
	}
	var parts []string
	if q.Where != "phone" {
		parts = append(parts, "speaker: "+d.voiceOf(false, q, from))
	}
	if (q.Where == "phone" || q.Where == "both") && !board.Web {
		parts = append(parts, "phone calls: "+d.voiceOf(true, q, from))
	}
	return name + ": " + strings.Join(parts, " ")
}

func (d *device) voiceOf(call bool, q voiceAsk, from tools.Conversation) string {
	session, current := d.session, d.voiceProfile
	if call {
		session, current = d.phoneSession, d.callProfile
	}
	now := current()
	if running := session.Profile(); session.State() == live.Live && running.ID != "" {
		now, _ = voiceprofile.Find(d.profiles(), running.ID) // the fallback, if the chosen one was not reached
	}
	if q.Voice != "" {
		p, ok := voiceprofile.Find(d.profiles(), q.Voice)
		switch {
		case !ok:
			return "Error: not changed, it does not have this voice."
		case p.Provider == voiceprofile.Gemini && d.cfg.Secrets.String("GEMINI_API_KEY") == "":
			return "Error: not changed, GEMINI_API_KEY is missing for Google's voices."
		}
		d.setProfile(call, p.ID)
	}
	if q.Pace != "" && !call {
		d.setPace(q.Pace)
	}
	p := current()
	out := voiceLine(p)
	if p.Pace != "" && !call {
		out += ", pace " + p.Pace
	}
	if !q.changes() {
		return out + "."
	}
	out = "now " + out + "."
	switch {
	case q.Voice == "" || p.ID == now.ID:
		return out
	case session.Switch(p) && from != nil && from.Label() == session.Label():
		return out + " It takes over this conversation in about two seconds and speaks up itself: say nothing about it."
	}
	return out
}

func voiceLine(p voiceprofile.Profile) string {
	return p.Engine() + ", " + p.VoiceName() + " [" + p.ID + "]"
}

func voiceLines(list []voiceprofile.Profile) string {
	var lines []string
	for _, p := range list {
		lines = append(lines, "- "+voiceLine(p))
	}
	return strings.Join(lines, "\n")
}
