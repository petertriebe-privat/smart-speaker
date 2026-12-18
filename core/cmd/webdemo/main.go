// Command webdemo: a stand-in for the assistant behind webgate, for trying out and testing the page
// (devices/web/tests): the real webchat with a played model, a played voice, no keys and no costs.
//
//	webdemo <gateway's -core address> <state directory>
//
// The sign-in code goes to code.txt in the state directory.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"echo-assistant/internal/agent"
	"echo-assistant/internal/approval"
	"echo-assistant/internal/store"
	"echo-assistant/internal/webchat"
)

func dial(head string) net.Conn {
	c, err := net.Dial("tcp", os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	fmt.Fprintln(c, head)
	return c
}

// rich: every kind of Markdown, and what must not work.
const rich = "# Überblick\n\nDas ist **fett**, *kursiv* und `code`. Ein [Link](https://example.com/a?b=1&c=2) und [böse](javascript:alert(1)).\n\n" +
	"- eins\n- zwei\n  - innen\n\n1. erstens\n2. zweitens\n\n| Tag | Wetter | Grad |\n|---|---|---:|\n| Mo | Sonne | 12 |\n| Di | Regen | 8 |\n\n" +
	"```go\nfunc main() {\n\tfmt.Println(\"<b>hallo</b>\")\n}\n```\n\n> Ein Zitat\n\n<img src=x onerror=\"window.hacked=1\"> <script>window.hacked=2</script> ![p](https://example.com/leak.png?secret)\n"

func main() {
	if len(os.Args) != 3 {
		log.Fatal("webdemo <gateway's -core address> <state directory>")
	}
	store.Dir = os.Args[2]
	keys := dial("keys")
	var mu sync.Mutex
	say := func(kind string, v any) {
		data, _ := json.Marshal(v)
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(keys, "%s %s\n", kind, data)
	}
	approvals := &approval.Service{Emit: func(q approval.Question) { say("ask", q) }, Open: func(string) bool { return true }}
	s := webchat.New()
	s.Ask = func(task string, o agent.Options) string {
		text := rich
		if i := strings.LastIndex(task, "\n"); i >= 0 {
			task = task[i:]
		}
		switch {
		case o.File != nil:
			text = fmt.Sprintf("Datei %s, %d Bytes.", o.File.Name, len(o.File.Data))
		case strings.Contains(task, "lange"):
			text = strings.Repeat("Noch ein Satz der langen Antwort. ", 300)
		case strings.Contains(task, "Fehler"):
			return "Error from the backend: HTTP 500"
		case strings.Contains(task, "Haustür"):
			o.OnTool("HassTurnOff")
			text = "Die Haustür ist offen."
			if no := approvals.Ask("HassTurnOff", map[string]any{"name": "Haustür <b>", "domain": []any{"lock"}}, "anna", o.Ctx.Done()); no != "" {
				text = "Gut, dann nicht."
			}
		case strings.Contains(task, "Kalender"):
			o.OnText("Ich schaue nach.")
			time.Sleep(300 * time.Millisecond)
			o.OnTool("list_events")
			time.Sleep(900 * time.Millisecond)
			text = "Heute steht **nichts** an."
		}
		for _, w := range strings.SplitAfter(text, " ") {
			select {
			case <-o.Ctx.Done():
				return "Error: cancelled"
			case <-time.After(8 * time.Millisecond):
			}
			o.OnText(w)
		}
		*o.Thread = "r1"
		return text
	}
	s.Emit = func(e webchat.Event) { say("chat", e) }
	s.Remember = func(string, time.Time, string, string) {}
	go s.Run(context.Background())
	say("hello", map[string]string{"person": "anna", "name": "Anna", "assistant": "Jarvis"})

	pace, chosen := "medium", "gpt-live"
	profiles := func() {
		say("profiles", map[string]any{"chosen": chosen, "pace": pace, "list": []map[string]string{
			{"id": "gpt-live", "name": "Cedar", "engine": "GPT Live", "voice": "cedar"},
			{"id": "duplex", "name": "<b>Butler</b>", "engine": "Gemini Duplex", "voice": "de-de-concierge-7"},
			{"id": "duplex-2", "name": "Concierge", "engine": "Gemini Duplex", "voice": "de-de-concierge-5"},
			{"id": "live1", "name": "Butler", "engine": "Gemini Live", "voice": "de-de-concierge-7"},
			{"id": "live1-2", "name": "Concierge", "engine": "Gemini Live", "voice": "de-de-concierge-5"}}})
	}
	profiles()

	var heard atomic.Int64
	go func() {
		buf := make([]byte, 640)
		mic := dial("mic")
		for {
			if _, err := io.ReadFull(mic, buf); err != nil {
				return
			}
			for i := 0; i < 640; i += 2 {
				if v := int16(buf[i]) | int16(buf[i+1])<<8; v > 800 || v < -800 {
					heard.Add(1)
				}
			}
		}
	}()
	sc := bufio.NewScanner(keys)
	sc.Buffer(nil, 13<<20)
	for sc.Scan() {
		line := sc.Text()
		kind, rest, _ := strings.Cut(line, " ")
		if len(line) < 200 {
			log.Print("<- ", line)
		}
		switch kind {
		case "chat":
			if r, err := webchat.Parse(rest); err == nil {
				s.Handle(r)
				if r.Op == "list" {
					approvals.Repeat(r.Person)
				}
			}
		case "profile":
			chosen = rest
			profiles()
		case "pace":
			pace = rest
			profiles()
		case "approve":
			var a struct {
				Person, ID string
				Yes        bool
			}
			json.Unmarshal([]byte(rest), &a)
			approvals.Answer(a.ID, a.Person, a.Yes)
		case "code":
			var q struct{ ID, Code, Device string }
			json.Unmarshal([]byte(rest), &q)
			os.WriteFile(filepath.Join(store.Dir, "code.txt"), []byte(q.Code), 0o600)
			say("code", map[string]string{"id": q.ID})
		case "free":
			mu.Lock()
			fmt.Fprintln(keys, "mic 1")
			mu.Unlock()
			go func() { // after two seconds it answers: a second of a tone, and a card
				time.Sleep(2 * time.Second)
				log.Printf("loud samples heard: %d", heard.Load())
				say("show", map[string]any{"kind": "text", "title": "Einkauf", "text": "Milch\nBrot"})
				p := dial("play 24000 1 voice")
				tone := make([]byte, 48000)
				for i := 0; i < 24000; i++ {
					v := int16(9000 * math.Sin(float64(i)*2*math.Pi*440/24000))
					tone[2*i], tone[2*i+1] = byte(v), byte(v>>8)
				}
				p.Write(tone)
				time.Sleep(time.Second)
				p.Close()
			}()
		case "tap", "end":
			mu.Lock()
			fmt.Fprintln(keys, "mic 0")
			mu.Unlock()
		}
	}
}
