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
