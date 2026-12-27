// SPDX-License-Identifier: AGPL-3.0-or-later

package detect

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"math/bits"
	"slices"
	"sort"
	"sync"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/config"
	"diphy/internal/core/ident"
	"diphy/internal/core/iq"
	"diphy/tools/observatory/model"
)

// Frame is the result of processing one complete sweep of a scanner segment.
type Frame struct {
	Scanner     string
	Segment     int
	Start, End  time.Time
	Lo, Hi      float64
	Step        float64
	Bins        int
	NoiseMedian float64
	Detections  []Detection

	// Scan-plan frames (diphy-soapy) come from one of two hop grids (Phase 0
	// and 1) or from a single hop retuned to confirm a detection (Revisit).
	// Artefacts tied to the grid (DC residue, IQ images, hop-edge steps) only
	// show on one of them, so a phased candidate needs hits from two before it
	// is stored. Covered lists the ranges that had data (bins another layer
	// owns are blank); only signals there count a miss.
	Phased  bool
	Phase   int
	Revisit bool
	Covered [][2]float64
}

// covers reports whether the frame had data at fc.
func (f *Frame) covers(fc float64) bool {
	if f.Covered == nil {
		return fc >= f.Lo && fc <= f.Hi
	}
	for _, c := range f.Covered {
		if fc >= c[0] && fc <= c[1] {
			return true
		}
	}
	return false
}

type track struct {
	m           model.Signal
	misses      int
	lastObs     time.Time
	lastSave    time.Time
	dirty       bool
	stateChange bool // new / went idle / came back / identified: save without waiting
	labelDirty  bool // the automatic label changed and must be written (unless the analyst locked it)
	step        float64
	iq          *iq.Features
	nextIdent   int64 // re-identify when Hits reaches this
}

type candidate struct {
	d       Detection
	device  uint
	first   time.Time
	hits    int
	maxSNR  float64
	phased  bool  // seen in scan-plan frames: needs hits from two hop grids
	phases  uint8 // bit per hop grid it was seen on (revisits included)
	revisit bool  // a confirming look was requested
}

// confirmed reports whether a candidate has enough evidence to be stored.
func (c *candidate) confirmed(cfg config.Config) bool {
	if c.hits < max(1, cfg.ConfirmHits) || c.maxSNR < cfg.MinSNRDb {
		return false
	}
	return !c.phased || bits.OnesCount8(c.phases) >= 2
}

// revisitReq is a confirming look to ask the scanner for.
type revisitReq struct {
	scanner string
	fc      float64
}

type pendingObs struct {
	t   *track
	obs model.Observation
}

// pendingEvent waits for its signal to have a database id.
type pendingEvent struct {
	t    *track
	kind string
	at   time.Time
}

type sweepAgg struct {
	s     model.Sweep
	since time.Time
}

// Tracker associates detections across sweeps and devices into signals and
// persists them (plus sampled observations and sweep summaries) with GORM.
type Tracker struct {
	locks    [][2]float64 // the locked bands: only what is detected inside one is tracked
	bands    [][2]float64 // the bands in the Logbook: followed too, locked or not
	channels [][2]float64 // the channels saved from the Receiver: followed too, locked or not
	db       *gorm.DB
	cfg      config.Config
	DeviceID func(scanner string) uint
	// Emit, if set, receives the signal's lifecycle events (signal.new, signal.idle,
	// signal.active, signal.identified) once the signal is stored. Called without locks held.
	Emit func(kind string, s model.Signal, at time.Time)
	// Revisit, if set, is asked for a confirming look at a new candidate from a
	// scan plan, so a real signal is confirmed in seconds. Called without locks held.
	Revisit func(scanner string, fc float64)

	mu      sync.Mutex
	tracks  []*track // sorted by centre frequency
	byID    map[uint]*track
	cands   []*candidate
	obs     []pendingObs
	sweeps  map[string]*sweepAgg
	pending []model.Sweep
	events  []pendingEvent
	version uint64
}

const (
	persistEvery = 30 * time.Second
	freqAlpha    = 0.2
	dutyAlpha    = 0.05
	reobserve    = 10 * time.Second // a signal that comes back is logged again, but not more often than this
)

