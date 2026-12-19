package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"echo-assistant/internal/aec"
)

// The Echo Gen 1's second echo cancellation (package aec). Its DSP takes the playback out of
// BMicsOut only in part: at MainVolume 100 the speaker drives the raw microphones into clipping,
// and what is left has the level of a voice in the room. GPT Live ignores its own words, Gemini
// Live Duplex answers them and stops in the middle of a sentence (measured 2026-12-19). What the
// DSP leaves cannot be cancelled after it (its gain moves all the time), so this starts again
// from the raw capture (ring.go): one raw microphone and the DSP's own playback reference, which
// come in step. In telephone quality, for the one slow core; only while the assistant is audible
// the cleaned signal replaces BMicsOut.

const (
	rawMics = "/dev/shm/BCaptureMics.shm"
	rawRef  = "/dev/shm/BCaptureRef.shm"
	// the microphone is held back: the filter cannot look ahead of the reference
	rawHold = 320
	// the reference is 20 dB and more below the microphones; the filter wants similar levels
	rawRefGain = 8
	rawPeriod  = 320         // 20 ms at 16 kHz
	roomEvery  = time.Hour   // between two writes of the room (the flash wears)
	rawLost    = 2 * MicRate // further behind: skip (under load the loop stood still for 0.6 s; the ring holds 6 s)
)

type rawEcho struct {
	mics, ref *Ring
	c         *aec.Canceller
	next      uint64 // the next frame in both: they count alike, 128 frames at a time
	hold      []float32
	downM     halver
	downR     halver
	last      float32
	out       []int16 // cleaned, 16 kHz, not yet delivered
	buf       []byte
}

// StartEchoCancel: the raw capture runs, audible tells when the assistant sounds. From then on
// Run delivers the cleaned microphone while audible. roomFile keeps what it learns of the room over
// a restart ("" = do not).
func (m *Mic) StartEchoCancel(audible func() bool, roomFile string) error {
	mics, err := OpenRing(rawMics)
	if err != nil {
		return err
	}
	ref, err := OpenRing(rawRef)
	if err != nil {
		mics.Close()
		return err
	}
	if mics.Frame < 2 || ref.Frame < 2 {
		mics.Close()
		ref.Close()
		return fmt.Errorf("raw capture: frames of %d and %d bytes", mics.Frame, ref.Frame)
	}
	m.echoMu.Lock()
	defer m.echoMu.Unlock()
	m.stopEchoLocked()
	if m.canceller == nil { // it knows the room from the last conversation
		m.canceller = aec.New(aec.Small)
		m.loadRoom(roomFile)
	}
	m.roomFile = roomFile
	m.canceller.Pause()
	m.echo = &rawEcho{mics: mics, ref: ref, c: m.canceller, next: min(mics.Written(), ref.Written()),
		hold: make([]float32, rawHold)}
	m.audible = audible
	return nil
}

func (m *Mic) StopEchoCancel() {
	m.echoMu.Lock()
	defer m.echoMu.Unlock()
	m.stopEchoLocked()
}

func (m *Mic) stopEchoLocked() {
	if m.echo != nil {
		m.saveRoom()
		m.echo.mics.Close()
		m.echo.ref.Close()
		m.echo = nil
	}
	m.echoReady.Store(false)
}

// loadRoom: the canceller goes on with the room it knew before the restart.
func (m *Mic) loadRoom(file string) {
	if file == "" {
		return
	}
	data, err := os.ReadFile(file)
	if err == nil {
		err = m.canceller.SetRoom(data)
	}
	switch {
	case err == nil:
		log.Printf("[Echo] the room is known from before the restart (%.0f dB)", m.canceller.Reduction())
	case !errors.Is(err, os.ErrNotExist):
		log.Printf("[Echo] the room is learned anew: %v", err)
	}
}

// saveRoom: after the first conversation that knew the room, then once an hour at most.
func (m *Mic) saveRoom() {
	if m.roomFile == "" || !m.roomSaved.IsZero() && time.Since(m.roomSaved) < roomEvery {
		return
	}
	data := m.canceller.Room()
	if data == nil {
		return
	}
	m.roomSaved = time.Now()
	err := os.WriteFile(m.roomFile+".new", data, 0o600)
	if err == nil {
		err = os.Rename(m.roomFile+".new", m.roomFile)
	}
	if err != nil {
		log.Printf("[Echo] the room is not saved: %v", err)
		return
	}
	log.Printf("[Echo] the room is saved (%.0f dB)", m.canceller.Reduction())
}

