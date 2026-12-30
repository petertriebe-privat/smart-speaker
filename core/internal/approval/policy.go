// Package approval: what the assistant does in the browser only after a click (board.Web, docs in
// devices/web). Doors, the alarm, calls, messages to others and the household's administration
// wait until the person confirms on their page; what they see there is made from the call's
// arguments here, not by the model. An e-mail or a web page the model has read can therefore not
// open a door.
package approval

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"echo-assistant/internal/tools"
)

// Device: something of the house that Home Assistant can switch.
type Device struct {
	Domain string `json:"d"`
	Class  string `json:"c"` // device_class, "" = none
	Name   string `json:"n"`
}

// Rules says which calls wait for a click.
type Rules struct {
	// Self: the name stands for the person themselves.
	Self func(name, person string) bool
	// OwnAddress: the e-mail address is the person's own.
	OwnAddress func(address, person string) bool
	// Devices of the house, to tell a lamp from a lock; an error: everything is asked.
	Devices func() ([]Device, error)
}

// free: reads, or does something harmless at home or for the person alone. Whatever is in neither list
// (a new tool, a connected server's, a script of the house) is asked: a list that was not kept
// up must not open anything. TestEveryToolIsDecided wants a decision for each of ours.
var free = set(
	// reading
	"list_affairs", "read_attachment", "look_at_picture", "list_files", "list_events", "find_free_time", "find_contact",
	"upcoming_birthdays", "caller_name", "read_sheet", "list_todos", "find_entities",
	"list_emails", "read_email", "mail_news", "search_private_mail", "read_private_mail", "find_place",
	"travel_time", "get_weather", "maps_usage", "list_mcp_servers", "related", "recall", "open_topic",
	"open_conversation", "list_activities", "use_skill", "room_sensor", "list_people", "get_presence",
	"locate_person", "list_tasks", "list_timers", "read_webpage", "crawl_website", "map_website", "web_search",
	"find_video", "summarize_video", "list_background_tasks", "music_insights",
	// the person's own things; what is deleted there lies in Google's trash
	"update_affair", "pause_hints", "create_event", "update_event", "delete_event", "save_contact",
	"delete_contact", "add_sheet_row", "update_sheet_row", "delete_sheet", "add_todo", "change_todo",
	"remember", "update_profile", "forget", "save_skill", "delete_skill", "save_rule", "confirm_rule", "delete_rule",
	"log_behaviour", "dream", "delete_task", "pause_task", "set_timer", "cancel_timer", "notify_phone", "set_humor",
	// at home, harmless
	"speak", "play_music", "music_control", "music_speakers", "music_playlist", "music_library", "play_video",
	"control_video", "show_on_screen", "set_volume", "set_ring_brightness", "own_voice", "print_document", "end_call",
	// runs of the assistant itself: their calls are decided one by one
	"start_background_task", "research_parallel", "think_harder",
	"confirm_action", // has nothing to run here: the click decides before a call would wait
)

// freeHome: Home Assistant's own tools that open nothing.
var freeHome = set("GetLiveContext", "GetDateTime", "HassGetState", "HassGetWeather", "HassGetCurrentTime",
	"HassGetCurrentDate", "HassNevermind", "HassListAddItem", "HassListCompleteItem", "HassListRemoveItem",
	"HassShoppingListAddItem", "HassMediaPause", "HassMediaUnpause", "HassMediaNext", "HassMediaPrevious",
	"HassMediaSearchAndPlay", "HassMediaPlayerMute", "HassMediaPlayerUnmute", "HassSetVolume", "HassSetVolumeRelative",
	"HassLightSet", "HassClimateSetTemperature", "HassClimateGetTemperature", "HassFanSetSpeed",
	"HassHumidifierSetpoint", "HassHumidifierMode", "HassVacuumStart", "HassVacuumReturnToBase", "HassBroadcast",
	"todo__get_items", "todo_get_items", "calendar_get_events")

// homeName: Home Assistant's name of one of its own tools without what it puts in front since 2026
// ("intent__HassTurnOff"); other names as they are.
func homeName(name string) string {
	if _, bare, ok := strings.Cut(name, "__"); ok && (freeHome[bare] || strings.HasPrefix(bare, "Hass")) {
		return bare
	}
	return name
}