func NewTracker(db *gorm.DB, cfg config.Config) *Tracker {
	return &Tracker{db: db, cfg: cfg, byID: map[uint]*track{}, sweeps: map[string]*sweepAgg{}}
}

// Load restores recently seen signals so they keep their identity across restarts.
func (t *Tracker) Load() error {
	if err := t.db.Model(&model.Signal{}).Where("active").Update("active", false).Error; err != nil {
		return err
	}
	var rows []model.Signal
	if err := t.db.Where("last_seen > ? OR logged", time.Now().Add(-t.cfg.TrackRetain)).Order("center_hz").Find(&rows).Error; err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range rows {
		tr := &track{m: m, lastSave: time.Now(), nextIdent: m.Hits + 200}
		if m.IQFeatures != "" {
			var f iq.Features
			if json.Unmarshal([]byte(m.IQFeatures), &f) == nil {
				tr.iq = &f
			}
		}
		t.tracks = append(t.tracks, tr)
		t.byID[m.ID] = tr
	}
	slog.Info("tracker loaded signals", "count", len(rows))
	return nil
}

// nearest returns the index of the track closest to fc that is compatible with a
// detection of width bw at resolution step, or -1.
func (t *Tracker) nearest(fc, bw, step float64) int {
	i := sort.Search(len(t.tracks), func(i int) bool { return t.tracks[i].m.CenterHz >= fc })
	best, bestD := -1, math.Inf(1)
	for _, j := range []int{i - 2, i - 1, i, i + 1} {
		if j < 0 || j >= len(t.tracks) {
			continue
		}
		s := &t.tracks[j].m
		if narrower(bw, s) {
			continue // in the place of a wide carrier, not the carrier
		}
		d := math.Abs(s.CenterHz - fc)
		if d <= math.Max(s.BandwidthHz, bw)/2+1.5*step && d < bestD {
			best, bestD = j, d
		}
	}
	return best
}

// narrower reports whether an emission bw wide is too narrow to be s, a wide carrier.
func narrower(bw float64, s *model.Signal) bool {
	return bw < s.BandwidthHz/2 && ident.WideCarrier(s.CenterHz, s.BandwidthHz)
}

// match returns the index of the track that d is of, or -1; piece says that it is part
// of a wide carrier that is on the air, seen in a sweep that did not show it whole.
func (t *Tracker) match(d Detection, step float64) (j int, piece bool) {
	if d.Wide {
		// The nearest of about its width: what was tracked inside it are pieces.
		j, best := -1, math.Inf(1)
		for i, tr := range t.tracks {
			s := &tr.m
			if off := math.Abs(s.CenterHz - d.Fc); off <= d.Bw/4 && off < best && s.BandwidthHz >= d.Bw/2 && s.BandwidthHz <= 2*d.Bw {
				j, best = i, off
			}
		}
		return j, false
	}
	if j = t.nearest(d.Fc, d.Bw, step); j >= 0 {
		return j, false
	}
	for _, tr := range t.tracks {
		if s := &tr.m; s.Active && math.Abs(s.CenterHz-d.Fc) <= s.BandwidthHz/2 && narrower(d.Bw, s) {
			return -1, true
		}
	}
	return -1, false
}

