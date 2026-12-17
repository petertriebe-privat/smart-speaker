// Package haautomations: automations in Home Assistant, created by the assistant (tools
// create_home_automation, home_automations, find_entities), as
// devices/atoms3r/src/services/ha_automations.cpp. Device control on a schedule or on sensors
// belongs there: HA runs it locally, also when the assistant or the internet is down. Uses HA's config
// API (/api/config/automation/config/<id>, as the HA UI does; needs an admin token). The assistant's own
// have ids that start with idPrefix() ("jarvis_" by default); home_automations also changes, switches
// and deletes those the user made in HA's UI, after they confirmed it (the owner's wish, 17.12.2026). To make the assistant speak or
// act, an automation fires the events <slug>_announce / <slug>_task / <slug>_conversation (internal/haevents).
package haautomations

import (
	"echo-assistant/internal/prompts"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"echo-assistant/internal/homeassistant"
	"echo-assistant/internal/tools"
)

const (
	entityHits = 40
)

// Service holds the three automation tools.
type Service struct {
	ha *homeassistant.HA
}

// New creates the service on a Home Assistant connection.
func New(ha *homeassistant.HA) *Service { return &Service{ha: ha} }

type state struct {
	EntityID   string `json:"entity_id"`
	State      string `json:"state"`
	Attributes struct {
		ID            string `json:"id"`
		FriendlyName  string `json:"friendly_name"`
		LastTriggered string `json:"last_triggered"`
	} `json:"attributes"`
}

// states: the states of one domain through HA's template (small, #85); "" = all of /api/states
// (find_entities without a domain, now and then).
func (s *Service) states(domain string) ([]state, string) {
	status, body, err := 0, []byte(nil), error(nil)
	if domain != "" {
		status, body, err = s.ha.DomainStates(domain)
	} else {
		status, body, err = s.ha.Rest("GET", "/api/states", nil)
	}
	if err != nil || status != 200 {
		return nil, homeassistant.Failure(status, body, err)
	}
	var list []state
	json.Unmarshal(body, &list)
	return list, ""
}

func (s *Service) create(args map[string]any) string {
	alias := tools.String(args, "alias")
	if alias == "" {
		return "Error: give an alias"
	}
	raw, _ := args["config"].(string)
	var config map[string]any
	if err := json.Unmarshal([]byte(raw), &config); err != nil || config == nil {
		return "Error: config is not a JSON object"
	}
	_, hasTriggers := config["triggers"].([]any)
	_, hasActions := config["actions"].([]any)
	if !hasTriggers || !hasActions {
		return "Error: config needs triggers and actions (lists)"
	}
	id := fmt.Sprintf("%s%d", idPrefix(), time.Now().Unix())
	description, _ := args["description"].(string)
	config["id"] = id
	config["alias"] = prompts.Name() + ": " + alias
	config["description"] = description + " (created by the assistant)"
	if _, ok := config["mode"].(string); !ok {
		config["mode"] = "single"
	}
	status, body, err := s.ha.Rest("POST", "/api/config/automation/config/"+id, config)
	payload, _ := json.Marshal(config)
	log.Printf("[Automations] %s: HTTP %d %s", id, status, payload)
	if err != nil || status != 200 {
		return homeassistant.Failure(status, body, err) + ". Check the config and try again."
	}
	return "Created: \"" + prompts.Name() + ": " + alias + "\" (" + id + "). Home Assistant runs it by itself from now on."
}

