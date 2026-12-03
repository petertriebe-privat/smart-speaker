package memory

import (
	"testing"
	"time"

	"echo-assistant/internal/prompts"
)

func TestEvidenceDays(t *testing.T) {
	times := map[string]bool{"2026-10-01 10:00": true, "2026-10-02 16:28": true, "2026-10-02 18:00": true}
	got := evidenceDays([]string{"[2026-10-01 10:00]", " 2026-10-02 16:28 ", "2026-10-02 18:00", "2026-10-05 09:00", "short"}, times)
	if got != 2 {
		t.Errorf("evidenceDays = %d, want 2", got)
	}
}

func TestDreamChange(t *testing.T) {
	if got := dreamChange(200, 150); got != "200 → 150 (-25 %)" {
		t.Error(got)
	}
	if got := dreamChange(0, 3); got != "0 → 3" {
		t.Error(got)
	}
}

func TestAddKeywords(t *testing.T) {
	got := addKeywords([]string{"a"}, "a, b, , c")
	if len(got) != 3 || got[1] != "b" || got[2] != "c" {
		t.Errorf("got %v", got)
	}
}

// A secondary's memory is a stale copy: it never dreams at night, the primary does.
func TestDreamOnlyOnPrimary(t *testing.T) {
	saved := ArchiveWritable
	defer func() { ArchiveWritable, dreamLastDay = saved, -1 }()
	m := &Memory{idle: true}
	m.core.normalize()
	night := time.Date(2026, 11, 29, prompts.Int("DREAM_HOUR", 3), 0, 0, 0, time.Local)
	dreamLastDay = 0
	ArchiveWritable = func() bool { return false }
	if m.dreamDueAt(night) {
		t.Error("a secondary dreams at night")
	}
	ArchiveWritable = func() bool { return true }
	if !m.dreamDueAt(night) {
		t.Error("the primary does not dream at night")
	}
	if m.dreamDueAt(night.Add(-time.Hour)) {
		t.Error("the primary dreams outside DREAM_HOUR")
	}
}
