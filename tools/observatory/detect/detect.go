// SPDX-License-Identifier: AGPL-3.0-or-later

// Package detect estimates the noise floor of a sweep, finds emissions that rise
// above it, and tracks them over time as persistent signals.
package detect

import (
	"math"
	"sort"
)

// Sweep is one complete pass over a scanner segment, bins in ascending frequency.
type Sweep struct {
	Lo []float64 // bin low edge (Hz)
	W  []float64 // bin width (Hz)
	P  []float32 // power (dBm / dBFS as reported by the tool)
}

func (s *Sweep) Len() int { return len(s.P) }

// Detection is one emission found in a sweep.
type Detection struct {
	Fc, Bw     float64 // centre (power weighted) and occupied bandwidth (-26 dB)
	Bw3, Bw20  float64 // widths at -3 and -20 dB from the peak
	Step       float64 // bin width the emission was measured with
	CarrierDb  float64 // peak bin over the median of the other occupied bins: a carrier (AM, CW) stands out
	PeakDbm    float64
	FloorDbm   float64
	SNR        float64
	Lo, Hi     float64
	PeakBinIdx int
	Burst      bool // found only by the max detector: on for a small part of the look
	Wide       bool // a whole wide carrier, put together by Join
}

const (
	floorBlock   = 32   // bins per block
	floorRadius  = 20   // blocks either side considered
	floorBlockPc = 0.25 // percentile within a block
	floorNeighPc = 0.15 // percentile across neighbouring blocks
)

// Floor estimates the noise floor for every bin. Each block of bins gets a low
// percentile; each bin's floor is then a low percentile of the surrounding
// blocks, interpolated between block centres. This tolerates wide emitters
// (DVB-T, LTE) covering most of a block neighbourhood.
func Floor(p []float32) []float32 {
	n := len(p)
	out := make([]float32, n)
	if n == 0 {
		return out
	}
	nb := (n + floorBlock - 1) / floorBlock
	blk := make([]float64, nb)
	buf := make([]float64, 0, floorBlock)
	for j := 0; j < nb; j++ {
		buf = buf[:0]
		for i := j * floorBlock; i < min(n, (j+1)*floorBlock); i++ {
			if v := float64(p[i]); !math.IsNaN(v) {
				buf = append(buf, v)
			}
		}
		blk[j] = percentile(buf, floorBlockPc)
	}
	nm := make([]float64, nb)
	nbuf := make([]float64, 0, 2*floorRadius+1)
	for j := 0; j < nb; j++ {
		nbuf = nbuf[:0]
		for k := max(0, j-floorRadius); k <= min(nb-1, j+floorRadius); k++ {
			if !math.IsNaN(blk[k]) {
				nbuf = append(nbuf, blk[k])
			}
		}
		nm[j] = percentile(nbuf, floorNeighPc)
	}
	for i := 0; i < n; i++ {
		x := (float64(i)+0.5)/floorBlock - 0.5
		j := int(math.Floor(x))
		t := x - float64(j)
		a, b := nm[clampInt(j, 0, nb-1)], nm[clampInt(j+1, 0, nb-1)]
		switch {
		case math.IsNaN(a):
			out[i] = float32(b)
		case math.IsNaN(b):
			out[i] = float32(a)
		default:
			out[i] = float32(a + (b-a)*t)
		}
	}
	return out
}

func percentile(v []float64, q float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	sort.Float64s(v)
	return v[int(q*float64(len(v)-1)+0.5)]
}

func clampInt(v, lo, hi int) int { return max(lo, min(hi, v)) }

// Find returns the runs of bins exceeding floor+threshold. Runs separated by a
// single quiet bin are merged; frequency gaps between rows split runs.
func Find(s *Sweep, floor []float32, threshold float64) []Detection {
	n := s.Len()
	var out []Detection
	above := func(i int) bool {
		return !math.IsNaN(float64(s.P[i])) && float64(s.P[i]) > float64(floor[i])+threshold
	}
	contiguous := func(i int) bool { // bin i follows bin i-1 without a frequency gap
		return math.Abs(s.Lo[i]-(s.Lo[i-1]+s.W[i-1])) <= 0.5*s.W[i]
	}
	for i := 0; i < n; i++ {
		if !above(i) {
			continue
		}
		a, b := i, i
		for j := i + 1; j < n && contiguous(j); j++ {
			if above(j) {
				b = j
			} else if j-b > 1 {
				break
			}
		}
		for _, r := range split(s.P, a, b, splitDb) {
			out = append(out, measure(s, floor, r[0], r[1]))
		}
		i = b
	}
	return out
}

