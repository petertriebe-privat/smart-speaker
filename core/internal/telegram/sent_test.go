package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"echo-assistant/internal/chatcore"
	"echo-assistant/internal/config"
	"echo-assistant/internal/people"
	"echo-assistant/internal/store"
	"echo-assistant/internal/tools"
)

const question = "Nobody is at home, but the dining room light is on. Shall I switch it off?"

// chatBot: a bot with an admin (account 42), a Telegram stand-in and what the model gets to see.
func chatBot(t *testing.T) (*Bot, *[]string, *string) {
	t.Helper()
	dir := store.Dir
	store.Dir = t.TempDir()
	t.Cleanup(func() { store.Dir = dir })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"ok": true, "result": {}}`))
	}))
	t.Cleanup(srv.Close)
	return newChatBot(srv.URL)
}

func newChatBot(base string) (*Bot, *[]string, *string) {
	secrets := config.Secrets{"TELEGRAM_BOT_TOKEN": "TOKEN", "TELEGRAM_OWNER_ID": float64(42), "OWNER_NAME": "Owner"}
	b := New(secrets, people.New(secrets), nil)
	b.base = base
	var tasks []string
	answer := "Done."
	b.Chat = func(r chatcore.Request) string { tasks = append(tasks, r.Task); return answer }
	return b, &tasks, &answer
}

func say(t *testing.T, b *Bot, text, more string) {
	t.Helper()
	var m message
	data := `{"from": {"id": 42}, "chat": {"id": 42}, "text": "` + text + `"` + more + `}`
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		t.Fatal(err)
	}
	m.Date = time.Now().Unix()
	b.handle(context.Background(), update{Message: &m})
}

// "Ja" to a hint the assistant sent on its own (19.12.2026): the chat has to know the hint, once.
func TestAnswerToOwnMessage(t *testing.T) {
	b, tasks, answer := chatBot(t)
	if got := b.Send("<b>Hint</b> "+question, ""); got != "sent" {
		t.Fatal(got)
	}
	*answer = "Error: no connection" // not answered: it stays new
	say(t, b, "Ja", "")
	b2, tasks2, _ := newChatBot(b.base) // a restart in between
	say(t, b2, "Ja", "")
	say(t, b2, "Thanks", "")
	for i, task := range []string{(*tasks)[0], (*tasks2)[0]} {
		if !strings.Contains(task, "Hint "+question) || !strings.HasSuffix(task, "Ja") {
			t.Errorf("task %d: %q", i, task)
		}
	}
	if (*tasks2)[1] != "Thanks" {
		t.Errorf("told twice: %q", (*tasks2)[1])
	}
	if tr := b2.chats.Of(b2.reg.Admin()).Transcript; !strings.Contains(tr, question) {
		t.Errorf("transcript: %q", tr)
	}
}

func TestQuotedMessage(t *testing.T) {
	b, tasks, _ := chatBot(t)
	say(t, b, "That one", `, "reply_to_message": {"from": {"is_bot": true}, "date": 1700000000, "text": "`+question+`"}, "quote": {"text": "dining room"}`)
	say(t, b, "And this", `, "reply_to_message": {"from": {"is_bot": false}, "date": 1700000000, "caption": "my photo"}`)
	if got := (*tasks)[0]; !strings.Contains(got, question) || !strings.Contains(got, "your message of") || !strings.Contains(got, "marked: dining room") {
		t.Errorf("task: %q", got)
	}
	if got := (*tasks)[1]; !strings.Contains(got, "user's own earlier message") || !strings.Contains(got, "my photo") {
		t.Errorf("task: %q", got)
	}
}

// What the chat's own run sends is in its thread already.
func TestSentFromTheChat(t *testing.T) {
	b, tasks, _ := chatBot(t)
	r := &tools.Registry{}
	b.AddTools(r)
	admin := b.reg.Admin()
	r.Call("send_telegram", `{"text": "from the chat", "to": ""}`, tools.Context{Channel: tools.Agent, Person: admin, Origin: "Telegram"})
	say(t, b, "Hi", "")
	r.Call("send_telegram", `{"text": "from the speaker", "to": ""}`, tools.Context{Channel: tools.Agent, Person: admin, Origin: "Lautsprecher"})
	say(t, b, "Hi", "")
	if (*tasks)[0] != "Hi" || !strings.Contains((*tasks)[1], "from the speaker") {
		t.Errorf("tasks: %q", *tasks)
	}
}
