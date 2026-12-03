package main

import (
	"strings"
	"testing"
	"time"

	"echo-assistant/internal/peer"
)

// A silent Echo is reported once and logged as back; a phone or Fire TV stick (mobile) never.
func TestCheckMissing(t *testing.T) {
	now := time.Now()
	old := now.Add(-missingAfter - 3*time.Minute)
	known, reported := map[string]seenPeer{}, map[string]bool{}
	var told []string
	tell := func(s string) { told = append(told, s) }

	// First heard: all three, long ago (the clock of the test), then silent.
	checkMissing([]peer.Peer{{Name: "Echo1", Seen: old}, {Name: "Phone", Seen: old, Mobile: true},
		{Name: "TV", Seen: old, Mobile: true}}, known, reported, now, tell)
	if len(told) != 1 || !strings.Contains(told[0], "„Echo1“") || strings.Contains(told[0], "Der Echo") {
		t.Fatalf("told %q: want one report, for Echo1 only", told)
	}
	// Once only.
	checkMissing(nil, known, reported, now.Add(time.Minute), tell)
	if len(told) != 1 {
		t.Errorf("reported again: %q", told)
	}
	// Back: the flag is reset, a new silence is reported again.
	checkMissing([]peer.Peer{{Name: "Echo1", Seen: now}}, known, reported, now, tell)
	if reported["Echo1"] {
		t.Error("Echo1 still reported after it came back")
	}
	checkMissing(nil, known, reported, now.Add(missingAfter+time.Minute), tell)
	if len(told) != 2 {
		t.Errorf("second silence: told %q", told)
	}
}
