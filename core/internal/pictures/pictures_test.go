package pictures

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"echo-assistant/internal/config"
	"echo-assistant/internal/people"
	"echo-assistant/internal/store"
	"echo-assistant/internal/tools"
)

func TestLookAtPicture(t *testing.T) {
	store.Dir = t.TempDir()
	s := New(people.New(config.Secrets{"OWNER_NAME": "Anna"}))
	now := time.Date(2026, 12, 19, 15, 45, 0, 0, time.Local)
	s.now = func() time.Time { return now }
	asked := ""
	var fail error
	s.ask = func(_ context.Context, body map[string]any) (string, error) {
		asked = fmt.Sprint(body["input"])
		return "250 g Mehl", fail
	}
	r := &tools.Registry{}
	s.AddTools(r)
	look := func(args, person string) string {
		return r.Call("look_at_picture", args, tools.Context{Channel: tools.Voice, Person: person})
	}
	owner := s.people.Admin()

	if out := look(`{"question":"Zutaten"}`, owner); !strings.HasPrefix(out, "No picture") || asked != "" {
		t.Errorf("nothing sent yet: %s", out)
	}
	s.Keep(owner, "Telegram", "", "data:first")
	now = now.Add(3 * time.Minute)
	s.Keep(owner, "Telegram", "Das Rezept", "data:second")
	s.Keep("someone", "WhatsApp", "", "data:other")

	out := look(`{"question":"Alle Zutaten"}`, owner)
	if !strings.Contains(asked, "data:second") || !strings.Contains(asked, "Alle Zutaten") ||
		!strings.Contains(out, "250 g Mehl") || !strings.Contains(out, "15:48") || !strings.Contains(out, "Das Rezept") {
		t.Errorf("the user's newest: %s (asked %s)", out, asked)
	}
	if out = look(`{"question":"Was?","back":2}`, owner); !strings.Contains(asked, "data:first") || !strings.Contains(out, "3 min ago") {
		t.Errorf("the one before: %s", out)
	}
	if out = look(`{"question":"Was?","back":3}`, owner); !strings.HasPrefix(out, "Error") {
		t.Errorf("not there: %s", out)
	}
	if look(`{"question":"Was?"}`, ""); !strings.Contains(asked, "data:other") {
		t.Errorf("at home, nobody named: %s", asked)
	}
	if out = look(`{"question":"Was?","person":"Niemand"}`, owner); !strings.HasPrefix(out, "Error") {
		t.Errorf("unknown person: %s", out)
	}
	fail = errors.New("away")
	if out = look(`{"question":"Was?"}`, owner); !strings.HasPrefix(out, "Error") {
		t.Errorf("the model is away: %s", out)
	}
	for range 9 {
		s.Keep(owner, "Telegram", "", "data:more")
	}
	if n := len(s.of("")); n != most {
		t.Errorf("%d pictures kept", n)
	}
	now = now.Add(25 * time.Hour)
	if n := len(s.of("")); n != 0 {
		t.Errorf("%d pictures after a day", n)
	}
}

// Only the admin sees what others sent.
func TestOthersPictures(t *testing.T) {
	store.Dir = t.TempDir()
	store.SaveJSON("people.json", map[string]any{"people": []map[string]any{{"id": "anna", "name": "Anna"}, {"id": "max", "name": "Max"}}})
	s := New(people.New(config.Secrets{"OWNER_NAME": "Anna"}))
	s.ask = func(_ context.Context, body map[string]any) (string, error) { return fmt.Sprint(body["input"]), nil }
	if s.people.ByName("Max") == "" {
		t.Fatal("no second person")
	}
	s.Keep("anna", "Telegram", "", "data:anna")
	look := func(person, as string) string {
		return s.look(map[string]any{"question": "Was?", "person": person}, tools.Context{Person: as})
	}
	if out := look("", "max"); !strings.HasPrefix(out, "No picture") {
		t.Errorf("Max sees Anna's: %s", out)
	}
	if out := look("Anna", "max"); !strings.HasPrefix(out, "Error") {
		t.Errorf("Max asks for Anna's: %s", out)
	}
	s.Keep("max", "Telegram", "", "data:max")
	if out := look("Max", "anna"); !strings.Contains(out, "data:max") {
		t.Errorf("the admin: %s", out)
	}
}
