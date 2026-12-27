// SPDX-License-Identifier: AGPL-3.0-or-later

// Package spectrum keeps the latest power, noise floor and occupancy for every
// scanner row, assembles rows into sweeps for detection, and pools the
// composite spectrum onto arbitrary display bins for the UI.
package spectrum

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"diphy/internal/core/sdr"
	"diphy/tools/observatory/detect"
)

type row struct {
	lo, step float64
	live     []float32
	peak     []float32 // max over the look's frames (scan-plan rows), nil if not reported
	noise    []float32
	occ      []float32
	updated  time.Time
}

func (r *row) hi() float64 { return r.lo + float64(len(r.live))*r.step }

type trace struct {
	scanner string
	segment int
	rows    []*row // sorted by lo
	byLo    map[int64]*row
	maxSpan float64

	frame      []*row
	frameKeys  map[int64]bool
	frameStart time.Time

	// From the rows of the current frame: FFT frames per look (0 unknown), the
	// hop grid of a scan-plan pass, and whether the rows came from a scan plan.
	frames int
	phase  int
	phased bool
	// The trace holds single confirming hops (scan-plan revisits): each is its
	// own frame, and only the latest few are kept.
	revisit bool
}

// revisitRows is how many confirming hops a revisit trace keeps for display.
const revisitRows = 32

// Store is safe for concurrent use.
type Store struct {
	mu      sync.RWMutex
	traces  map[string]*trace
	version atomic.Uint64

	Threshold  func(scanner string) float64 // dB above floor for detection / occupancy
	OnFrame    func(detect.Frame)           // called (outside the lock) for every completed sweep
	StaleAfter time.Duration                // rows older than this are not displayed
	PFA        float64                      // false-alarm target per bin and look (detect.Margin); 0 = threshold only

	// Fixed patterns (detect.Flatten) by scanner, detector, row length and bin
	// width, kept for frames with too few rows to measure their own (revisits).
	shapes map[string][]float32
}

func NewStore() *Store {
	return &Store{traces: map[string]*trace{}, StaleAfter: 15 * time.Minute, shapes: map[string][]float32{}}
}

// Version changes whenever new data arrives.
func (s *Store) Version() uint64 { return s.version.Load() }

// Ingest consumes a runner event.
func (s *Store) Ingest(ev sdr.Event) {
	key := fmt.Sprintf("%s#%d", ev.Scanner, ev.Segment)
	revisit := ev.Phase == sdr.PhaseRevisit
	if revisit {
		key += "!r"
	}
	var done *detect.Frame
	s.mu.Lock()
	tr := s.traces[key]
	if tr == nil {
		tr = &trace{scanner: ev.Scanner, segment: ev.Segment, byLo: map[int64]*row{}, frameKeys: map[int64]bool{}, revisit: revisit}
		s.traces[key] = tr
	}
	if ev.End {
		done = s.closeFrame(tr)
	} else if r := ev.Row; r != nil && len(r.DB) > 0 {
		k := int64(math.Round(r.Lo))
		// A row we already have in this sweep means the tool wrapped around: the sweep is complete.
		if tr.frameKeys[k] {
			done = s.closeFrame(tr)
		}
		st := tr.byLo[k]
		if st == nil || len(st.live) != len(r.DB) || st.step != r.Step {
			st = &row{lo: r.Lo, step: r.Step, live: make([]float32, len(r.DB)), noise: make([]float32, len(r.DB)), occ: make([]float32, len(r.DB))}
			for i := range st.noise {
				st.noise[i] = float32(math.NaN())
			}
			tr.put(k, st)
		}
		copy(st.live, r.DB)
		if r.Max != nil {
			if len(st.peak) != len(r.Max) {
				st.peak = make([]float32, len(r.Max))
			}
			copy(st.peak, r.Max)
		} else {
			st.peak = nil
		}
		st.updated = time.Now()
		if len(tr.frame) == 0 {
			tr.frameStart = st.updated
			tr.frames, tr.phase, tr.phased = r.Frames, ev.Phase, r.Tagged
		}
		if tr.revisit && len(tr.rows) > revisitRows {
			tr.dropOldest()
		}
		tr.frame = append(tr.frame, st)
		tr.frameKeys[k] = true
		s.version.Add(1)
	}
	s.mu.Unlock()
	if done != nil && s.OnFrame != nil {
		s.OnFrame(*done)
	}
}

