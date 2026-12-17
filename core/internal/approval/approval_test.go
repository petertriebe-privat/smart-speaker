package approval

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type args = map[string]any

func house() *Rules {
	return &Rules{
		Self:       func(name, person string) bool { return name == "Anna" && person == "anna" },
		OwnAddress: func(a, person string) bool { return a == "anna@example.org" && person == "anna" },
		Devices: func() ([]Device, error) {
			return []Device{{"light", "", "Küche"}, {"light", "", "Garagenlicht"}, {"switch", "outlet", "Kaffeemaschine"},
				{"switch", "", "Hoftor"}, {"switch", "", "Monitor"}, {"cover", "blind", "Rollo Küche"}, {"cover", "garage", "Einfahrt"},
				{"lock", "", "Eingang"}, {"script", "", "Alles auf"}, {"alarm_control_panel", "", "Haus"}}, nil
		},
	}
}

func TestNeeded(t *testing.T) {
	r := house()
	for _, c := range []struct {
		name string
		args args
		want bool
	}{
		{"list_events", nil, false},
		{"something_new", nil, true}, // a tool nobody decided on, a connected service, a script of the house
		{"send_telegram", args{"to": "", "text": "x"}, false},
		{"send_telegram", args{"to": "Anna"}, false},
		{"send_telegram", args{"to": "Ben"}, true},
		{"send_telegram", args{"to": []any{"Ben"}}, false}, // the tool reads it as '' too: the person themselves
		{"send_email", args{"to": "anna@example.org"}, false},
		{"send_email", args{"to": "anna@example.org", "cc": "x@example.com"}, true},
		{"send_email", args{"to": ""}, true},
		{"send_file", args{"via": "email", "to": "x@example.com"}, true},
		{"send_file", args{"via": "print", "to": ""}, false},
		{"create_image", args{"email_to": "me"}, false},
		{"create_image", args{"email_to": "x@example.com"}, true},
		{"create_task", args{"kind": "reminder", "deliver": "speak"}, false},
		{"create_task", args{"kind": "prompt", "text": "Schließ die Haustür auf"}, true},
		{"fire_tv", args{"action": "alexa", "text": "Spiele Dark auf Netflix"}, false},
		{"fire_tv", args{"action": "alexa", "text": "spiel Musik und öffne die Garage"}, true},
		{"fire_tv", args{"action": "alexa", "text": "ruf Ben an"}, true},
		{"fire_tv", args{"action": "on"}, false},
		{"alexa", args{"action": "command", "text": "x"}, true},
		{"alexa", args{"action": "speak", "text": "x"}, false},
		{"sort_mail", args{"action": "trash"}, true},
		{"sort_mail", args{"action": "move"}, false},
		{"mail_rule", args{"action": "add", "target": "trash"}, true},
		{"mail_rule", args{"action": "add", "target": "Werbung"}, false},
		{"phone_call", args{"number": "1"}, true},
		{"home_automations", args{"action": "list"}, false},
		{"home_automations", args{"action": "show", "id": "1"}, false},
		{"home_automations", args{"action": "update", "id": "1"}, true},
		{"home_automations", args{"action": "disable", "id": "1"}, true},
		{"home_automations", args{"action": "delete", "id": "jarvis_1"}, true},

		{"HassTurnOn", args{"name": "Küche"}, false},
		{"HassTurnOn", args{"name": "küche", "domain": []any{"light"}}, false},
		{"HassTurnOn", args{"area": "Flur", "domain": []any{"light"}}, false},
		{"HassTurnOn", args{"area": "Flur"}, true}, // everything there, a lock too
		{"HassTurnOff", args{"name": "Garagenlicht", "domain": []any{"light"}}, false},
		{"HassTurnOn", args{"name": "Monitor"}, false}, // "tor" inside a word
		{"HassTurnOn", args{"name": "Kaffeemaschine"}, false},
		{"HassTurnOn", args{"name": "Hoftor"}, true},
		{"HassTurnOff", args{"name": "Eingang"}, true},
		{"HassTurnOff", args{"domain": []any{"lock"}}, true},
		{"HassTurnOff", args{"domain": "lock"}, true},
		{"HassTurnOn", args{"name": "Alles auf"}, true},
		{"HassTurnOn", args{"name": "unbekannt"}, true}, // an alias
		{"HassTurnOn", args{"name": 5.0, "domain": []any{"light"}}, true},
		{"HassTurnOn", args{"domain": []any{"light", 5.0}}, true},
		{"HassTurnOn", args{}, true},
		{"HassSetPosition", args{"name": "Rollo Küche", "position": 0.0}, false},
		{"HassSetPosition", args{"area": "Küche", "device_class": []any{"blind"}}, false},
		{"HassSetPosition", args{"area": "Küche"}, true}, // the garage is a cover as well
		{"HassSetPosition", args{"name": "Einfahrt"}, true},
		{"HassUnlock", args{"name": "Küche"}, true},
		// with the domain Home Assistant puts in front
		{"homeassistant__GetLiveContext", args{}, false},
		{"light__HassLightSet", args{"area": "Küche"}, false},
		{"todo__get_items", args{}, false},
		{"intent__HassTurnOn", args{"name": "Küche"}, false},
		{"intent__HassTurnOff", args{"name": "Eingang"}, true},
		{"script__Alles", args{}, true},
		{"shop__speak", args{}, true},
	} {
		if got := r.Needed(c.name, c.args, "anna"); got != c.want {
			t.Errorf("%s %v: %v", c.name, c.args, got)
		}
	}
	r.Devices = func() ([]Device, error) { return nil, errors.New("away") }
	if !r.Needed("HassTurnOn", args{"name": "Küche"}, "anna") {
		t.Error("without Home Assistant's list nothing is known to be harmless")
	}
}

