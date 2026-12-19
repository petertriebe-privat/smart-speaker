package audio

import (
	"encoding/binary"
	"math"
	"math/rand"
	"path/filepath"
	"testing"

	"echo-assistant/internal/aec"
)

// fakeRing: a ring as audioproxyd's, written by the test.
func fakeRing(t *testing.T, channels int) (*Ring, func([]int16)) {
	t.Helper()
	const capacity = 1 << 15
	data := make([]byte, micHeader+capacity*channels*2)
	binary.LittleEndian.PutUint32(data[0x64:], uint32(channels*2))
	binary.LittleEndian.PutUint32(data[0x68:], capacity)
	r, err := newRing(data)
	if err != nil {
		t.Fatal(err)
	}
	return r, func(pcm []int16) {
		n := binary.LittleEndian.Uint64(data)
		for i, v := range pcm {
			for c := range channels {
				binary.LittleEndian.PutUint16(data[micHeader+(int(n+uint64(i))%capacity*channels+c)*2:], uint16(v))
			}
		}
		binary.LittleEndian.PutUint64(data, n+uint64(len(pcm)))
	}
}

// The raw microphone hears the assistant through the DSP's own reference: while it is audible Run
// gets the cleaned microphone, otherwise what the DSP made of it.
func TestRawEchoCancelled(t *testing.T) {
	mics, hear := fakeRing(t, 7)
	ref, play := fakeRing(t, 2)
	audible := true
	m := &Mic{canceller: aec.New(aec.Small), audible: func() bool { return audible }}
	m.echo = &rawEcho{mics: mics, ref: ref, c: m.canceller, hold: make([]float32, rawHold)}
	rng := rand.New(rand.NewSource(1))
	phase, loud := 0.0, 0.0
	var in, out float64
	pcm := make([]int16, rawPeriod)
	for i := range 600 {
		if i%7 == 0 {
			loud = 8000 * rng.Float64()
		}
		sound, small := make([]int16, rawPeriod), make([]int16, rawPeriod)
		for k := range sound {
			phase += 2 * math.Pi * (110 + float64(i%23)) / MicRate
			v := loud * (math.Sin(phase) + 0.5*math.Sin(5*phase) + 0.3*math.Sin(13*phase) + 0.2*rng.NormFloat64())
			sound[k], small[k] = int16(v), int16(v/10)
		}
		play(small)
		hear(sound)
		for k := range pcm {
			pcm[k] = 5000 // the DSP's leftover
		}
		m.withoutEcho(pcm)
		if i >= 500 {
			for k, v := range pcm {
				in, out = in+float64(sound[k])*float64(sound[k]), out+float64(v)*float64(v)
			}
		}
	}
	if !m.EchoCancelled() || 10*math.Log10(in/(out+1)) < 20 {
		t.Fatalf("ready %v, %.1f dB less", m.EchoCancelled(), 10*math.Log10(in/(out+1)))
	}
	m.roomFile = filepath.Join(t.TempDir(), "room")
	m.saveRoom()
	next := &Mic{canceller: aec.New(aec.Small)}
	if next.loadRoom(m.roomFile); next.canceller.Reduction() < 8 {
		t.Error("the room is forgotten after a restart")
	}
	audible = false
	pcm[0] = 1234
	m.withoutEcho(pcm)
	if pcm[0] != 1234 {
		t.Error("replaced the DSP's microphone although nothing plays")
	}
}
