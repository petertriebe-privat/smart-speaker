package main

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"echo-assistant/internal/homeassistant"
)

func TestRaiseVolume(t *testing.T) {
	for _, c := range []struct {
		name, state string
		getStatus   int
		setStatus   int
		want        float64 // the volume set, 0 = none
		raised, err bool
	}{
		{"nearly zero", `{"state":"idle","attributes":{"volume_level":0.01}}`, 200, 200, 0.6, true, false},
		{"zero", `{"state":"idle","attributes":{"volume_level":0}}`, 200, 200, 0.6, true, false},
		{"quiet by choice", `{"state":"idle","attributes":{"volume_level":0.1}}`, 200, 200, 0, false, false},
		{"loud", `{"state":"idle","attributes":{"volume_level":0.8}}`, 200, 200, 0, false, false},
		{"unavailable", `{"state":"unavailable","attributes":{}}`, 200, 200, 0, false, false},
		{"no such entity", `{"message":"Entity not found."}`, 404, 200, 0, false, true},
		{"refused", `{"state":"idle","attributes":{"volume_level":0.01}}`, 200, 500, 0.6, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			set := 0.0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/states/media_player.speaker":
					w.WriteHeader(c.getStatus)
					io.WriteString(w, c.state)
				case "POST /api/services/media_player/volume_set":
					var data struct {
						Entity string  `json:"entity_id"`
						Level  float64 `json:"volume_level"`
					}
					json.NewDecoder(r.Body).Decode(&data)
					if data.Entity != "media_player.speaker" {
						t.Errorf("set on %q", data.Entity)
					}
					set = data.Level
					w.WriteHeader(c.setStatus)
					io.WriteString(w, "[]")
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
			}))
			defer server.Close()
			_, raised, errText := raiseVolume(homeassistant.New(server.URL, "token"), "media_player.speaker", 60)
			if set != c.want || raised != c.raised || (errText != "") != c.err {
				t.Fatalf("set %v, raised %v, error %q; want %v, %v, error %v", set, raised, errText, c.want, c.raised, c.err)
			}
		})
	}
}

func TestReadyAmp(t *testing.T) {
	for volume, want := range map[int]float64{10: 0.15, 40: 0.15, 80: 0.0375, 100: 0.024} {
		if got := readyAmp(volume); math.Abs(got-want) > 1e-9 {
			t.Errorf("readyAmp(%d) = %v, want %v", volume, got, want)
		}
	}
}
