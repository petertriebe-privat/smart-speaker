package aec

import "encoding/binary"

// WAV: the channels (-1..1, equally long) as a 16-bit wav at Rate.
func WAV(ch ...[]float32) []byte {
	size := len(ch[0]) * len(ch) * 2
	b := make([]byte, 0, 44+size)
	b = binary.LittleEndian.AppendUint32(append(b, "RIFF"...), uint32(36+size))
	b = binary.LittleEndian.AppendUint32(append(b, "WAVEfmt "...), 16)
	b = binary.LittleEndian.AppendUint16(b, 1)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(ch)))
	b = binary.LittleEndian.AppendUint32(b, Rate)
	b = binary.LittleEndian.AppendUint32(b, uint32(Rate*len(ch)*2))
	b = binary.LittleEndian.AppendUint16(b, uint16(len(ch)*2))
	b = binary.LittleEndian.AppendUint16(b, 16)
	b = binary.LittleEndian.AppendUint32(append(b, "data"...), uint32(size))
	for i := range ch[0] {
		for _, c := range ch {
			b = binary.LittleEndian.AppendUint16(b, uint16(int16(max(-1, min(1, c[i]))*32767)))
		}
	}
	return b
}
