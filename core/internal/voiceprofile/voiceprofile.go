// Package voiceprofile: which speech model talks, with which voice, and which backend works for it.
// A profile is chosen per device (the browser's page, Home Assistant, ctl profile) and holds from
// the next conversation on.
package voiceprofile

import (
	"cmp"
	"slices"
	"strings"
)

const (
	OpenAI = "openai" // GPT Live
	Gemini = "gemini" // Google's Live Interactions API

	// DuplexModel listens while it talks; it calls tools for some requests only (live/duplex.go).
	DuplexModel = "gemini-live-duplex-1"
	Live1Model  = "gemini-live-1"

	// Default is the profile of a device nothing was chosen for, and the fallback.
	Default = "gpt-live"
)

// Profile: empty fields take the defaults of devices/atoms3r/include/config.h (LIVE_MODEL,
// LIVE_VOICE, DELEGATION_MODEL, DELEGATION_EFFORT).
type Profile struct {
	ID       string `json:"id"`
	Name     string `json:"name"` // as the page and Home Assistant show it
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Voice    string `json:"voice,omitempty"`
	Language string `json:"language,omitempty"` // Gemini: "de-DE"
	Thinking string `json:"thinking,omitempty"` // Gemini: low, medium, high
	// Pace: "low", "medium" or "high". GPT Live: how soon it answers in a pause (speech_eagerness);
	// Duplex 1: how often it puts in a "mhm" or interrupts. Gemini Live 1 has nothing like it.
	Pace    string `json:"pace,omitempty"`
	Backend string `json:"backend,omitempty"` // the model with the tools
	Effort  string `json:"effort,omitempty"`  // its reasoning
}

// Duplex: the model talks and listens at once; the backend listens along.
func (p Profile) Duplex() bool { return p.Provider == Gemini && p.Model == DuplexModel }

// Paces: the values of Pace.
var Paces = []string{"low", "medium", "high"}

// WithPace: the pace the user chose, "" = the profile's own; "" back = the model has none.
func (p Profile) WithPace(pace string) Profile {
	switch {
	case p.Provider == Gemini && !p.Duplex():
		p.Pace = ""
	case slices.Contains(Paces, pace):
		p.Pace = pace
	case p.Pace == "":
		p.Pace = "medium"
	}
	return p
}

// Engine: the speech model as the page names it.
func (p Profile) Engine() string {
	switch {
	case p.Duplex():
		return "Gemini Duplex"
	case p.Provider == Gemini:
		return "Gemini Live"
	}
	return "GPT Live"
}

// VoiceName: the name without its model.
func (p Profile) VoiceName() string {
	if _, voice, ok := strings.Cut(p.Name, ": "); ok {
		return voice
	}
	return p.Name
}

// ShortName: "Professor" of "Professor, ruhig und nahbar".
func (p Profile) ShortName() string {
	name, _, _ := strings.Cut(p.VoiceName(), ",")
	return name
}

// voices: Google's presets whose own language is German, the deepest first (measured from what
// Duplex 1 says with them; devices/web/static/voices has it as samples). The British ones speak
// German with a heavy accent. GET /v1beta/voices?type=prebuilt lists all.
var voices = []struct{ id, name string }{
	{"concierge-7", "Butler, tief und entspannt"},
	{"csagent-5", "Älterer Herr, tief und vertraulich"},
	{"storyteller-7", "Philosoph, tief und nachdenklich"},
	{"storyteller-5", "Naturfilm, tief und sachlich"},
	{"tutor-6", "Professor, ruhig und nahbar"},
	{"techagent-3", "Techniker, gelassen"},
	{"tutor-5", "Professor, klar und bestimmt"},
	{"advisor-10", "Arzt, klar und freundlich"},
	{"advisor-4", "Anwalt, selbstbewusst"},
	{"assistant-9", "Assistent, klar und höflich"},
	{"concierge-5", "Concierge, kühl und souverän"},
	{"assistant-6", "Filmstimme, sonor"},
	{"storyteller-8", "Naturfilm, volltönend"},
	{"advisor-6", "Anwalt, warm und vornehm"},
	{"concierge-10", "Concierge, präzise"},
	{"advisor-11", "Berater, ruhig und besonnen"},
	{"storyteller-2", "Erzähler, hell und klar"},
	{"assistant-4", "Frau, warm mit trockenem Humor"},
	{"advisor-5", "Frau, samtig und ruhig"},
	{"storyteller-6", "Frau, volltönend und sanft"},
	{"advisor-1", "Frau, sachlich und direkt"},
}

var builtin = func() []Profile {
	list := []Profile{{ID: Default, Name: "GPT Live: Cedar, bisher", Provider: OpenAI}}
	for _, v := range []struct{ id, name string }{
		{"flitz", "Flitz, deutsch"}, {"vesper", "Vesper, britisch"}, {"stone", "Stone, irisch"}, {"meridian", "Meridian, amerikanisch"},
	} {
		list = append(list, Profile{ID: "gpt-live-" + v.id, Name: "GPT Live: " + v.name, Provider: OpenAI, Voice: v.id})
	}
	for _, v := range voices {
		list = append(list, Profile{ID: "duplex-" + v.id, Name: "Duplex: " + v.name, Provider: Gemini, Model: DuplexModel,
			Voice: "de-de-" + v.id, Language: "de-DE", Thinking: "low", Pace: "medium"})
	}
	for _, v := range voices {
		list = append(list, Profile{ID: "live1-" + v.id, Name: "Gemini Live: " + v.name, Provider: Gemini, Model: Live1Model,
			Voice: "de-de-" + v.id, Language: "de-DE", Thinking: "low"})
	}
	return list
}()

