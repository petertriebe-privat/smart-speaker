package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"echo-assistant/internal/openai"
	"echo-assistant/internal/prompts"
	"echo-assistant/internal/tools"
)

// A model that calls a tool in every round until tools are switched off: after AGENT_MAX_ROUNDS
// rounds the agent asks once more without tools, returns that answer and keeps the thread.
func TestStepLimitEndsWithAnswer(t *testing.T) {
	var requests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&requests, 1)
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		out := []any{map[string]any{"type": "function_call", "name": "create_entry", "arguments": "{}",
			"call_id": fmt.Sprint("call", n)}}
		if body["tool_choice"] == "none" {
			out = []any{map[string]any{"type": "message", "content": []any{map[string]any{"text": "20 angelegt, 1 offen"}}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"id": fmt.Sprint("resp", n), "output": out})
	}))
	defer server.Close()
	openai.SetBase(server.URL)
	defer openai.SetBase("https://api.openai.com")

	calls := 0
	registry := &tools.Registry{}
	registry.Add(tools.Tool{Name: "create_entry", Description: "test", Parameters: `{"type":"object","properties":{}}`,
		Run: func(map[string]any, tools.Context) string { calls++; return "Created" }})
	a := &Agent{Registry: registry}
	thread := ""
	answer := a.Run("viele Termine", Options{Thread: &thread})

	limit := prompts.Int("AGENT_MAX_ROUNDS", 20)
	if answer != "20 angelegt, 1 offen" {
		t.Errorf("answer %q", answer)
	}
	if calls != limit || int(requests) != limit+1 {
		t.Errorf("%d tool calls in %d requests, want %d in %d", calls, requests, limit, limit+1)
	}
	if thread != fmt.Sprint("resp", limit+1) {
		t.Errorf("thread %q", thread)
	}
}

// The browser's chat: the text comes as it is written, every tool is told, and after a stop no
// further tool runs.
func TestStreamedAndStopped(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		reply := `{"type":"response.output_text.delta","delta":"Fertig."}` + "\n\n" +
			`data: {"type":"response.completed","response":{"id":"r2","output":[{"type":"message","content":[{"text":"Fertig."}]}]}}`
		if body["previous_response_id"] == nil {
			call := `{"type":"function_call","name":"%s","arguments":"{}","call_id":"%s"}`
			reply = `{"type":"response.completed","response":{"id":"r1","output":[` +
				fmt.Sprintf(call, "look", "1") + "," + fmt.Sprintf(call, "send", "2") + `]}}`
		}
		fmt.Fprintf(w, "data: %s\n\n", reply)
	}))
	defer server.Close()
	openai.SetBase(server.URL)
	defer openai.SetBase("https://api.openai.com")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := false
	var ran, told []string
	registry := &tools.Registry{}
	for _, name := range []string{"look", "send"} {
		registry.Add(tools.Tool{Name: name, Description: "test", Parameters: `{"type":"object","properties":{}}`,
			Run: func(map[string]any, tools.Context) string {
				ran = append(ran, name)
				if stop {
					cancel()
				}
				return "ok"
			}})
	}
	a, text, thread := &Agent{Registry: registry}, "", ""
	o := Options{Thread: &thread, Ctx: ctx, OnText: func(s string) { text += s }, OnTool: func(n string) { told = append(told, n) }}
	if got := a.Run("los", o); got != "Fertig." || text != "Fertig." || thread != "r2" {
		t.Errorf("answer %q, streamed %q, thread %q", got, text, thread)
	}
	if fmt.Sprint(ran, told) != "[look send] [look send]" {
		t.Errorf("ran %v, told %v", ran, told)
	}
	stop, ran, thread = true, nil, ""
	if a.Run("los", o); fmt.Sprint(ran) != "[look]" {
		t.Errorf("after the stop %v ran", ran)
	}
}

// The model looks for a tool first (tool_search): its item has the arguments as an object, not as
// a text. The found tool runs in the same round and its result goes back in the second.
func TestToolSearch(t *testing.T) {
	var second map[string]any
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			fmt.Fprint(w, `{"id":"resp1","output":[
				{"type":"reasoning","summary":[]},
				{"type":"tool_search_call","execution":"server","call_id":null,"status":"completed","arguments":{"paths":["ha_logs"]}},
				{"type":"tool_search_output","execution":"server","call_id":null,"status":"completed","tools":[{"type":"namespace","name":"ha_logs","tools":[]}]},
				{"type":"function_call","name":"get_logs","namespace":"ha_logs","arguments":"{\"level\":\"error\"}","call_id":"call1"}]}`)
			return
		}
		json.NewDecoder(r.Body).Decode(&second)
		fmt.Fprint(w, `{"id":"resp2","output":[{"type":"message","content":[{"text":"Keine Fehler"}]}]}`)
	}))
	defer server.Close()
	openai.SetBase(server.URL)
	defer openai.SetBase("https://api.openai.com")

	level := ""
	registry := &tools.Registry{}
	registry.Add(tools.Tool{Name: "get_logs", Description: "test", Parameters: `{"type":"object","properties":{"level":{"type":"string"}}}`,
		Run: func(args map[string]any, _ tools.Context) string { level, _ = args["level"].(string); return "none" }})
	if answer := (&Agent{Registry: registry}).Run("Fehler im Protokoll?", Options{}); answer != "Keine Fehler" {
		t.Errorf("answer %q", answer)
	}
	if level != "error" {
		t.Errorf("the tool got level %q", level)
	}
	if second["previous_response_id"] != "resp1" {
		t.Errorf("second request after %v", second["previous_response_id"])
	}
	input, _ := second["input"].([]any)
	if len(input) != 1 {
		t.Fatalf("second input %v", second["input"])
	}
	if out, _ := input[0].(map[string]any); out["call_id"] != "call1" || out["output"] != "none" {
		t.Errorf("second input %v", input[0])
	}
}