// HandleFrame updates tracks from one processed sweep.
func (t *Tracker) HandleFrame(f Frame) {
	dev := uint(0)
	if t.DeviceID != nil {
		dev = t.DeviceID(f.Scanner)
	}
	now := f.End
	var revisits []revisitReq
	defer func() {
		if t.Revisit != nil {
			for _, r := range revisits {
				t.Revisit(r.scanner, r.fc)
			}
		}
	}()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.version++
	phase := uint8(1) << min(f.Phase, 7)

	hit := map[*track]bool{}
	candHit := map[*candidate]bool{}
	for _, d := range f.Detections {
		j, piece := t.match(d, f.Step)
		if piece {
			continue
		}
		// A signal in the Logbook is followed wherever it is; anything else inside what is followed.
		if !t.inLocks(d.Fc) && (j < 0 || !t.tracks[j].m.Logged) {
			continue
		}
		if j >= 0 {
			tr := t.tracks[j]
			if !hit[tr] {
				hit[tr] = true
				t.update(tr, d, dev, now)
			}
			continue
		}
		if d.Wide { // its pieces, from sweeps that did not show it whole, are not signals
			t.cands = slices.DeleteFunc(t.cands, func(c *candidate) bool {
				return c.hits >= 0 && !candHit[c] && c.d.Bw < d.Bw/2 && c.d.Fc >= d.Lo && c.d.Fc <= d.Hi
			})
		}
		if c := t.matchCandidate(d, f.Step); c != nil {
			if candHit[c] {
				continue
			}
			candHit[c] = true
			c.hits++
			c.d = d
			c.maxSNR = math.Max(c.maxSNR, d.SNR)
			c.phases |= phase
			c.phased = c.phased || f.Phased
			if c.confirmed(t.cfg) {
				t.promote(c, dev, now)
			} else if c.phased && !c.revisit && c.maxSNR >= t.cfg.MinSNRDb {
				c.revisit = true
				revisits = append(revisits, revisitReq{f.Scanner, c.d.Fc})
			}
			continue
		}
		c := &candidate{d: d, device: dev, first: now, hits: 1, maxSNR: d.SNR, phased: f.Phased, phases: phase}
		t.cands = append(t.cands, c)
		candHit[c] = true
		if c.confirmed(t.cfg) {
			t.promote(c, dev, now)
		} else if c.phased && !f.Revisit && c.maxSNR >= t.cfg.MinSNRDb {
			c.revisit = true
			revisits = append(revisits, revisitReq{f.Scanner, d.Fc})
		}
	}

	// Centres move a little on every update; keep the slice sorted for searching.
	sort.SliceStable(t.tracks, func(i, j int) bool { return t.tracks[i].m.CenterHz < t.tracks[j].m.CenterHz })

	// Coverage: everything inside this sweep that was not seen counts as a miss.
	lo := sort.Search(len(t.tracks), func(i int) bool { return t.tracks[i].m.CenterHz >= f.Lo })
	for i := lo; i < len(t.tracks) && t.tracks[i].m.CenterHz <= f.Hi; i++ {
		tr := t.tracks[i]
		if !f.covers(tr.m.CenterHz) {
			continue
		}
		tr.m.Sweeps++
		if hit[tr] {
			tr.m.Duty += (1 - tr.m.Duty) * dutyAlpha
			continue
		}
		tr.m.Duty -= tr.m.Duty * dutyAlpha
		tr.misses++
		if tr.m.Active && tr.misses >= max(1, t.cfg.InactiveAfter) && now.Sub(tr.m.LastSeen) >= t.cfg.InactiveMin {
			tr.m.Active = false
			tr.dirty, tr.stateChange = true, true
			t.event(tr, "signal.idle", now)
		}
	}
	// A candidate has the confirmation window from its first detection to collect
	// its hits, however many sweeps miss it in between: a sweeper looks at each
	// frequency for milliseconds every few seconds, so bursts are seen rarely.
	keep := t.cands[:0]
	for _, c := range t.cands {
		if c.hits >= 0 && now.Sub(c.first) < t.cfg.ConfirmWindow { // hits < 0: promoted
			keep = append(keep, c)
		}
	}
	t.cands = keep

	t.logSweep(f, dev)
}

func (t *Tracker) matchCandidate(d Detection, step float64) *candidate {
	for _, c := range t.cands {
		if c.hits >= 0 && math.Abs(c.d.Fc-d.Fc) <= math.Max(c.d.Bw, d.Bw)/2+1.5*step {
			return c
		}
	}
	return nil
}

func (t *Tracker) update(tr *track, d Detection, dev uint, now time.Time) {
	s := &tr.m
	s.CenterHz += (d.Fc - s.CenterHz) * freqAlpha
	s.BandwidthHz += (d.Bw - s.BandwidthHz) * freqAlpha
	s.Bw3Hz += (d.Bw3 - s.Bw3Hz) * freqAlpha
	s.Bw20Hz += (d.Bw20 - s.Bw20Hz) * freqAlpha
	s.CarrierDb += (d.CarrierDb - s.CarrierDb) * freqAlpha
	tr.step = d.Step
	s.LastDbm = d.PeakDbm
	s.AvgDbm += (d.PeakDbm - s.AvgDbm) * freqAlpha
	s.PeakDbm = math.Max(s.PeakDbm, d.PeakDbm)
	s.NoiseDbm, s.SNRDb = d.FloorDbm, d.SNR
	s.Hits++
	s.LastSeen = now
	if dev != 0 {
		s.DeviceID = dev
	}
	returned := !s.Active
	if returned {
		s.Active = true
		tr.stateChange = true
		t.event(tr, "signal.active", now)
	}
	tr.misses = 0
	tr.dirty = true
	if since := now.Sub(tr.lastObs); since >= t.cfg.ObservationInterval || (returned && since >= reobserve) {
		t.observe(tr, d, now)
	}
	// Re-identify as the averaged measurements and the duty cycle firm up.
	if s.Hits >= tr.nextIdent {
		t.identify(tr)
		tr.nextIdent = s.Hits * 10
	}
}