// dropOldest forgets the least recently updated row.
func (t *trace) dropOldest() {
	o := 0
	for i, r := range t.rows {
		if r.updated.Before(t.rows[o].updated) {
			o = i
		}
	}
	for k, r := range t.byLo {
		if r == t.rows[o] {
			delete(t.byLo, k)
		}
	}
	t.rows = append(t.rows[:o], t.rows[o+1:]...)
}

func (t *trace) put(k int64, r *row) {
	if old := t.byLo[k]; old != nil {
		for i, x := range t.rows {
			if x == old {
				t.rows = append(t.rows[:i], t.rows[i+1:]...)
				break
			}
		}
	}
	t.byLo[k] = r
	i := sort.Search(len(t.rows), func(i int) bool { return t.rows[i].lo >= r.lo })
	t.rows = append(t.rows, nil)
	copy(t.rows[i+1:], t.rows[i:])
	t.rows[i] = r
	t.maxSpan = math.Max(t.maxSpan, r.hi()-r.lo)
}

// closeFrame runs floor estimation and detection over the rows of the current
// sweep and updates their noise and occupancy. Called with s.mu held.
func (s *Store) closeFrame(tr *trace) *detect.Frame {
	rows := tr.frame
	tr.frame = nil
	clear(tr.frameKeys)
	if len(rows) == 0 {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].lo < rows[j].lo })
	sw, shape := s.assemble(tr, rows, "m", func(r *row) []float32 { return r.live })
	floor := detect.Floor(sw.P)

	// The configured threshold covers ripple and floor errors; with rough noise
	// (few frames per look) the false-alarm margin is larger and wins.
	thr := 10.0
	if s.Threshold != nil {
		thr = s.Threshold(tr.scanner)
	}
	thrMean := math.Max(thr, detect.Margin(tr.frames, false, s.PFA))

	// Smooth the floor over time and update occupancy.
	k := 0
	for _, r := range rows {
		for i := range r.live {
			prev := r.noise[i] - shape[k]
			if !math.IsNaN(float64(prev)) {
				floor[k] = prev + (floor[k]-prev)*0.3
			}
			r.noise[i] = floor[k] + shape[k] // back in the displayed (raw) domain
			busy := float32(0)
			if float64(sw.P[k]) > float64(floor[k])+thrMean {
				busy = 1
			}
			r.occ[i] += (busy - r.occ[i]) * 0.1
			k++
		}
	}

	dets := detect.Join(&sw, floor, detect.Find(&sw, floor, thrMean), thrMean, tr.frames)

	// The max detector: a burst taking a small part of the look is diluted in
	// the mean but keeps its level here, over a higher but steadier floor.
	withPeak := true
	for _, r := range rows {
		withPeak = withPeak && len(r.peak) == len(r.live)
	}
	if withPeak {
		swp, _ := s.assemble(tr, rows, "p", func(r *row) []float32 { return r.peak })
		thrPeak := math.Max(thr, detect.Margin(tr.frames, true, s.PFA))
		mean := len(dets)
		for _, d := range detect.Find(&swp, detect.Floor(swp.P), thrPeak) {
			if !overlapsAny(d, dets[:mean]) {
				d.Burst = true
				dets = append(dets, d)
			}
		}
	}

	med := append([]float32(nil), floor...)
	sort.Slice(med, func(i, j int) bool { return med[i] < med[j] })
	last := rows[len(rows)-1]
	return &detect.Frame{
		Scanner: tr.scanner, Segment: tr.segment,
		Start: tr.frameStart, End: time.Now(),
		Lo: rows[0].lo, Hi: last.hi(), Step: rows[0].step, Bins: len(sw.P),
		NoiseMedian: float64(med[len(med)/2]), Detections: dets,
		Phased: tr.phased, Phase: tr.phase, Revisit: tr.revisit, Covered: covered(&sw),
	}
}

