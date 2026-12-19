// Package aec: acoustic echo cancellation in software, for a speaker without a DSP that does it
// (the Echo Dot 2). It takes what the speaker plays out of what the microphone hears, so that the
// assistant can be interrupted while it talks.
//
// Three steps: the delay between playback and microphone (delay.go), an adaptive filter for the
// room, and a suppressor for what the filter leaves. The filter is a partitioned-block
// frequency-domain Kalman filter (Enzner and Vary 2006, Kuech et al. 2014): its step size comes
// from its own uncertainty and the power of what it cannot explain, so it holds still while the
// user talks over the echo, without a double-talk detector.
package aec

import "math"

const (
	Rate = 16000 // Full's
	// Latency of the cleaned microphone in samples (30 ms at 16 kHz).
	Latency = 2*block - 32

	block  = 256 // 16 ms at 16 kHz
	fftLen = 2 * block
	bins   = block + 1

	forget   = 0.998 // the room changes slowly: people move, the Bluetooth speaker's clock drifts
	startVar = 0.1   // the filter's uncertainty at the start
	quiet    = 1e-4  // playback below this peak (about 3 of 32768) is silence
	refRing  = 1 << 16

	bandWidth = 8 // bins that share an estimate of what the filter leaves
	overDrive = 4 // suppress more than that estimate
	gainFloor = 0.01
	readyERLE = 8.0 // dB the filter must take away before the microphone may stay open
)

// Config: what a device can afford and what it knows about its speaker.
type Config struct {
	Rate       int // samples per second
	Partitions int // the room's length, in blocks of 256 samples
	// Delay of the filter's first tap in samples, when playback and microphone come in step; -1:
	// search it.
	Delay int
	Lead  int // the filter starts this much before the delay found
	// Background runs the search (some 50 ms on the Dot) beside the audio.
	Background bool
}

// Full: 16 kHz, 288 ms of room, the delay is searched (a Bluetooth speaker's is unknown).
var Full = Config{Rate: Rate, Partitions: 18, Delay: -1, Lead: 1024, Background: true}

// Small: telephone quality for the Echo Gen 1's one slow core, whose DSP delivers playback and
// raw microphones in step: 8 kHz, 192 ms of room.
var Small = Config{Rate: 8000, Partitions: 6}

// Canceller: feed it from one goroutine.
type Canceller struct {
	cfg  Config
	fft  *fft
	work []complex64

	inMic, inRef []float32 // not yet a whole block
	out          []float32

	ref   [refRing]float32 // the playback as it came in
	heard [searchSpan]float32
	n     int64 // samples processed (64 bits: an int is full after 37 hours on the Dot)
	delay int   // of the filter's first tap; -1 = not known yet
	peak  int   // the echo's own delay

	micOld, refOld []float32
	x              [][]complex64
	w              [][]complex64
	p              [][]float32
	head           int // the partition with the newest playback
	turn           int // the partition whose filter is cut to its length next
	errPower       []float32
	spec, estimate []complex64
	a, b           []float32

	left, echo      []float32 // this block's microphone without the echo, and the echo
	errOld, echoOld []float32
	window          []float32
	specE, specY    []complex64
	overlap         []float32
	leak            [bins/bandWidth + 1]struct{ cross, power, e, y float32 }
	residual        []float32
	gain            []float32

	active    int // blocks until the last playback has left the filter
	search    *delaySearch
	found     chan foundDelay // a search is running in the background
	sinceFind int
	playedFor int // samples of playback since the last search
	searching bool
	restart   bool // forget the earlier searches, and one that is running

	micSum, errSum float64
	worse          int
	best           float64 // the best second's echo reduction lately, dB
	second         []float64
	stale          int
	ready          bool
	silent         int  // samples since the filter last saw playback
	unproven       bool // playing again after a pause, the filter has not shown yet that it still fits
	resets         int
}

type foundDelay struct{ at int }

