// SPDX-License-Identifier: AGPL-3.0-or-later

package iq

import "math"

// ampKurt measures E|s|^4 / (E|s|^2)^2 of the symbols of a linearly modulated
// signal: 1 for any PSK (one ring), 1.32 for 16-QAM, 1.38 for 64-QAM. The xⁿ
// lines cannot tell QPSK from QAM (both show the 4th-power line); the spread of
// the symbol amplitudes can.
//
// y is matched filtered (root raised cosine, roll-off 0.35, the most common one),
// sampled once per symbol at the instant of greatest energy, chosen afresh every
// block of symbols so that a slightly wrong rate does not drift out of the eye,
// and the noise's share of the moments is taken out (noiseVar: per-sample
// variance of the noise in y). 0 means not measurable.
func ampKurt(y []complex128, on []bool, fs, rate, noiseVar float64) float64 {
	sps := fs / rate
	if rate <= 0 || sps < 2 || sps > 160 {
		return 0
	}
	const span, alpha, block, phases = 6, 0.35, 32, 16
	h := rrc(sps, alpha, span)
	half := len(h) / 2
	if len(y) < len(h)+4*block*int(sps) {
		return 0
	}
	z := make([]complex128, len(y))
	for n := half; n < len(y)-half; n++ {
		var acc complex128
		for k, hk := range h {
			acc += y[n+half-k] * complex(hk, 0)
		}
		z[n] = acc
	}
	at := func(t float64) (complex128, bool) {
		i := int(t)
		if i < half || i+1 >= len(y)-half || !on[i] || !on[i+1] {
			return 0, false
		}
		fr := t - float64(i)
		return z[i]*complex(1-fr, 0) + z[i+1]*complex(fr, 0), true
	}
	var m2, m4 float64
	cnt := 0
	blockLen := float64(block) * sps
	for start := float64(half); start+blockLen+sps < float64(len(y)-half); start += blockLen {
		best, bestE := 0.0, -1.0
		for p := 0; p < phases; p++ {
			off := float64(p) * sps / phases
			e := 0.0
			for k := 0; k < block; k++ {
				if v, ok := at(start + off + float64(k)*sps); ok {
					e += real(v)*real(v) + imag(v)*imag(v)
				}
			}
			if e > bestE {
				best, bestE = off, e
			}
		}
		for k := 0; k < block; k++ {
			if v, ok := at(start + best + float64(k)*sps); ok {
				p := real(v)*real(v) + imag(v)*imag(v)
				m2 += p
				m4 += p * p
				cnt++
			}
		}
	}
	if cnt < 200 {
		return 0
	}
	m2 /= float64(cnt)
	m4 /= float64(cnt)
	// Complex Gaussian noise of variance N: E|s+n|^2 = S+N, E|s+n|^4 = E|s|^4 + 4SN + 2N².
	// The matched filter has unit energy, so the noise keeps its per-sample variance.
	N := noiseVar
	S := m2 - N
	if S < 0.5*m2 { // the noise would dominate the correction
		return 0
	}
	return (m4 - 4*S*N - 2*N*N) / (S * S)
}

// rrc returns root raised cosine taps for sps samples per symbol, spanning
// ±span symbols, scaled to unit energy.
func rrc(sps, alpha float64, span int) []float64 {
	half := int(math.Ceil(float64(span) * sps))
	h := make([]float64, 2*half+1)
	e := 0.0
	for i := range h {
		t := float64(i-half) / sps
		var v float64
		switch {
		case t == 0:
			v = 1 - alpha + 4*alpha/math.Pi
		case math.Abs(math.Abs(4*alpha*t)-1) < 1e-9:
			v = alpha / math.Sqrt2 * ((1+2/math.Pi)*math.Sin(math.Pi/(4*alpha)) + (1-2/math.Pi)*math.Cos(math.Pi/(4*alpha)))
		default:
			v = (math.Sin(math.Pi*t*(1-alpha)) + 4*alpha*t*math.Cos(math.Pi*t*(1+alpha))) /
				(math.Pi * t * (1 - 16*alpha*alpha*t*t))
		}
		h[i] = v
		e += v * v
	}
	for i := range h {
		h[i] /= math.Sqrt(e)
	}
	return h
}