// identify classifies a track from its averaged sweep measurements and its last
// IQ analysis. Called with t.mu held.
func (t *Tracker) identify(tr *track) {
	s := &tr.m
	step := tr.step
	if step == 0 {
		step = s.BandwidthHz
	}
	r := ident.Classify(ident.Input{
		Fc: s.CenterHz, Bw: s.BandwidthHz, Bw3: s.Bw3Hz, Bw20: s.Bw20Hz, Step: step,
		CarrierDb: s.CarrierDb, Duty: s.Duty, Sweeps: s.Sweeps, IQ: tr.iq,
	})
	cands, _ := json.Marshal(r.Candidates)
	s.Service, s.Band, s.Modulation, s.Shape = r.Service, r.Band, r.Modulation, r.Shape
	s.IdentScore, s.IdentSource, s.Candidates = r.Score, r.Source, string(cands)
	if !s.LabelLocked && s.Label != r.Label {
		s.Label = r.Label
		tr.labelDirty = true
	}
	tr.dirty = true
	t.version++
}

func (t *Tracker) promote(c *candidate, dev uint, now time.Time) {
	d := c.d
	tr := &track{
		m: model.Signal{
			CenterHz: d.Fc, BandwidthHz: d.Bw, Bw3Hz: d.Bw3, Bw20Hz: d.Bw20, CarrierDb: d.CarrierDb,
			PeakDbm: d.PeakDbm, AvgDbm: d.PeakDbm, LastDbm: d.PeakDbm,
			NoiseDbm: d.FloorDbm, SNRDb: d.SNR, Duty: 1, Hits: int64(c.hits),
			Active: true, FirstSeen: c.first, LastSeen: now, DeviceID: dev,
		},
		dirty: true, stateChange: true, step: d.Step, nextIdent: 20,
	}
	t.identify(tr)
	tr.labelDirty = false // inserted with its label
	c.hits = -1
	i := sort.Search(len(t.tracks), func(i int) bool { return t.tracks[i].m.CenterHz >= d.Fc })
	t.tracks = append(t.tracks, nil)
	copy(t.tracks[i+1:], t.tracks[i:])
	t.tracks[i] = tr
	t.observe(tr, d, now)
	t.event(tr, "signal.new", now)
	slog.Info("new signal", "fc_hz", int64(d.Fc), "bw_hz", int64(d.Bw), "snr_db", math.Round(d.SNR), "label", tr.m.Label)
}

// event queues a lifecycle event. Called with t.mu held.
func (t *Tracker) event(tr *track, kind string, at time.Time) {
	if t.Emit != nil {
		t.events = append(t.events, pendingEvent{tr, kind, at})
	}
}

func (t *Tracker) observe(tr *track, d Detection, now time.Time) {
	tr.lastObs = now
	t.obs = append(t.obs, pendingObs{t: tr, obs: model.Observation{
		DeviceID: tr.m.DeviceID, Time: now, CenterHz: d.Fc, BandwidthHz: d.Bw,
		PowerDbm: d.PeakDbm, NoiseDbm: d.FloorDbm, SNRDb: d.SNR,
	}})
}