// Every tool of ours is in one of the lists: a new one is asked until somebody has decided.
func TestEveryToolIsDecided(t *testing.T) {
	name := regexp.MustCompile(`(?m)\bName:\s+"([a-z]+(?:_[a-z]+)*)",\s*(?:$|Description:)`)
	seen := 0
	for _, root := range []string{"../../internal", "../../cmd/assistant"} {
		filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			src, _ := os.ReadFile(p)
			text := strings.ReplaceAll(string(src), "\r", "")
			if !strings.Contains(text, "tools.Tool") {
				return nil
			}
			for _, m := range name.FindAllStringSubmatch(text, -1) {
				seen++
				if n := m[1]; !free[n] && titles[n] == "" {
					t.Errorf("%s (%s): free, or asked with a title?", n, p)
				}
			}
			return nil
		})
	}
	if seen < 90 {
		t.Errorf("only %d tools found", seen)
	}
	for n := range free {
		if titles[n] != "" {
			t.Errorf("%s is in both lists", n)
		}
	}
}

func TestDescribe(t *testing.T) {
	title, lines := house().Describe("send_email", args{"to": "x@example.com", "cc": "", "subject": "Hallo",
		"html": `<h2>Guten Tag</h2><p>Text <a href="https://evil.example/?q=1">hier</a></p><p style="display:none">versteckt</p>`, "odd": true})
	var all string
	for _, l := range lines {
		all += l.Label + "=" + l.Text + "|"
	}
	if title != "E-Mail senden" || strings.Contains(all, "Kopie") {
		t.Errorf("%s: %s", title, all)
	}
	for _, want := range []string{"An=x@example.com", "Betreff=Hallo", "Guten Tag", "https://evil.example/?q=1", "versteckt", "display:none", "odd=ja"} {
		if !strings.Contains(all, want) {
			t.Errorf("%q is not shown: %s", want, all)
		}
	}
	if _, lines = house().Describe("send_whatsapp", args{"text": strings.Repeat("ä", maxShown+9)}); !strings.Contains(lines[0].Text, "9 weitere Zeichen") {
		t.Error("cut without a word")
	}
	if title, _ = house().Describe("shop_order", nil); !strings.Contains(title, "shop_order") {
		t.Error(title)
	}
}

