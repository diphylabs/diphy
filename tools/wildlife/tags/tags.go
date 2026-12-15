// SPDX-License-Identifier: AGPL-3.0-or-later

// Package tags works out which animal tag the pulses come from.
//
// Coded tags (Lotek NanoTags, the tags of the Motus network) send a burst of
// four short pulses (2.5 ms) every few seconds. The three gaps between the
// pulses are the tag's code, and the time between bursts (the burst interval)
// tells apart tags with the same code: together they make the Motus tag ID. As
// in Motus's tag finder, a burst is four pulses of the same frequency and about
// the same strength whose gaps match a tag's within 1.5 ms each, and a tag is
// heard once a second burst follows the first after a whole number of its burst
// intervals (within 10 ms, and 1 ms more for each burst missed in between).
// Tags come from the registry (imported from Motus, with the gaps measured when
// each was registered); a tag that is not in it is learned from its own
// bursts: three with the same gaps at a steady interval make it a tag.
//
// Collar beacons (plain VHF tracking transmitters) send one longer pulse at a
// steady rate, tens of times a minute, each collar on its own frequency. Many
// change the rate when the animal has not moved for hours (mortality mode).
// A beacon is a frequency with longer pulses at a steady rate.
package tags

import (
	"fmt"
	"math"
	"sort"
)

// Pulse is one pulse of carrier as the radio heard it.
type Pulse struct {
	Seq   uint64  // the tracker's number for it
	T     float64 // unix seconds, its centre
	Freq  float64 // Hz
	Width float64 // ms
	SNR   float64 // dB
	Sig   float64 // dBFS
}

// Params are the tolerances. Defaults follow Motus's tag finder.
type Params struct {
	PulseSlop     float64 // ms each gap may differ from the tag's
	FreqSlop      float64 // Hz between a burst's pulses
	SigSlop       float64 // dB between a burst's pulses
	BurstSlop     float64 // s the burst interval may be off
	SkipSlop      float64 // s more for each burst missed
	MaxSkipped    int     // bursts that may be missed between two
	MinGap        float64 // ms, the shortest gap of a code
	MaxGap        float64 // ms, the longest
	TagFreqTol    float64 // Hz between a burst and a registered tag's frequency
	CodedMaxWidth float64 // ms: wider pulses are not a coded tag's
	LearnBursts   int     // bursts with the same gaps at a steady interval that make a new tag
	MinBI, MaxBI  float64 // s, the burst intervals tags use
	// Beacons
	BeaconMinWidth float64 // ms: narrower pulses are not a beacon's
	BeaconFreqTol  float64 // Hz: pulses this close are one beacon
	BeaconConfirm  int     // pulses at a steady rate that make a new beacon
	BeaconFollow   int     // pulses at a steady rate that find a known beacon, or show its new rate
	BeaconJitter   float64 // share of the interval a pulse may be off
	MinInterval    float64 // s between a beacon's pulses: at most 300 a minute ...
	MaxInterval    float64 // ... at least 6 a minute
}

// Defaults are Motus's tolerances (find_tags: pulse slop 1.5 ms, burst slop
// 10 ms plus 1 ms a skipped burst, frequency slop 0.5 kHz, signal slop 10 dB).
var Defaults = Params{
	PulseSlop: 1.5, FreqSlop: 500, SigSlop: 10, BurstSlop: 0.010, SkipSlop: 0.001, MaxSkipped: 60,
	MinGap: 5, MaxGap: 400, TagFreqTol: 4000, CodedMaxWidth: 6, LearnBursts: 3, MinBI: 1, MaxBI: 300,
	BeaconMinWidth: 6, BeaconFreqTol: 1500, BeaconConfirm: 8, BeaconFollow: 4, BeaconJitter: 0.06, MinInterval: 0.2, MaxInterval: 10,
}

// Coded is a coded tag: registered, or learned from its bursts.
type Coded struct {
	Key        string
	ID         uint       // registry row (0: learned)
	Nominal    float64    // Hz
	Offset     float64    // kHz from the nominal frequency, as registered (NaN: not known)
	Gaps       [3]float64 // ms
	BI         float64    // s
	Registered bool
}