func (t *Tracker) logSweep(f Frame, dev uint) {
	if dev == 0 {
		return
	}
	key := fmt.Sprintf("%s#%d", f.Scanner, f.Segment)
	a := t.sweeps[key]
	if a == nil {
		a = &sweepAgg{since: f.Start, s: model.Sweep{StartedAt: f.Start}}
		t.sweeps[key] = a
	}
	a.s.Frames++
	a.s.DeviceID, a.s.Segment, a.s.EndedAt = dev, f.Segment, f.End
	a.s.LoHz, a.s.HiHz, a.s.BinHz, a.s.Bins = f.Lo, f.Hi, f.Step, f.Bins
	a.s.NoiseDbm, a.s.Detections = f.NoiseMedian, len(f.Detections)
	if f.End.Sub(a.since) >= t.cfg.SweepLogInterval {
		t.pending = append(t.pending, a.s)
		delete(t.sweeps, key)
	}
}

// ---------------------------------------------------------------- persistence

// Run flushes tracker state to the database until ctx is done.
func (t *Tracker) Run(ctx context.Context) {
	tk := time.NewTicker(3 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			t.flush(true)
			return
		case <-tk.C:
			t.flush(false)
		}
	}
}

func (t *Tracker) flush(all bool) {
	// 1. Insert newly promoted signals so their observations can reference them.
	t.mu.Lock()
	var fresh []*track
	var rows []model.Signal
	for _, tr := range t.tracks {
		if tr.m.ID == 0 {
			fresh = append(fresh, tr)
			rows = append(rows, tr.m)
		}
	}
	t.mu.Unlock()
	for i := range rows {
		fit(&rows[i])
	}
	if len(rows) > 0 {
		if err := t.db.CreateInBatches(&rows, 200).Error; err != nil {
			// One bad row must not hold back every later write: insert them one by
			// one and give up on those the database refuses.
			slog.Error("insert signals", "err", err)
			var bad []*track
			okFresh, okRows := fresh[:0], rows[:0]
			for i := range rows {
				rows[i].ID = 0
				if err := t.db.Create(&rows[i]).Error; err != nil {
					slog.Error("insert signal, dropped", "fc_hz", int64(rows[i].CenterHz), "label", rows[i].Label, "err", err)
					bad = append(bad, fresh[i])
					continue
				}
				okFresh, okRows = append(okFresh, fresh[i]), append(okRows, rows[i])
			}
			fresh, rows = okFresh, okRows
			if len(bad) > 0 {
				t.mu.Lock()
				t.drop(bad)
				t.mu.Unlock()
			}
		}
	}

	// 2. Collect due updates, observations and sweep summaries.
	now := time.Now()
	t.mu.Lock()
	for i, tr := range fresh {
		tr.m.ID = rows[i].ID
		tr.m.CreatedAt = rows[i].CreatedAt
		tr.lastSave, tr.dirty, tr.stateChange = now, false, false
		t.byID[tr.m.ID] = tr
	}
	var updates []model.Signal
	var labels []model.Signal
	for _, tr := range t.tracks {
		if tr.m.ID != 0 && tr.dirty && (all || tr.stateChange || now.Sub(tr.lastSave) >= persistEvery) {
			fit(&tr.m)
			updates = append(updates, tr.m)
			if tr.labelDirty {
				labels = append(labels, tr.m)
				tr.labelDirty = false
			}
			tr.lastSave, tr.dirty, tr.stateChange = now, false, false
		}
	}
	var obs []model.Observation
	keep := t.obs[:0]
	for _, p := range t.obs {
		if p.t.m.ID == 0 {
			keep = append(keep, p)
			continue
		}
		p.obs.SignalID = p.t.m.ID
		obs = append(obs, p.obs)
	}
	t.obs = keep
	sweeps := t.pending
	t.pending = nil
	type emit struct {
		kind string
		s    model.Signal
		at   time.Time
	}
	var emits []emit
	keepEv := t.events[:0]
	for _, e := range t.events {
		if e.t.m.ID == 0 {
			keepEv = append(keepEv, e)
			continue
		}
		emits = append(emits, emit{e.kind, e.t.m, e.at})
	}
	t.events = keepEv
	t.prune(now)
	t.mu.Unlock()
	for _, e := range emits {
		t.Emit(e.kind, e.s, e.at)
	}

	// 3. Write.
	if len(updates) > 0 {
		err := t.db.Transaction(func(tx *gorm.DB) error {
			for i := range updates {
				// Label/notes belong to the analyst once edited, so only measured columns are written here.
				if err := tx.Model(&model.Signal{ID: updates[i].ID}).Select(measuredColumns).Updates(&updates[i]).Error; err != nil {
					return err
				}
			}
			for _, l := range labels {
				// Never over an analyst's label, even one set since the snapshot was taken.
				if err := tx.Model(&model.Signal{}).Where("id = ? AND NOT coalesce(label_locked, false)", l.ID).Update("label", l.Label).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			slog.Error("update signals", "err", err)
		}
	}
	if len(obs) > 0 {
		if err := t.db.CreateInBatches(&obs, 500).Error; err != nil {
			slog.Error("insert observations", "err", err)
		}
	}
	if len(sweeps) > 0 {
		if err := t.db.CreateInBatches(&sweeps, 200).Error; err != nil {
			slog.Error("insert sweeps", "err", err)
		}
	}
}

var measuredColumns = []string{"center_hz", "bandwidth_hz", "peak_dbm", "avg_dbm", "last_dbm", "noise_dbm", "snr_db",
	"duty", "hits", "sweeps", "active", "last_seen", "device_id", "updated_at",
	"bw3_hz", "bw20_hz", "carrier_db", "shape", "service", "band", "modulation", "ident_score", "ident_source", "candidates",
	"iq_summary", "iq_features", "identified_at"}

// drop forgets tracks that could not be stored, with their pending
// observations and events. Called with t.mu held.
func (t *Tracker) drop(bad []*track) {
	gone := map[*track]bool{}
	for _, tr := range bad {
		gone[tr] = true
	}
	keep := t.tracks[:0]
	for _, tr := range t.tracks {
		if !gone[tr] {
			keep = append(keep, tr)
		}
	}
	clear(t.tracks[len(keep):])
	t.tracks = keep
	obs := t.obs[:0]
	for _, p := range t.obs {
		if !gone[p.t] {
			obs = append(obs, p)
		}
	}
	t.obs = obs
	evs := t.events[:0]
	for _, e := range t.events {
		if !gone[e.t] {
			evs = append(evs, e)
		}
	}
	t.events = evs
}

// fit trims text to its column size and replaces non-finite numbers, which
// the database would refuse.
func fit(m *model.Signal) {
	for _, f := range []struct {
		s *string
		n int
	}{{&m.Service, 16}, {&m.Band, 96}, {&m.Label, 128}, {&m.Modulation, 64}, {&m.Shape, 16}, {&m.IdentSource, 16}, {&m.IQSummary, 255}} {
		if r := []rune(*f.s); len(r) > f.n {
			*f.s = string(r[:f.n])
		}
	}
	for _, v := range []*float64{&m.CenterHz, &m.BandwidthHz, &m.PeakDbm, &m.AvgDbm, &m.LastDbm, &m.NoiseDbm, &m.SNRDb,
		&m.Duty, &m.Bw3Hz, &m.Bw20Hz, &m.CarrierDb, &m.IdentScore} {
		if math.IsNaN(*v) || math.IsInf(*v, 0) {
			*v = 0
		}
	}
}

func (t *Tracker) prune(now time.Time) {
	keep := t.tracks[:0]
	for _, tr := range t.tracks {
		if tr.m.ID != 0 && !tr.dirty && !tr.m.Logged && now.Sub(tr.m.LastSeen) > t.cfg.TrackRetain { // the Logbook's stay
			delete(t.byID, tr.m.ID)
			continue
		}
		keep = append(keep, tr)
	}
	for i := len(keep); i < len(t.tracks); i++ {
		t.tracks[i] = nil
	}
	t.tracks = keep
}

// ---------------------------------------------------------------- queries

// LiveSignal is the compact form streamed to the UI.
type LiveSignal struct {
	ID     uint    `json:"id"`
	Fc     float64 `json:"fc"`
	Bw     float64 `json:"bw"`
	Pwr    float64 `json:"pwr"` // average level
	Cur    float64 `json:"cur"` // last level
	Peak   float64 `json:"peak"`
	SNR    float64 `json:"snr"`
	Duty   float64 `json:"duty"`
	Active bool    `json:"active"`
	Svc    string  `json:"svc"`
	Band   string  `json:"band"`
	Label  string  `json:"label"`
	Mod    string  `json:"mod"`
	First  int64   `json:"first"` // unix ms
	Last   int64   `json:"last"`
	Dev    uint    `json:"dev"`
	Score  float64 `json:"score"`
	Src    string  `json:"src"` // iq | spectrum | band
	Shape  string  `json:"shape"`
	IQ     string  `json:"iq,omitempty"`
	Locked bool    `json:"locked,omitempty"`
	Logged bool    `json:"logged,omitempty"`
}

// Keys of what the UI shows of a signal, at the precision it shows it: the
// live feed resends a signal only when one changes. Ident is what is known
// about it, Levels its measurements (duty in 5 % steps, so the slow decay of
// idle signals is not resent every sweep). Last is left out: the UI shows it
// only for idle signals, and going idle changes Active.
func (l LiveSignal) Ident() string {
	return fmt.Sprintf("%s|%s|%s|%s|%d|%d|%.0f|%s|%s|%s|%t|%t", l.Svc, l.Band, l.Label, l.Mod, l.First, l.Dev, l.Score, l.Src, l.Shape, l.IQ, l.Locked, l.Logged)
}

func (l LiveSignal) Levels() string {
	return fmt.Sprintf("%.0f|%.0f|%.0f|%.0f|%.0f|%.0f|%.0f|%t", l.Fc/100, l.Bw/100, l.Pwr, l.Cur, l.Peak, l.SNR, l.Duty*20, l.Active)
}

// Row is the compact form of a signal whose levels changed:
// [id, fc, bw, pwr, cur, peak, snr, duty, active (0/1), last].
func (l LiveSignal) Row() [10]float64 {
	a := 0.0
	if l.Active {
		a = 1
	}
	return [10]float64{float64(l.ID), math.Round(l.Fc), math.Round(l.Bw), l.Pwr, l.Cur, l.Peak, l.SNR, l.Duty, a, float64(l.Last)}
}

// Live returns stored signals seen within the live window, and a version that
// changes whenever tracking state changes.
func (t *Tracker) Live() ([]LiveSignal, uint64) {
	cut := time.Now().Add(-t.cfg.LiveWindow)
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]LiveSignal, 0, len(t.tracks))
	for _, tr := range t.tracks {
		s := &tr.m
		if s.ID == 0 || s.LastSeen.Before(cut) {
			continue
		}
		out = append(out, LiveSignal{
			ID: s.ID, Fc: s.CenterHz, Bw: s.BandwidthHz, Pwr: round1(s.AvgDbm), Cur: round1(s.LastDbm), Peak: round1(s.PeakDbm),
			SNR: round1(s.SNRDb), Duty: math.Round(s.Duty*1000) / 1000, Active: s.Active, Svc: s.Service, Band: s.Band,
			Label: s.Label, Mod: s.Modulation, First: s.FirstSeen.UnixMilli(), Last: s.LastSeen.UnixMilli(), Dev: s.DeviceID,
			Score: s.IdentScore, Src: s.IdentSource, Shape: s.Shape, IQ: s.IQSummary, Locked: s.LabelLocked, Logged: s.Logged,
		})
	}
	return out, t.version
}

