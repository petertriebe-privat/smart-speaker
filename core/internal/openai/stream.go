package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
)

// streamLine: the longest event line taken; the last event carries the whole response.
const streamLine = 16 << 20

// StreamResponse runs one request of the Responses API and hands the answer's text to onText as
// the model writes it, and calls onSearch when a web search starts. It returns the finished response as Post would.
func StreamResponse(ctx context.Context, body map[string]any, onText func(delta string), onSearch func()) (json.RawMessage, error) {
	body = maps.Clone(body)
	body["stream"] = true
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/v1/responses", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, errorMessage(data))
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), streamLine)
	for sc.Scan() {
		line, ok := bytes.CutPrefix(sc.Bytes(), []byte("data:"))
		if !ok {
			continue // "event: …" repeats the type inside data; empty lines part the events
		}
		var e struct {
			Type     string          `json:"type"`
			Delta    string          `json:"delta"`
			Message  string          `json:"message"`
			Response json.RawMessage `json:"response"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch e.Type {
		case "response.output_text.delta":
			onText(e.Delta)
		case "response.web_search_call.in_progress":
			onSearch()
		case "response.completed", "response.incomplete":
			return e.Response, nil
		case "response.failed":
			return nil, errors.New(errorMessage(e.Response))
		case "error":
			return nil, errors.New(e.Message)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("the answer broke off")
}