// assemble lays the rows of a frame end to end as one sweep, with the fixed
// pattern shared by rows of the same shape taken out (otherwise the HackRF's
// slice ripple reads as hundreds of emitters). It returns the sweep and the
// pattern per bin. Called with s.mu held.
func (s *Store) assemble(tr *trace, rows []*row, det string, vals func(*row) []float32) (detect.Sweep, []float32) {
	n := 0
	for _, r := range rows {
		n += len(r.live)
	}
	groups := map[[2]float64][][]float32{}
	for _, r := range rows {
		k := [2]float64{float64(len(r.live)), r.step}
		groups[k] = append(groups[k], vals(r))
	}
	shapes := map[[2]float64][]float32{}
	for k, g := range groups {
		key := fmt.Sprintf("%s|%s|%.0f|%g", tr.scanner, det, k[0], k[1])
		if sh := detect.Flatten(g); sh != nil {
			shapes[k] = sh
			s.shapes[key] = sh
		} else if sh := s.shapes[key]; sh != nil {
			shapes[k] = sh
		}
	}
	shape := make([]float32, 0, n) // per bin, aligned with sw
	sw := detect.Sweep{Lo: make([]float64, 0, n), W: make([]float64, 0, n), P: make([]float32, 0, n)}
	for _, r := range rows {
		sh := shapes[[2]float64{float64(len(r.live)), r.step}]
		for i, v := range vals(r) {
			d := float32(0)
			if sh != nil {
				d = sh[i]
			}
			sw.Lo = append(sw.Lo, r.lo+float64(i)*r.step)
			sw.W = append(sw.W, r.step)
			sw.P = append(sw.P, v-d)
			shape = append(shape, d)
		}
	}
	return sw, shape
}

func overlapsAny(d detect.Detection, others []detect.Detection) bool {
	for _, o := range others {
		if d.Lo < o.Hi && o.Lo < d.Hi {
			return true
		}
	}
	return false
}

// covered returns the ranges of a sweep that hold data (masked bins are NaN).
func covered(sw *detect.Sweep) [][2]float64 {
	out := [][2]float64{}
	for i := 0; i < sw.Len(); i++ {
		if math.IsNaN(float64(sw.P[i])) {
			continue
		}
		hi := sw.Lo[i] + sw.W[i]
		if n := len(out); n > 0 && math.Abs(out[n-1][1]-sw.Lo[i]) <= 0.5*sw.W[i] {
			out[n-1][1] = hi
		} else {
			out = append(out, [2]float64{sw.Lo[i], hi})
		}
	}
	return out
}

// Pool max-pools live power and occupancy (and averages the floor) of every
// trace onto the display bins delimited by edges (ascending, len n+1). Bins
// with no data are NaN.
func (s *Store) Pool(edges []float64) (live, noise, occ []float32) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return pool(s.traces, edges, time.Now().Add(-s.StaleAfter))
}

// Snapshot is a frozen copy of the spectrum (for a paused display): it can be
// pooled onto any bins while the live store keeps changing.
type Snapshot struct {
	traces map[string]*trace
	cut    time.Time
}

// Snapshot copies the current spectrum.
func (s *Store) Snapshot() *Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := &Snapshot{traces: make(map[string]*trace, len(s.traces)), cut: time.Now().Add(-s.StaleAfter)}
	for k, tr := range s.traces {
		c := &trace{scanner: tr.scanner, segment: tr.segment, maxSpan: tr.maxSpan, rows: make([]*row, len(tr.rows))}
		for i, r := range tr.rows {
			c.rows[i] = &row{lo: r.lo, step: r.step, updated: r.updated,
				live: append([]float32(nil), r.live...), noise: append([]float32(nil), r.noise...), occ: append([]float32(nil), r.occ...)}
		}
		out.traces[k] = c
	}
	return out
}

// Pool works like Store.Pool on the frozen copy.
func (sn *Snapshot) Pool(edges []float64) (live, noise, occ []float32) {
	return pool(sn.traces, edges, sn.cut)
}

func pool(traces map[string]*trace, edges []float64, cut time.Time) (live, noise, occ []float32) {
	n := len(edges) - 1
	if n <= 0 {
		return nil, nil, nil
	}
	live, noise, occ = make([]float32, n), make([]float32, n), make([]float32, n)
	cnt := make([]uint16, n)
	nan := float32(math.NaN())
	for i := range live {
		live[i], occ[i] = nan, nan
	}
	e0, eN := edges[0], edges[n]
	for _, tr := range traces {
		start := sort.Search(len(tr.rows), func(i int) bool { return tr.rows[i].lo >= e0-tr.maxSpan })
		for _, r := range tr.rows[start:] {
			if r.lo >= eN {
				break
			}
			if r.hi() <= e0 || r.updated.Before(cut) {
				continue
			}
			// First bin of the row that reaches the view, and the view bin it falls in.
			i0 := max(0, int((e0-r.lo)/r.step))
			bLo := r.lo + float64(i0)*r.step
			k := max(0, sort.SearchFloat64s(edges, bLo)-1)
			for i := i0; i < len(r.live); i++ {
				bLo = r.lo + float64(i)*r.step
				bHi := bLo + r.step
				if bLo >= eN {
					break
				}
				v := r.live[i]
				if math.IsNaN(float64(v)) {
					continue
				}
				for k < n-1 && edges[k+1] <= bLo {
					k++
				}
				for j := k; j < n && edges[j] < bHi; j++ {
					if !(live[j] >= v) { // also replaces NaN
						live[j] = v
					}
					if o := r.occ[i]; !(occ[j] >= o) {
						occ[j] = o
					}
					if nf := r.noise[i]; !math.IsNaN(float64(nf)) {
						noise[j] += nf
						cnt[j]++
					}
				}
			}
		}
	}

	for i := range noise {
		if cnt[i] > 0 {
			noise[i] /= float32(cnt[i])
		} else {
			noise[i] = nan
		}
	}
	return
}

