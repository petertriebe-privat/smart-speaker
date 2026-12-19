// Command voicecompare plays the same recordings to several voice profiles at once and shows what
// each makes of them: who said what when, which tools ran, what it cost in time. The models and the
// backend are the real ones (paid: a minute of each profile); the house is a stand-in.
//
//	go run ./cmd/voicecompare -secrets ../local/secrets.h -profiles gpt-live,duplex-concierge-7 \
//	    -seconds 30 -out <directory> hello.wav@1 light.wav@12
//
// The recordings are 16-bit mono WAV; @ is the second they begin at. -out gets a stereo WAV per
// profile: the user on the left, the assistant on the right.
package main

import (
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"echo-assistant/internal/agent"
	"echo-assistant/internal/assistant"
	"echo-assistant/internal/audio"
	"echo-assistant/internal/live"
	"echo-assistant/internal/netx"
	"echo-assistant/internal/openai"
	"echo-assistant/internal/tools"
	"echo-assistant/internal/voiceprofile"
)

const rate = audio.SpeakerRate

var (
	secrets  = flag.String("secrets", "../local/secrets.h", "OPENAI_API_KEY and GEMINI_API_KEY as #define lines")
	profiles = flag.String("profiles", "gpt-live,duplex-concierge-7,live1-concierge-7", "ids, comma separated")
	seconds  = flag.Int("seconds", 30, "length of the conversation")
	out      = flag.String("out", "", "directory for the recordings")
	notes    = flag.String("notes", "", "a file with the household's notes for the instructions")
	slow     = flag.Duration("slow", 300*time.Millisecond, "how long the stand-in house takes for a tool")
)

func main() {
	flag.Parse()
	user, err := mix(flag.Args(), *seconds*rate)
	if err != nil || flag.NArg() == 0 {
		log.Fatalf("recordings: %v (file.wav@second …)", err)
	}
	openai.APIKey = secret("OPENAI_API_KEY")
	netx.TimeSynced = true
	if *notes != "" {
		data, err := os.ReadFile(*notes)
		if err != nil {
			log.Fatal(err)
		}
		assistant.Notes = func(bool, string) string { return string(data) }
	}
	if os.Getenv("VERBOSE") == "" {
		log.SetOutput(discard{})
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, id := range strings.Split(*profiles, ",") {
		p, ok := voiceprofile.Find(voiceprofile.List(nil), id)
		if !ok {
			fmt.Printf("no profile %q\n", id)
			continue
		}
		wg.Go(func() {
			report := talk(p, user)
			mu.Lock()
			defer mu.Unlock()
			fmt.Printf("=== %s\n%s\n", p.ID, report)
		})
	}
	wg.Wait()
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func secret(name string) string {
	data, err := os.ReadFile(*secrets)
	if err != nil {
		log.Fatal(err)
	}
	if m := regexp.MustCompile(`(?m)^\s*#define\s+` + name + `\s+"([^"]+)"`).FindSubmatch(data); m != nil {
		return string(m[1])
	}
	return ""
}

// recorder is the line: it keeps what is spoken, at the time it would be heard.
type recorder struct {
	mu     sync.Mutex
	start  time.Time
	ends   time.Time
	loudAt time.Time
	pcm    []int16
}

func (r *recorder) Queue(pcm []int16) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := time.Now(); r.ends.Before(now) {
		r.ends = now
	}
	if at := int(r.ends.Sub(r.start) * rate / time.Second); at >= 0 && at < len(r.pcm) {
		copy(r.pcm[at:], pcm)
	}
	r.ends = r.ends.Add(time.Duration(len(pcm)) * time.Second / rate)
	for _, v := range pcm {
		if v > 500 {
			r.loudAt = r.ends
			break
		}
	}
	return nil
}
func (r *recorder) Queued() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return max(0, time.Until(r.ends))
}
func (r *recorder) Speaking(tail time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Now().Before(r.loudAt.Add(tail))
}
func (r *recorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if at := int(time.Since(r.start) * rate / time.Second); at >= 0 && at < len(r.pcm) {
		clear(r.pcm[at:])
	}
	r.ends, r.loudAt = time.Time{}, time.Time{}
}
func (r *recorder) Tone(float64, int, float64) {}

