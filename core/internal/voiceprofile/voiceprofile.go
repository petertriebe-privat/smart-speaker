// Package voiceprofile: which speech model talks, with which voice, and which backend works for it.
// A profile is chosen per device (the browser's page, Home Assistant, ctl profile) and holds from
// the next conversation on.
package voiceprofile

import (
	"cmp"
	"slices"
)

const (
	OpenAI = "openai" // GPT Live
	Gemini = "gemini" // Google's Live Interactions API

	// DuplexModel listens while it talks; it does not call tools reliably (live/gemini.go).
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
	// Lively: how often Duplex 1 puts in a "mhm" or interrupts: "high" or "low".
	Lively  string `json:"lively,omitempty"`
	Backend string `json:"backend,omitempty"` // the model with the tools
	Effort  string `json:"effort,omitempty"`  // its reasoning
}

// Duplex: the model talks and listens at once and gets no tools of its own.
func (p Profile) Duplex() bool { return p.Provider == Gemini && p.Model == DuplexModel }

func gemini(id, name, model, voice string) Profile {
	p := Profile{ID: id, Name: name, Provider: Gemini, Model: model, Voice: voice, Language: "de-DE", Thinking: "low"}
	if model == DuplexModel {
		p.Lively = "high"
	}
	return p
}

var builtin = []Profile{
	{ID: Default, Name: "GPT Live", Provider: OpenAI},
	gemini("duplex-concierge", "Duplex: Concierge (britisch)", DuplexModel, "en-gb-concierge-1"),
	gemini("duplex-storyteller", "Duplex: Erzähler (britisch)", DuplexModel, "en-gb-storyteller-4"),
	gemini("duplex-tutor", "Duplex: Tutor (britisch)", DuplexModel, "en-gb-tutor-8"),
	gemini("duplex-advisor", "Duplex: Berater (deutsch)", DuplexModel, "de-de-advisor-11"),
	gemini("live1-concierge", "Gemini Live: Concierge (britisch)", Live1Model, "en-gb-concierge-1"),
	gemini("live1-advisor", "Gemini Live: Berater (deutsch)", Live1Model, "de-de-advisor-11"),
}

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
