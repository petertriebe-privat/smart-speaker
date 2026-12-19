package aec

import (
	"math"
	"math/bits"
)

// fft: an in-place radix-2 FFT of complex64 (the 32-bit ARM's NEON has no float64).
type fft struct {
	n       int
	twiddle []complex64
}

func newFFT(n int) *fft {
	f := &fft{n: n, twiddle: make([]complex64, n/2)}
	for k := range f.twiddle {
		s, c := math.Sincos(-2 * math.Pi * float64(k) / float64(n))
		f.twiddle[k] = complex(float32(c), float32(s))
	}
	return f
}

func (f *fft) forward(x []complex64) {
	shift := 64 - bits.TrailingZeros(uint(f.n))
	for i := range x {
		if j := int(bits.Reverse64(uint64(i)) >> shift); j > i {
			x[i], x[j] = x[j], x[i]
		}
	}
	for i := 0; i+1 < len(x); i += 2 {
		x[i], x[i+1] = x[i]+x[i+1], x[i]-x[i+1]
	}
	for half := 2; half < f.n; half *= 2 {
		step := f.n / (2 * half)
		for start := 0; start < f.n; start += 2 * half {
			a, b := x[start:start+half], x[start+half:start+2*half]
			for k := range a {
				t := b[k] * f.twiddle[k*step]
				a[k], b[k] = a[k]+t, a[k]-t
			}
		}
	}
}

// inverse without the division by n.
func (f *fft) inverse(x []complex64) {
	for i, v := range x {
		x[i] = complex(real(v), -imag(v))
	}
	f.forward(x)
	for i, v := range x {
		x[i] = complex(real(v), -imag(v))
	}
}

// realPair: the spectra (bins 0..n/2) of two real signals with one transform.
func (f *fft) realPair(a, b []float32, work, specA, specB []complex64) {
	for i := range work {
		work[i] = complex(a[i], b[i])
	}
	f.forward(work)
	for k := range specA {
		p, q := work[k], work[(f.n-k)%f.n]
		q = complex(real(q), -imag(q))
		specA[k] = (p + q) * 0.5
		d := p - q // = 2i * B
		specB[k] = complex(imag(d)*0.5, -real(d)*0.5)
	}
}

// inversePair: two real signals from their spectra with one transform, scaled by 1/n.
func (f *fft) inversePair(specA, specB, work []complex64, a, b []float32) {
	half := f.n / 2
	for k := 0; k <= half; k++ {
		p, q := specA[k], specB[k]
		iq := complex(-imag(q), real(q))
		work[k] = p + iq
		if k > 0 && k < half {
			work[f.n-k] = complex(real(p)+imag(q), real(q)-imag(p))
		}
	}
	// the spectra of real signals are real here
	work[0] = complex(real(specA[0]), real(specB[0]))
	work[half] = complex(real(specA[half]), real(specB[half]))
	f.inverse(work)
	scale := 1 / float32(f.n)
	for i, v := range work {
		a[i], b[i] = real(v)*scale, imag(v)*scale
	}
}