// list: every automation in Home Assistant, the assistant's marked; one without an id (written in
// YAML by hand) cannot be changed through the config API and says so.
func (s *Service) list() string {
	states, errText := s.states("automation")
	if errText != "" {
		return errText
	}
	var text strings.Builder
	for _, e := range states {
		if !strings.HasPrefix(e.EntityID, "automation.") {
			continue
		}
		active := "aus"
		if e.State == "on" {
			active = "aktiv"
		}
		id := e.Attributes.ID
		if id == "" {
			id = "no id: only in Home Assistant's YAML, not changeable here"
		}
		fmt.Fprintf(&text, "- %s [%s], %s", e.Attributes.FriendlyName, id, active)
		if strings.HasPrefix(e.Attributes.ID, idPrefix()) {
			text.WriteString(", by the assistant")
		}
		if last := e.Attributes.LastTriggered; last != "" {
			if len(last) > 16 {
				last = last[:16]
			}
			text.WriteString(", last " + last + "\n")
		} else {
			text.WriteString(", never triggered\n")
		}
	}
	if text.Len() == 0 {
		return "No automations in Home Assistant."
	}
	return text.String()
}

// validID: a config id as HA makes them (digits, letters, _ - .); it goes into the URL.
func validID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// config: an automation's stored config (GET /api/config/automation/config/<id>).
func (s *Service) config(id string) (map[string]any, string) {
	status, body, err := s.ha.Rest("GET", "/api/config/automation/config/"+id, nil)
	if err != nil || status != 200 {
		if err == nil && status == 404 {
			return nil, "Error: no automation with the id " + id + " in Home Assistant's automations.yaml (list gives the ids)"
		}
		return nil, homeassistant.Failure(status, body, err)
	}
	var config map[string]any
	if json.Unmarshal(body, &config) != nil || config == nil {
		return nil, "Error: Home Assistant sent no config for " + id
	}
	return config, ""
}

const maxShown = 8000

func (s *Service) show(id string) string {
	config, errText := s.config(id)
	if errText != "" {
		return errText
	}
	data, _ := json.Marshal(config)
	if len(data) > maxShown {
		return string(data[:maxShown]) + "â€¦ (cut; too long to change here)"
	}
	return string(data)
}

// listOf: whether config holds a list under the new key or the one before HA 2024.10 (trigger, action).
func listOf(config map[string]any, key string) bool {
	_, now := config[key+"s"].([]any)
	_, before := config[key].([]any)
	return now || before
}

// update replaces an automation's config, keeping its id; alias and description stay unless given.
func (s *Service) update(args map[string]any) string {
	id := tools.String(args, "id")
	old, errText := s.config(id)
	if errText != "" {
		return errText
	}
	config := old
	if raw := tools.String(args, "config"); raw != "" {
		config = nil
		if err := json.Unmarshal([]byte(raw), &config); err != nil || config == nil {
			return "Error: config is not a JSON object"
		}
		if !listOf(config, "trigger") || !listOf(config, "action") {
			return "Error: config needs triggers and actions (lists); show gives the current one"
		}
		for _, key := range []string{"alias", "description", "mode"} {
			if _, ok := config[key]; !ok && old[key] != nil {
				config[key] = old[key]
			}
		}
	}
	own := strings.HasPrefix(id, idPrefix())
	if alias := tools.String(args, "alias"); alias != "" {
		if own && !strings.HasPrefix(alias, prompts.Name()+": ") {
			alias = prompts.Name() + ": " + alias
		}
		config["alias"] = alias
	}
	if description := tools.String(args, "description"); description != "" {
		if own {
			description += " (created by the assistant)"
		}
		config["description"] = description
	}
	if tools.String(args, "config") == "" && tools.String(args, "alias") == "" && tools.String(args, "description") == "" {
		return "Error: give the new config, alias or description"
	}
	config["id"] = id
	status, body, err := s.ha.Rest("POST", "/api/config/automation/config/"+id, config)
	payload, _ := json.Marshal(config)
	log.Printf("[Automations] update %s: HTTP %d %s", id, status, payload)
	if err != nil || status != 200 {
		return homeassistant.Failure(status, body, err) + ". Check the config and try again."
	}
	return fmt.Sprintf("Changed: %q (%s). Home Assistant runs the new version from now on.", config["alias"], id)
}

