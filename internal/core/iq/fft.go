// SPDX-License-Identifier: AGPL-3.0-or-later

// Package iq measures the modulation fingerprint of a short complex-baseband
// capture: bandwidths, envelope statistics, FSK levels and deviation, symbol
// rate, PSK order, OFDM symbol length and carrier presence.
package iq

import (
	"math"
	"math/bits"
	"math/cmplx"
)

// fft computes an in-place radix-2 FFT; len(x) must be a power of two.
func fft(x []complex128) {
	n := len(x)
	if n <= 1 {
		return
	}
	shift := 64 - bits.TrailingZeros(uint(n))
	for i := 0; i < n; i++ {
		j := int(bits.Reverse64(uint64(i)) >> shift)
		if j > i {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		w := cmplx.Exp(complex(0, -2*math.Pi/float64(size)))
		for start := 0; start < n; start += size {
			wk := complex(1, 0)
			for k := 0; k < half; k++ {
				a, b := x[start+k], x[start+k+half]*wk
				x[start+k], x[start+k+half] = a+b, a-b
				wk *= w
			}
		}
	}
}

func nextPow2(n int) int {
	p := 1
	for p < n {
		p <<= 1
	}
	return p
}

// powerSpectrum returns |FFT|^2 of the real or complex series, zero padded to a power of two (at most maxN).
func powerSpectrum(x []complex128, maxN int) []float64 {
	n := min(nextPow2(len(x)), maxN)
	buf := make([]complex128, n)
	copy(buf, x)
	fft(buf)
	out := make([]float64, n)
	for i, v := range buf {
		out[i] = real(v)*real(v) + imag(v)*imag(v)
	}
	return out
}

// lineIn finds the strongest spectral line of a power spectrum between loHz and
// hiHz and returns its frequency and how far it stands above its local
// neighbourhood (dB). Comparing locally keeps a broad continuum from reading as a line.
func lineIn(ps []float64, fs, loHz, hiHz float64) (hz, db float64) {
	n := len(ps)
	res := fs / float64(n)
	a, b := max(1, int(loHz/res)), min(n/2-1, int(hiHz/res))
	if b-a < 8 {
		return 0, 0
	}
	best, bi := -1.0, a
	for i := a; i <= b; i++ {
		if ps[i] > best {
			best, bi = ps[i], i
		}
	}
	if best <= 0 {
		return 0, 0
	}
	off := 0.0
	if bi > 0 && bi < n/2-1 {
		l, c, r := math.Log(ps[bi-1]+1e-30), math.Log(ps[bi]+1e-30), math.Log(ps[bi+1]+1e-30)
		if d := l - 2*c + r; d < 0 {
			off = 0.5 * (l - r) / d
		}
	}
	return (float64(bi) + off) * res, lineDb(ps, bi)
}

// lineDb is bin i over the median of the bins 4..64 away from it on both sides.
func lineDb(ps []float64, i int) float64 {
	n := len(ps)
	var nb []float64
	for d := 4; d <= 64; d++ {
		nb = append(nb, ps[(i+d)%n], ps[(i-d+n)%n])
	}
	m := median(nb)
	if m <= 0 {
		return 60
	}
	return 10 * math.Log10(ps[i]/m)
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	c := append([]float64(nil), v...)
	sortFloats(c)
	return c[len(c)/2]
}

func percentile(v []float64, q float64) float64 {
	if len(v) == 0 {
		return 0
	}
	c := append([]float64(nil), v...)
	sortFloats(c)
	return c[int(q*float64(len(c)-1)+0.5)]
}