// Coverage describes the frequency ranges that currently have data.
type Coverage struct {
	Scanner string    `json:"scanner"`
	Segment int       `json:"segment"`
	Lo      float64   `json:"lo"`
	Hi      float64   `json:"hi"`
	Bins    int       `json:"bins"`
	Updated time.Time `json:"updated"`
}

func (s *Store) Coverage() []Coverage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Coverage
	for _, tr := range s.traces {
		if len(tr.rows) == 0 || tr.revisit {
			continue
		}
		c := Coverage{Scanner: tr.scanner, Segment: tr.segment, Lo: tr.rows[0].lo}
		for _, r := range tr.rows {
			c.Hi = math.Max(c.Hi, r.hi())
			c.Bins += len(r.live)
			if r.updated.After(c.Updated) {
				c.Updated = r.updated
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Lo < out[j].Lo })
	return out
}

// BandPower is what one scanner's latest sweep holds between Lo and Hi, for
// tools that measure power over a band (the Exposure tool). Levels are in the
// scanner's own units (dBFS from diphy-soapy): Excess, the noise-referenced
// power, is what calibrates it — Σ over the bins of (power / floor − 1), so
// the band's power is Excess × the floor's power per bin width.
type BandPower struct {
	Scanner string    `json:"scanner"`
	Lo      float64   `json:"lo"`
	Hi      float64   `json:"hi"`
	Step    float64   `json:"step"`     // bin width, Hz
	Covered float64   `json:"covered"`  // Hz of the band with fresh data
	Excess  float64   `json:"excess"`   // Σ (power/floor − 1) over the bins, linear
	FloorDb float64   `json:"floor_db"` // mean floor per bin
	PeakDb  float64   `json:"peak_db"`  // strongest bin
	RowDb   float64   `json:"row_db"`   // 10·log10 Σ power over the busiest row (hop) touching the band
	Updated time.Time `json:"updated"`  // oldest row used
}

// Bands measures each [lo, hi) range in every trace that covers it, from rows
// updated after the store's StaleAfter cut.
func (s *Store) Bands(ranges [][2]float64) []BandPower {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cut := time.Now().Add(-s.StaleAfter)
	var out []BandPower
	for _, rg := range ranges {
		for _, tr := range s.traces {
			if tr.revisit {
				continue
			}
			bp := BandPower{Scanner: tr.scanner, Lo: rg[0], Hi: rg[1], PeakDb: math.Inf(-1), RowDb: math.Inf(-1)}
			var floorSum float64
			n := 0
			for _, r := range tr.rows {
				if r.hi() <= rg[0] || r.lo >= rg[1] || r.updated.Before(cut) {
					continue
				}
				var rowSum float64
				for i, v := range r.live {
					if !math.IsNaN(float64(v)) {
						rowSum += math.Pow(10, float64(v)/10)
					}
					c := r.lo + (float64(i)+0.5)*r.step
					nf := r.noise[i]
					if c < rg[0] || c >= rg[1] || math.IsNaN(float64(v)) || math.IsNaN(float64(nf)) {
						continue
					}
					bp.Excess += math.Max(0, math.Pow(10, float64(v-nf)/10)-1)
					floorSum += float64(nf)
					bp.PeakDb = math.Max(bp.PeakDb, float64(v))
					bp.Covered += r.step
					n++
				}
				bp.RowDb = math.Max(bp.RowDb, 10*math.Log10(rowSum))
				bp.Step = r.step
				if bp.Updated.IsZero() || r.updated.Before(bp.Updated) {
					bp.Updated = r.updated
				}
			}
			if n == 0 {
				continue
			}
			bp.FloorDb = floorSum / float64(n)
			out = append(out, bp)
		}
	}
	return out
}