// switchOn turns an automation on or off (it stays, only does nothing while off).
func (s *Service) switchOn(id string, on bool) string {
	states, errText := s.states("automation")
	if errText != "" {
		return errText
	}
	for _, e := range states {
		if e.Attributes.ID != id {
			continue
		}
		service := map[bool]string{true: "turn_on", false: "turn_off"}[on]
		status, body, err := s.ha.Rest("POST", "/api/services/automation/"+service, map[string]string{"entity_id": e.EntityID})
		if err != nil || status != 200 {
			return homeassistant.Failure(status, body, err)
		}
		return fmt.Sprintf("Automation %q is %s.", e.Attributes.FriendlyName, map[bool]string{true: "on again", false: "off (kept; enable turns it on again)"}[on])
	}
	return "Error: no automation with the id " + id + " (list gives the ids)"
}

func (s *Service) remove(id string) string {
	if _, errText := s.config(id); errText != "" {
		return errText
	}
	status, body, err := s.ha.Rest("DELETE", "/api/config/automation/config/"+id, nil)
	if err != nil || status != 200 {
		return homeassistant.Failure(status, body, err)
	}
	return "Automation " + id + " deleted."
}

// manage: the tool home_automations.
func (s *Service) manage(args map[string]any) string {
	action, id := tools.String(args, "action"), tools.String(args, "id")
	if action == "list" {
		return s.list()
	}
	if !validID(id) {
		return "Error: give the automation's id as list shows it"
	}
	switch action {
	case "show":
		return s.show(id)
	case "update":
		return s.update(args)
	case "enable", "disable":
		return s.switchOn(id, action == "enable")
	case "delete":
		return s.remove(id)
	}
	return "Error: action is list, show, update, enable, disable or delete"
}

// findEntities gives entity_ids for automations: GetLiveContext gives names, HA's config needs ids.
func (s *Service) findEntities(query, domain string) string {
	states, errText := s.states(domain)
	if errText != "" {
		return errText
	}
	wanted := strings.ToLower(query)
	var text strings.Builder
	hits := 0
	for _, e := range states {
		if domain != "" && !strings.HasPrefix(e.EntityID, domain+".") {
			continue
		}
		name := e.Attributes.FriendlyName
		if wanted != "" && !strings.Contains(strings.ToLower(e.EntityID+" "+name), wanted) {
			continue
		}
		if hits++; hits > entityHits {
			text.WriteString("â€¦ (mehr Treffer, genauer suchen)\n")
			break
		}
		fmt.Fprintf(&text, "%s = %s (%s)\n", e.EntityID, name, e.State)
	}
	if text.Len() == 0 {
		return "No matching entities."
	}
	return text.String()
}

