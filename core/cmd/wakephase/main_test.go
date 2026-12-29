package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSilenceAtEveryPosition(t *testing.T) {
	dir := t.TempDir()
	var b bytes.Buffer
	b.WriteString("RIFF\x00\x00\x00\x00WAVEfmt ")
	data := make([]int16, 3*16000)
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(16000), uint32(32000), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(2*len(data)))
	_ = binary.Write(&b, binary.LittleEndian, data)
	wav, list := filepath.Join(dir, "a.wav"), filepath.Join(dir, "list")
	if err := os.WriteFile(wav, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(list, []byte("500|"+wav+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run("../../internal/wakeword/hey_jarvis.tflite", list, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != offsets {
		t.Fatalf("%d lines, want %d", len(lines), offsets)
	}
	for _, l := range lines {
		if !strings.HasSuffix(l, "|0") {
			t.Errorf("silence scores: %s", l)
		}
	}
}
