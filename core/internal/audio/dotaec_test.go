package audio

import (
	"math"
	"math/rand"
	"testing"
)

// The playback loop and the capture loop in step: the Dot hears its own voice 300 ms later over
// Bluetooth, the echo cancellation takes it out; a lost capture buffer starts the search again.
func TestDotEchoCancelled(t *testing.T) {
	e := &dotEcho{mic: make([]float32, dotInPeriod), playing: make([]float32, dotInPeriod), out: make([]float32, dotInPeriod)}
	rng := rand.New(rand.NewSource(1))
	const later = 15 // periods
	var sound [][]int32
	phase, loud := 0.0, 0.0
	step := func(i, xruns int) (heard, left float64) {
		mix := make([]int32, 2*dotPeriod)
		if i%7 == 0 {
			loud = 6000 * rng.Float64()
		}
		for k := range dotPeriod { // a buzz with noise, in syllables
			phase += 2 * math.Pi * (110 + float64(i%23)) / dotOutRate
			v := loud * (math.Sin(phase) + 0.5*math.Sin(5*phase) + 0.3*math.Sin(13*phase) + 0.2*rng.NormFloat64())
			mix[2*k], mix[2*k+1] = int32(v), int32(v)
		}
		sound = append(sound, mix)
		e.put(mix, true)
		clear(e.mic)
		if i >= later {
			for k := range e.mic {
				old := sound[i-later]
				e.mic[k] = 0.3 * float32(old[6*k]+old[6*k+2]+old[6*k+4]) / 3 / 32768
				heard += float64(e.mic[k] * e.mic[k])
			}
		}
		for _, v := range e.clean(true, xruns) {
			left += float64(v * v)
		}
		return
	}
	var heard, left float64
	for i := range 500 {
		h, l := step(i, 0)
		if i >= 450 {
			heard, left = heard+h, left+l
		}
	}
	if !e.ready.Load() || 10*math.Log10(heard/left) < 20 {
		t.Fatalf("ready %v, delay %d ms, %.1f dB less", e.ready.Load(), e.delayMs.Load(), 10*math.Log10(heard/left))
	}
	step(500, 1)
	if e.ready.Load() {
		t.Error("samples were lost and the gate stays open")
	}
	e.stop()
	if e.delayMs.Load() != -1 || e.c != nil {
		t.Error("switched off and still knows the room")
	}
}
