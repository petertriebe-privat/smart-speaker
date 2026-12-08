package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func useSpeechServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	previousBase, previousKey := base, APIKey
	SetBase(server.URL)
	APIKey = "test-key-not-a-secret"
	t.Cleanup(func() { SetBase(previousBase); APIKey = previousKey })
}

func TestSpeechPCM(t *testing.T) {
	const phrase = "Der Timer endet um 17:45 Uhr. Grüße an Ute."
	for _, tc := range []struct {
		name, status string
		chunks       []string
		ok           bool
	}{
		{"complete", "completed", []string{"AQI=", "AwQ="}, true},
		{"partial", "incomplete", []string{"AQI="}, false},
		{"bad base64", "completed", []string{"bad base64"}, false},
		{"odd PCM size", "completed", []string{"AQ=="}, false},
		{"empty", "completed", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useSpeechServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/realtime" || r.URL.Query().Get("model") != "gpt-realtime-2.1-mini" ||
					r.Header.Get("Authorization") != "Bearer test-key-not-a-secret" {
					t.Error("wrong speech endpoint, model or authorization")
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.CloseNow()
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				defer cancel()
				var msg json.RawMessage
				if err := wsjson.Read(ctx, ws, &msg); err != nil {
					t.Error(err)
					return
				}
				if !strings.Contains(string(msg), `"type":"session.update"`) || !strings.Contains(string(msg), `"rate":24000`) {
					t.Errorf("unexpected setup: %s", msg)
				}
				if err := wsjson.Write(ctx, ws, map[string]string{"type": "session.updated"}); err != nil {
					t.Error(err)
					return
				}
				if err := wsjson.Read(ctx, ws, &msg); err != nil {
					t.Error(err)
					return
				}
				if !strings.Contains(string(msg), `"conversation":"none"`) || !strings.Contains(string(msg), phrase) ||
					strings.Contains(string(msg), `"tools"`) {
					t.Errorf("unexpected request: %s", msg)
				}
				for _, chunk := range tc.chunks {
					if wsjson.Write(ctx, ws, map[string]string{"type": "response.output_audio.delta", "delta": chunk}) != nil {
						return
					}
				}
				_ = wsjson.Write(ctx, ws, map[string]any{"type": "response.done", "response": map[string]string{"status": tc.status}})
			})
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			got, err := Speech(ctx, phrase, "pcm")
			if tc.ok {
				if err != nil || !bytes.Equal(got, []byte{1, 2, 3, 4}) {
					t.Fatalf("Speech = %v, %v", got, err)
				}
			} else if err == nil || got != nil {
				t.Fatalf("expected error and no partial PCM, got %v, %v", got, err)
			}
		})
	}
}

func TestSpeechOpus(t *testing.T) {
	pcm := []byte{1, 2, 3, 4}
	ogg := make([]byte, 47)
	copy(ogg, "OggS")
	ogg[26], ogg[27] = 1, 19
	copy(ogg[28:], "OpusHead")

	for _, tc := range []struct {
		name, status string
		audio        []byte
		ok           bool
	}{
		{"Ogg Opus", "stop", ogg, true},
		{"wrong container", "stop", pcm, false},
		{"truncated", "length", ogg, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useSpeechServer(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Model string
					Audio struct{ Format string }
					Store *bool
				}
				if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" ||
					r.Header.Get("Authorization") != "Bearer test-key-not-a-secret" ||
					json.NewDecoder(r.Body).Decode(&body) != nil ||
					body.Model != "gpt-audio-1.5" || body.Audio.Format != "opus" || body.Store == nil || *body.Store {
					t.Error("unexpected voice-note request")
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
					"finish_reason": tc.status,
					"message":       map[string]any{"audio": map[string]any{"data": base64.StdEncoding.EncodeToString(tc.audio)}},
				}}})
			})
			got, err := Speech(context.Background(), "Hallo!", "opus")
			if tc.ok {
				if err != nil || !bytes.Equal(got, ogg) {
					t.Fatalf("Speech = %v, %v", got, err)
				}
			} else if err == nil || got != nil {
				t.Fatalf("expected error and no voice note, got %v, %v", got, err)
			}
		})
	}
}
