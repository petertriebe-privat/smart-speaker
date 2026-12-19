package main

import (
	"cmp"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync/atomic"

	"echo-assistant/internal/board"
	"echo-assistant/internal/config"
	"echo-assistant/internal/errorlog"
	"echo-assistant/internal/hamqtt"
	"echo-assistant/internal/live"
	"echo-assistant/internal/prompts"
	"echo-assistant/internal/tools"
	"echo-assistant/internal/voiceprofile"
)

// Voice profiles: which speech model, voice and backend talk here, and on the phone. Chosen in Home
// Assistant, on the browser's page or with "ctl profile"; kept in ha.json; the next conversation
// takes it. Push to talk keeps its own model (phoneboard.go, tvboard.go).

func (d *device) profiles() []voiceprofile.Profile {
	return voiceprofile.List(d.cfg.Settings.VoiceProfiles)
}

func (d *device) voiceProfile() voiceprofile.Profile {
	pace, _ := d.paceChoice.Load().(string)
	return d.chosen(&d.profileChoice).WithPace(pace)
}

// setPace: how soon the model answers or chimes in, whatever the voice; not on the phone.
func (d *device) setPace(pace string) bool {
	if !slices.Contains(voiceprofile.Paces, pace) {
		log.Printf("[Profile] no pace: %.60q", pace)
		return false
	}
	d.paceChoice.Store(pace)
	d.session.SetProfile(d.voiceProfile())
	log.Printf("[Profile] pace: %s", pace)
	d.saveHA(func(v *config.HAValues) { v.VoicePace = pace })
	if d.ha != nil {
		d.ha.Changed()
	}
	d.webProfiles()
	return true
}

// paceNames: Home Assistant's for voiceprofile.Paces.
var paceNames = []string{"Zurückhaltend", "Normal", "Lebhaft"}

// pace: what is chosen, also while a model without one talks.
func (d *device) pace() string {
	chosen, _ := d.paceChoice.Load().(string)
	if !slices.Contains(voiceprofile.Paces, chosen) {
		chosen = ""
	}
	return cmp.Or(chosen, d.voiceProfile().Pace, "medium")
}

// paceCommand: ctl pace [low|medium|high].
func (d *device) paceCommand(arg string) string {
	if arg != "" {
		d.setPace(arg)
	}
	return cmp.Or(d.voiceProfile().Pace, "this model has none")
}

func (d *device) callProfile() voiceprofile.Profile { return d.chosen(&d.callChoice) }

func (d *device) chosen(choice *atomic.Value) voiceprofile.Profile {
	id, _ := choice.Load().(string)
	p, _ := voiceprofile.Find(d.profiles(), id)
	return p
}

// setProfile by id or name; false: there is none.
func (d *device) setProfile(call bool, key string) bool {
	p, ok := voiceprofile.Find(d.profiles(), key)
	if !ok {
		log.Printf("[Profile] unknown: %.60q", key)
		return false
	}
	choice, session, what := &d.profileChoice, d.session, "conversations"
	if call {
		choice, session, what = &d.callChoice, d.phoneSession, "phone calls"
	}
	choice.Store(p.ID)
	if !call {
		p = d.voiceProfile() // with its pace
	}
	session.SetProfile(p)
	log.Printf("[Profile] %s: %s", what, p.ID)
	d.saveHA(func(v *config.HAValues) {
		if call {
			v.CallProfile = p.ID
		} else {
			v.VoiceProfile = p.ID
		}
	})
	if d.ha != nil {
		d.ha.Changed()
	}
	d.webProfiles()
	return true
}

// profileCommand: ctl profile [id], ctl callprofile [id].
func (d *device) profileCommand(call bool, arg string) string {
	if arg != "" && !d.setProfile(call, arg) {
		arg = ""
	}
	current := d.voiceProfile()
	if call {
		current = d.callProfile()
	}
	var list []string
	for _, p := range d.profiles() {
		list = append(list, p.ID)
	}
	return fmt.Sprintf("%s (of %s)", current.ID, strings.Join(list, ", "))
}

func (d *device) profileEntities() []hamqtt.Entity {
	var names []string
	for _, p := range d.profiles() {
		names = append(names, p.Name)
	}
	selects := []hamqtt.Entity{{Component: "select", Key: "voice_profile",
		State:   func() string { return d.voiceProfile().Name },
		Command: func(name string) { d.setProfile(false, name) },
		Config: map[string]any{"name": "Sprachprofil", "icon": "mdi:account-voice", "options": names,
			"entity_category": "config"}}}
	selects = append(selects, hamqtt.Entity{Component: "select", Key: "voice_pace",
		State: func() string { return paceNames[max(0, slices.Index(voiceprofile.Paces, d.pace()))] },
		Command: func(name string) {
			if i := slices.Index(paceNames, name); i >= 0 {
				d.setPace(voiceprofile.Paces[i])
			}
		},
		Config: map[string]any{"name": "Sprachtempo", "icon": "mdi:account-clock", "options": paceNames,
			"entity_category": "config"}})
	if !board.App {
		selects = append(selects, hamqtt.Entity{Component: "select", Key: "call_profile",
			State:   func() string { return d.callProfile().Name },
			Command: func(name string) { d.setProfile(true, name) },
			Config: map[string]any{"name": "Sprachprofil Telefon", "icon": "mdi:phone-in-talk", "options": names,
				"entity_category": "config"}})
	}
	return selects
}