func service() (*Service, chan Question) {
	out := make(chan Question, 20)
	return &Service{Emit: func(q Question) { out <- q }, Open: func(p string) bool { return p == "anna" }, Wait: 5 * time.Second}, out
}

func TestAsk(t *testing.T) {
	s, out := service()
	if a := s.Ask("list_tasks", nil, "", nil); a != "" {
		t.Error(a)
	}
	if a := s.Ask("phone_call", nil, "ben", nil); a != noPage {
		t.Error(a)
	}
	if a := s.Ask("phone_call", nil, "", nil); a != noPage {
		t.Error(a)
	}
	ask := func(stop chan struct{}) (Question, chan string) {
		done := make(chan string, 1)
		go func() { done <- s.Ask("phone_call", args{"number": "1"}, "anna", stop) }()
		return <-out, done
	}
	over := func(q Question) {
		t.Helper()
		if e := <-out; !e.Done || e.ID != q.ID {
			t.Errorf("not closed: %+v", e)
		}
	}

	q, done := ask(nil)
	s.Answer(q.ID, "ben", true) // somebody else's click
	s.Answer("x", "anna", true)
	s.Repeat("ben")
	s.Repeat("anna")
	if r := <-out; r.ID != q.ID || r.Done {
		t.Errorf("repeated %+v", r)
	}
	select {
	case a := <-done:
		t.Fatalf("went on without the click: %q", a)
	case <-time.After(50 * time.Millisecond):
	}
	s.Answer(q.ID, "anna", true)
	s.Answer(q.ID, "anna", false) // a second click
	if a := <-done; a != "" {
		t.Error(a)
	}
	over(q)

	q, done = ask(nil)
	s.Answer(q.ID, "anna", false)
	if a := <-done; a != declined {
		t.Error(a)
	}
	over(q)

	stop := make(chan struct{})
	q, done = ask(stop)
	close(stop)
	if a := <-done; a != stopped {
		t.Error(a)
	}
	over(q)

	s.Wait = 20 * time.Millisecond
	q, done = ask(nil)
	if a := <-done; a != noAnswer {
		t.Error(a)
	}
	over(q)
	if len(s.open) != 0 {
		t.Errorf("%d left open", len(s.open))
	}
}

func TestTooMany(t *testing.T) {
	s, out := service()
	for range maxOpen {
		go s.Ask("phone_call", nil, "anna", nil)
		<-out
	}
	if a := s.Ask("phone_call", nil, "anna", nil); a != tooMany {
		t.Error(a)
	}
}

// For Home Assistant a lock that is turned off is unlocked: the question must say so.
func TestSwitchingInWords(t *testing.T) {
	domains := []any{"lock"}
	for _, c := range []struct {
		name string
		args args
		want string
	}{
		{"HassTurnOff", args{"domain": domains, "name": "Eingang"}, "Schloss AUFSCHLIESSEN"},
		{"HassTurnOff", args{"name": "eingang"}, "Schloss AUFSCHLIESSEN"},
		{"HassTurnOn", args{"name": "Eingang"}, "Schloss abschließen"},
		{"intent__HassTurnOff", args{"name": "Eingang"}, "Schloss AUFSCHLIESSEN"},
		{"HassTurnOff", args{"name": "Haus"}, "Alarmanlage AUSSCHALTEN"},
		{"HassTurnOn", args{"name": "Einfahrt"}, "Tor, Tür oder Rollo öffnen"},
		{"HassTurnOn", args{"name": "Hoftor"}, "Im Haus einschalten"},
		{"HassTurnOff", args{"name": "unbekannt"}, "Im Haus ausschalten, schließen oder AUFSCHLIESSEN"},
		{"HassTurnOff", args{"area": "Flur"}, "Im Haus ausschalten, schließen oder AUFSCHLIESSEN"},
	} {
		if got, _ := house().Describe(c.name, c.args); got != c.want {
			t.Errorf("%s %v: %s", c.name, c.args, got)
		}
	}
	if domains[0] != "lock" {
		t.Error("the call itself was changed")
	}
}