func New(cfg Config) *Canceller {
	c := &Canceller{cfg: cfg, fft: newFFT(fftLen), work: make([]complex64, fftLen), delay: cfg.Delay,
		x: make([][]complex64, cfg.Partitions), w: make([][]complex64, cfg.Partitions), p: make([][]float32, cfg.Partitions),
		micOld: make([]float32, block), refOld: make([]float32, block), errPower: make([]float32, bins),
		spec: make([]complex64, bins), estimate: make([]complex64, bins), a: make([]float32, fftLen), b: make([]float32, fftLen),
		left: make([]float32, block), echo: make([]float32, block), errOld: make([]float32, block), echoOld: make([]float32, block), window: make([]float32, fftLen),
		specE: make([]complex64, bins), specY: make([]complex64, bins), overlap: make([]float32, block),
		residual: make([]float32, bins), gain: make([]float32, bins),
		search: newDelaySearch(cfg.Rate), found: make(chan foundDelay, 1), out: make([]float32, block-32, 4*block)}
	for i := range c.window {
		c.window[i] = float32(math.Sin(math.Pi * (float64(i) + 0.5) / fftLen))
	}
	for i := range c.x {
		c.x[i], c.w[i], c.p[i] = make([]complex64, bins), make([]complex64, bins), make([]float32, bins)
	}
	for k := range c.gain {
		c.gain[k] = 1
	}
	c.resetFilter()
	return c
}

func (c *Canceller) resetFilter() {
	for i := range c.w {
		clear(c.w[i])
		for k := range c.p[i] {
			c.p[i][k] = startVar
		}
	}
	for b := range c.leak {
		c.leak[b].cross, c.leak[b].power, c.leak[b].e, c.leak[b].y = 1, 1, 0, 0
	}
	c.ready, c.worse, c.stale, c.second = false, 0, 0, c.second[:0]
	c.best, c.micSum, c.errSum = 0, 0, 0
}

// Reset forgets delay and room: another speaker plays, or samples were lost.
func (c *Canceller) Reset() {
	c.delay, c.peak = c.cfg.Delay, c.cfg.Delay
	c.restart = true
	c.resetFilter()
	c.resets++
}

// Pause: nothing was fed for a while; what it knows has to prove itself again.
func (c *Canceller) Pause() {
	c.silent, c.active, c.unproven = math.MaxInt32/2, 0, true
	clear(c.refOld)
	for i := range c.x {
		clear(c.x[i])
	}
}

// Ready: the echo is known well enough to leave the microphone open while the speaker plays. After
// a pause it has to prove that first: a Bluetooth speaker came back 9 ms later after 20 s of
// silence, and the assistant heard its own first words (measured 2026-12-19).
func (c *Canceller) Ready() bool { return c.ready && !c.unproven }

// Delay of the echo in samples against the playback given to Process; -1 = not found yet.
func (c *Canceller) Delay() int {
	if c.delay < 0 {
		return -1
	}
	return c.peak
}

// Reduction: dB the filter alone took away in the best recent moments (without the suppressor).
func (c *Canceller) Reduction() float64 { return c.best }

// Restarts: how often the filter made it worse and began again, or was told to.
func (c *Canceller) Restarts() int { return c.resets }

// Process: mic is what the microphone heard and ref what was played, at the same time, both
// -1..1. The cleaned microphone goes to out (as long as mic), Latency samples later.
func (c *Canceller) Process(mic, ref, out []float32) {
	c.inMic = append(c.inMic, mic...)
	c.inRef = append(c.inRef, ref...)
	for len(c.inMic) >= block {
		c.block(c.inMic[:block], c.inRef[:block])
		c.inMic = append(c.inMic[:0], c.inMic[block:]...)
		c.inRef = append(c.inRef[:0], c.inRef[block:]...)
	}
	copy(out, c.out[:len(mic)])
	c.out = append(c.out[:0], c.out[len(mic):]...)
}

func (c *Canceller) block(mic, ref []float32) {
	playing := false
	for i, v := range ref {
		c.ref[(c.n+int64(i))%refRing] = v
		playing = playing || v > quiet || v < -quiet
		c.heard[(c.n+int64(i))%searchSpan] = mic[i]
	}
	c.n += block
	if playing {
		c.playedFor += block
	}
	c.track()

	// the playback that the filter sees, delay samples ago
	seen := false
	if c.delay != -1 {
		for i := range c.b[:block] {
			at := c.n + int64(i-block-c.delay)
			v := float32(0)
			if at >= 0 && c.n-at < refRing {
				v = c.ref[at%refRing]
			}
			c.b[i] = v
			seen = seen || v > quiet || v < -quiet
		}
	}
	if seen {
		c.active = len(c.x) + 8
	}
	if c.active > 0 {
		c.active--
		if c.silent > 2*c.cfg.Rate {
			c.unproven, c.micSum, c.errSum = true, 0, 0
		}
		c.silent = 0
		c.cancel(mic, c.b[:block])
	} else {
		c.silent += block
		c.pass(mic)
	}
	copy(c.micOld, mic)
}

