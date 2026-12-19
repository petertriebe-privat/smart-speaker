package aec

import (
	"math"
	"math/rand"
	"testing"
)

// searched: the search runs in step, for the same result every time.
var searched = Config{Rate: Rate, Partitions: 18, Delay: -1, Lead: 1024}

// speech: something like it: syllables of a voice with a moving pitch, pauses between them.
func speech(seed int64, seconds int, pitch float64) []float32 {
	rng := rand.New(rand.NewSource(seed))
	out := make([]float32, 0, seconds*Rate)
	phase := 0.0
	for len(out) < seconds*Rate {
		f, n := pitch*(0.8+0.5*rng.Float64()), Rate/10+rng.Intn(Rate/6)
		var tilt [20]float64
		for h := range tilt {
			tilt[h] = rng.Float64() / float64(1+h/3)
		}
		for i := range n {
			phase += 2 * math.Pi * f / Rate
			v := 0.15 * rng.NormFloat64()
			for h, a := range tilt {
				v += a * math.Sin(float64(h+1)*phase)
			}
			out = append(out, float32(0.04*v*math.Sin(math.Pi*float64(i)/float64(n))))
		}
		out = append(out, make([]float32, rng.Intn(Rate/8))...)
	}
	return out[:seconds*Rate]
}

func inRoom(play []float32, delay int) []float32 {
	rng := rand.New(rand.NewSource(9))
	ir := make([]float32, 1600)
	for i := range ir {
		ir[i] = float32(rng.NormFloat64() * 0.2 * math.Exp(-float64(i)/250))
	}
	ir[0] = 1
	out := make([]float32, len(play))
	for i := range out {
		for k := 0; k < len(ir) && i-delay-k >= 0; k++ {
			out[i] += ir[k] * play[i-delay-k]
		}
		out[i] += float32(rng.NormFloat64() * 1e-4)
	}
	return out
}

func run(c *Canceller, mic, ref []float32) []float32 {
	out := make([]float32, len(mic))
	for i := 0; i+320 <= len(mic); i += 320 {
		c.Process(mic[i:i+320], ref[i:i+320], out[i:i+320])
	}
	return out
}

func db(x []float32) float64 {
	s := 1e-15
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	return 10 * math.Log10(s/float64(len(x)))
}

func TestFFTPairs(t *testing.T) {
	f := newFFT(16)
	a, b := make([]float32, 16), make([]float32, 16)
	for i := range a {
		a[i], b[i] = float32(i%5)-1, float32(i*i%7)-3
	}
	work, sa, sb := make([]complex64, 16), make([]complex64, 9), make([]complex64, 9)
	f.realPair(a, b, work, sa, sb)
	for k := range sa { // against the definition
		var want complex128
		for i, v := range b {
			s, c := math.Sincos(-2 * math.Pi * float64(i*k) / 16)
			want += complex(float64(v)*c, float64(v)*s)
		}
		if d := complex128(sb[k]) - want; math.Hypot(real(d), imag(d)) > 1e-4 {
			t.Fatalf("bin %d: %v, want %v", k, sb[k], want)
		}
	}
	ra, rb := make([]float32, 16), make([]float32, 16)
	f.inversePair(sa, sb, work, ra, rb)
	for i := range a {
		if math.Abs(float64(ra[i]-a[i])) > 1e-5 || math.Abs(float64(rb[i]-b[i])) > 1e-5 {
			t.Fatalf("sample %d: %v %v, want %v %v", i, ra[i], rb[i], a[i], b[i])
		}
	}
}

// The echo of a Bluetooth speaker goes, the user talking over it stays.
func TestEchoGoesUserStays(t *testing.T) {
	const delay = 5000
	ref, user := speech(1, 24, 110), make([]float32, 24*Rate)
	copy(user[16*Rate:20*Rate], speech(2, 4, 190))
	mic := inRoom(ref, delay)
	for i := range mic {
		mic[i] += 0.5 * user[i]
		user[i] *= 0.5
	}
	c := New(searched)
	out := run(c, mic, ref)
	if !c.Ready() || c.Delay() < delay-100 || c.Delay() > delay+100 {
		t.Fatalf("ready %v, delay %d, %.1f dB", c.Ready(), c.Delay(), c.Reduction())
	}
	if before, after := db(mic[12*Rate:16*Rate]), db(out[12*Rate:16*Rate]); before-after < 25 {
		t.Errorf("only the echo: %.1f dB, cleaned %.1f dB", before, after)
	}
	if before, after := db(mic[22*Rate:]), db(out[22*Rate:]); before-after < 20 {
		t.Errorf("after the user: %.1f dB, cleaned %.1f dB", before, after)
	}
	rest := make([]float32, 4*Rate)
	for i := range rest {
		rest[i] = out[16*Rate+Latency+i] - user[16*Rate+i]
	}
	if voice, wrong := db(user[16*Rate:20*Rate]), db(rest); voice-wrong < 5 {
		t.Errorf("the user's voice %.1f dB, what is not it %.1f dB", voice, wrong)
	}
}

