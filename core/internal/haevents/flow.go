package haevents

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"echo-assistant/internal/prompts"
	"echo-assistant/internal/textutil"
)

// A flow (n8n, services/n8n-nodes) gives the assistant a task and goes on with its answer:
//
//	<slug>_task        {id, instruction, data?, person?}  data: material for the task, any JSON
//	<slug>_task_result {id, ok, text}                     the answer, or why there is none
//
// Both sides meet in Home Assistant: neither has to reach the other, and nobody else can answer
// than who may fire events there. One task at a time, a few wait.

const (
	flowWaiting = 5         // tasks at once, the running one included
	flowText    = 24 * 1024 // HA drops events over 32 KB from its history
)

type flows struct {
	mu      sync.Mutex
	open    int
	started []time.Time // the last hour's
	turn    sync.Mutex  // one agent run at a time (the Echo Gen 1's memory)
}

// enter counts a task in; the text says why it is refused.
func (f *flows) enter(now time.Time) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	recent := f.started[:0]
	for _, t := range f.started {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	f.started = recent
	if limit := prompts.Int("FLOW_TASKS_PER_HOUR", 30); len(f.started) >= limit {
		return fmt.Sprintf("Fehler: mehr als %d Aufträge in einer Stunde, vielleicht eine Schleife.", limit)
	}
	if f.open >= flowWaiting {
		return "Fehler: Es warten schon zu viele Aufträge."
	}
	f.open++
	f.started = append(f.started, now)
	return ""
}

func (f *flows) leave() {
	f.mu.Lock()
	f.open--
	f.mu.Unlock()
}

// flowTask: the instruction, and the data marked as such.
func flowTask(instruction string, data json.RawMessage) string {
	task := "Instruction: " + instruction
	if len(data) == 0 || string(data) == "null" {
		return task
	}
	text := string(data)
	var plain string
	if json.Unmarshal(data, &plain) == nil {
		text = plain
	}
	// the mark cannot be closed from inside
	text = strings.ReplaceAll(text, "<<<", "< < <")
	return task + "\n<<<DATA\n" + textutil.Prefix(text, flowText) + "\n<<<END OF DATA"
}

func (e *Events) answer(id, instruction, person string, data json.RawMessage) {
	send := func(ok bool, text string) {
		log.Printf("[HA events] flow task %.40s: ok %v, %d characters", id, ok, len(text))
		result := map[string]any{"id": id, "ok": ok, "text": textutil.Prefix(text, flowText)}
		if err := e.Fire(prompts.Slug()+"_task_result", result); err != nil {
			log.Printf("[HA events] the result was not sent: %v", err)
		}
	}
	refused := ""
	who := ""
	if person != "" {
		if who = e.ByName(person); who == "" {
			refused = "Fehler: Die Person " + person + " ist nicht bekannt."
		}
	}
	if strings.TrimSpace(instruction) == "" {
		refused = "Fehler: Der Auftrag ist leer."
	}
	if refused == "" {
		refused = e.flows.enter(time.Now())
	}
	if refused != "" {
		go send(false, refused) // the event loop goes on reading
		return
	}
	go func() {
		defer e.flows.leave()
		e.flows.turn.Lock()
		text := e.Answer(flowTask(instruction, data), who)
		e.flows.turn.Unlock()
		send(!strings.HasPrefix(text, "Error") && !strings.HasPrefix(text, "Fehler:"), text)
	}()
}
