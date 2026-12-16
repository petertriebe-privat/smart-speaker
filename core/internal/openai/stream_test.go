package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestStreamResponse(t *testing.T) {
	useSpeechServer(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] != true {
			t.Error("not asked as a stream")
		}
		for _, e := range []string{
			`{"type":"response.created","response":{"id":"r1"}}`,
			`{"type":"response.web_search_call.in_progress"}`,
			`{"type":"response.output_text.delta","delta":"Guten "}`,
			`{"type":"response.output_text.delta","delta":"Abend"}`,
			`{"type":"response.completed","response":{"id":"r1","output":[]}}`,
		} {
			fmt.Fprintf(w, "event: x\ndata: %s\n\n", e)
		}
	})
	text, searches := "", 0
	body := map[string]any{"model": "m"}
	raw, err := StreamResponse(context.Background(), body, func(d string) { text += d }, func() { searches++ })
	if err != nil || text != "Guten Abend" || searches != 1 || !strings.Contains(string(raw), `"r1"`) {
		t.Fatalf("text %q, raw %s, err %v", text, raw, err)
	}
	if _, set := body["stream"]; set {
		t.Error("the caller's body was changed")
	}
}

func TestStreamResponseErrors(t *testing.T) {
	for name, c := range map[string]struct {
		status      int
		reply, want string
	}{
		"refused":    {400, `{"error":{"message":"no such response"}}`, "no such response"},
		"failed":     {200, `data: {"type":"response.failed","response":{"error":{"message":"overloaded"}}}` + "\n\n", "overloaded"},
		"broken off": {200, `data: {"type":"response.created"}` + "\n\n", "broke off"},
	} {
		t.Run(name, func(t *testing.T) {
			useSpeechServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				fmt.Fprint(w, c.reply)
			})
			_, err := StreamResponse(context.Background(), map[string]any{}, func(string) {}, func() {})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
		})
	}
}
