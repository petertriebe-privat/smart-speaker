package live

import (
	"testing"
	"time"
)

func TestStallWatch(t *testing.T) {
	var w stallWatch
	t0 := time.Now()
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	w.packet(at(0), true, true)
	w.packet(at(100*time.Millisecond), true, false)  // in time
	w.packet(at(3*time.Second), true, true)          // 2.9 s with nothing to play: a stall
	w.packet(at(5*time.Second), true, false)         // late, but the speaker still had audio
	w.packet(at(5100*time.Millisecond), false, true) // silence
	w.packet(at(8*time.Second), true, true)          // after silence: a pause, no stall
	w.packet(at(50*time.Second), true, true)         // a new answer after a tool
	if n, d := w.summary(); n != 1 || d != 2900*time.Millisecond {
		t.Fatalf("%d stalls, %v", n, d)
	}
	w.idle() // Realtime: the answer is over
	w.packet(at(53*time.Second), true, true)
	if n, _ := w.summary(); n != 1 {
		t.Fatalf("after idle: %d stalls", n)
	}
	w.reset()
	if n, d := w.summary(); n != 0 || d != 0 {
		t.Fatalf("after reset: %d, %v", n, d)
	}
}
