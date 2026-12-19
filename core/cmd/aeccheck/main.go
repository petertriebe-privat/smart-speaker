// aeccheck runs the echo cancellation (internal/aec) on the PC, for measuring and tuning.
//
//	aeccheck recording.wav [out.wav]       a recording of the device ("ctl aecrec": microphone,
//	                                       playback, what the canceller made of it there)
//	aeccheck -far voice.wav -near user.wav [-delay ms] [-tail ms] [-echo dB] [-clip x] [-noise dB]
//	         [-at s] [out.wav]             a simulated room: the voice plays, the user talks over it
//
// out.wav: microphone, playback, cleaned microphone.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand"
	"os"
	"time"

	"echo-assistant/internal/aec"
)

func main() {
	far := flag.String("far", "", "what the speaker plays (wav)")
	near := flag.String("near", "", "what the user says over it (wav)")
	delay := flag.Int("delay", 300, "ms from the playback to the microphone")
	tail := flag.Int("tail", 250, "ms until the room's echo is 60 dB down")
	echo := flag.Float64("echo", 0, "the echo's level against the user's voice at the microphone, dB")
	clip := flag.Float64("clip", 0, "the speaker's distortion: 0 none, 1 strong")
	noise := flag.Float64("noise", -60, "the room's noise, dB of full scale")
	at := flag.Float64("at", 8, "the user starts after this many seconds, again every 8 s")
	drift := flag.Float64("drift", 0, "the speaker's clock against the microphone's, ppm")
	each := flag.Bool("v", false, "a line for every second")
	flag.Parse()

	var mic, ref, user []float32
	out := flag.Arg(0)
	if *far == "" {
		ch := read(flag.Arg(0))
		if len(ch) < 2 {
			log.Fatal("need a recording with microphone and playback")
		}
		mic, ref, out = ch[0], ch[1], flag.Arg(1)
	} else {
		ref = read(*far)[0]
		for len(ref) < 30*aec.Rate {
			ref = append(ref, ref...)
		}
		if *near != "" {
			user = make([]float32, len(ref))
			voice := read(*near)[0]
			for start := int(*at * aec.Rate); start+len(voice) < len(user); start += 8 * aec.Rate {
				copy(user[start:], voice)
			}
		}
		mic = room(ref, user, *delay, *tail, *echo, *clip, *noise, *drift)
	}
	cfg := aec.Full
	cfg.Background = false
	c := aec.New(cfg)
	cleaned := make([]float32, len(mic))
	const step = 320
	began, open := time.Now(), false
	for i := 0; i+step <= len(mic); i += step {
		c.Process(mic[i:i+step], ref[i:i+step], cleaned[i:i+step])
		if *each && c.Ready() != open {
			open = !open
			fmt.Printf("%6.2f s  microphone open while the speaker plays: %v\n", float64(i)/aec.Rate, open)
		}
		if sec := i / aec.Rate; *each && i%aec.Rate == 0 && sec > 0 {
			from := i - aec.Rate
			line := fmt.Sprintf("%3d s  mic %6.1f dB  cleaned %6.1f dB  filter %5.1f dB  delay %4d ms  ready %v", sec,
				level(mic[from:i]), level(cleaned[from:i]), c.Reduction(), c.Delay()*1000/aec.Rate, c.Ready())
			if user != nil {
				line += fmt.Sprintf("  user %6.1f dB", level(user[from:i]))
			}
			fmt.Println(line)
		}
	}
	took := time.Since(began)
	fmt.Printf("%.1f s of audio in %v\n", float64(len(mic))/aec.Rate, took.Round(time.Millisecond))
	summary(mic, cleaned, user)
	if out != "" {
		if err := os.WriteFile(out, aec.WAV(mic, ref, cleaned), 0o600); err != nil {
			log.Fatal(err)
		}
	}
}