// AddTools registers the three tools (nothing without Home Assistant, as on the M5).
func (s *Service) AddTools(r *tools.Registry) {
	if !s.ha.Configured() {
		return
	}
	r.Add(tools.Tool{
		Name: "create_home_automation",
		Description: "Creates a permanent automation in Home Assistant, after the user confirmed it: recurring device " +
			"control at a time, at sunrise/sunset or when a sensor or device changes. HA runs it locally from " +
			"then on; a time trigger fires every day. Never for one-off or delayed actions ('in a minute', " +
			"'tomorrow once'): use create_task. config is the automation as JSON in Home Assistant's format " +
			"with triggers, optional conditions, actions and mode, e.g. " +
			"{\"triggers\":[{\"trigger\":\"time\",\"at\":\"19:00:00\"}],\"conditions\":[]," +
			"\"actions\":[{\"action\":\"light.turn_on\",\"target\":{\"entity_id\":\"light.x\"}}]," +
			"\"mode\":\"single\"}. Sunset: {\"trigger\":\"sun\",\"event\":\"sunset\",\"offset\":\"-00:15:00\"}; " +
			"state: {\"trigger\":\"state\",\"entity_id\":\"...\",\"to\":\"off\",\"for\":\"00:05:00\"}; weekdays: " +
			"condition {\"condition\":\"time\",\"weekday\":[\"mon\",\"tue\"]}. Get entity_ids with find_entities " +
			"first. To make " + prompts.Name() + " speak: action {\"event\":\"" + prompts.Slug() + "_announce\",\"event_data\":{\"text\":\"...\"}}; " +
			"to make him think and act (search, mail, summarize): {\"event\":\"" + prompts.Slug() + "_task\"," +
			"\"event_data\":{\"title\":\"...\",\"instruction\":\"...\",\"deliver\":\"speak\"}} " +
			"(deliver: speak, email, both, telegram, none); to make him talk WITH whoever is there (greet them " +
			"and ask, wait for the answer): {\"event\":\"" + prompts.Slug() + "_conversation\",\"event_data\":{\"text\":\"...\"}} " +
			"(text: the occasion and what to say or ask, in German; optional person: a household name; " +
			"insist: true keeps at it until someone answers). " + prompts.Slug() + "_announce and " + prompts.Slug() + "_conversation take an " +
			"optional room (a assistant speaker's room) to speak there. The assistant speakers' night mode (their " +
			"night volume, the ring dimmed) is switch." + prompts.Slug() + "_<room>_nachtmodus: one automation with a trigger " +
			"id 'on' and one 'off' and a choose on the trigger. To change an automation that exists (\"Nachtmodus " +
			"zwischen 22 und 7 Uhr\", \"ab Sonnenuntergang\"), use home_automations update instead, so two never " +
			"contradict each other.",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {
              "alias": {"type": "string", "description": "short German name"},
              "description": {"type": "string", "description": "what it does, in German"},
              "config": {"type": "string", "description": "the automation as a JSON object (string)"}},
            "required": ["alias", "description", "config"]}`,
		Channels: tools.Everywhere,
		Run:      func(args map[string]any, _ tools.Context) string { return s.create(args) },
	})
	r.Add(tools.Tool{
		Name: "home_automations",
		Description: "The automations that exist in Home Assistant, the assistant's and those the user made in " +
			"Home Assistant: list (name, id, on or off, last run), show (one's config as JSON), update (replace " +
			"its config: show first, change what was asked, send the whole config back), enable, disable " +
			"(keeps it, does nothing while off), delete. Change, switch off or delete only what the user " +
			"asked for, after they confirmed it; one the user made only when they named it.",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {
              "action": {"type": "string", "enum": ["list", "show", "update", "enable", "disable", "delete"]},
              "id": {"type": "string", "description": "the id from list; '' for list"},
              "config": {"type": "string", "description": "update: the whole new automation as a JSON object (string), as create_home_automation; '' keeps it"},
              "alias": {"type": "string", "description": "update: a new short German name; '' keeps it"},
              "description": {"type": "string", "description": "update: what it does now, in German; '' keeps it"}},
            "required": ["action", "id", "config", "alias", "description"]}`,
		Channels: tools.Everywhere,
		Run:      func(args map[string]any, _ tools.Context) string { return s.manage(args) },
	})
	r.Add(tools.Tool{
		Name: "find_entities",
		Description: "Finds Home Assistant entity_ids (light.*, switch.*, sensor.*, binary_sensor.*, ...) by name, for " +
			"create_home_automation.",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {
              "query": {"type": "string", "description": "part of the name or id, e.g. 'wohnzimmer'; '' for all of a domain"},
              "domain": {"type": "string", "description": "optional: light, switch, sensor, binary_sensor, ...; '' for all"}},
            "required": ["query"]}`,
		Channels: tools.Everywhere,
		Run: func(args map[string]any, _ tools.Context) string {
			return s.findEntities(tools.String(args, "query"), tools.String(args, "domain"))
		},
	})
}

// idPrefix: the ids of the automations the assistant made (jarvis_ by default).
func idPrefix() string { return prompts.Slug() + "_" }
