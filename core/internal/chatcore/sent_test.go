package chatcore

import (
	"strings"
	"testing"

	"echo-assistant/internal/store"
)

func TestSentKeepsTheNewest(t *testing.T) {
	dir := store.Dir
	store.Dir = t.TempDir()
	defer func() { store.Dir = dir }()
	m := &Manager{Label: "Test", File: "test.json"}
	m.Sent("b", "other person")
	for _, text := range []string{"n1", "n2", "n3", "n4", "n5", "n6", strings.Repeat("x", 5000)} {
		m.Sent("a", text)
	}
	note, seen := m.Unseen(m.Of("a"))
	if strings.Contains(note, "n2") || !strings.Contains(note, "n3") || strings.Contains(note, "other") || len(note) > 2000 {
		t.Errorf("note: %q", note)
	}
	m.Sent("a", "meanwhile")
	seen()
	if note, _ = m.Unseen(m.Of("a")); !strings.Contains(note, "meanwhile") || strings.Contains(note, "n6") {
		t.Errorf("after the answer: %q", note)
	}
	if note, _ = m.Unseen(m.Of("b")); !strings.Contains(note, "other person") {
		t.Errorf("the other person's: %q", note)
	}
}
