// SPDX-License-Identifier: AGPL-3.0-or-later

package detect

import (
	"math"
	"math/rand"
	"testing"
)

func TestMarginKnownValues(t *testing.T) {
	for _, c := range []struct {
		k      int
		peak   bool
		lo, hi float64
	}{
		{1, false, 18.4, 18.8}, // single FFT: ln(1e9) / ln(4/3)
		{5, false, 9.0, 11.0},  // RTL-SDR at 1 kHz bins
		{780, false, 0.8, 1.6}, // HackRF at 100 kHz bins: smooth noise
		{780, true, 6.0, 7.0},  // its max detector
		{0, false, 0, 0},       // unknown: threshold only
	} {
		if m := Margin(c.k, c.peak, 1e-9); m < c.lo || m > c.hi {
			t.Errorf("Margin(%d, %v) = %.2f dB, want %.1f-%.1f", c.k, c.peak, m, c.lo, c.hi)
		}
	}
}

// The margin holds the false-alarm rate it promises (checked at 1e-3, where a
// simulation can count), measured from the lower quartile as Floor sits.
func TestMarginFalseAlarmRate(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	const n = 400000
	for _, k := range []int{1, 4, 20} {
		for _, peak := range []bool{false, true} {
			v := make([]float64, n)
			for i := range v {
				for j := 0; j < k; j++ {
					x := r.ExpFloat64()
					if peak {
						v[i] = math.Max(v[i], x)
					} else {
						v[i] += x / float64(k)
					}
				}
			}
			q := append([]float64(nil), v...)
			lq := percentile(q, 0.25)
			thr := lq * math.Pow(10, Margin(k, peak, 1e-3)/10)
			over := 0
			for _, x := range v {
				if x > thr {
					over++
				}
			}
			if rate := float64(over) / n; rate < 0.5e-3 || rate > 2e-3 {
				t.Errorf("k=%d peak=%v: false-alarm rate %.2g, want ~1e-3", k, peak, rate)
			}
		}
	}
}