// Nothing plays: the microphone comes through as it is (the wake word listens to it).
func TestSilentSpeakerChangesNothing(t *testing.T) {
	mic := speech(3, 3, 150)
	out := run(New(searched), mic, make([]float32, len(mic)))
	for i := 0; i+Latency < len(mic)-320; i++ {
		if math.Abs(float64(out[i+Latency]-mic[i])) > 1e-5 {
			t.Fatalf("sample %d: %v, want %v", i, out[i+Latency], mic[i])
		}
	}
}

// An unrelated voice is never taken for the echo, and the microphone stays gated.
func TestNoEchoNotReady(t *testing.T) {
	c := New(searched)
	mic := speech(4, 12, 180)
	out := run(c, mic, speech(5, 12, 110))
	if c.Ready() {
		t.Fatalf("ready with no echo (delay %d, %.1f dB)", c.Delay(), c.Reduction())
	}
	if before, after := db(mic[6*Rate:]), db(out[6*Rate:]); before-after > 3 {
		t.Errorf("the user lost %.1f dB", before-after)
	}
}

// After a pause the speaker plays a little later than before: the microphone stays shut until the
// filter fits again.
func TestAfterPauseProvesItselfFirst(t *testing.T) {
	c := New(searched)
	ref := speech(8, 12, 120)
	run(c, inRoom(ref, 3000), ref)
	if !c.Ready() {
		t.Fatal("did not learn the room")
	}
	quiet := make([]float32, 5*Rate)
	run(c, quiet, quiet)
	again := speech(9, 10, 120)
	mic := inRoom(again, 3150)
	run(c, mic[:Rate/2], again[:Rate/2])
	if c.Ready() {
		t.Error("open although the old filter does not fit")
	}
	run(c, mic[Rate/2:], again[Rate/2:])
	if !c.Ready() {
		t.Errorf("stays shut (%.1f dB)", c.Reduction())
	}
}

// Another speaker takes over (Bluetooth dropped): the new delay is found.
func TestNewDelayAfterReset(t *testing.T) {
	c := New(searched)
	ref := speech(6, 10, 120)
	run(c, inRoom(ref, 6000), ref)
	c.Reset()
	if c.Ready() || c.Delay() != -1 {
		t.Fatal("still knows the old echo")
	}
	run(c, inRoom(ref, 600), ref)
	if !c.Ready() || c.Delay() < 500 || c.Delay() > 700 {
		t.Fatalf("ready %v, delay %d", c.Ready(), c.Delay())
	}
}

// The Echo Gen 1's: no search, the first tap is the playback's own time.
func TestSmall(t *testing.T) {
	c := New(Small)
	ref := speech(10, 12, 120)
	mic := inRoom(ref, 200)
	out := run(c, mic, ref)
	if !c.Ready() {
		t.Fatalf("not ready, %.1f dB", c.Reduction())
	}
	if before, after := db(mic[8*Rate:]), db(out[8*Rate:]); before-after < 20 {
		t.Errorf("echo %.1f dB, cleaned %.1f dB", before, after)
	}
	c.Reset()
	if c.Delay() != 0 {
		t.Error("lost the fixed delay")
	}
}

func BenchmarkFull(b *testing.B)  { benchmark(b, searched) }
func BenchmarkSmall(b *testing.B) { benchmark(b, Small) }

// benchmark: ten seconds of audio.
func benchmark(b *testing.B, cfg Config) {
	ref := speech(7, 10*cfg.Rate/Rate, 120)
	mic := inRoom(ref, 200)
	c := New(cfg)
	b.ResetTimer()
	for range b.N {
		run(c, mic, ref)
	}
}

// After a restart the filter goes on with the room it knew, when it still is that room.
func TestRoomAfterRestart(t *testing.T) {
	if New(Small).Room() != nil {
		t.Error("a room although nothing was learned")
	}
	before := New(Small)
	ref := speech(11, 12, 120)
	run(before, inRoom(ref, 200), ref)
	room := before.Room()
	if room == nil {
		t.Fatalf("no room, %.1f dB", before.Reduction())
	}
	start := func(delay int) *Canceller {
		c := New(Small)
		if err := c.SetRoom(room); err != nil {
			t.Fatal(err)
		}
		if c.Ready() {
			t.Error("open before it has proved itself")
		}
		again := speech(12, 1, 130)
		run(c, inRoom(again, delay), again)
		return c
	}
	if c := start(200); !c.Ready() {
		t.Errorf("same room: shut after a second (%.1f dB)", c.Reduction())
	}
	if c := start(330); c.Ready() {
		t.Errorf("another room: open after a second (%.1f dB)", c.Reduction())
	}
	// moved: it learns the new place
	c, again := start(330), speech(13, 20, 120)
	run(c, inRoom(again, 330), again)
	if !c.Ready() {
		t.Errorf("another room: not learned (%.1f dB)", c.Reduction())
	}

	damaged := append([]byte(nil), room...)
	damaged[len(damaged)/2] ^= 1
	for name, data := range map[string][]byte{"damaged": damaged, "cut": room[:100], "empty": nil} {
		if c := New(Small); c.SetRoom(data) == nil || c.ready {
			t.Errorf("%s room taken", name)
		}
	}
	if New(Full).SetRoom(room) == nil {
		t.Error("another canceller's room taken")
	}
}