// Freq is where the tag is expected (its nominal frequency when its offset is not known).
func (t *Coded) Freq() float64 {
	if math.IsNaN(t.Offset) {
		return t.Nominal
	}
	return t.Nominal + t.Offset*1e3
}

// Beacon is a collar beacon: registered, or learned from its pulses.
type Beacon struct {
	Key          string
	ID           uint
	Freq         float64 // Hz
	PPM          float64 // its usual rate, pulses a minute (0: not known)
	MortalityPPM float64 // its rate in mortality mode (0: not known)
	Registered   bool
}

// Burst is four pulses that fit together.
type Burst struct {
	T      float64    // the first pulse
	Gaps   [3]float64 // ms
	Freq   float64    // Hz, the mean
	SNR    float64    // dB, the mean
	Sig    float64    // dBFS, the mean
	Pulses [4]uint64
}

// Hit is a burst of a coded tag, or a pulse of a beacon.
type Hit struct {
	Key    string
	Coded  *Coded  // a coded tag's burst
	Beacon *Beacon // a beacon's pulse
	T      float64
	Freq   float64
	SNR    float64
	Sig    float64
	Gaps   [3]float64 // a burst's
	Rate   float64    // a beacon's rate now, pulses a minute
	Pulses []uint64
	New    bool // the hit that made a learned tag or beacon
	Part   bool // a short piece of a beacon's pulse: it marks the pulse, and is not a hit
}

// Finder works out the tags of one radio's pulses. Coded and beacon lists are
// shared between radios (Known), so a tag learned on one is known on the others.
type Finder struct {
	P     Params
	Known *Known
	// Nominal is the Motus frequency the radio watches: a tag learned within
	// MotusNear of it is taken to be a Motus tag there (0: none).
	Nominal float64

	recent []Pulse                // short pulses of the last second, not yet in a burst
	state  map[string]*codedState // per coded tag
	cands  []*cand                // gaps heard more than once, not yet a tag
	beams  []*cluster             // frequencies with beacon-like pulses
}

type codedState struct {
	last    float64 // the last burst of the run (0: no run)
	pending []Burst // bursts with its gaps that no run took yet, the latest last
}

type cand struct {
	gaps   [3]float64
	freq   float64
	bursts []Burst
}

type cluster struct {
	freq     float64
	times    []float64
	beacon   *Beacon
	interval float64 // s, the last steady one
}

// Known is the tags and beacons all radios match against.
type Known struct {
	Coded   []*Coded
	Beacons []*Beacon
	// Name makes the key of a learned tag or beacon (the tracker sets it).
	Name func(c *Coded, b *Beacon) string
}

func NewFinder(p Params, k *Known) *Finder {
	return &Finder{P: p, Known: k, state: map[string]*codedState{}}
}

// MotusNear is how far from the Motus frequency a learned tag is taken to be on it.
const MotusNear = 15e3

// Push takes a pulse and returns the hits it completes.
func (f *Finder) Push(p Pulse) []Hit {
	switch {
	case p.Width >= f.P.BeaconMinWidth:
		return f.beacon(p)
	case f.partOfBeacon(p):
		return []Hit{f.part(p)}
	case p.Width <= f.P.CodedMaxWidth:
		return f.coded(p)
	}
	return nil
}

// partOfBeacon says whether a short pulse is a piece of a known beacon's pulse:
// on its frequency, and within a tenth of a second of its last pulse or the next
// one due (a weak pulse can be found in pieces as well as whole).
func (f *Finder) partOfBeacon(p Pulse) bool {
	return f.beaconAt(p) != nil
}

func (f *Finder) beaconAt(p Pulse) *cluster {
	for _, c := range f.beams {
		if c.beacon == nil || c.interval == 0 || math.Abs(c.freq-p.Freq) > f.P.BeaconFreqTol {
			continue
		}
		last := c.times[len(c.times)-1]
		if d := p.T - last; math.Abs(d) <= 0.1 || math.Abs(d-c.interval) <= 0.1 {
			return c
		}
	}
	return nil
}

