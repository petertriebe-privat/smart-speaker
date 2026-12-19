package main

import (
	"log"
	"path/filepath"
	"time"

	"echo-assistant/internal/audio"
	"echo-assistant/internal/board"
	"echo-assistant/internal/errorlog"
	"echo-assistant/internal/live"
)

// roomFile (in state_dir): what our echo cancellation has learned about this device's room.
const roomFile = "echo-room.bin"

// duplexEcho: a Duplex conversation runs at the Echo Gen 1 (or another model's: on = false).
// Duplex answers the little of its own voice that the DSP leaves in the microphone, so the echo
// gate is on for it, and with echo_cancel our own cancellation (audio/gen1aec.go) opens it again.
// The other models keep the DSP's signal and are interrupted as ever.
func (d *device) duplexEcho(on bool) {
	if board.App || board.Dot2 || d.mic == nil {
		return
	}
	d.session.SetEchoGate(on || d.cfg.Settings.EchoGate)
	if !on || !d.cfg.Settings.EchoCancel {
		d.mic.StopEchoCancel()
		return
	}
	if !captureRunning() {
		// It stays on from here: no lipc call per conversation (audioCtrl's hung after several).
		if err := setCapture(captureForever); err != nil {
			errorlog.Add("Echo cancellation: raw capture: %v", err)
			return
		}
		if !audio.WaitForRawCapture(3 * time.Second) {
			errorlog.Add("Echo cancellation: the raw capture does not run")
			return
		}
	}
	err := d.mic.StartEchoCancel(func() bool { return d.speaker.Speaking(300 * time.Millisecond) },
		filepath.Join(d.cfg.Settings.StateDir, roomFile))
	if err != nil {
		errorlog.Add("Echo cancellation: %v", err)
		return
	}
	if d.session.State() == live.Idle { // over before it began
		d.mic.StopEchoCancel()
		return
	}
	log.Print("[Echo] our own cancellation runs")
}

// echoCancelled: the microphone is free of the assistant's voice right now.
func (d *device) echoCancelled() bool {
	return audio.DotEchoCancelled() || d.mic != nil && d.mic.EchoCancelled()
}