func talk(p voiceprofile.Profile, user []int16) string {
	rec := &recorder{pcm: make([]int16, len(user)), start: time.Now()}
	var mu sync.Mutex
	var lines []string
	at := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf("%6.1f  ", time.Since(rec.start).Seconds())+fmt.Sprintf(format, args...))
	}
	registry := &tools.Registry{}
	for _, t := range house(at) {
		registry.Add(t)
	}
	registry.Add(live.EndCallTool())
	var session *live.Session
	registry.Add(tools.Tool{Name: "own_voice", Channels: tools.Voice,
		Description: voiceprofile.ToolDescription(),
		Parameters:  `{"type":"object","additionalProperties":false,"properties":{"voice":{"type":"string"}},"required":[]}`,
		Run: func(args map[string]any, _ tools.Context) string {
			wanted, _ := args["voice"].(string)
			if wanted == "" {
				at("TOOL own_voice asked")
				return "Now " + session.Profile().Name + ". All: " + voiceprofile.Names()
			}
			q, _, ok := voiceprofile.Match(voiceprofile.List(nil), wanted, p)
			ok = ok && session.Switch(q)
			at("TOOL own_voice %q -> %s %v", wanted, q.ID, ok)
			if !ok {
				return "Not changed: no such voice, or several."
			}
			return "Voice is now " + q.Name + ". It takes over in about two seconds and speaks up itself: say nothing about it."
		}})
	worker := &agent.Agent{Registry: registry, Context: assistant.Context}
	options := func(req live.Request, thread *string) agent.Options {
		return agent.Options{Instructions: assistant.BackendInstructions(req), Thread: thread, Model: p.Backend, Effort: "low",
			Channel: tools.Voice, Conversation: session}
	}
	spoke := map[bool]string{}
	over := make(chan live.Ended, 1)
	session = live.New(live.Options{APIKey: openai.APIKey, GeminiKey: secret("GEMINI_API_KEY"), Profile: p, Label: p.ID, Voices: true}, live.Hooks{
		Instructions: assistant.LiveInstructions,
		Backend:      assistant.BackendInstructions,
		Delegate: func(req live.Request, task string, thread *string) string {
			at("backend gets %q", task)
			return worker.Run(task, options(req, thread))
		},
		Listen: func(req live.Request, heard string, thread *string, onTool func(string)) string {
			at("backend hears %q", heard)
			o := options(req, thread)
			o.Instructions += live.ListenInstructions
			o.OnTool = onTool
			answer := worker.Run(heard, o)
			at("backend says %q", answer)
			return answer
		},
		OnWords: func(user bool, line string) {
			mu.Lock()
			known := spoke[user]
			spoke[user] = line
			mu.Unlock()
			if known == "" || !strings.HasPrefix(line, known) {
				known = ""
			}
			if added := strings.TrimSpace(line[len(known):]); added != "" {
				at("%s %s", map[bool]string{true: "USER", false: "    ASSISTANT"}[user], added)
			}
		},
		OnProfile: func(q voiceprofile.Profile, err error) {
			if err != nil {
				at("%s cannot be reached: %v; %s answers", p.ID, err, q.ID)
			} else if q.ID != p.ID {
				at("%s goes on", q.ID)
			}
		},
		OnError: func(message string) { at("ERROR %s", message) },
		OnOver:  func(e live.Ended) { over <- e },
	}, registry, audio.NewSpeaker(300), nil)

	session.Start(live.Request{Phone: true, Line: rec, Reason: "The user called you up to talk; wait for them to speak."})
	if !session.WaitLive(12 * time.Second) {
		return "no connection\n" + strings.Join(lines, "\n")
	}
	mu.Lock()
	rec.mu.Lock()
	rec.start = time.Now()
	rec.mu.Unlock()
	mu.Unlock()
	const chunk = rate / 50
	for i := 0; i+chunk <= len(user) && session.Open(); i += chunk {
		time.Sleep(time.Until(rec.start.Add(time.Duration(i) * time.Second / rate)))
		session.FeedLine(user[i : i+chunk])
	}
	session.Close()
	select {
	case e := <-over:
		at("over, %d s billed", e.Seconds)
	case <-time.After(8 * time.Second):
	}
	if *out != "" {
		if err := writeStereo(filepath.Join(*out, p.ID+".wav"), user, rec.pcm); err != nil {
			at("%v", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	return strings.Join(lines, "\n")
}

// house: tools that only say they did it.
func house(at func(string, ...any)) []tools.Tool {
	tool := func(name, description, parameters, result string) tools.Tool {
		return tools.Tool{Name: name, Description: description, Parameters: parameters, Channels: tools.Voice,
			Run: func(args map[string]any, _ tools.Context) string {
				at("TOOL %s %v", name, args)
				time.Sleep(*slow)
				return result
			}}
	}
	return []tools.Tool{
		tool("set_light", "Switches the light of a room.", `{"type":"object","additionalProperties":false,"properties":`+
			`{"room":{"type":"string"},"on":{"type":"boolean"}},"required":["room","on"]}`, "Done."),
		tool("weather", "The weather forecast for a place.", `{"type":"object","additionalProperties":false,"properties":`+
			`{"place":{"type":"string"},"day":{"type":"string"}},"required":["place","day"]}`,
			"4 °C, rain from 14:00, wind from the north-west."),
	}
}

func mix(files []string, length int) ([]int16, error) {
	pcm := make([]int16, length)
	for i := range pcm { // a room is never digitally silent
		pcm[i] = int16(rand.IntN(41) - 20)
	}
	for _, f := range files {
		name, second, _ := strings.Cut(f, "@")
		from, _ := strconv.ParseFloat(second, 64)
		voice, err := readWAV(name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for i, v := range voice {
			if at := int(from*rate) + i; at < length {
				pcm[at] = int16(max(-32768, min(32767, int(pcm[at])+int(v))))
			}
		}
	}
	return pcm, nil
}

func readWAV(name string) ([]int16, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	if len(data) < 12 || string(data[:4]) != "RIFF" {
		return nil, errors.New("not a WAV file")
	}
	from := 0
	for i := 12; i+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[i+4:]))
		body := data[i+8 : min(len(data), i+8+size)]
		switch string(data[i : i+4]) {
		case "fmt ":
			if len(body) < 16 || binary.LittleEndian.Uint16(body[2:]) != 1 || binary.LittleEndian.Uint16(body[14:]) != 16 {
				return nil, errors.New("only 16-bit mono")
			}
			from = int(binary.LittleEndian.Uint32(body[4:]))
		case "data":
			if from == 0 {
				return nil, errors.New("no format")
			}
			pcm := make([]int16, len(body)/2*rate/from)
			for n := range pcm {
				pcm[n] = int16(binary.LittleEndian.Uint16(body[n*from/rate*2:]))
			}
			return pcm, nil
		}
		i += 8 + size + size%2
	}
	return nil, errors.New("no samples")
}

func writeStereo(name string, left, right []int16) error {
	size := len(left) * 4
	data := make([]byte, 0, 44+size)
	data = append(data, "RIFF"...)
	data = binary.LittleEndian.AppendUint32(data, uint32(36+size))
	data = append(data, "WAVEfmt "...)
	data = binary.LittleEndian.AppendUint32(data, 16)
	for _, v := range []uint16{1, 2} {
		data = binary.LittleEndian.AppendUint16(data, v)
	}
	data = binary.LittleEndian.AppendUint32(data, rate)
	data = binary.LittleEndian.AppendUint32(data, rate*4)
	for _, v := range []uint16{4, 16} {
		data = binary.LittleEndian.AppendUint16(data, v)
	}
	data = append(data, "data"...)
	data = binary.LittleEndian.AppendUint32(data, uint32(size))
	for i := range left {
		data = binary.LittleEndian.AppendUint16(data, uint16(left[i]))
		data = binary.LittleEndian.AppendUint16(data, uint16(right[i]))
	}
	return os.WriteFile(name, data, 0o644)
}