func (f *Finder) part(p Pulse) Hit {
	c := f.beaconAt(p)
	return Hit{Key: c.beacon.Key, Beacon: c.beacon, T: p.T, Freq: p.Freq, SNR: p.SNR, Sig: p.Sig, Pulses: []uint64{p.Seq}, Part: true}
}

// ---------------------------------------------------------------- coded tags

func (f *Finder) coded(p Pulse) []Hit {
	horizon := 3 * f.P.MaxGap / 1000
	keep := f.recent[:0]
	for _, q := range f.recent {
		if p.T-q.T <= horizon {
			keep = append(keep, q)
		}
	}
	f.recent = append(keep, p)
	var out []Hit
	for _, b := range f.bursts(p) {
		hits, ok := f.matchKnown(b)
		if !ok {
			hits = f.learn(b)
		}
		if ok || hits != nil { // the burst's pulses are taken
			f.take(b)
			out = append(out, hits...)
			break
		}
	}
	f.expire(p.T)
	return out
}

// take removes a burst's pulses from those waiting.
func (f *Finder) take(b Burst) {
	keep := f.recent[:0]
	for _, q := range f.recent {
		if q.Seq != b.Pulses[0] && q.Seq != b.Pulses[1] && q.Seq != b.Pulses[2] && q.Seq != b.Pulses[3] {
			keep = append(keep, q)
		}
	}
	f.recent = keep
}

// bursts lists the bursts p could end, closest fit first: the three pulses
// before it at the same frequency and strength, with gaps a code can have.
func (f *Finder) bursts(p Pulse) []Burst {
	var near []Pulse
	for _, q := range f.recent[:len(f.recent)-1] {
		if math.Abs(q.Freq-p.Freq) <= f.P.FreqSlop && math.Abs(q.SNR-p.SNR) <= f.P.SigSlop {
			near = append(near, q)
		}
	}
	if len(near) > 12 { // a busy channel: the latest are enough
		near = near[len(near)-12:]
	}
	gapOK := func(a, b Pulse) bool {
		g := (b.T - a.T) * 1000
		return g >= f.P.MinGap && g <= f.P.MaxGap
	}
	var out []Burst
	for i := 0; i < len(near); i++ {
		for j := i + 1; j < len(near); j++ {
			if !gapOK(near[i], near[j]) {
				continue
			}
			for k := j + 1; k < len(near); k++ {
				a, b, c := near[i], near[j], near[k]
				if !gapOK(b, c) || !gapOK(c, p) {
					continue
				}
				ps := [4]Pulse{a, b, c, p}
				lo, hi, slo, shi := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
				var bu Burst
				for n, q := range ps {
					lo, hi = math.Min(lo, q.Freq), math.Max(hi, q.Freq)
					slo, shi = math.Min(slo, q.SNR), math.Max(shi, q.SNR)
					bu.Freq += q.Freq / 4
					bu.SNR += q.SNR / 4
					bu.Sig += q.Sig / 4
					bu.Pulses[n] = q.Seq
				}
				if hi-lo > f.P.FreqSlop || shi-slo > f.P.SigSlop {
					continue
				}
				bu.T = a.T
				bu.Gaps = [3]float64{(b.T - a.T) * 1000, (c.T - b.T) * 1000, (p.T - c.T) * 1000}
				out = append(out, bu)
			}
		}
	}
	// The latest pulses first: a burst's own pulses are next to each other.
	sort.SliceStable(out, func(i, j int) bool { return out[i].T > out[j].T })
	return out
}

// gapErr is how far a burst's gaps are from a tag's (the largest of the three, ms).
func gapErr(a, b [3]float64) float64 {
	return math.Max(math.Abs(a[0]-b[0]), math.Max(math.Abs(a[1]-b[1]), math.Abs(a[2]-b[2])))
}

