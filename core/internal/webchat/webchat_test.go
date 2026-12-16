package webchat

import (
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"echo-assistant/internal/agent"
	"echo-assistant/internal/store"
)

// bench: a service whose events are kept and whose model is a function.
type bench struct {
	*Service
	events chan Event
	mu     sync.Mutex
	kept   []string // what the memory got
}

func newBench(t *testing.T, ask func(task string, o agent.Options) string) *bench {
	t.Helper()
	old := store.Dir
	store.Dir = t.TempDir()
	t.Cleanup(func() { store.Dir = old })
	b := &bench{Service: New(), events: make(chan Event, 200)}
	b.Ask = ask
	b.Emit = func(e Event) { b.events <- e }
	b.Remember = func(text string, _ time.Time, person, channel string) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.kept = append(b.kept, person+"/"+channel+": "+text)
	}
	return b
}

func (b *bench) next(t *testing.T, kind string) Event {
	t.Helper()
	for {
		select {
		case e := <-b.events:
			if e.Event == kind {
				return e
			}
			if e.Event == "error" {
				t.Fatalf("error instead of %s: %s", kind, e.Text)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s", kind)
		}
	}
}

func TestConversation(t *testing.T) {
	var tasks, threads []string
	b := newBench(t, func(task string, o agent.Options) string {
		tasks, threads = append(tasks, task), append(threads, *o.Thread)
		if o.Person != "anna" || o.Origin != "Browser" {
			t.Errorf("person %q, origin %q", o.Person, o.Origin)
		}
		o.OnText("Moment")
		o.OnTool("get_weather")
		o.OnText("Es ")
		o.OnText("regnet.")
		*o.Thread = "r1"
		return "Es regnet."
	})
	b.Handle(Request{Op: "send", Person: "anna", Text: " Wie wird das Wetter? ", Ref: "x"})
	s := b.next(t, "started")
	if s.Ref != "x" || s.Title != "Wie wird das Wetter?" || s.Message.Text != "Wie wird das Wetter?" {
		t.Errorf("started %+v", s)
	}
	if e := b.next(t, "tool"); e.Text != "get_weather" {
		t.Errorf("tool %+v", e)
	}
	if e := b.next(t, "done"); e.Message.Text != "Es regnet." || e.Message.Failed {
		t.Errorf("done %+v", e.Message)
	}
	b.Handle(Request{Op: "send", Person: "anna", Chat: s.Chat, Text: "Und morgen?"})
	b.next(t, "done")
	if threads[1] != "r1" || tasks[1] != "Und morgen?" {
		t.Errorf("the thread does not go on: %q, %q", threads[1], tasks[1])
	}

	// A restart keeps it, the list and the thread.
	again := New()
	again.Emit = b.Emit
	again.Handle(Request{Op: "open", Person: "anna", Client: "c", Chat: s.Chat})
	if e := b.next(t, "opened"); len(e.History) != 4 || e.Client != "c" {
		t.Errorf("after the restart %+v", e)
	}
	if again.chats[s.Chat].Thread != "r1" {
		t.Error("the thread is lost")
	}
}

func TestOthersSeeNothing(t *testing.T) {
	b := newBench(t, func(string, agent.Options) string { return "Ja." })
	b.Handle(Request{Op: "send", Person: "anna", Text: "Geheim"})
	id := b.next(t, "done").Chat
	for _, op := range []string{"open", "send", "rename", "delete", "stop"} {
		b.Handle(Request{Op: op, Person: "ben", Chat: id, Text: "x"})
		if e := <-b.events; e.Event != "error" || e.Person != "ben" {
			t.Errorf("%s: %+v", op, e)
		}
	}
	b.Handle(Request{Op: "list", Person: "ben"})
	if e := b.next(t, "list"); len(e.Chats) != 0 {
		t.Errorf("ben sees %+v", e.Chats)
	}
	b.Handle(Request{Op: "send", Text: "niemand"})
	select {
	case e := <-b.events:
		t.Errorf("without a person: %+v", e)
	default:
	}
	if len(b.chats[id].Messages) != 2 {
		t.Error("the conversation was changed")
	}
}

func TestStop(t *testing.T) {
	var second string
	b := newBench(t, func(task string, o agent.Options) string {
		if strings.Contains(task, "Zweite") {
			second = task
			return "Gut."
		}
		o.OnText("Der Anfang")
		<-o.Ctx.Done()
		return "Error from the backend: context canceled"
	})
	b.Handle(Request{Op: "send", Person: "anna", Text: "Erzähl"})
	id := b.next(t, "delta").Chat
	b.Handle(Request{Op: "send", Person: "anna", Chat: id, Text: "Noch was"})
	if e := <-b.events; e.Event != "error" {
		t.Errorf("a second message at once: %+v", e)
	}
	b.Handle(Request{Op: "open", Person: "anna", Chat: id})
	if e := b.next(t, "opened"); !e.Running || e.Draft != "Der Anfang" {
		t.Errorf("opened while it writes: %+v", e)
	}
	b.Handle(Request{Op: "stop", Person: "anna", Chat: id})
	if m := b.next(t, "done").Message; !m.Stopped || m.Failed || m.Text != "Der Anfang" {
		t.Errorf("stopped %+v", m)
	}
	// The thread is gone with the stop: the next answer gets the messages so far.
	b.Handle(Request{Op: "send", Person: "anna", Chat: id, Text: "Zweite Frage"})
	b.next(t, "done")
	if !strings.Contains(second, "Erzähl") || !strings.Contains(second, "Der Anfang") || !strings.HasSuffix(second, "Zweite Frage") {
		t.Errorf("the next task: %q", second)
	}
}

func TestLostThread(t *testing.T) {
	toolFirst := false
	var tasks []string
	b := newBench(t, func(task string, o agent.Options) string {
		tasks = append(tasks, task)
		if *o.Thread == "old" {
			*o.Thread = ""
			if toolFirst {
				o.OnTool("send_email")
			}
			return "Error from the backend: HTTP 400: Previous response with id 'old' not found."
		}
		*o.Thread = "old"
		return "Ja."
	})
	b.Handle(Request{Op: "send", Person: "anna", Text: "Eins"})
	id := b.next(t, "done").Chat
	b.Handle(Request{Op: "send", Person: "anna", Chat: id, Text: "Zwei"})
	if m := b.next(t, "done").Message; m.Failed || len(tasks) != 3 || !strings.Contains(tasks[2], "Eins") {
		t.Errorf("%+v, tasks %q", m, tasks)
	}
	toolFirst = true // something was done already: never twice
	b.Handle(Request{Op: "send", Person: "anna", Chat: id, Text: "Drei"})
	if m := b.next(t, "done").Message; !m.Failed || len(tasks) != 4 {
		t.Errorf("after a tool: %+v, %d tasks", m, len(tasks))
	}
}

func TestMemory(t *testing.T) {
	b := newBench(t, func(string, agent.Options) string { return "Gern." })
	b.Handle(Request{Op: "send", Person: "anna", Text: "Merk dir das"})
	id := b.next(t, "done").Chat
	b.sweep(time.Now())
	time.Sleep(20 * time.Millisecond)
	count := func() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.kept) }
	if count() != 0 {
		t.Error("remembered while it still goes on")
	}
	wait := func(n int) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); count() < n && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		}
		if count() != n {
			t.Fatalf("the memory has %d, want %d", count(), n)
		}
	}
	later := time.Now().Add(b.Quiet + time.Minute)
	b.sweep(later)
	b.sweep(later)
	wait(1)
	if !strings.HasPrefix(b.kept[0], "anna/web: Du (im Browser): Merk dir das\n") {
		t.Errorf("remembered %q", b.kept[0])
	}
	b.Handle(Request{Op: "send", Person: "anna", Chat: id, Text: "Noch etwas"})
	b.next(t, "done")
	b.Handle(Request{Op: "delete", Person: "anna", Chat: id})
	b.next(t, "deleted")
	wait(2)
	if strings.Contains(b.kept[1], "Merk dir das") {
		t.Errorf("remembered twice: %q", b.kept[1])
	}
	if store.Exists(fileOf(id)) {
		t.Error("the file is still there")
	}
}

func TestUpload(t *testing.T) {
	var got *agent.File
	b := newBench(t, func(_ string, o agent.Options) string { got = o.File; return "Gesehen." })
	data := base64.StdEncoding.EncodeToString([]byte("a;b"))
	b.Handle(Request{Op: "send", Person: "anna", File: &Upload{Name: `..\..\x.csv`, MIME: "text/csv", Data: data,
		Thumb: "https://elsewhere.example/x"}})
	m := b.next(t, "started").Message
	b.next(t, "done")
	if got == nil || got.Name != "x.csv" || string(got.Data) != "a;b" || m.File != "x.csv" || m.Thumb != "" {
		t.Errorf("file %+v, message %+v", got, m)
	}
	for name, u := range map[string]*Upload{
		"kind":   {Name: "x.exe", MIME: "application/octet-stream", Data: data},
		"broken": {Name: "x.csv", MIME: "text/csv", Data: "%%"},
		"large":  {Name: "x.csv", MIME: "text/csv", Data: base64.StdEncoding.EncodeToString(make([]byte, maxFile+1))},
	} {
		b.Handle(Request{Op: "send", Person: "anna", File: u})
		if e := <-b.events; e.Event != "error" {
			t.Errorf("%s: %+v", name, e)
		}
	}
}
