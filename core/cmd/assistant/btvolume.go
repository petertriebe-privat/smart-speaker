package main

import (
	"encoding/json"
	"log"
	"math"
	"net/http"
	"time"

	"echo-assistant/internal/audio"
	"echo-assistant/internal/homeassistant"
)

// The Bluetooth speaker's own volume (Echo Dot 2, dotbt.go): it comes on top of the assistant's,
// and an Alexa Echo drops the link when it is set over Bluetooth (AVRCP). At 1 % the assistant
// was hardly audible at its own full volume (15.12.2026). Home Assistant knows and sets it, when
// device.json names the speaker's media player (bt_speaker_entity).

const (
	btVolumeEvery = 5 * time.Minute
	// btVolumeFloor: below this share the speaker counts as turned down by mistake. Anything above
	// is somebody's choice and stays.
	btVolumeFloor = 0.10
)

// watchBTVolume raises the Bluetooth speaker's volume when it is nearly zero while the assistant
// plays through it.
func (d *device) watchBTVolume(ha *homeassistant.HA) {
	entity, level := d.cfg.Settings.BTSpeakerEntity, d.cfg.Settings.BTSpeakerVolume
	last := ""
	for wait := 30 * time.Second; ; wait = btVolumeEvery {
		time.Sleep(wait)
		if !audio.DotBluetoothPlays() {
			continue
		}
		from, raised, errText := raiseVolume(ha, entity, level)
		if errText != last && errText != "" { // once, not every five minutes
			log.Printf("[Bluetooth] the speaker's volume: %s", errText)
		}
		last = errText
		if raised {
			log.Printf("[Bluetooth] the speaker's own volume was %.0f %%, raised to %d %%", from*100, level)
		}
	}
}

// raiseVolume sets the media player to level (percent) when its volume is under btVolumeFloor;
// from is the volume it had. A player without a volume (unavailable) is left alone.
func raiseVolume(ha *homeassistant.HA, entity string, level int) (from float64, raised bool, errText string) {
	status, body, err := ha.Rest(http.MethodGet, "/api/states/"+entity, nil)
	if err != nil || status != http.StatusOK {
		return 0, false, homeassistant.Failure(status, body, err)
	}
	var state struct {
		Attributes struct {
			Volume *float64 `json:"volume_level"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal(body, &state); err != nil {
		return 0, false, err.Error()
	}
	volume := state.Attributes.Volume
	if volume == nil || *volume >= btVolumeFloor {
		return 0, false, ""
	}
	target := math.Min(float64(level), 100) / 100
	if target <= *volume {
		return *volume, false, ""
	}
	status, body, err = ha.Rest(http.MethodPost, "/api/services/media_player/volume_set",
		map[string]any{"entity_id": entity, "volume_level": target})
	if err != nil || status != http.StatusOK {
		return *volume, false, homeassistant.Failure(status, body, err)
	}
	return *volume, true, ""
}