// fits says whether a burst at t follows one at last after a whole number of
// burst intervals, and how far off it is.
func (f *Finder) fits(t, last, bi float64) (float64, bool) {
	dt := t - last
	k := math.Round(dt / bi)
	if k < 1 || k > float64(f.P.MaxSkipped+1) {
		return 0, false
	}
	e := math.Abs(dt - k*bi)
	return e, e <= f.P.BurstSlop+(k-1)*f.P.SkipSlop
}

// matchKnown gives a burst to the known tag whose gaps it has and whose burst
// interval it keeps: after the tag's run, or after one of its bursts that no
// run took (then both are hits, and a run starts). A burst with a tag's gaps
// that keeps no interval waits. ok is false when no known tag has these gaps.
func (f *Finder) matchKnown(b Burst) ([]Hit, bool) {
	var with []*Coded
	for _, t := range f.Known.Coded {
		if gapErr(b.Gaps, t.Gaps) <= f.P.PulseSlop && math.Abs(b.Freq-t.Freq()) <= f.P.TagFreqTol {
			with = append(with, t)
		}
	}
	if len(with) == 0 {
		return nil, false
	}
	var best *Coded
	bestFrom, bestErr := -2, math.Inf(1) // -1: the run; i: pending[i]
	for _, t := range with {
		st := f.state[t.Key]
		if st == nil {
			continue
		}
		if st.last > 0 {
			if e, ok := f.fits(b.T, st.last, t.BI); ok && e < bestErr {
				best, bestFrom, bestErr = t, -1, e
			}
		}
		for i, q := range st.pending {
			if e, ok := f.fits(b.T, q.T, t.BI); ok && e < bestErr {
				best, bestFrom, bestErr = t, i, e
			}
		}
	}
	if best == nil {
		for _, t := range with {
			st := f.st(t.Key)
			if st.pending = append(st.pending, b); len(st.pending) > 4 {
				st.pending = st.pending[1:]
			}
		}
		return nil, true
	}
	st := f.st(best.Key)
	var out []Hit
	if bestFrom >= 0 {
		out = append(out, hitOf(best, st.pending[bestFrom]))
	}
	out = append(out, hitOf(best, b))
	st.pending, st.last = nil, b.T
	for _, t := range with { // the burst is this tag's, not a first one of the others
		if o := f.state[t.Key]; o != nil && t != best && len(o.pending) > 0 && o.pending[len(o.pending)-1].T == b.T {
			o.pending = o.pending[:len(o.pending)-1]
		}
	}
	return out, true
}

func (f *Finder) st(key string) *codedState {
	st := f.state[key]
	if st == nil {
		st = &codedState{}
		f.state[key] = st
	}
	return st
}

func hitOf(t *Coded, b Burst) Hit {
	return Hit{Key: t.Key, Coded: t, T: b.T, Freq: b.Freq, SNR: b.SNR, Sig: b.Sig, Gaps: b.Gaps, Pulses: b.Pulses[:]}
}

// learn keeps bursts no known tag has, by their gaps; once LearnBursts with the
// same gaps keep a steady burst interval, they are a new tag.
func (f *Finder) learn(b Burst) []Hit {
	var c *cand
	for _, x := range f.cands {
		if gapErr(x.gaps, b.Gaps) <= f.P.PulseSlop && math.Abs(x.freq-b.Freq) <= 2*f.P.FreqSlop {
			c = x
			break
		}
	}
	if c == nil {
		if len(f.cands) >= 2000 {
			f.cands = f.cands[1:]
		}
		c = &cand{gaps: b.Gaps, freq: b.Freq}
		f.cands = append(f.cands, c)
	}
	c.bursts = append(c.bursts, b)
	if len(c.bursts) > 12 {
		c.bursts = c.bursts[len(c.bursts)-12:]
	}
	bi, used := f.interval(c.bursts)
	if len(used) < f.P.LearnBursts {
		return nil
	}
	nominal := math.Round(c.freq/1e3) * 1e3
	if f.Nominal > 0 && math.Abs(c.freq-f.Nominal) <= MotusNear {
		nominal = f.Nominal
	}
	t := &Coded{Nominal: nominal, Offset: math.NaN(), BI: bi}
	var n float64
	for _, u := range used {
		for i := range t.Gaps {
			t.Gaps[i] += u.Gaps[i]
		}
		n++
	}
	for i := range t.Gaps {
		t.Gaps[i] = math.Round(t.Gaps[i]/n*10) / 10
	}
	t.Key = f.Known.name(t, nil)
	f.Known.Coded = append(f.Known.Coded, t)
	f.cands = removeCand(f.cands, c)
	out := make([]Hit, 0, len(used))
	for i, u := range used {
		h := hitOf(t, u)
		h.New = i == 0
		out = append(out, h)
	}
	last := used[len(used)-1]
	f.state[t.Key] = &codedState{last: last.T}
	return out
}