// addVoiceTool: the assistant tells which voice it has and takes another one, at once where a
// conversation runs (live/switch.go). Not on the Fire TV and in the phone app: push to talk there.
func (d *device) addVoiceTool() {
	if board.Android {
		return
	}
	where := `, "where": {"type": "string", "enum": ["here", "speaker", "phone"], "description": "here (default): this ` +
		`conversation's, i.e. phone during a call; phone: all calls"}`
	if board.Web {
		where = "" // no calls
	}
	d.registry.Add(tools.Tool{
		Name: "own_voice",
		Description: "The assistant's own voice and speech model (GPT Live, Gemini Live, Gemini Duplex): which it has now, " +
			"which there are, and changing it ('nimm eine andere Stimme', 'sprich wie der Butler', 'wechsle zu GPT Live'). " +
			"Without voice it changes nothing and returns the current one and the list. A change holds from now on, also " +
			"for later conversations, and a running one goes on with it at once. Not the volume, not the character.",
		Parameters: `{"type": "object", "additionalProperties": false,
			"properties": {"voice": {"type": "string", "description": "id or name from the list, or what the user called it; leave out to ask"}` + where + `},
			"required": []}`,
		Run: d.ownVoice,
	})
}

func (d *device) ownVoice(args map[string]any, ctx tools.Context) string {
	where, _ := args["where"].(string)
	call := where == "phone" || where != "speaker" && ctx.Conversation != nil && ctx.Conversation.Label() == "phone"
	session, now, place := d.session, d.voiceProfile(), "at the speaker"
	if call {
		session, now, place = d.phoneSession, d.callProfile(), "on the phone"
	}
	if running := session.Profile(); session.State() == live.Live && running.ID != "" {
		now, _ = voiceprofile.Find(d.profiles(), running.ID) // the fallback, if the chosen one was not reached
	}
	wanted, _ := args["voice"].(string)
	if strings.TrimSpace(wanted) == "" {
		return "Voice " + place + " now: " + voiceLine(now) + "\nAll:\n" + voiceLines(d.profiles())
	}
	p, fits, ok := voiceprofile.Match(d.profiles(), wanted, now)
	switch {
	case !ok && len(fits) > 0:
		return "Not changed, several fit. Ask the user which one:\n" + voiceLines(fits)
	case !ok:
		return "Not changed, there is no such voice. All:\n" + voiceLines(d.profiles())
	}
	if p.Provider == voiceprofile.Gemini && d.cfg.Secrets.String("GEMINI_API_KEY") == "" {
		return "Error: not changed, GEMINI_API_KEY is missing for Google's voices."
	}
	d.setProfile(call, p.ID)
	done := "Voice " + place + " is now " + voiceLine(p) + "."
	if !call {
		p = d.voiceProfile() // with its pace
	}
	switch {
	case p.ID == now.ID:
		return done
	case session.Switch(p):
		return done + " It takes over this conversation in about two seconds and speaks up itself: say nothing about it."
	}
	return done + " It holds from the next conversation on."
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

// listenAlong: the backend of a Duplex session (live/duplex.go).
func (d *device) listenAlong(req live.Request, heard string, thread *string, onTool func(string)) string {
	if d.svc.agent == nil {
		return "Error: no backend"
	}
	o := d.delegateOptions(req, thread)
	o.Instructions += live.ListenInstructions
	o.OnTool = onTool
	return d.svc.agent.Run(heard, o)
}

// profileRuns: a conversation has begun with this profile; err: the chosen one was not reached.
func (d *device) profileRuns(label string, p voiceprofile.Profile, err error) {
	log.Printf("[Profile] %s runs with %s", label, p.ID)
	if label == "speaker" {
		d.duplexEcho(p.Duplex())
	}
	if err == nil {
		return
	}
	errorlog.Add("Voice profile (%s): not reached, GPT Live answers: %v", label, err)
	if board.Web {
		webSend("note", map[string]string{"text": "Das gewählte Sprachmodell ist nicht erreichbar, GPT Live antwortet."})
	}
}

// webProfiles tells the browser's page the choices (webboard.go).
func (d *device) webProfiles() {
	if !board.Web {
		return
	}
	type choice struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Engine string `json:"engine"`
		Voice  string `json:"voice"` // the sample's name, "" = none
	}
	var list []choice
	for _, p := range d.profiles() {
		voice := p.Voice
		if voice == "" && p.Provider == voiceprofile.OpenAI {
			voice = prompts.Text("LIVE_VOICE")
		}
		list = append(list, choice{p.ID, p.VoiceName(), p.Engine(), voice})
	}
	p := d.voiceProfile()
	webSend("profiles", map[string]any{"list": list, "chosen": p.ID, "pace": p.Pace})
}
