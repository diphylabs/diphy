// SPDX-License-Identifier: AGPL-3.0-or-later

package detect

import (
	"math"
	"sync"
)

// Margin returns how far (dB) above the noise floor estimate a bin must be for
// noise alone to get there with probability pfa, given the look the bin comes
// from: the mean of k FFT frames (peak false) or their maximum (peak true).
// Floor estimates sit near the lower quartile of the noise, so the margin is
// measured from there. k <= 0 (unknown) returns 0.
//
// With many frames the noise is smooth and the margin small (the configured
// threshold, which covers ripple and floor errors, then decides); with few,
// as from hackrf_sweep (k = 1), noise alone reaches 15-20 dB above the floor
// somewhere in every sweep, and the margin keeps it out.
func Margin(k int, peak bool, pfa float64) float64 {
	if k <= 0 || pfa <= 0 || pfa >= 0.25 {
		return 0
	}
	key := marginKey{k, peak, pfa}
	if v, ok := margins.Load(key); ok {
		return v.(float64)
	}
	var lo, hi float64
	if peak {
		lo, hi = maxQuantile(k, 0.25), maxQuantile(k, 1-pfa)
	} else {
		lo, hi = gammaQuantile(k, 0.25), gammaQuantile(k, 1-pfa)
	}
	m := 10 * math.Log10(hi/lo)
	margins.Store(key, m)
	return m
}

type marginKey struct {
	k    int
	peak bool
	pfa  float64
}

var margins sync.Map

// maxQuantile is the p-quantile of the largest of k unit exponentials (the
// power of one noise bin in each of k frames): (1-e^-x)^k = p.
func maxQuantile(k int, p float64) float64 {
	return -math.Log(-math.Expm1(math.Log(p) / float64(k)))
}

// gammaQuantile is the p-quantile of the sum of k unit exponentials (k times
// the mean of k noise frames; the scale cancels in Margin).
func gammaQuantile(k int, p float64) float64 {
	lo, hi := 0.0, float64(k)+60*math.Sqrt(float64(k))+60
	for i := 0; i < 200 && hi-lo > 1e-9*hi; i++ {
		m := (lo + hi) / 2
		if gammaCDF(k, m) < p {
			lo = m
		} else {
			hi = m
		}
	}
	return (lo + hi) / 2
}

// gammaCDF is P(sum of k unit exponentials <= y) = 1 - e^-y Σ_{j<k} y^j/j!,
// summed in log space; the upper tail is kept as computed so small tail
// probabilities stay accurate.
func gammaCDF(k int, y float64) float64 {
	if y <= 0 {
		return 0
	}
	ly := math.Log(y)
	var q float64
	for j := 0; j < k; j++ {
		lg, _ := math.Lgamma(float64(j + 1))
		q += math.Exp(-y + float64(j)*ly - lg)
	}
	return 1 - math.Min(1, q)
}