// Version changes whenever tracking state changes.
func (t *Tracker) Version() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.version
}

// Snapshot returns the in-memory state of a signal (fresher than the database).
func (t *Tracker) Snapshot(id uint) (model.Signal, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if tr, ok := t.byID[id]; ok {
		return tr.m, true
	}
	return model.Signal{}, false
}

// Annotate sets the analyst label and notes of a signal. A non-empty label is
// locked against automatic identification; an empty one hands it back.
func (t *Tracker) Annotate(id uint, label, notes *string) error {
	upd := map[string]any{}
	if notes != nil {
		upd["notes"] = *notes
	}
	unlock := label != nil && *label == ""
	if label != nil && !unlock {
		upd["label"], upd["label_locked"] = *label, true
	}
	if unlock {
		upd["label_locked"] = false
	}
	if len(upd) == 0 {
		return nil
	}
	if err := t.db.Model(&model.Signal{}).Where("id = ?", id).Updates(upd).Error; err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if tr, ok := t.byID[id]; ok {
		if notes != nil {
			tr.m.Notes = *notes
		}
		switch {
		case unlock:
			tr.m.LabelLocked = false
			tr.m.Label = "" // force the identifier to write its label
			t.identify(tr)
			tr.stateChange = true
		case label != nil:
			tr.m.Label, tr.m.LabelLocked = *label, true
			tr.labelDirty = false
			t.event(tr, "signal.named", time.Now()) // reaches the Logbook if it is logged
		}
		t.version++
	}
	return nil
}

