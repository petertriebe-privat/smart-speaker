package live

import (
	"testing"
	"time"
)

type talking struct{ line }

func (*talking) Speaking(time.Duration) bool { return true }

// The echo gate mutes the microphone while the assistant talks, unless the echo is cancelled.
func TestGateOpensWhileTheEchoIsCancelled(t *testing.T) {
	cancelled := false
	s := &Session{opts: Options{EchoCancelled: func() bool { return cancelled }}}
	s.current.Store(&Request{Phone: true, Line: &talking{}})
	s.SetEchoGate(true)
	if !s.gateClosed() {
		t.Error("open while the assistant hears itself")
	}
	cancelled = true
	if s.gateClosed() {
		t.Error("closed although the echo is gone: no interrupting")
	}
	cancelled, s.opts.EchoCancelled = false, nil
	if !s.gateClosed() {
		t.Error("a device without cancellation lost its gate")
	}
}
