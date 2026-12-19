package aec

import "math"

// The echo's delay: a Bluetooth speaker plays a quarter of a second or more later than the codec,
// and nobody reports how much. The cross-correlation of the playback and the microphone with
// whitened spectra (GCC-PHAT) has a sharp peak there, whoever else talks in the room.
const (
	searchSpan   = 1 << 14 // samples of the microphone per search, and the longest delay: 1.02 s at 16 kHz
	searchFFT    = 2 * searchSpan
	searchKeep   = 0.6 // of the earlier searches' cross-spectrum
	searchSure   = 14  // peak over the correlation's rms: taken at once
	searchLikely = 8   // taken when two searches in a row agree
	searchAgree  = 48  // samples
)

type delaySearch struct {
	rate         int
	fft          *fft
	work         []complex64
	mic, ref     []float32
	specM, specR []complex64
	cross        []complex64
	last         int // the previous likely peak, -1 = none
}

func newDelaySearch(rate int) *delaySearch {
	return &delaySearch{rate: rate, fft: newFFT(searchFFT), work: make([]complex64, searchFFT),
		mic: make([]float32, searchFFT), ref: make([]float32, searchFFT),
		specM: make([]complex64, searchSpan+1), specR: make([]complex64, searchSpan+1),
		cross: make([]complex64, searchSpan+1), last: -1}
}

func (s *delaySearch) reset() {
	clear(s.cross)
	s.last = -1
}

// find: s.mic holds the latest searchSpan samples in its second half (the first is silence),
// s.ref the latest searchFFT samples. Returns the delay, -1 while unsure.
func (s *delaySearch) find() int {
	s.fft.realPair(s.mic, s.ref, s.work, s.specM, s.specR)
	lo, hi := 200*searchFFT/s.rate, 6000*searchFFT/Rate
	for k := lo; k < hi; k++ {
		m, r := s.specM[k], s.specR[k]
		c := m * complex(real(r), -imag(r))
		a := float32(math.Sqrt(float64(real(c)*real(c) + imag(c)*imag(c))))
		if a > 0 {
			c = complex(real(c)/a, imag(c)/a)
		}
		s.cross[k] = s.cross[k]*searchKeep + c
	}
	clear(s.work)
	for k := lo; k < hi; k++ {
		s.work[k] = s.cross[k]
		s.work[searchFFT-k] = complex(real(s.cross[k]), -imag(s.cross[k]))
	}
	s.fft.inverse(s.work)
	peak, at, sum := float32(0), 0, 0.0
	for i := 0; i < searchSpan; i++ {
		v := real(s.work[i])
		sum += float64(v) * float64(v)
		if v < 0 { // a speaker may be wired the other way round
			v = -v
		}
		if v > peak {
			peak, at = v, i
		}
	}
	ratio := float64(peak) / math.Sqrt(sum/searchSpan+1e-30)
	agreed := s.last >= 0 && at-s.last < searchAgree && s.last-at < searchAgree
	s.last = -1
	if ratio >= searchLikely {
		s.last = at
	}
	if ratio >= searchSure || ratio >= searchLikely && agreed {
		return at
	}
	return -1
}