// switching: these act on every device that fits their arguments, locks and gates too.
var switching = set("HassTurnOn", "HassTurnOff", "HassToggle", "HassSetPosition")

// titles of what is asked, or may be, by its arguments (Needed).
var titles = map[string]string{
	"send_email": "E-Mail senden", "send_telegram": "Nachricht senden (Telegram)",
	"send_whatsapp": "Nachricht senden (WhatsApp)", "send_file": "Datei senden",
	"create_image": "Bild erstellen und senden", "send_last_image": "Bild senden",
	"phone_call": "Anrufen", "dial_for_me": "Telefonnummer wählen", "press_keys": "Tasten im Telefonat drücken",
	"speaker_call": "Telefonat am Lautsprecher", "connect_speaker": "Anruf mit einem Lautsprecher verbinden",
	"speaker_access": "Zugang zum Lautsprecher ändern", "call_followups": "Nachbereitung von Anrufen",
	"mobile_call": "Handy-Anruf steuern", "mobile_handsfree": "Freisprechen fürs Handy ändern",
	"intercom": "Gegensprechen mit einem Raum", "start_conversation": "Gespräch zu Hause beginnen",
	"tell_other_conversation": "Nachricht in ein anderes Gespräch",
	"alexa":                   "Alexa-Gerät steuern", "fire_tv": "Fire TV steuern",
	"create_home_automation": "Automation im Haus anlegen", "home_automations": "Automation im Haus ändern",
	"create_task": "Aufgabe für später planen", "run_task": "Geplante Aufgabe jetzt ausführen",
	"answer_suggestion": "Vorschlag beantworten", "affair_trust": "Selbstständigkeit des Assistenten ändern",
	"sort_mail": "E-Mails in den Papierkorb", "mail_rule": "Regel für E-Mails anlegen",
	"add_person": "Person hinzufügen", "update_person": "Person ändern", "remove_person": "Person entfernen",
	"send_welcome": "Willkommensnachricht senden", "google_login": "Google-Anmeldung",
	"bluetooth_pair": "Bluetooth-Kopplung", "connect_mcp_server": "Dienst verbinden",
	"disconnect_mcp_server": "Dienst trennen", "allow_web_search": "Mehr Geld für die Websuche freigeben",
	"HassToggle": "Im Haus umschalten", "HassSetPosition": "Im Haus öffnen oder schließen",
}

// switched: what on and off mean for a kind of device. For Home Assistant a lock that is turned off
// is unlocked: the person must read what will happen.
var switched = map[string][2]string{
	"lock":                {"Schloss abschließen", "Schloss AUFSCHLIESSEN"},
	"cover":               {"Tor, Tür oder Rollo öffnen", "Tor, Tür oder Rollo schließen"},
	"valve":               {"Ventil öffnen", "Ventil schließen"},
	"alarm_control_panel": {"Alarmanlage einschalten", "Alarmanlage AUSSCHALTEN"},
	"":                    {"Im Haus einschalten, öffnen oder abschließen", "Im Haus ausschalten, schließen oder AUFSCHLIESSEN"},
}

// automationTitles: home_automations by its action.
var automationTitles = map[string]string{"update": "Automation im Haus ändern", "enable": "Automation im Haus einschalten",
	"disable": "Automation im Haus ausschalten", "delete": "Automation im Haus löschen"}

var kinds = map[string]string{"lock": "Schloss", "cover": "Tor, Tür oder Rollo", "valve": "Ventil", "light": "Licht",
	"alarm_control_panel": "Alarmanlage", "switch": "Schalter", "script": "Skript", "scene": "Szene", "siren": "Sirene",
	"automation": "Automation", "button": "Taster"}

// kind of the one sort of device a switching call is about, "" when there may be several.
func (r *Rules) kind(args map[string]any) string {
	domains, ok := list(args["domain"])
	if ok && len(domains) == 1 {
		return domains[0]
	}
	wanted := tools.String(args, "name")
	if !ok || len(domains) > 1 || wanted == "" || r.Devices == nil {
		return ""
	}
	found := ""
	devices, _ := r.Devices()
	for _, d := range devices {
		if strings.EqualFold(strings.TrimSpace(d.Name), wanted) {
			if found != "" && found != d.Domain {
				return ""
			}
			found = d.Domain
		}
	}
	return found
}