// SetLocks sets the locked bands ([lo, hi] in Hz). Signals are tracked and
// identified only inside them; those outside go idle and are no longer followed.
func (t *Tracker) SetLocks(locks [][2]float64) {
	t.mu.Lock()
	t.locks = locks
	t.version++
	t.mu.Unlock()
}

// SetBands sets the bands saved in the Logbook ([lo, hi] in Hz). Signals in them are
// tracked as in a locked band, so a band stays heard after its lock is removed.
func (t *Tracker) SetBands(bands [][2]float64) {
	t.mu.Lock()
	t.bands = bands
	t.version++
	t.mu.Unlock()
}

// SetChannels sets the passbands of the channels saved from the Receiver ([lo, hi]
// in Hz). Signals in them are tracked as in a locked band, so a saved channel is
// heard here whether a band around it is locked or not.
func (t *Tracker) SetChannels(channels [][2]float64) {
	t.mu.Lock()
	t.channels = channels
	t.version++
	t.mu.Unlock()
}

// inLocks says whether a signal at fc is followed: it is in a locked band, a band in
// the Logbook or a saved channel.
func (t *Tracker) inLocks(fc float64) bool {
	for _, rs := range [][][2]float64{t.locks, t.bands, t.channels} {
		for _, r := range rs {
			if fc >= r[0] && fc <= r[1] {
				return true
			}
		}
	}
	return false
}