// List: the built-in profiles with the device's own (settings voice_profiles): one with the same id
// replaces it, others follow. Incomplete ones are left out.
func List(own []Profile) []Profile {
	list := slices.Clone(builtin)
	for _, p := range own {
		p.Provider = cmp.Or(p.Provider, OpenAI)
		p.Name = cmp.Or(p.Name, p.ID)
		if p.ID == "" || p.Provider != OpenAI && p.Provider != Gemini || p.Provider == Gemini && (p.Model == "" || p.Voice == "") {
			continue
		}
		if i := slices.IndexFunc(list, func(q Profile) bool { return q.ID == p.ID }); i >= 0 {
			list[i] = p
		} else {
			list = append(list, p)
		}
	}
	return list
}

// Find by id or name; the default profile and false when there is none.
func Find(list []Profile, key string) (Profile, bool) {
	for _, p := range list {
		if key != "" && (p.ID == key || p.Name == key) {
			return p, true
		}
	}
	for _, p := range list {
		if p.ID == Default {
			return p, false
		}
	}
	return builtin[0], false
}

// filler: words around a voice's name ("GPT Live mit der Stimme Stone").
var filler = strings.Fields("mit der die das den dem ein eine einen von vom wie und zu stimme voice with the modell model")

// Match finds the profile a person means: by id or name, else by the words of it ("Butler", "GPT Live
// Stone"). Where several have them, the one with the voice of now, then the one of the same speech
// model, then the first one if they are all called the same (fits: the others). Not clear: ok is false
// and fits has those in question.
func Match(list []Profile, words string, now Profile) (p Profile, fits []Profile, ok bool) {
	words = strings.TrimSpace(words)
	if words == "" {
		return now, nil, false
	}
	if p, ok := Find(list, words); ok {
		return p, nil, true
	}
	lower := strings.ToLower(words)
	if p, ok := Find(list, strings.ReplaceAll(lower, " ", "-")); ok { // "GPT Live", "GPT Live Stone"
		return p, nil, true
	}
	wanted := strings.FieldsFunc(lower, func(r rune) bool { return strings.ContainsRune(" ,:;.-/()[]„“\"'", r) })
	wanted = slices.DeleteFunc(wanted, func(w string) bool { return slices.Contains(filler, w) })
	if len(wanted) == 0 {
		return now, nil, false
	}
	for _, q := range list {
		text := strings.ToLower(q.Engine() + " " + q.Name + " " + q.ID)
		if !slices.ContainsFunc(wanted, func(w string) bool { return !strings.Contains(text, w) }) {
			fits = append(fits, q)
		}
	}
	var narrowed []Profile
	for _, same := range []func(Profile) bool{
		func(Profile) bool { return true },
		func(q Profile) bool { return now.Voice != "" && q.Voice == now.Voice },
		func(q Profile) bool { return q.Engine() == now.Engine() },
	} {
		var left []Profile
		for _, q := range fits {
			if same(q) {
				left = append(left, q)
			}
		}
		if len(left) == 1 {
			return left[0], nil, true
		}
		if len(left) > 0 {
			narrowed = left
		}
	}
	// "Professor": there are two; the first one, and fits has the others
	if len(narrowed) > 0 && !slices.ContainsFunc(narrowed, func(q Profile) bool { return q.ShortName() != narrowed[0].ShortName() }) {
		return narrowed[0], narrowed[1:], true
	}
	return now, fits, false
}

// Names: what the voices are called, for the prompts: "wie der Butler" is a voice, not a tone.
func Names() string {
	var google, openai []string
	for _, p := range builtin {
		name := p.ShortName()
		list := &google
		if p.Provider == OpenAI {
			list = &openai
		}
		if !slices.Contains(*list, name) {
			*list = append(*list, name)
		}
	}
	return "Gemini Duplex and Gemini Live: " + strings.Join(google, ", ") + "; GPT Live: " + strings.Join(openai, ", ")
}

// ToolDescription of own_voice (cmd/assistant/ownvoice.go; voicecompare has a stand-in).
func ToolDescription() string {
	return "The assistant's own voice, speech model (GPT Live, Gemini Live, Gemini Duplex) and pace: which it has, which " +
		"there are, and changing it ('nimm eine andere Stimme', 'sprich wie der Butler', 'wechsle im Schlafzimmer zu GPT " +
		"Live'). The voices: " + Names() + ". Pass on what the user called it and do not ask for the speech model first: " +
		"the tool finds it and says when it is not clear. Without voice and pace it changes nothing and returns the " +
		"current ones and the list. A change is kept and shown in Home Assistant; a running conversation goes on with the " +
		"new voice at once. Not the volume, not the character."
}
