package live

import (
	"testing"
	"time"
)

// AskedAt: a run's own delegation is no answer of the user's, nor is a late piece of the transcript.
func TestAskedAt(t *testing.T) {
	at := func(s int) time.Time { return time.Date(2030, 1, 1, 0, 0, s, 0, time.UTC) }
	s := &Session{}
	s.delegatedAt = at(1)
	if !s.AskedAt().IsZero() {
		t.Error("nobody has said anything")
	}
	s.userAt = at(3) // late: the delegation of second 1 answers what came before
	if s.AskedAt() != at(1) {
		t.Errorf("late transcript: %v", s.AskedAt())
	}
	s.delegatedAt = at(4)
	if s.AskedAt() != at(3) {
		t.Errorf("answer: %v", s.AskedAt())
	}
}