// interval finds the burst interval most of the bursts keep: each gap between
// them, divided by 1 to 4, is tried, and the one most bursts fit wins (ties: the
// longer, so a tag is not split into halves). It returns the interval and the
// bursts that keep it.
func (f *Finder) interval(bs []Burst) (float64, []Burst) {
	var best []Burst
	var bestBI float64
	for i := 1; i < len(bs); i++ {
		for div := 1.0; div <= 4; div++ {
			bi := (bs[i].T - bs[i-1].T) / div
			if bi < f.P.MinBI || bi > f.P.MaxBI {
				continue
			}
			// The longest chain from any burst that keeps bi.
			for s := 0; s < len(bs); s++ {
				chain := []Burst{bs[s]}
				for _, x := range bs[s+1:] {
					if _, ok := f.fits(x.T, chain[len(chain)-1].T, bi); ok {
						chain = append(chain, x)
					}
				}
				if len(chain) > len(best) || (len(chain) == len(best) && bi > bestBI) {
					best, bestBI = chain, bi
				}
			}
		}
	}
	if len(best) < 2 {
		return 0, nil
	}
	// Refine: the whole span over the number of intervals in it.
	var k float64
	for i := 1; i < len(best); i++ {
		k += math.Round((best[i].T - best[i-1].T) / bestBI)
	}
	return math.Round((best[len(best)-1].T-best[0].T)/k*1e4) / 1e4, best
}

func removeCand(cs []*cand, c *cand) []*cand {
	for i, x := range cs {
		if x == c {
			return append(cs[:i], cs[i+1:]...)
		}
	}
	return cs
}

// expire forgets runs and candidates that have been silent too long to continue.
func (f *Finder) expire(now float64) {
	for _, t := range f.Known.Coded {
		st := f.state[t.Key]
		if st == nil {
			continue
		}
		horizon := float64(f.P.MaxSkipped+1)*t.BI + f.P.BurstSlop
		if st.last > 0 && now-st.last > horizon {
			st.last = 0
		}
		for len(st.pending) > 0 && now-st.pending[0].T > horizon {
			st.pending = st.pending[1:]
		}
		if st.last == 0 && len(st.pending) == 0 {
			delete(f.state, t.Key)
		}
	}
	keep := f.cands[:0]
	for _, c := range f.cands {
		if now-c.bursts[len(c.bursts)-1].T < float64(f.P.MaxSkipped+1)*f.P.MaxBI/10 {
			keep = append(keep, c)
		}
	}
	f.cands = keep
}

// ---------------------------------------------------------------- beacons

func (f *Finder) beacon(p Pulse) []Hit {
	var c *cluster
	best := f.P.BeaconFreqTol
	for _, x := range f.beams {
		if d := math.Abs(x.freq - p.Freq); d <= best {
			c, best = x, d
		}
	}
	if c == nil {
		c = &cluster{freq: p.Freq}
		f.beams = append(f.beams, c)
	}
	c.freq += 0.1 * (p.Freq - c.freq)
	c.times = append(c.times, p.T)
	if len(c.times) > 24 {
		c.times = c.times[len(c.times)-24:]
	}
	f.prune(p.T)
	n := f.P.BeaconConfirm
	if c.beacon != nil || f.findBeacon(c.freq) != nil { // a known one: its rate is enough
		n = f.P.BeaconFollow
	}
	interval, steady := f.steady(c.times, n)
	if steady {
		c.interval = interval
	}
	if c.beacon == nil {
		if !steady {
			return nil
		}
		c.beacon = f.findBeacon(c.freq)
		isNew := c.beacon == nil
		if isNew {
			b := &Beacon{Freq: math.Round(c.freq/100) * 100}
			b.Key = f.Known.name(nil, b)
			f.Known.Beacons = append(f.Known.Beacons, b)
			c.beacon = b
		}
		h := f.beaconHit(c, p)
		h.New = isNew
		return []Hit{h}
	}
	if c.interval == 0 {
		return nil
	}
	return []Hit{f.beaconHit(c, p)}
}