// pass: nothing plays, the microphone goes through as it is.
func (c *Canceller) pass(mic []float32) {
	clear(c.refOld)
	clear(c.residual)
	c.synth(mic, nil)
}

// cancel: one block of the filter.
func (c *Canceller) cancel(mic, ref []float32) {
	// Overlap-save: the spectrum of the old and the new block of the playback
	copy(c.a, c.refOld)
	copy(c.a[block:], ref)
	copy(c.refOld, ref) // ref is c.b
	clear(c.b)
	c.head = (c.head + len(c.x) - 1) % len(c.x)
	c.fft.realPair(c.a, c.b, c.work, c.x[c.head], c.spec)

	clear(c.estimate)
	for i := range c.w {
		x, w := c.x[(c.head+i)%len(c.x)], c.w[i]
		for k := range c.estimate {
			c.estimate[k] += x[k] * w[k]
		}
	}
	clear(c.spec)
	c.fft.inversePair(c.estimate, c.spec, c.work, c.a, c.b)
	echo, left := c.echo, c.left
	copy(echo, c.a[block:])
	var micE, errE float64
	for i, m := range mic {
		left[i] = m - echo[i]
		micE += float64(m * m)
		errE += float64(left[i] * left[i])
	}
	c.adapt(left)
	c.judge(micE, errE)
	if errE > micE { // never louder than the microphone itself
		copy(left, mic)
	}
	c.synth(left, echo)
}

func (c *Canceller) adapt(left []float32) {
	clear(c.a[:block])
	copy(c.a[block:], left)
	clear(c.b)
	c.fft.realPair(c.a, c.b, c.work, c.spec, c.specE)
	for k, e := range c.spec {
		power := real(e)*real(e) + imag(e)*imag(e)
		c.errPower[k] = 0.8*c.errPower[k] + 0.2*power
		sum := float32(0)
		for i := range c.p {
			x := c.x[(c.head+i)%len(c.x)][k]
			sum += c.p[i][k] * (real(x)*real(x) + imag(x)*imag(x))
		}
		step := e * complex(1/(sum+2*c.errPower[k]+1e-9), 0)
		scale := 0.5 / (sum + 2*c.errPower[k] + 1e-9)
		for i := range c.p {
			x, p := c.x[(c.head+i)%len(c.x)][k], c.p[i][k]
			w := (c.w[i][k] + complex(p, 0)*complex(real(x), -imag(x))*step) * forget
			c.w[i][k] = w
			c.p[i][k] = forget*forget*(1-p*(real(x)*real(x)+imag(x)*imag(x))*scale)*p +
				(1-forget*forget)*(real(w)*real(w)+imag(w)*imag(w))
		}
	}
	// Each partition holds block taps, the product's circular rest is cut off: four of them per
	// block in turn (all of them would be most of the work).
	for range 2 {
		i, j := c.turn, (c.turn+1)%len(c.x)
		c.turn = (c.turn + 2) % len(c.x)
		c.fft.inversePair(c.w[i], c.w[j], c.work, c.a, c.b)
		clear(c.a[block:])
		clear(c.b[block:])
		c.fft.realPair(c.a, c.b, c.work, c.w[i], c.w[j])
	}
}

// judge: how much the filter takes away. Measured in the moments when only the echo is there: the
// best quarter of a second in each second of playback.
func (c *Canceller) judge(micE, errE float64) {
	if errE > 1.5*micE && micE > 1e-6*block {
		if c.worse++; c.worse > 12 {
			c.resetFilter() // the filter makes it worse: the room or the path changed
			c.resets++
			return
		}
	} else if c.worse > 0 {
		c.worse--
	}
	c.micSum, c.errSum = 0.85*c.micSum+0.15*micE, 0.85*c.errSum+0.15*errE
	if c.micSum < 1e-7*block { // too quiet to tell; and to disturb anybody
		return
	}
	now := 10 * math.Log10(c.micSum/(c.errSum+1e-12))
	if now >= readyERLE {
		c.unproven = false
	}
	c.second = append(c.second, now)
	if len(c.second) < c.cfg.Rate/block {
		return
	}
	top := c.second[0]
	for _, v := range c.second {
		top = max(top, v)
	}
	c.second = c.second[:0]
	c.best = 0.5*c.best + 0.5*top
	if c.best >= readyERLE {
		c.ready, c.stale = true, 0
	} else if c.stale++; c.stale > 12 {
		c.ready = false
	}
}