const (
	splitDb = 12 // a dip this deep between two peaks separates two emitters
	obwDb   = 26 // occupied bandwidth: span within this many dB of the peak
)

// split breaks a run at valleys at least dip (dB) below the lower of the peaks on
// either side, so adjacent channels (e.g. FM stations) are reported separately.
func split(p []float32, a, b int, dip float64) [][2]int {
	if b-a < 2 {
		return [][2]int{{a, b}}
	}
	n := b - a + 1
	left, right := make([]float64, n), make([]float64, n)
	m := math.Inf(-1)
	for i := 0; i < n; i++ {
		if v := float64(p[a+i]); v > m {
			m = v
		}
		left[i] = m
	}
	m = math.Inf(-1)
	for i := n - 1; i >= 0; i-- {
		if v := float64(p[a+i]); v > m {
			m = v
		}
		right[i] = m
	}
	best, depth := -1, dip
	for i := 1; i < n-1; i++ {
		v := float64(p[a+i])
		if math.IsNaN(v) {
			continue
		}
		if d := math.Min(left[i], right[i]) - v; d >= depth {
			best, depth = i, d
		}
	}
	if best < 0 {
		return [][2]int{{a, b}}
	}
	return append(split(p, a, a+best-1, dip), split(p, a+best+1, b, dip)...)
}

func measure(s *Sweep, floor []float32, a, b int) Detection {
	pk, pkI := math.Inf(-1), a
	var wsum, fsum float64
	for i := a; i <= b; i++ {
		v := float64(s.P[i])
		if math.IsNaN(v) {
			continue
		}
		if v > pk {
			pk, pkI = v, i
		}
		w := math.Pow(10, v/10) - math.Pow(10, float64(floor[i])/10)
		if w > 0 {
			wsum += w
			fsum += w * (s.Lo[i] + s.W[i]/2)
		}
	}
	fc := s.Lo[pkI] + s.W[pkI]/2
	if wsum > 0 {
		fc = fsum / wsum
	}
	// Widths: outermost bins within x dB of the peak.
	width := func(x float64) (int, int) {
		oa, ob := pkI, pkI
		for i := a; i <= b; i++ {
			if float64(s.P[i]) >= pk-x {
				oa = min(oa, i)
				ob = max(ob, i)
			}
		}
		return oa, ob
	}
	oa, ob := width(obwDb)
	lo, hi := s.Lo[oa], s.Lo[ob]+s.W[ob]
	a3, b3 := width(3)
	a20, b20 := width(20)
	var others []float64
	for i := oa; i <= ob; i++ {
		if v := float64(s.P[i]); i != pkI && !math.IsNaN(v) {
			others = append(others, v)
		}
	}
	carrier := 0.0
	if len(others) >= 2 {
		carrier = pk - percentile(others, 0.5)
	}
	fl := float64(floor[pkI])
	return Detection{
		Fc: fc, Bw: hi - lo, Bw3: s.Lo[b3] + s.W[b3] - s.Lo[a3], Bw20: s.Lo[b20] + s.W[b20] - s.Lo[a20],
		Step: s.W[pkI], CarrierDb: carrier, PeakDbm: pk, FloorDbm: fl, SNR: pk - fl, Lo: lo, Hi: hi, PeakBinIdx: pkI,
	}
}

// Flatten removes a fixed pattern that repeats in every row of a sweep (the
// HackRF's per-slice ripple, rtl_power's hop roll-off): for rows of equal
// length it takes, per bin position, the median deviation from each row's own
// median, and returns it so it can be subtracted. nil when there are too few rows.
func Flatten(rows [][]float32) []float32 {
	if len(rows) < 8 {
		return nil
	}
	n := len(rows[0])
	dev := make([][]float64, n)
	buf := make([]float64, 0, n)
	for _, r := range rows {
		if len(r) != n {
			return nil
		}
		buf = buf[:0]
		for _, v := range r {
			if !math.IsNaN(float64(v)) {
				buf = append(buf, float64(v))
			}
		}
		if len(buf) < n/2 {
			continue
		}
		med := percentile(buf, 0.5)
		for i, v := range r {
			if !math.IsNaN(float64(v)) {
				dev[i] = append(dev[i], float64(v)-med)
			}
		}
	}
	out := make([]float32, n)
	for i := range dev {
		if len(dev[i]) >= 8 {
			out[i] = float32(percentile(dev[i], 0.5))
		}
	}
	return out
}
