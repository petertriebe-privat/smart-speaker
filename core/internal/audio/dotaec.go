package audio

import (
	"fmt"
	"log"
	"os"
	"sync/atomic"

	"echo-assistant/internal/aec"
)

// The Echo Dot 2's echo cancellation (package aec). The reference is the mix of the playback loop,
// not the codecs' loopback channel: while the Bluetooth speaker plays, the DAC and with it the
// loopback are silent. The canceller finds the delay by itself, Bluetooth's too.

const (
	dotRefRing  = 1 << 14 // 1 s at 16 kHz
	dotRefTaps  = 45
	dotRefAhead = 2 * dotInPeriod
	// the playback loop ran further ahead of the capture than its buffers explain
	dotRefLost   = 9 * dotInPeriod
	dotRecordMax = 120 // seconds
)

type dotEcho struct {
	on      atomic.Bool
	ref     [dotRefRing]float32
	written atomic.Uint64 // samples in ref so far
	filter  refFilter

	// the capture loop's
	c       *aec.Canceller
	pos     uint64 // the next reference sample
	synced  bool
	viaBT   bool
	xruns   int
	mic     []float32
	playing []float32
	out     []float32

	ready     atomic.Bool
	delayMs   atomic.Int32 // -1 = not found yet
	reduction atomic.Int32 // dB
	record    atomic.Pointer[dotRecording]
}

type dotRecording struct {
	path         string
	left         int
	mic, ref, to []float32
}

// refFilter: 48 kHz to 16 kHz behind a low-pass (windowed sinc, 7 kHz).
type refFilter struct {
	taps []float32
	past [dotRefTaps - 1 + dotPeriod]float32
}

// put: one period of the mix (48 kHz stereo). Bluetooth speakers sum both channels, the DAC
// plays the right one ("Right Channel Only"); the voice is the same on both.
func (e *dotEcho) put(mix []int32, viaBT bool) {
	f := &e.filter
	if f.taps == nil {
		f.taps = lowPass(dotRefTaps, 7000.0/dotOutRate)
	}
	const keep = dotRefTaps - 1
	copy(f.past[:keep], f.past[dotPeriod:])
	for i := range dotPeriod {
		l, r := float32(clip16(mix[2*i])), float32(clip16(mix[2*i+1]))
		if viaBT {
			r = (l + r) / 2
		}
		f.past[keep+i] = r / 32768
	}
	n := e.written.Load()
	for i := range dotPeriod / 3 {
		var v float32
		for k, t := range f.taps {
			v += t * f.past[3*i+k]
		}
		e.ref[(n+uint64(i))%dotRefRing] = v
	}
	e.written.Store(n + dotPeriod/3)
}

// clean: e.mic holds a period of the microphone; returns it without the echo. xruns: the
// capture's overruns so far (samples were lost: the two no longer fit).
func (e *dotEcho) clean(viaBT bool, xruns int) []float32 {
	if e.c == nil {
		e.c = aec.New(aec.Full)
	}
	n := e.written.Load()
	if e.synced && (n < e.pos+dotInPeriod || n > e.pos+dotRefLost || viaBT != e.viaBT || xruns != e.xruns) {
		e.synced = false
		e.c.Reset()
		log.Print("[Echo] playback and microphone out of step: searching the delay again")
	}
	if !e.synced {
		clear(e.playing)
		if n >= dotRefAhead+dotInPeriod {
			e.synced, e.viaBT, e.xruns, e.pos = true, viaBT, xruns, n-dotRefAhead-dotInPeriod
		}
	}
	if e.synced {
		for i := range e.playing {
			e.playing[i] = e.ref[(e.pos+uint64(i))%dotRefRing]
		}
		e.pos += dotInPeriod
	}
	e.c.Process(e.mic, e.playing, e.out)
	ms := -1
	if d := e.c.Delay(); d >= 0 {
		ms = d * 1000 / MicRate
	}
	if ready := e.c.Ready(); ready != e.ready.Load() {
		e.ready.Store(ready)
		log.Printf("[Echo] cancelled: %v (delay %d ms, %.0f dB)", ready, ms, e.c.Reduction())
	}
	e.delayMs.Store(int32(ms))
	e.reduction.Store(int32(e.c.Reduction()))
	e.keep()
	return e.out
}

// stop: switched off; what it knew is outdated when it is switched on again.
func (e *dotEcho) stop() {
	if e.c != nil {
		e.c, e.synced = nil, false
		e.ready.Store(false)
		e.delayMs.Store(-1)
		e.reduction.Store(0)
	}
}

func (e *dotEcho) keep() {
	r := e.record.Load()
	if r == nil {
		return
	}
	r.mic, r.ref, r.to = append(r.mic, e.mic...), append(r.ref, e.playing...), append(r.to, e.out...)
	if r.left -= dotInPeriod; r.left > 0 {
		return
	}
	e.record.Store(nil)
	go func() {
		if err := os.WriteFile(r.path, aec.WAV(r.mic, r.ref, r.to), 0o600); err != nil {
			log.Printf("[Echo] recording: %v", err)
			return
		}
		log.Printf("[Echo] recorded to %s", r.path)
	}()
}

// SetDotEchoCancel switches the echo cancellation (it runs from the next period on).
func SetDotEchoCancel(on bool) {
	if dot != nil {
		dot.echo.on.Store(on)
	}
}

// DotEchoCancelled: the Dot hears the user while it plays; the echo gate may stay open.
func DotEchoCancelled() bool {
	return dot != nil && dot.echo.on.Load() && dot.echo.ready.Load()
}

// DotEchoStatus: for ctl status.
func DotEchoStatus() string {
	switch {
	case dot == nil || !dot.echo.on.Load():
		return "off"
	case dot.echo.delayMs.Load() < 0:
		return "searching"
	}
	state := "learning"
	if dot.echo.ready.Load() {
		state = "ready"
	}
	return fmt.Sprintf("%s,%dms,%ddB", state, dot.echo.delayMs.Load(), dot.echo.reduction.Load())
}

// RecordDotEcho writes the next seconds to a wav: microphone, playback, cleaned microphone (for
// cmd/aeccheck).
func RecordDotEcho(path string, seconds int) error {
	if dot == nil || !dot.echo.on.Load() {
		return fmt.Errorf("the echo cancellation is off")
	}
	seconds = max(1, min(dotRecordMax, seconds))
	if !dot.echo.record.CompareAndSwap(nil, &dotRecording{path: path, left: seconds * MicRate}) {
		return fmt.Errorf("a recording is running")
	}
	return nil
}
