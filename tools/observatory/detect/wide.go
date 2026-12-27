// SPDX-License-Identifier: AGPL-3.0-or-later

package detect

import (
	"math"

	"diphy/internal/core/ident"
)

// A wide carrier (LTE, DVB-T) seldom arrives flat: reflections fade parts of it by 10 dB
// and more, so the detection threshold cuts through it and Find reports its humps as
// signals of their own. Join looks again at a lower level, which only a run of bins this
// wide can be trusted at, and puts the pieces together.
const (
	wideLowDb    = 2.5   // a wide carrier stays this far above the mean noise, also where it fades
	wideMedianDb = 6     // and half of it is at least this far above the floor
	widePeakDb   = 18    // its peak is no further above its median: more is a narrow signal with skirts
	wideSplitDb  = 15    // a dip this deep is the gap between two carriers, not fading
	wideSeen     = 0.15  // share of its width that Find must have found by itself
	wideSmoothHz = 200e3 // the level is averaged over this much, and 5 bins at least
)

// Join replaces the detections that are pieces of one wide carrier by that carrier,
// where such carriers are known to be (ident.WideCarrier). frames is how many FFT frames
// the look averaged (0: unknown). A carrier cut off by the edge of the sweep is left as
// it was found, as its width is not known.
func Join(s *Sweep, floor []float32, dets []Detection, threshold float64, frames int) []Detection {
	n := s.Len()
	if n == 0 || len(dets) == 0 {
		return dets
	}
	low := wideLowDb
	if frames > 0 { // the floor is near the lower quartile of the noise (Margin), its mean above that
		low += 10 * math.Log10(float64(frames)/gammaQuantile(frames, 0.25))
	}
	low = math.Min(low, threshold)

	var wide []Detection
	for a := 0; a < n; {
		if math.IsNaN(float64(s.P[a])) {
			a++
			continue
		}
		b := a // a..b: bins with data and no gap in frequency
		for b+1 < n && !math.IsNaN(float64(s.P[b+1])) && math.Abs(s.Lo[b+1]-(s.Lo[b]+s.W[b])) <= 0.5*s.W[b+1] {
			b++
		}
		over := smoothed(s, floor, a, b)
		for i := 0; i < len(over); i++ {
			if float64(over[i]) <= low {
				continue
			}
			j := i
			for j+1 < len(over) && float64(over[j+1]) > low {
				j++
			}
			for _, r := range split(over, i, j, wideSplitDb) {
				if r[0] == 0 || r[1] == len(over)-1 {
					continue // cut off
				}
				if d, ok := carrier(s, floor, over, a, r[0], r[1], dets); ok {
					wide = append(wide, d)
				}
			}
			i = j
		}
		a = b + 1
	}
	if len(wide) == 0 {
		return dets
	}
	out := wide
	for _, d := range dets {
		in := false
		for _, w := range wide {
			in = in || d.Lo < w.Hi && w.Lo < d.Hi
		}
		if !in {
			out = append(out, d)
		}
	}
	return out
}

// smoothed is how far (dB) the bins a..b are above the floor, averaged over their neighbours.
func smoothed(s *Sweep, floor []float32, a, b int) []float32 {
	sum := make([]float64, b-a+2)
	for i := a; i <= b; i++ {
		sum[i-a+1] = sum[i-a] + math.Pow(10, float64(s.P[i]-floor[i])/10)
	}
	r := max(2, int(wideSmoothHz/s.W[a]/2))
	out := make([]float32, b-a+1)
	for i := range out {
		lo, hi := max(0, i-r), min(len(out)-1, i+r)
		out[i] = float32(10 * math.Log10((sum[hi+1]-sum[lo])/float64(hi-lo+1)))
	}
	return out
}

// carrier measures the run i..j of over, whose first bin is bin a of the sweep, and
// reports whether it is one wide carrier.
func carrier(s *Sweep, floor, over []float32, a, i, j int, dets []Detection) (Detection, bool) {
	median := func() float64 {
		v := make([]float64, 0, j-i+1)
		for _, x := range over[i : j+1] {
			v = append(v, float64(x))
		}
		return percentile(v, 0.5)
	}
	// Its sides are steep: they are where the level reaches half its median, not where
	// the last of a hump in the noise beside it ends. Unsmoothed, as smoothing widens it.
	side := median() / 2
	above := func(k int) bool { return float64(s.P[a+k]-floor[a+k]) >= side }
	for i < j && !above(i) {
		i++
	}
	for j > i && !above(j) {
		j--
	}
	med := median()
	lo, hi := s.Lo[a+i], s.Lo[a+j]+s.W[a+j]
	if med < wideMedianDb || !ident.WideCarrier((lo+hi)/2, hi-lo) {
		return Detection{}, false
	}
	seen := 0.0
	for _, d := range dets {
		seen += math.Max(0, math.Min(d.Hi, hi)-math.Max(d.Lo, lo))
	}
	d := measure(s, floor, a+i, a+j)
	if seen < wideSeen*(hi-lo) || d.SNR-med > widePeakDb {
		return Detection{}, false
	}
	// Its middle and widths are those of the whole: with parts of it faded, the ones
	// measured from its peak say more about the reflections than about the carrier.
	within := func(x float64) float64 {
		k, l := i, j
		for k < l && float64(over[k]) < med-x {
			k++
		}
		for l > k && float64(over[l]) < med-x {
			l--
		}
		return s.Lo[a+l] + s.W[a+l] - s.Lo[a+k]
	}
	d.Lo, d.Hi, d.Fc, d.Bw = lo, hi, (lo+hi)/2, hi-lo
	d.Bw3, d.Bw20, d.Wide = within(3), hi-lo, true
	return d, true
}