// SetLogged says whether a signal goes to the Logbook, identified or not. Logging
// one sends what is known of it now (signal.logged: an unidentified one is named
// after its allocation until it is identified); stopping sends signal.unlogged, and
// Labs takes the entry out of the Logbook.
func (t *Tracker) SetLogged(id uint, on bool) error {
	res := t.db.Model(&model.Signal{}).Where("id = ?", id).Update("logged", on)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	t.mu.Lock()
	tr, ok := t.byID[id]
	var s model.Signal
	if ok {
		tr.m.Logged = on
		s = tr.m
		t.version++
	}
	t.mu.Unlock()
	if !ok {
		if err := t.db.First(&s, id).Error; err != nil {
			return err
		}
	}
	if t.Emit != nil {
		kind := "signal.logged"
		if !on {
			kind = "signal.unlogged" // Labs takes it out of the Logbook, with the watches on it
		}
		t.Emit(kind, s, time.Now())
	}
	return nil
}

// Target is what an IQ capture needs to know about a signal.
type Target struct {
	ID       uint
	CenterHz float64
	Bw       float64
	DeviceID uint
	Service  string
	Score    float64
	IQDone   bool
}

// Targets returns tracked signals, for choosing what to capture.
func (t *Tracker) Targets() []Target {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Target, 0, len(t.tracks))
	for _, tr := range t.tracks {
		if tr.m.ID != 0 && tr.m.Active {
			out = append(out, Target{tr.m.ID, tr.m.CenterHz, tr.m.BandwidthHz, tr.m.DeviceID, tr.m.Service, tr.m.IdentScore, tr.iq != nil})
		}
	}
	return out
}

// TargetOf returns one signal's capture target.
func (t *Tracker) TargetOf(id uint) (Target, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr, ok := t.byID[id]
	if !ok {
		return Target{}, false
	}
	return Target{tr.m.ID, tr.m.CenterHz, tr.m.BandwidthHz, tr.m.DeviceID, tr.m.Service, tr.m.IdentScore, tr.iq != nil}, true
}

// ApplyIQ records an IQ analysis of a signal and re-identifies it.
func (t *Tracker) ApplyIQ(id uint, f iq.Features, at time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	tr, ok := t.byID[id]
	if !ok {
		return fmt.Errorf("signal %d is not tracked", id)
	}
	raw, _ := json.Marshal(f)
	tr.m.IQFeatures, tr.m.IQSummary = string(raw), f.Summary
	tr.m.IdentifiedAt = &at
	if f.Mod != "Noise" {
		tr.iq = &f
	}
	t.identify(tr)
	tr.stateChange = true
	if f.Mod != "Noise" {
		t.event(tr, "signal.identified", at)
	}
	return nil
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