// synth: the suppressor. What the filter leaves of the echo follows the echo's estimate; per
// band, how much of it is left is learned from how the two move together (as Speex does), which
// the user's own voice does not disturb. echo == nil: nothing plays, the gain opens again.
func (c *Canceller) synth(left, echo []float32) {
	for i := 0; i < block; i++ {
		c.a[i], c.a[block+i] = c.errOld[i]*c.window[i], left[i]*c.window[block+i]
		c.b[i] = c.echoOld[i] * c.window[i]
		c.b[block+i] = 0
		if echo != nil {
			c.b[block+i] = echo[i] * c.window[block+i]
		}
	}
	copy(c.errOld, left)
	if echo != nil {
		copy(c.echoOld, echo)
	} else {
		clear(c.echoOld)
	}
	c.fft.realPair(c.a, c.b, c.work, c.specE, c.specY)
	for b := range c.leak {
		l := &c.leak[b]
		from, to := b*bandWidth, min((b+1)*bandWidth, bins)
		if from >= to {
			continue
		}
		var e, y float32
		for k := from; k < to; k++ {
			e += power(c.specE[k])
			y += power(c.specY[k])
		}
		if echo != nil {
			// the covariance of the two powers' movements over the echo's variance
			de, dy := e-l.e, y-l.y
			l.e, l.y = l.e+0.1*de, l.y+0.1*dy
			const slow = 0.02
			l.cross += slow * (de*dy - l.cross)
			l.power += slow * (dy*dy - l.power)
		}
		share := float32(0)
		if l.power > 0 {
			share = max(0.003, min(1, l.cross/l.power))
		}
		for k := from; k < to; k++ {
			r := max(share*power(c.specY[k]), 0.75*c.residual[k]) // the room's tail beyond the filter
			c.residual[k] = r
			p := power(c.specE[k]) + 1e-12
			g := max(gainFloor, 1-overDrive*r/p)
			if r < 1e-9 {
				g = 1
			}
			if g > c.gain[k] {
				g = 0.5*c.gain[k] + 0.5*g
			}
			if g > 0.9999 {
				g = 1
			}
			c.gain[k] = g
			c.specE[k] *= complex(g, 0)
		}
	}
	clear(c.specY)
	c.fft.inversePair(c.specE, c.specY, c.work, c.a, c.b)
	for i := 0; i < block; i++ {
		c.out = append(c.out, c.overlap[i]+c.a[i]*c.window[i])
		c.overlap[i] = c.a[block+i] * c.window[block+i]
	}
}

func power(v complex64) float32 { return real(v)*real(v) + imag(v)*imag(v) }

// track looks for the delay while something plays, and takes it when it is new.
func (c *Canceller) track() {
	if c.cfg.Delay >= 0 {
		return
	}
	select {
	case f := <-c.found:
		c.searching, c.sinceFind, c.playedFor = false, 0, 0
		if !c.restart && f.at >= 0 {
			c.take(f.at)
		}
	default:
	}
	c.sinceFind += block
	gap := c.cfg.Rate * 3 / 4
	if c.ready {
		gap *= 4
	}
	if c.searching || c.sinceFind < gap || c.playedFor < searchSpan/3 || c.n < searchFFT {
		return
	}
	s := c.search
	if c.restart {
		c.restart = false
		s.reset()
	}
	for i := range searchSpan {
		s.mic[searchSpan+i] = c.heard[(c.n+int64(i))%searchSpan]
	}
	for i := range searchFFT {
		s.ref[i] = c.ref[(c.n-searchFFT+int64(i))%refRing]
	}
	c.searching = true
	if c.cfg.Background {
		go func() { c.found <- foundDelay{s.find()} }()
	} else {
		c.found <- foundDelay{s.find()}
	}
}

func (c *Canceller) take(at int) {
	lead := c.cfg.Lead
	// within the filter's reach: it follows by itself
	if c.delay >= 0 && at >= c.delay+lead/4 && at < c.delay+3*lead || c.delay == 0 && at < 3*lead {
		c.peak = at
		return
	}
	c.delay, c.peak = max(0, at-lead), at
	c.resetFilter()
	clear(c.refOld)
	for i := range c.x {
		clear(c.x[i])
	}
}