func (f *Finder) beaconHit(c *cluster, p Pulse) Hit {
	return Hit{Key: c.beacon.Key, Beacon: c.beacon, T: p.T, Freq: p.Freq, SNR: p.SNR, Sig: p.Sig,
		Rate: math.Round(600/c.interval) / 10, Pulses: []uint64{p.Seq}}
}

func (f *Finder) findBeacon(freq float64) *Beacon {
	var best *Beacon
	d := f.P.BeaconFreqTol
	for _, b := range f.Known.Beacons {
		if x := math.Abs(b.Freq - freq); x <= d {
			best, d = b, x
		}
	}
	return best
}

// steady says whether the last n pulses come at a steady rate, and at what
// interval: each gap between them a whole number of the interval (a missed
// pulse leaves a double gap), at least half of them single.
func (f *Finder) steady(times []float64, n int) (float64, bool) {
	if len(times) < n {
		return 0, false
	}
	var ints []float64
	for i := len(times) - n + 1; i < len(times); i++ {
		ints = append(ints, times[i]-times[i-1])
	}
	m := append([]float64(nil), ints...)
	sort.Float64s(m)
	base := m[0] // the shortest: a single interval, unless pulses were missed
	if base < f.P.MinInterval || base > f.P.MaxInterval {
		return 0, false
	}
	var single, sum float64
	for _, d := range ints {
		k := math.Round(d / base)
		if k < 1 || math.Abs(d-k*base) > f.P.BeaconJitter*base+0.005 {
			return 0, false
		}
		if k == 1 {
			single++
			sum += d
		}
	}
	if single*2 < float64(len(ints)) {
		return 0, false
	}
	return sum / single, true
}

// prune forgets frequencies whose pulses stopped a while ago.
func (f *Finder) prune(now float64) {
	keep := f.beams[:0]
	for _, c := range f.beams {
		if now-c.times[len(c.times)-1] < 600 {
			keep = append(keep, c)
		}
	}
	f.beams = keep
}

// Retain drops what the finder holds of tags and beacons no longer known (removed
// from the registry, or a learned one the registry now covers): their pulses are
// matched afresh, to what is known now.
func (f *Finder) Retain() {
	known := map[string]bool{}
	for _, c := range f.Known.Coded {
		known[c.Key] = true
	}
	for _, b := range f.Known.Beacons {
		known[b.Key] = true
	}
	for k := range f.state {
		if !known[k] {
			delete(f.state, k)
		}
	}
	for _, c := range f.beams {
		if c.beacon != nil && !known[c.beacon.Key] {
			c.beacon = nil
		}
	}
}

func (k *Known) name(c *Coded, b *Beacon) string {
	if k.Name != nil {
		return k.Name(c, b)
	}
	return DefaultName(c, b)
}

// DefaultName is a learned tag's or beacon's key, from what identifies it:
// coded/150.100/22.0-19.6-24.4/19.99 (the frequency, the gaps in ms and the
// burst interval in s) or beacon/150.1500.
func DefaultName(c *Coded, b *Beacon) string {
	if c != nil {
		return fmt.Sprintf("coded/%.3f/%.1f-%.1f-%.1f/%.2f", c.Nominal/1e6, c.Gaps[0], c.Gaps[1], c.Gaps[2], c.BI)
	}
	return fmt.Sprintf("beacon/%.4f", b.Freq/1e6)
}
