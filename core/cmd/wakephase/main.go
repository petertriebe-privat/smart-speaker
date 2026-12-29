// wakephase runs the wake word detector over WAV files at several positions of its 30 ms grid: a clip that
// scores 0.07 at one position can score 0.99 a few milliseconds later, and a device hears it at a random one.
//
//	go run ./cmd/wakephase <model.tflite> <list>
//
// List lines: <pad ms at the end>|<wav>. Output: <wav>|<shift>|<max average 0..255 after the warm-up>
// tools/wakeword/phase_eval.py makes the list and compares models.
package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"echo-assistant/internal/wakeword"
)

const (
	grid, offsets  = 480, 6 // samples: 3 features of 10 ms per inference
	window, warmup = 5, 34  // as Detector: sliding window, warmupInferences
)

// pcm returns a WAV file's samples (16 kHz mono int16).
func pcm(path string) ([]int16, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 12 || string(b[8:12]) != "WAVE" {
		return nil, fmt.Errorf("%s: not a WAV", path)
	}
	for i := 12; i+8 <= len(b); {
		n := int(binary.LittleEndian.Uint32(b[i+4:]))
		d := b[i+8:]
		d = d[:min(n, len(d))]
		switch string(b[i : i+4]) {
		case "fmt ":
			if len(d) < 16 || binary.LittleEndian.Uint16(d) != 1 || binary.LittleEndian.Uint16(d[2:]) != 1 ||
				binary.LittleEndian.Uint32(d[4:]) != 16000 || binary.LittleEndian.Uint16(d[14:]) != 16 {
				return nil, fmt.Errorf("%s: 16 kHz mono int16 only", path)
			}
		case "data":
			s := make([]int16, len(d)/2)
			for k := range s {
				s[k] = int16(binary.LittleEndian.Uint16(d[2*k:]))
			}
			return s, nil
		}
		i += 8 + n + n%2
	}
	return nil, fmt.Errorf("%s: no data", path)
}

// peak is the highest average of the sliding window over the samples, with a fresh model.
func peak(model []byte, s []int16) (int, error) {
	m, err := wakeword.LoadModel(model)
	if err != nil {
		return 0, err
	}
	fe, at, runs, best := wakeword.NewFrontend(), 0, 0, 0
	var h [window]int
	for i := 0; i+160 <= len(s); i += 160 {
		fe.Process(s[i:i+160], func(v []uint16) {
			in := m.InputInt8()
			for k, val := range v {
				in[at*len(v)+k] = int8(max(-128, min(127, (int32(val)*256+333)/666-128)))
			}
			if at++; at < m.Stride() {
				return
			}
			at = 0
			h[runs%window] = int(m.Invoke())
			runs++
			sum := 0
			for _, q := range h {
				sum += q
			}
			if runs >= warmup {
				best = max(best, sum/window)
			}
		})
	}
	return best, nil
}

func run(modelPath, listPath string, w io.Writer) error {
	model, err := os.ReadFile(modelPath)
	if err != nil {
		return err
	}
	list, err := os.ReadFile(listPath)
	if err != nil {
		return err
	}
	out := bufio.NewWriter(w)
	defer out.Flush()
	for _, line := range strings.Split(strings.TrimSpace(string(list)), "\n") {
		p, path, _ := strings.Cut(strings.TrimSpace(line), "|")
		pad, err := strconv.Atoi(p)
		if err != nil {
			return fmt.Errorf("list line %q: %w", line, err)
		}
		x, err := pcm(path)
		if err != nil {
			return err
		}
		for o := 0; o < offsets; o++ {
			shift := min(o*grid/offsets, len(x)) // the clip's own first samples, once more in front
			s := append(append([]int16(nil), x[:shift]...), x...)
			best, err := peak(model, append(s, make([]int16, pad*16)...))
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "%s|%d|%d\n", path, shift, best)
		}
	}
	return nil
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: wakephase <model.tflite> <list>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