func (r *Rules) title(name string, args map[string]any) string {
	name = homeName(name)
	if name == "HassTurnOn" || name == "HassTurnOff" {
		k := r.kind(args)
		words, ok := switched[k]
		if !ok && k != "" {
			words = [2]string{"Im Haus einschalten", "Im Haus ausschalten"}
		} else if !ok {
			words = switched[""]
		}
		return words[map[string]int{"HassTurnOn": 0, "HassTurnOff": 1}[name]]
	}
	if t := automationTitles[tools.String(args, "action")]; name == "home_automations" && t != "" {
		return t
	}
	if t := titles[name]; t != "" {
		return t
	}
	return "Werkzeug ausführen: " + name
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// Needed: whether the call waits for a click of person.
func (r *Rules) Needed(name string, args map[string]any, person string) bool {
	name = homeName(name)
	if free[name] || freeHome[name] {
		return false
	}
	if switching[name] {
		return r.opens(name, args)
	}
	s := func(key string) string { return tools.String(args, key) }
	self := func(to string) bool { return to == "" || r.Self != nil && r.Self(to, person) }
	own := func(address string) bool { return r.OwnAddress != nil && r.OwnAddress(address, person) }
	switch name {
	case "send_telegram", "send_whatsapp":
		return !self(s("to"))
	case "send_email":
		return !own(s("to")) || s("cc") != "" && !own(s("cc"))
	case "send_file":
		return s("via") != "print" && !self(s("to")) && !own(s("to"))
	case "create_image", "send_last_image":
		return s("email_to") != "" && s("email_to") != "me" && !own(s("email_to"))
	case "create_task": // a reminder only talks; an instruction runs at home, where nobody is asked
		return s("kind") != "reminder" || s("deliver") == "call"
	case "fire_tv":
		return s("action") == "alexa" && !playing.MatchString(s("text")) || opening.MatchString(s("text"))
	case "alexa":
		return s("action") != "speak" && s("action") != "announce"
	case "sort_mail":
		return !slices.Contains([]string{"folders", "move", "archive", "restore", "file_older"}, s("action"))
	case "home_automations": // looking is free; changing, switching and deleting are asked
		return s("action") != "list" && s("action") != "show"
	case "mail_rule":
		return s("action") != "list" && s("action") != "delete" && (s("action") != "add" || strings.EqualFold(s("target"), "trash"))
	}
	return true
}

var (
	playing = regexp.MustCompile(`(?i)^\s*(spiele?|play|pause|stopp?|weiter)(\s|$)`)
	// opening: a name or a command about a door, a gate, a lock or an alarm.
	opening = regexp.MustCompile(`(?i)tür|tuer|garage|schloss|schlöss|alarm|sirene|öffne|oeffne|sperr|riegel|bestell|kauf|` +
		`(^|[^\p{L}])tor([^\p{L}]|$)|(hof|einfahrts?|schiebe|roll)tor|\b(doors?|gate|lock|opener)\b`)
)

// plain domains: what switching them does is seen and undone easily.
var plain = set("light", "switch", "fan", "media_player", "climate", "humidifier", "vacuum", "scene", "remote",
	"water_heater", "lawn_mower", "cover")

func risky(d Device) bool {
	if !plain[d.Domain] || d.Domain != "light" && d.Domain != "media_player" && opening.MatchString(d.Name) {
		return true
	}
	return d.Domain == "cover" && slices.Contains([]string{"door", "garage", "gate", "window"}, d.Class)
}

// opens: whether a switching call could reach a lock, a gate, an alarm or the like. Home Assistant
// decides itself what fits; here the house's devices are narrowed down by name, domain and class
// only, so a whole room counts every room's.
func (r *Rules) opens(name string, args map[string]any) bool {
	domains, ok1 := list(args["domain"])
	classes, ok2 := list(args["device_class"])
	wanted, ok3 := args["name"].(string)
	if args["name"] == nil {
		ok3 = true
	}
	if !ok1 || !ok2 || !ok3 || r.Devices == nil {
		return true
	}
	if opening.MatchString(wanted) && !(len(domains) == 1 && domains[0] == "light") {
		return true
	}
	if name == "HassSetPosition" && len(domains) == 0 {
		domains = []string{"cover", "valve"}
	}
	devices, err := r.Devices()
	if err != nil {
		return true
	}
	hits := 0
	for _, d := range devices {
		if len(domains) > 0 && !slices.Contains(domains, d.Domain) || len(classes) > 0 && !slices.Contains(classes, d.Class) ||
			wanted != "" && !strings.EqualFold(strings.TrimSpace(d.Name), strings.TrimSpace(wanted)) {
			continue
		}
		if hits++; risky(d) {
			return true
		}
	}
	return hits == 0 // an alias, or a name the model made up
}

// list reads a string or a list of strings; false for anything else.
func list(v any) ([]string, bool) {
	switch x := v.(type) {
	case nil:
		return nil, true
	case string:
		if x == "" {
			return nil, true
		}
		return []string{x}, true
	case []any:
		out := []string{}
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// Line: one argument as the person reads it.
type Line struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

// labels in the order they are shown; the rest follows by name.
var labels = []struct{ key, label string }{
	{"to", "An"}, {"cc", "Kopie an"}, {"email_to", "E-Mail an"}, {"number", "Nummer"}, {"name", "Name"},
	{"room", "Raum"}, {"area", "Bereich"}, {"floor", "Etage"}, {"device", "Gerät"}, {"action", "Aktion"},
	{"domain", "Art"}, {"device_class", "Klasse"}, {"position", "Stellung"}, {"subject", "Betreff"},
	{"title", "Titel"}, {"id", "Kennung"}, {"alias", "Titel"}, {"task", "Auftrag"}, {"text", "Text"}, {"message", "Text"},
	{"html", "Text"}, {"description", "Beschreibung"}, {"file", "Datei"}, {"content", "Inhalt"},
	{"schedule", "Wann"}, {"date", "Datum"}, {"time", "Uhrzeit"}, {"deliver", "Ausgabe"}, {"config", "Regel"},
}

// Describe: title and details of a call, complete: whatever is cut is said to be.
func (r *Rules) Describe(name string, args map[string]any) (string, []Line) {
	var lines []Line
	add := func(label string, v any) {
		if text := show(v); text != "" {
			lines = append(lines, Line{label, text})
		}
	}
	done := map[string]bool{}
	for _, l := range labels {
		done[l.key] = true
		if l.key == "html" {
			if s, ok := args["html"].(string); ok {
				add(l.label, readable(s))
				continue
			}
		}
		if domains, ok := list(args[l.key]); l.key == "domain" && ok {
			for i, d := range domains {
				if kinds[d] != "" {
					domains[i] = kinds[d]
				}
			}
			add(l.label, strings.Join(domains, ", "))
			continue
		}
		add(l.label, args[l.key])
	}
	var rest []string
	for k := range args {
		if !done[k] {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	for _, k := range rest {
		add(k, args[k])
	}
	return r.title(name, args), lines
}

const maxShown = 6000

func show(v any) string {
	var s string
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		s = strings.TrimSpace(x)
	case bool:
		s = map[bool]string{true: "ja", false: "nein"}[x]
	case []any:
		var parts []string
		for _, e := range x {
			parts = append(parts, show(e))
		}
		s = strings.Join(parts, ", ")
	default:
		s = fmt.Sprint(x)
	}
	if r := []rune(s); len(r) > maxShown {
		s = string(r[:maxShown]) + fmt.Sprintf("\n… (%d weitere Zeichen, hier nicht gezeigt)", len(r)-maxShown)
	}
	return s
}

var (
	simpleTag = regexp.MustCompile(`(?i)</?(h[1-6]|p|ul|ol|b|strong|i|em|table|thead|tbody|tr|td|th|div|span)>`)
	lineTag   = regexp.MustCompile(`(?i)<(br\s*/?|li|/h[1-6]|/p|/tr|/div)>|</li>`)
	blank     = regexp.MustCompile(`\n\s*\n\s*`)
)

// readable drops a mail's plain tags. Whatever has attributes (a link, a hidden part) stays as it is
// written: the person must see it.
func readable(html string) string {
	s := lineTag.ReplaceAllString(html, "$0\n")
	s = regexp.MustCompile(`(?i)<li>\n`).ReplaceAllString(s, "- ")
	s = regexp.MustCompile(`(?i)<br\s*/?>|</li>`).ReplaceAllString(s, "")
	s = simpleTag.ReplaceAllString(s, " ")
	return strings.TrimSpace(blank.ReplaceAllString(s, "\n"))
}
