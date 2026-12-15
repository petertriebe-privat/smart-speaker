package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"echo-assistant/internal/board"
)

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// device.json next to settings.json overrides it; fields it does not name keep their values.
func TestDeviceFileOverrides(t *testing.T) {
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets.json")
	settings := filepath.Join(dir, "settings.json")
	write(t, secrets, `{"OPENAI_API_KEY": "k"}`)
	write(t, settings, `{"volume": 40, "primary": false}`)

	c, err := Load(secrets, settings)
	if err != nil {
		t.Fatal(err)
	}
	if c.Settings.Primary || !c.Settings.WakeWord || c.Settings.SpotifyName != "Jarvis" {
		t.Fatalf("without device.json: %+v", c.Settings)
	}

	write(t, filepath.Join(dir, DeviceFile), `{"primary": true, "wake_word": false, "spotify_name": "Jarvis 2", "room": "Kitchen"}`)
	c, err = Load(secrets, settings)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Settings
	if !s.Primary || s.WakeWord || s.SpotifyName != "Jarvis 2" || s.Room != "Kitchen" || s.Volume != 40 {
		t.Fatalf("with device.json: %+v", s)
	}

	// a takeover's role.json in the state dir wins over device.json
	write(t, settings, `{"volume": 40, "primary": false, "state_dir": `+quote(dir)+`}`)
	if err := SaveRole(dir, false, 3); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(secrets, settings); err != nil || c.Settings.Primary || c.Settings.Epoch != 3 || c.Settings.SpotifyName != "Jarvis 2" {
		t.Fatalf("with role.json: %+v %v", c.Settings, err)
	}

	// HA's name and room win over device.json; what HA leaves empty stays
	if err := SaveHA(dir, HAValues{Name: "Jarvis Bad", Room: "Bad", HAArea: "Bad"}); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(secrets, settings); err != nil || c.Settings.Name != "Jarvis Bad" || c.Settings.Room != "Bad" ||
		c.Settings.SpotifyName != "Jarvis 2" || c.Settings.Epoch != 3 {
		t.Fatalf("with ha.json: %+v %v", c.Settings, err)
	}

	write(t, filepath.Join(dir, DeviceFile), `{"primary": tru`)
	if _, err := Load(secrets, settings); err == nil {
		t.Fatal("a broken device.json must not be ignored")
	}
}

// A Fire TV APK regenerates settings.json on startup; older device and HA files
// can override that new default. Only the effective old ID should be migrated.
func TestFireTVRealtimeModelOverrides(t *testing.T) {
	previous := board.FireTV
	t.Cleanup(func() { board.FireTV = previous })

	const old = "gpt-realtime-mini"
	const newModel = "gpt-realtime-2.1-mini"
	tests := []struct {
		name   string
		base   string
		device string
		ha     *string
		fireTV bool
		want   string
	}{
		{"new install", newModel, "", nil, true, newModel},
		{"legacy generated settings", old, "", nil, true, newModel},
		{"legacy device override", newModel, old, nil, true, newModel},
		{"legacy HA override", newModel, "gpt-realtime-2.1", ptr(old), true, newModel},
		{"HA full model wins", newModel, old, ptr("gpt-realtime-2.1"), true, "gpt-realtime-2.1"},
		{"HA text mode wins", newModel, old, ptr("text"), true, "text"},
		{"HA GPT Live wins", newModel, old, ptr(""), true, ""},
		{"device full model preserved", newModel, "gpt-realtime-2.1", nil, true, "gpt-realtime-2.1"},
		{"non-Fire TV unchanged", old, "", nil, false, old},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			board.FireTV = tt.fireTV
			dir := t.TempDir()
			secrets := filepath.Join(dir, "secrets.json")
			settings := filepath.Join(dir, "settings.json")
			write(t, secrets, `{"OPENAI_API_KEY":"test"}`)
			write(t, settings, `{"state_dir":`+quote(dir)+`,"realtime_model":`+quote(tt.base)+`}`)
			if tt.device != "" {
				write(t, filepath.Join(dir, DeviceFile), `{"realtime_model":`+quote(tt.device)+`}`)
			}
			if tt.ha != nil {
				if err := SaveHA(dir, HAValues{RealtimeModel: tt.ha}); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				cfg, err := Load(secrets, settings)
				if err != nil {
					t.Fatal(err)
				}
				if got := cfg.Settings.RealtimeModel; got != tt.want {
					t.Fatalf("RealtimeModel = %q, want %q", got, tt.want)
				}
			}
			if tt.ha != nil {
				saved := LoadHA(dir).RealtimeModel
				if saved == nil || *saved != *tt.ha {
					t.Fatal("Load changed the saved Home Assistant selection")
				}
			}
		})
	}
}

func ptr(s string) *string { return &s }
