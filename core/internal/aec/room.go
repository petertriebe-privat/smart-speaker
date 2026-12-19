package aec

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
)

// What the filter has learned about the room, for after a restart. Only for a device whose delay is
// fixed: a searched one is another at the next start.

const roomVersion = 1

type roomHeader struct {
	Magic                           [4]byte
	Version, Rate, Partitions, Bins uint32
	Reduction                       float32
}

func (c *Canceller) roomHeader() roomHeader {
	return roomHeader{Magic: [4]byte{'R', 'O', 'O', 'M'}, Version: roomVersion, Rate: uint32(c.cfg.Rate),
		Partitions: uint32(c.cfg.Partitions), Bins: bins}
}

// Room: what it knows now, nil when that is not good enough to keep.
func (c *Canceller) Room() []byte {
	if c.cfg.Delay < 0 || !c.Ready() {
		return nil
	}
	h := c.roomHeader()
	h.Reduction = float32(c.best)
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, h) // a bytes.Buffer does not fail
	for i := range c.w {
		binary.Write(&b, binary.LittleEndian, c.w[i])
		binary.Write(&b, binary.LittleEndian, c.p[i])
	}
	return binary.LittleEndian.AppendUint32(b.Bytes(), crc32.ChecksumIEEE(b.Bytes()))
}

// SetRoom takes what Room gave before the restart. As after a pause it has to prove itself before
// the microphone stays open: the speaker may stand somewhere else now.
func (c *Canceller) SetRoom(data []byte) error {
	want := c.roomHeader()
	if c.cfg.Delay < 0 || len(data) != binary.Size(want)+c.cfg.Partitions*bins*12+4 {
		return errors.New("not this canceller's room")
	}
	body := data[:len(data)-4]
	if crc32.ChecksumIEEE(body) != binary.LittleEndian.Uint32(data[len(body):]) {
		return errors.New("the room's file is damaged")
	}
	r := bytes.NewReader(body)
	var h roomHeader
	binary.Read(r, binary.LittleEndian, &h) // the length is right
	best := float64(h.Reduction)
	h.Reduction = 0
	if h != want || math.IsNaN(best) || best < readyERLE {
		return errors.New("not this canceller's room")
	}
	c.resetFilter()
	for i := range c.w {
		binary.Read(r, binary.LittleEndian, c.w[i])
		binary.Read(r, binary.LittleEndian, c.p[i])
	}
	c.best, c.ready = best, true
	c.Pause()
	return nil
}