// EchoCancelStatus: for ctl status.
func (m *Mic) EchoCancelStatus() string {
	m.echoMu.Lock()
	defer m.echoMu.Unlock()
	switch {
	case m.echo == nil:
		return "off"
	case m.canceller.Ready():
		return fmt.Sprintf("ready,%.0fdB", m.canceller.Reduction())
	}
	return fmt.Sprintf("learning,%.0fdB", m.canceller.Reduction())
}

// EchoCancelled: the microphone is free of the assistant's own voice (the echo gate may stay open).
func (m *Mic) EchoCancelled() bool { return m.echoReady.Load() }

// withoutEcho replaces the period by the cleaned one while the assistant is audible.
func (m *Mic) withoutEcho(pcm []int16) {
	m.echoMu.Lock()
	defer m.echoMu.Unlock()
	e := m.echo
	if e == nil {
		return
	}
	e.read()
	if ready := e.c.Ready(); ready != m.echoReady.Load() {
		m.echoReady.Store(ready)
		log.Printf("[Echo] cancelled: %v (%.0f dB, %d new starts)", ready, e.c.Reduction(), e.c.Restarts())
	}
	n := min(len(pcm), len(e.out))
	if m.audible() {
		clear(pcm[n:]) // not yet processed: better nothing than the echo
		copy(pcm, e.out[:n])
	}
	e.out = append(e.out[:0], e.out[n:]...)
	if extra := len(e.out) - MicRate/10; extra > 0 { // never falls behind
		e.out = append(e.out[:0], e.out[extra:]...)
	}
}

// read processes what the DSP has written since the last call.
func (e *rawEcho) read() {
	n := min(e.mics.Written(), e.ref.Written())
	if n < e.next || n-e.next > rawLost {
		log.Printf("[Echo] %d ms behind: skipped", (int64(n)-int64(e.next))*1000/MicRate)
		e.next, e.out = n, e.out[:0]
		e.c.Pause() // the two stay in step: what it knows still holds
		return
	}
	for e.next+rawPeriod <= n {
		mic := e.channel(e.mics, e.next, 1)
		ref := e.channel(e.ref, e.next, rawRefGain)
		e.next += rawPeriod
		e.hold = append(e.hold, mic...)
		e.period(e.hold[:rawPeriod], ref)
		e.hold = append(e.hold[:0], e.hold[rawPeriod:]...)
	}
}

func (e *rawEcho) period(mic, ref []float32) {
	var cleaned [rawPeriod / 2]float32
	e.c.Process(e.downM.halve(mic), e.downR.halve(ref), cleaned[:])
	for _, v := range cleaned { // back to 16 kHz
		e.out = append(e.out, clip16(int32((e.last+v)/2*32768)), clip16(int32(v*32768)))
		e.last = v
	}
}

// channel: a period of a ring's first channel.
func (e *rawEcho) channel(r *Ring, from uint64, gain float32) []float32 {
	e.buf = r.Append(e.buf[:0], from, from+rawPeriod)
	out := make([]float32, rawPeriod)
	for i := range out {
		out[i] = float32(int16(binary.LittleEndian.Uint16(e.buf[i*r.Frame:]))) / 32768 * gain
	}
	return out
}

// halver: 16 kHz to 8 kHz behind a half-band low-pass, without the microphones' offset.
type halver struct {
	past   [halfTaps - 1 + rawPeriod]float32
	x1, y1 float32
}

const halfTaps = 31

var halfBand = sync.OnceValue(func() []float32 { return lowPass(halfTaps, 0.22) })

func (h *halver) halve(in []float32) []float32 {
	copy(h.past[:halfTaps-1], h.past[rawPeriod:])
	for i, x := range in {
		h.y1 = x - h.x1 + 0.995*h.y1
		h.x1 = x
		h.past[halfTaps-1+i] = h.y1
	}
	taps := halfBand()
	out := make([]float32, rawPeriod/2)
	for i := range out {
		var v float32
		for k, t := range taps {
			v += t * h.past[2*i+k]
		}
		out[i] = v
	}
	return out
}

// WaitForRawCapture: the capture has just been started, its rings appear a moment later.
func WaitForRawCapture(wait time.Duration) bool {
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if r, err := OpenRing(rawRef); err == nil {
			before := r.Written()
			time.Sleep(60 * time.Millisecond)
			runs := r.Written() != before
			r.Close()
			if runs {
				return true
			}
		}
	}
	return false
}
