// SPDX-License-Identifier: AGPL-3.0-or-later

package iq

import (
	"math"
	"sort"
)

// chirp looks for linear frequency sweeps, as LoRa's chirp spread spectrum
// sends: the instantaneous frequency climbs (or falls) across the band at one
// steady rate and wraps around. FM and FSK change frequency at rates that vary
// or sit at zero; a chirp holds one rate for most of the time it is on.
//
// The discriminator is cut into windows and a straight line fitted to each;
// windows holding a wrap (or an off sample) are left out. Window lengths from
// short to long are tried, as a 1 ms sweep and a 30 ms one need different ones,
// and the length on which most windows share one rate wins. Sets ChirpHzPerSec,
// ChirpFrac and, when the sweep fits LoRa (T = 2^SF / BW), LoRaSF.
func chirp(disc []float64, fs float64, f *Features) {
	bw := f.ObwHz
	if bw <= 0 || len(disc) < 4096 {
		return
	}
	onSec := f.Duty * float64(len(disc)) / fs
	var bestFrac, bestRate float64
	for W := 16; W <= len(disc)/32; W *= 2 {
		slopes := make([]float64, 0, len(disc)/W)
		for s := 0; s+W <= len(disc); s += W {
			if k, ok := lineFit(disc[s:s+W], bw/4); ok {
				slopes = append(slopes, k*fs) // Hz per second
			}
		}
		if len(slopes) < 24 {
			continue
		}
		rate, n := slopeMode(slopes, 0.15)
		frac := float64(n) / float64(len(slopes))
		// A sweep of the whole band must take several windows (else the fit sees
		// little of it) and must repeat in the time the signal is on.
		T := bw / math.Abs(rate)
		if math.Abs(rate) == 0 || T < 4*float64(W)/fs || T > onSec/3 {
			continue
		}
		if frac > bestFrac {
			bestFrac, bestRate = frac, rate
		}
	}
	if bestFrac == 0 {
		return
	}
	f.ChirpFrac, f.ChirpHzPerSec = bestFrac, bestRate
	if bestFrac >= chirpFrac {
		sf := math.Log2(bw * bw / math.Abs(bestRate))
		if r := math.Round(sf); r >= 5 && r <= 12 && math.Abs(sf-r) < 0.3 {
			f.LoRaSF = int(r)
		}
	}
}

// chirpFrac is the share of windows that must hold the dominant rate.
const chirpFrac = 0.5

// lineFit returns the least-squares slope (per sample) of d, or false when d
// has a gap (NaN) or a jump larger than maxStep (a chirp wrapping round).
func lineFit(d []float64, maxStep float64) (float64, bool) {
	n := float64(len(d))
	mx := (n - 1) / 2
	var sxy, sxx, sy float64
	for i, v := range d {
		if math.IsNaN(v) || (i > 0 && math.Abs(v-d[i-1]) > maxStep) {
			return 0, false
		}
		sy += v
	}
	my := sy / n
	for i, v := range d {
		x := float64(i) - mx
		sxy += x * (v - my)
		sxx += x * x
	}
	return sxy / sxx, true
}

// slopeMode finds the value most of v lies close to (within ±tol of it, relative)
// and how many do. Rising and falling sweeps are counted apart.
func slopeMode(v []float64, tol float64) (float64, int) {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	best, bestN := 0.0, 0
	j := 0
	for i, x := range s {
		// Window [x, x+span] in ascending order, span relative to |x|.
		hi := x + 2*tol*math.Abs(x)
		if j < i {
			j = i
		}
		for j+1 < len(s) && s[j+1] <= hi {
			j++
		}
		if n := j - i + 1; n > bestN {
			best, bestN = s[(i+j)/2], n
		}
	}
	return best, bestN
}