// room: ref through a speaker and a room into the microphone, with the user's voice on top.
func room(ref, user []float32, delay, tail int, echoDB, clip, noiseDB, drift float64) []float32 {
	rng := rand.New(rand.NewSource(1))
	n := tail * aec.Rate / 1000
	ir := make([]float64, n)
	for i := range ir {
		ir[i] = rng.NormFloat64() * math.Exp(-6.9*float64(i)/float64(n)) * 0.25
	}
	ir[0] = 1
	play := make([]float64, len(ref))
	for i := range play {
		pos := float64(i) * (1 + drift/1e6)
		k := int(pos)
		if k+1 >= len(ref) {
			break
		}
		v := float64(ref[k]) + (float64(ref[k+1])-float64(ref[k]))*(pos-float64(k))
		if clip > 0 {
			v = math.Tanh(v*3*clip) / (3 * clip)
		}
		play[i] = v
	}
	mic := make([]float32, len(ref))
	var sum float64
	for i := range mic {
		v, from := 0.0, i-delay*aec.Rate/1000
		for k, h := range ir {
			if from-k < 0 {
				break
			}
			v += h * play[from-k]
		}
		mic[i] = float32(v)
		sum += v * v
	}
	// the user speaks at about -35 dB of full scale: a few metres away
	want := math.Pow(10, (-35+echoDB)/20)
	scale := float32(want / math.Sqrt(sum/float64(len(mic))))
	var us float32
	if user != nil {
		var p, c float64
		for _, v := range user {
			if v != 0 {
				p, c = p+float64(v*v), c+1
			}
		}
		us = float32(math.Pow(10, -35.0/20) / math.Sqrt(p/c))
	}
	hiss := math.Pow(10, noiseDB/20)
	for i := range mic {
		mic[i] = mic[i]*scale + float32(rng.NormFloat64()*hiss)
		if user != nil {
			user[i] *= us
			mic[i] += user[i]
		}
	}
	return mic
}

// summary: from the tenth second on, the echo left where only the speaker talks, and how well the
// user's voice comes through where both talk.
func summary(mic, cleaned, user []float32) {
	const frame = aec.Rate / 2
	var before, after, voice, wrong, n, worst float64
	worst = -200
	for i := 10 * aec.Rate; i+frame+aec.Latency <= len(mic); i += frame {
		c := cleaned[i+aec.Latency : i+aec.Latency+frame]
		if user == nil || level(user[i:i+frame]) < -100 {
			before, after, n = before+energy(mic[i:i+frame]), after+energy(c), n+frame
			worst = max(worst, level(c))
			continue
		}
		for k, v := range user[i : i+frame] {
			voice, wrong = voice+float64(v*v), wrong+float64((c[k]-v)*(c[k]-v))
		}
	}
	fmt.Printf("only the speaker: %.1f dB at the microphone, %.1f dB cleaned, at most %.1f dB in half a second\n",
		10*math.Log10(before/n+1e-12), 10*math.Log10(after/n+1e-12), worst)
	if voice > 0 {
		fmt.Printf("both talk: the user's voice %.1f dB above what is not it\n", 10*math.Log10(voice/wrong))
	}
}

func energy(x []float32) float64 {
	var s float64
	for _, v := range x {
		s += float64(v * v)
	}
	return s
}

func level(x []float32) float64 {
	return 10 * math.Log10(energy(x)/float64(len(x))+1e-12)
}

// read: a 16-bit wav's channels at 16 kHz.
func read(path string) [][]float32 {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	if len(b) < 44 || string(b[:4]) != "RIFF" {
		log.Fatalf("%s: no wav", path)
	}
	channels, rate := 1, aec.Rate
	var data []byte
	for p := 12; p+8 <= len(b); {
		size := min(int(binary.LittleEndian.Uint32(b[p+4:])), len(b)-p-8)
		body := b[p+8 : p+8+size]
		switch string(b[p : p+4]) {
		case "fmt ":
			channels, rate = int(binary.LittleEndian.Uint16(body[2:])), int(binary.LittleEndian.Uint32(body[4:]))
		case "data":
			data = body
		}
		p += 8 + size + size%2
	}
	frames := len(data) / 2 / channels
	out := make([][]float32, channels)
	for c := range out {
		at := func(i int) float64 {
			return float64(int16(binary.LittleEndian.Uint16(data[(min(i, frames-1)*channels+c)*2:]))) / 32768
		}
		out[c] = make([]float32, frames*aec.Rate/rate)
		for i := range out[c] {
			pos := float64(i) * float64(rate) / aec.Rate
			k := int(pos)
			out[c][i] = float32(at(k) + (at(k+1)-at(k))*(pos-float64(k)))
		}
	}
	return out
}
