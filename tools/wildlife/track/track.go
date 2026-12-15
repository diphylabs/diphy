// SPDX-License-Identifier: AGPL-3.0-or-later

// Package track turns the pulses the radios hear into tags and detections: each
// radio's pulses go through a tag finder (package tags), whose hits make the
// live picture. A detection opens with a transmitter's first hit and closes
// after it has been silent for a while; its hits are stored, and detections,
// mortality signals and changes of a beacon's rate are reported as Labs events.
// The last minutes of pulses are kept for the page's pulse scope, each marked
// with the tag it turned out to belong to.
package track

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/internal/core/events"
	"diphy/tools/wildlife/decoder"
	"diphy/tools/wildlife/model"
	"diphy/tools/wildlife/tags"
)

const (
	CodedGap    = 10 * time.Minute // a coded tag silent this long (and three bursts): its detection is over
	BeaconGap   = 5 * time.Minute  // a beacon silent this long: its detection is over
	LiveFor     = 2 * time.Minute  // shown as heard now while heard within this (or three of its bursts)
	ScopeFor    = 5 * time.Minute  // pulses kept for the scope
	scopeMax    = 40000
	beaconStore = 10 * time.Second // a beacon's pulses are stored as one hit per this
	rateHold    = time.Minute      // a beacon's new rate must hold this long to count
	trendEvery  = 10 * time.Second // the live signal trend keeps a point per this
	trendFor    = 30 * time.Minute
	saveEvery   = 30 * time.Second
	flushEvery  = 5 * time.Second
)

// Receiver is a radio as the page shows it: where it listens and how it hears.
type Receiver struct {
	Radio    string               `json:"radio"`
	Lat      *float64             `json:"lat"`
	Lon      *float64             `json:"lon"`
	Motus    float64              `json:"motus,omitempty"`
	Bands    []decoder.BandStatus `json:"bands"`
	Decoding bool                 `json:"decoding"`
}

// TrendPoint is a transmitter's signal at a moment.
type TrendPoint struct {
	T   time.Time `json:"t"`
	SNR float64   `json:"snr"`
}

// Live is a transmitter as currently heard.
type Live struct {
	Key         string       `json:"key"`
	Kind        string       `json:"kind"` // coded | beacon
	Name        string       `json:"name"`
	Label       string       `json:"label,omitempty"`
	Species     string       `json:"species,omitempty"`
	Project     string       `json:"project,omitempty"`
	MotusID     int          `json:"motus_id,omitempty"`
	TagID       uint         `json:"tag_id,omitempty"`
	Registered  bool         `json:"registered"`
	FreqHz      float64      `json:"freq_hz"`
	DFreqKHz    float64      `json:"dfreq_khz"` // a coded tag's offset from its nominal frequency
	Gaps        []float64    `json:"gaps,omitempty"`
	BI          float64      `json:"bi,omitempty"`
	PPM         float64      `json:"ppm,omitempty"`       // a beacon's rate now
	UsualPPM    float64      `json:"usual_ppm,omitempty"` // its usual rate
	Mortality   bool         `json:"mortality,omitempty"`
	RateChanged bool         `json:"rate_changed,omitempty"`
	SNR         float64      `json:"snr"` // the last hit
	MaxSNR      float64      `json:"max_snr"`
	Hits        int          `json:"hits"` // this detection
	FirstSeen   time.Time    `json:"first_seen"`
	LastSeen    time.Time    `json:"last_seen"`
	Radios      []string     `json:"radios"`
	DetectionID uint         `json:"detection_id,omitempty"`
	Trend       []TrendPoint `json:"trend"`
}

// ScopePulse is a pulse as the scope draws it.
type ScopePulse struct {
	Seq   uint64  `json:"s"`
	T     float64 `json:"t"` // unix seconds
	Radio string  `json:"r"`
	Freq  float64 `json:"f"`
	Width float64 `json:"w"` // ms
	SNR   float64 `json:"n"`
	Key   string  `json:"k,omitempty"` // the tag or beacon it belongs to
}

// Stats sums up the live picture.
type Stats struct {
	Tags            int     `json:"tags"`       // coded tags heard now
	Beacons         int     `json:"beacons"`    // beacons heard now
	PulseRate       float64 `json:"pulse_rate"` // pulses a minute, all radios
	DetectionsToday int64   `json:"detections_today"`
	Known           int     `json:"known"` // transmitters ever heard
}

// View is what the page shows.
type View struct {
	Now       time.Time  `json:"now"`
	Receivers []Receiver `json:"receivers"`
	Live      []Live     `json:"live"`
	Stats     Stats      `json:"stats"`
}

type entry struct {
	Live
	det       *model.Detection
	tag       *model.Tag // its registry row
	radioSeen map[string]time.Time
	savedAt   time.Time
	heardAt   time.Time // last told Labs it is still on the air (events.Heard)
	savedHits int64
	totalHits int64
	rateFrom  time.Time // when the rate left the usual one
	rateSaid  bool      // the change was reported
	mortSaid  bool
	agg       *model.Hit // a beacon's pulses being summed into one hit
	trendAt   time.Time
}

// Tracker holds the live picture and writes detections and hits.
type Tracker struct {
	db *gorm.DB
	// Emit sends a Labs event (nil: none).
	Emit func(events.Event)
	// Receivers lists the radios decoding now.
	Receivers func() []Receiver
	Params    tags.Params
	now       func() time.Time

	mu       sync.Mutex
	known    *tags.Known
	registry map[string]*model.Tag // key → registry row
	finders  map[string]*tags.Finder
	byKey    map[string]*entry
	seq      uint64
	scope    []ScopePulse
	bySeq    map[uint64]int // seq → index in scope (rebuilt on trim)
	pending  []model.Hit
	stored   map[string]bool        // transmitters stored at least once
	heard    map[string][]time.Time // per radio, pulse times of the last minute
}

func New(db *gorm.DB) *Tracker {
	return &Tracker{db: db, Params: tags.Defaults, now: time.Now, known: &tags.Known{}, registry: map[string]*model.Tag{},
		finders: map[string]*tags.Finder{}, byKey: map[string]*entry{}, bySeq: map[uint64]int{}, stored: map[string]bool{},
		heard: map[string][]time.Time{}}
}

// Load reads the registry and the transmitters learned before, so they are
// recognised at once, and resumes the detections that were open when the tool
// stopped; older ones are closed.
func (t *Tracker) Load() error {
	if t.db == nil {
		return nil
	}
	var reg []model.Tag
	if err := t.db.Find(&reg).Error; err != nil {
		return err
	}
	var txs []model.Transmitter
	if err := t.db.Find(&txs).Error; err != nil {
		return err
	}
	var open []model.Detection
	if err := t.db.Where("open").Find(&open).Error; err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.setRegistry(reg) // with the learned ones, from the transmitters
	for _, x := range txs {
		t.stored[x.Key] = true
	}
	now := t.now()
	for i := range open {
		d := &open[i]
		if now.Sub(d.End) > CodedGap {
			t.db.Model(d).Update("open", false)
			continue
		}
		e := t.newEntry(d.Key, d.Kind)
		e.det, e.FirstSeen, e.LastSeen, e.Hits, e.MaxSNR, e.DetectionID = d, d.Start, d.End, d.Hits, d.MaxSNR, d.ID
		e.savedHits = int64(d.Hits)
		e.savedAt = now
		for _, x := range txs {
			if x.Key == d.Key {
				e.FreqHz, e.BI, e.PPM, e.Gaps = x.FreqHz, x.BI, x.PPM, parseGaps(x.Gaps)
			}
		}
	}
	return nil
}

// SetRegistry replaces the registry (after it was edited or imported).
func (t *Tracker) SetRegistry(reg []model.Tag) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.setRegistry(reg)
}

func (t *Tracker) setRegistry(reg []model.Tag) {
	old := t.registry
	t.registry = map[string]*model.Tag{}
	var coded []*tags.Coded
	var beacons []*tags.Beacon
	for i := range reg {
		r := &reg[i]
		key := r.Key()
		t.registry[key] = r
		switch r.Kind {
		case model.KindCoded:
			c := &tags.Coded{Key: key, ID: r.ID, Nominal: r.FreqHz, Offset: math.NaN(), Gaps: [3]float64{r.Gap1, r.Gap2, r.Gap3}, BI: r.BI, Registered: true}
			if r.OffsetKHz != nil {
				c.Offset = *r.OffsetKHz
			}
			coded = append(coded, c)
		case model.KindBeacon:
			beacons = append(beacons, &tags.Beacon{Key: key, ID: r.ID, Freq: r.FreqHz, PPM: r.PPM, MortalityPPM: r.MortPPM, Registered: true})
		}
	}
	// Learned ones stay, unless a registered tag now covers them.
	t.known.Coded, t.known.Beacons = coded, beacons
	for _, e := range t.byKey {
		if r := t.registry[e.Key]; r != nil {
			e.applyTag(r)
		} else if old[e.Key] != nil {
			e.tag, e.Registered = nil, false
		}
	}
	t.relearn()
	for _, f := range t.finders {
		f.Retain()
	}
}

// relearn puts back the learned tags and beacons known so far (from the stored
// transmitters and those heard since), except those a registered one covers.
func (t *Tracker) relearn() {
	if t.db == nil {
		return
	}
	var txs []model.Transmitter
	t.db.Where("key LIKE 'coded/%' OR key LIKE 'beacon/%'").Find(&txs)
	seen := map[string]bool{}
	for _, x := range txs {
		seen[x.Key] = true
		t.learnFrom(x.Key, x.FreqHz, x.BI, x.PPM, parseGaps(x.Gaps))
	}
	for _, e := range t.byKey {
		if !seen[e.Key] {
			t.learnFrom(e.Key, e.FreqHz, e.BI, e.PPM, e.Gaps)
		}
	}
}

func (t *Tracker) learnFrom(key string, freq, bi, ppm float64, gaps []float64) {
	switch {
	case strings.HasPrefix(key, "coded/") && len(gaps) == 3:
		c := &tags.Coded{Key: key, Nominal: freq, Offset: math.NaN(), BI: bi}
		copy(c.Gaps[:], gaps)
		if !t.superseded(c) {
			t.known.Coded = append(t.known.Coded, c)
		}
	case strings.HasPrefix(key, "beacon/"):
		if t.findRegBeacon(freq) == nil {
			t.known.Beacons = append(t.known.Beacons, &tags.Beacon{Key: key, Freq: freq, PPM: ppm})
		}
	}
}

// superseded says whether a registered tag has a learned one's gaps, interval and frequency.
func (t *Tracker) superseded(c *tags.Coded) bool {
	for _, r := range t.known.Coded {
		if r.Registered && math.Abs(r.BI-c.BI) <= 0.02 && math.Abs(r.Freq()-c.Nominal) <= t.Params.TagFreqTol &&
			math.Abs(r.Gaps[0]-c.Gaps[0]) <= t.Params.PulseSlop && math.Abs(r.Gaps[1]-c.Gaps[1]) <= t.Params.PulseSlop &&
			math.Abs(r.Gaps[2]-c.Gaps[2]) <= t.Params.PulseSlop {
			return true
		}
	}
	return false
}

func (t *Tracker) findRegBeacon(freq float64) *tags.Beacon {
	for _, b := range t.known.Beacons {
		if b.Registered && math.Abs(b.Freq-freq) <= t.Params.BeaconFreqTol {
			return b
		}
	}
	return nil
}

// Ingest takes a pulse from a radio.
func (t *Tracker) Ingest(cfg decoder.Config, p decoder.Pulse) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seq++
	sp := ScopePulse{Seq: t.seq, T: p.TS, Radio: cfg.Name, Freq: p.Freq, Width: p.WidthMs, SNR: p.SNR}
	t.bySeq[sp.Seq] = len(t.scope)
	t.scope = append(t.scope, sp)
	hs := append(t.heard[cfg.Name], now)
	for len(hs) > 0 && now.Sub(hs[0]) > time.Minute {
		hs = hs[1:]
	}
	t.heard[cfg.Name] = hs
	f := t.finders[cfg.Name]
	if f == nil {
		f = tags.NewFinder(t.Params, t.known)
		t.finders[cfg.Name] = f
	}
	f.Nominal = cfg.Motus
	for _, h := range f.Push(tags.Pulse{Seq: sp.Seq, T: p.TS, Freq: p.Freq, Width: p.WidthMs, SNR: p.SNR, Sig: p.Sig}) {
		t.hit(cfg, h)
	}
	t.trimScope(now)
}

func (t *Tracker) trimScope(now time.Time) {
	cut := 0
	limit := float64(now.Add(-ScopeFor).UnixNano()) / 1e9
	for cut < len(t.scope) && (t.scope[cut].T < limit || len(t.scope)-cut > scopeMax) {
		cut++
	}
	if cut < 1024 && len(t.scope) < scopeMax+1024 {
		return // trim in batches
	}
	t.scope = append([]ScopePulse(nil), t.scope[cut:]...)
	t.bySeq = make(map[uint64]int, len(t.scope))
	for i, s := range t.scope {
		t.bySeq[s.Seq] = i
	}
}

func (t *Tracker) newEntry(key, kind string) *entry {
	e := &entry{Live: Live{Key: key, Kind: kind}, radioSeen: map[string]time.Time{}}
	if r := t.registry[key]; r != nil {
		e.applyTag(r)
	}
	e.Name = NameOf(e.Live)
	t.byKey[key] = e
	return e
}

func (e *entry) applyTag(r *model.Tag) {
	e.tag, e.Registered, e.TagID = r, true, r.ID
	e.Label, e.Species, e.Project, e.MotusID = r.Label, r.Species, r.Project, r.MotusID
	if r.Kind == model.KindBeacon && r.PPM > 0 {
		e.UsualPPM = r.PPM
	}
	e.Name = NameOf(e.Live)
}

func (t *Tracker) hit(cfg decoder.Config, h tags.Hit) {
	at := unix(h.T)
	for _, s := range h.Pulses {
		if i, ok := t.bySeq[s]; ok && i < len(t.scope) && t.scope[i].Seq == s {
			t.scope[i].Key = h.Key
		}
	}
	if h.Part {
		return
	}
	e := t.byKey[h.Key]
	if e == nil {
		kind := model.KindCoded
		if h.Beacon != nil {
			kind = model.KindBeacon
		}
		e = t.newEntry(h.Key, kind)
		e.FirstSeen = at
	}
	if e.det == nil {
		e.FirstSeen, e.Hits, e.MaxSNR, e.Mortality, e.RateChanged, e.rateSaid, e.mortSaid = at, 0, 0, false, false, false, false
		e.Trend = nil
	}
	if c := h.Coded; c != nil {
		e.Gaps, e.BI = []float64{round1(c.Gaps[0]), round1(c.Gaps[1]), round1(c.Gaps[2])}, c.BI // its code, as registered or learned
		e.FreqHz = h.Freq
		e.DFreqKHz = math.Round((h.Freq-c.Nominal)/10) / 100
	}
	if b := h.Beacon; b != nil {
		e.FreqHz = h.Freq
		e.PPM = h.Rate
		if e.UsualPPM == 0 {
			e.UsualPPM = h.Rate // the rate it was first heard at
		}
		t.watchRate(e, b, at)
	}
	e.Hits++
	e.totalHits++
	e.radioSeen[cfg.Name] = at
	if !at.Before(e.LastSeen) {
		e.LastSeen, e.SNR = at, h.SNR
	}
	if h.SNR > e.MaxSNR {
		e.MaxSNR = h.SNR
		if e.det != nil {
			e.det.PeakAt = at
		}
	}
	if at.Sub(e.trendAt) >= trendEvery || len(e.Trend) == 0 {
		e.trendAt = at
		e.Trend = append(e.Trend, TrendPoint{T: at, SNR: round1(h.SNR)})
		for len(e.Trend) > 0 && at.Sub(e.Trend[0].T) > trendFor {
			e.Trend = e.Trend[1:]
		}
	} else if last := &e.Trend[len(e.Trend)-1]; h.SNR > last.SNR {
		last.SNR = round1(h.SNR) // the strongest of the interval
	}
	if e.det == nil {
		t.openDetection(e, cfg.Name)
	}
	t.updateDetection(e, cfg.Name, h, at)
	row := model.Hit{Time: at, Key: e.Key, Radio: cfg.Name, SNR: round1(h.SNR), Sig: round1(h.Sig), FreqHz: math.Round(h.Freq), PPM: h.Rate, Pulses: len(h.Pulses)}
	if h.Beacon == nil {
		t.pending = append(t.pending, row)
		return
	}
	if a := e.agg; a != nil && at.Sub(a.Time) < beaconStore && a.Radio == cfg.Name {
		a.SNR = (a.SNR*float64(a.Pulses) + h.SNR) / float64(a.Pulses+1)
		a.Sig = (a.Sig*float64(a.Pulses) + h.Sig) / float64(a.Pulses+1)
		a.Pulses++
		a.PPM, a.FreqHz = h.Rate, row.FreqHz
		return
	}
	if e.agg != nil {
		t.pending = append(t.pending, *e.agg)
	}
	e.agg = &row
}

// watchRate notices a beacon's rate leaving its usual one and holding: the
// mortality rate when the registry gives one, else a change of rate, which on
// many collars means the animal has not moved for hours.
func (t *Tracker) watchRate(e *entry, b *tags.Beacon, at time.Time) {
	mort := b.MortalityPPM > 0 && math.Abs(e.PPM-b.MortalityPPM) <= 0.1*b.MortalityPPM
	changed := e.UsualPPM > 0 && math.Abs(e.PPM-e.UsualPPM) > 0.25*e.UsualPPM
	if !mort && !changed {
		e.rateFrom = time.Time{}
		if e.RateChanged || e.Mortality {
			e.RateChanged, e.Mortality = false, false
			e.rateSaid, e.mortSaid = false, false
		}
		return
	}
	if e.rateFrom.IsZero() {
		e.rateFrom = at
		return
	}
	if at.Sub(e.rateFrom) < rateHold {
		return
	}
	if mort {
		e.Mortality = true
		if !e.mortSaid {
			e.mortSaid = true
			if e.det != nil {
				e.det.Mortality = true
			}
			t.emit(e, "wildlife.mortality", fmt.Sprintf("%s is in mortality mode: %s pulses a minute instead of %s", e.Name, fmtRate(e.PPM), fmtRate(e.UsualPPM)))
		}
		return
	}
	e.RateChanged = true
	if !e.rateSaid {
		e.rateSaid = true
		t.emit(e, "wildlife.rate", fmt.Sprintf("%s changed from %s to %s pulses a minute. On many collars this means the animal has not moved for hours",
			e.Name, fmtRate(e.UsualPPM), fmtRate(e.PPM)))
	}
}

func (t *Tracker) openDetection(e *entry, radio string) {
	d := &model.Detection{Key: e.Key, Kind: e.Kind, Start: e.FirstSeen, End: e.LastSeen, Open: true, PeakAt: e.LastSeen}
	e.det = d
	e.savedAt = t.now()
	if t.db != nil {
		t.saveTransmitter(e, 1)
		if err := t.db.Create(d).Error; err != nil {
			slog.Error("store detection", "key", e.Key, "err", err)
			return
		}
		e.DetectionID = d.ID
	}
	sum := "Heard " + describe(e)
	if e.Kind == model.KindCoded && !e.Registered && !t.stored[e.Key] {
		sum = "A coded tag not in the registry: " + describe(e)
	}
	t.stored[e.Key] = true
	e.heardAt = e.LastSeen
	t.emit(e, "wildlife.seen", sum)
}

func (t *Tracker) updateDetection(e *entry, radio string, h tags.Hit, at time.Time) {
	d := e.det
	if at.After(d.End) {
		d.End = at
	}
	d.Hits = e.Hits
	d.SumSNR += h.SNR
	if h.SNR >= d.MaxSNR {
		d.MaxSNR, d.PeakAt = h.SNR, at
	}
	if h.Rate > 0 {
		if d.MinPPM == 0 || h.Rate < d.MinPPM {
			d.MinPPM = h.Rate
		}
		d.MaxPPM = math.Max(d.MaxPPM, h.Rate)
	}
	if radio != "" && !strings.Contains(","+d.Radios+",", ","+radio+",") && len(d.Radios)+len(radio) < 250 {
		if d.Radios != "" {
			d.Radios += ","
		}
		d.Radios += radio
	}
}

// gapOf is how long a transmitter may be silent before its detection ends.
func gapOf(e *entry) time.Duration {
	if e.Kind == model.KindBeacon {
		return BeaconGap
	}
	return max(CodedGap, time.Duration(3*e.BI*float64(time.Second)))
}

// Run writes detections and hits until ctx ends, then once more.
func (t *Tracker) Run(ctx context.Context) {
	tk := time.NewTicker(flushEvery)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Flush(true)
			return
		case <-tk.C:
			t.Flush(false)
		}
	}
}

// Flush writes hits and totals, and closes detections that went silent. The
// final flush (shutdown) leaves detections open, for Load to resume.
func (t *Tracker) Flush(final bool) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, e := range t.byKey {
		if e.agg != nil && (now.Sub(e.agg.Time) >= beaconStore || final) {
			t.pending = append(t.pending, *e.agg)
			e.agg = nil
		}
		if e.det == nil {
			if now.Sub(e.LastSeen) > LiveFor {
				delete(t.byKey, e.Key)
			}
			continue
		}
		if now.Sub(e.LastSeen) > gapOf(e) && !final {
			t.closeDetection(e)
			delete(t.byKey, e.Key)
			continue
		}
		if now.Sub(e.savedAt) >= saveEvery || final {
			t.saveDetection(e)
		}
		if e.LastSeen.Sub(e.heardAt) >= events.HeardEvery {
			e.heardAt = e.LastSeen
			t.emit(e, events.Heard, "")
		}
	}
	if len(t.pending) == 0 || t.db == nil {
		t.pending = t.pending[:0]
		return
	}
	rows := make([]model.Hit, 0, len(t.pending))
	for _, h := range t.pending {
		if e := t.byKey[h.Key]; e != nil && e.det != nil && e.det.ID != 0 {
			h.DetectionID = e.det.ID
			rows = append(rows, h)
		}
	}
	t.pending = t.pending[:0]
	if len(rows) > 0 {
		if err := t.db.CreateInBatches(&rows, 500).Error; err != nil {
			slog.Error("store wildlife hits", "err", err)
		}
	}
}

func (t *Tracker) saveDetection(e *entry) {
	e.savedAt = t.now()
	if t.db == nil || e.det.ID == 0 {
		return
	}
	if err := t.db.Save(e.det).Error; err != nil {
		slog.Error("update detection", "key", e.Key, "err", err)
	}
	t.saveTransmitter(e, 0)
}

func (t *Tracker) closeDetection(e *entry) {
	d := e.det
	d.Open = false
	t.saveDetection(e)
	sum := fmt.Sprintf("%s gone after %s: %d %s, strongest %.0f dB, %s before it went", e.Name, fmtDuration(d.End.Sub(d.Start)), d.Hits,
		map[bool]string{true: "bursts", false: "pulses"}[e.Kind == model.KindCoded], d.MaxSNR, fmtDuration(d.End.Sub(d.PeakAt)))
	t.emit(e, "wildlife.gone", sum)
	e.det, e.DetectionID = nil, 0
}

// saveTransmitter upserts the transmitter with the hits since the last save.
func (t *Tracker) saveTransmitter(e *entry, newDetections int) {
	x := model.Transmitter{Key: e.Key, Kind: e.Kind, TagID: e.TagID, FreqHz: math.Round(e.FreqHz), BI: e.BI, PPM: e.PPM,
		FirstSeen: e.FirstSeen, LastSeen: e.LastSeen, Detections: newDetections, Hits: e.totalHits - e.savedHits, MaxSNR: e.MaxSNR}
	if len(e.Gaps) == 3 {
		x.Gaps = fmt.Sprintf("%.1f,%.1f,%.1f", e.Gaps[0], e.Gaps[1], e.Gaps[2])
	}
	if c := t.codedOf(e.Key); c != nil && strings.HasPrefix(e.Key, "coded/") {
		x.FreqHz = c.Nominal // a learned tag is stored with its nominal frequency, as it is matched
	}
	err := t.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"tag_id": gorm.Expr("excluded.tag_id"), "freq_hz": gorm.Expr("excluded.freq_hz"), "bi": gorm.Expr("excluded.bi"),
			"ppm":        gorm.Expr("CASE WHEN excluded.ppm > 0 THEN excluded.ppm ELSE wildlife_transmitters.ppm END"),
			"gaps":       gorm.Expr("coalesce(nullif(excluded.gaps, ''), wildlife_transmitters.gaps)"),
			"last_seen":  gorm.Expr("greatest(wildlife_transmitters.last_seen, excluded.last_seen)"),
			"detections": gorm.Expr("wildlife_transmitters.detections + excluded.detections"),
			"hits":       gorm.Expr("wildlife_transmitters.hits + excluded.hits"),
			"max_snr":    gorm.Expr("greatest(wildlife_transmitters.max_snr, excluded.max_snr)"),
		}),
	}).Create(&x).Error
	if err != nil {
		slog.Error("store transmitter", "key", e.Key, "err", err)
		return
	}
	e.savedHits = e.totalHits
}

func (t *Tracker) codedOf(key string) *tags.Coded {
	for _, c := range t.known.Coded {
		if c.Key == key {
			return c
		}
	}
	return nil
}

func (t *Tracker) emit(e *entry, kind, summary string) {
	if t.Emit == nil {
		return
	}
	attrs := map[string]any{"service": "wildlife", "kind": e.Kind, "registered": e.Registered}
	for k, v := range map[string]string{"label": e.Label, "species": e.Species, "project": e.Project} {
		if v != "" {
			attrs[k] = v
		}
	}
	if e.MotusID > 0 {
		attrs["motus_id"] = e.MotusID
	}
	if len(e.Gaps) == 3 {
		attrs["gaps_ms"] = e.Gaps
		attrs["burst_interval_s"] = e.BI
		attrs["mode"] = "Coded tag (Lotek)"
	} else {
		attrs["mode"] = "Pulsed beacon"
		if e.PPM > 0 {
			attrs["pulses_per_min"] = e.PPM
		}
	}
	data := map[string]any{"key": e.Key, "hits": e.Hits, "snr": round1(e.SNR), "max_snr": round1(e.MaxSNR)}
	if e.det != nil {
		data["detection_id"] = e.det.ID
	}
	if e.PPM > 0 {
		data["ppm"] = e.PPM
	}
	t.Emit(events.Event{
		Time: e.LastSeen, Kind: kind, Source: "wildlife", FreqHz: math.Round(e.FreqHz), LevelDb: e.SNR,
		Summary: truncate(summary, 255), Data: events.JSON(data),
		Entity: &events.Entity{Kind: "wildlife", Key: "wildlife/" + e.Key, Name: truncate(e.Name, 128), Source: "wildlife",
			FreqHz: math.Round(e.FreqHz), Attrs: events.JSON(attrs), FirstSeen: e.FirstSeen, LastSeen: e.LastSeen},
	})
}

// View returns the transmitters heard now, the latest first.
func (t *Tracker) View() View {
	now := t.now()
	v := View{Now: now, Receivers: []Receiver{}, Live: []Live{}}
	if t.Receivers != nil {
		v.Receivers = append(v.Receivers, t.Receivers()...)
	}
	t.mu.Lock()
	for _, hs := range t.heard {
		for _, at := range hs {
			if now.Sub(at) <= time.Minute {
				v.Stats.PulseRate++
			}
		}
	}
	for _, e := range t.byKey {
		if !e.liveAt(now) {
			continue
		}
		l := e.snapshot(now)
		v.Live = append(v.Live, l)
		if l.Kind == model.KindBeacon {
			v.Stats.Beacons++
		} else {
			v.Stats.Tags++
		}
	}
	t.mu.Unlock()
	sort.Slice(v.Live, func(i, j int) bool { return v.Live[i].LastSeen.After(v.Live[j].LastSeen) })
	if t.db != nil {
		y, m, d := now.Date()
		t.db.Model(&model.Detection{}).Where("start >= ?", time.Date(y, m, d, 0, 0, 0, 0, now.Location())).Count(&v.Stats.DetectionsToday)
		var n int64
		t.db.Model(&model.Transmitter{}).Count(&n)
		v.Stats.Known = int(n)
	}
	return v
}

// liveAt says whether a transmitter counts as heard now: within LiveFor, or
// within three of its burst intervals for a slow tag.
func (e *entry) liveAt(now time.Time) bool {
	return now.Sub(e.LastSeen) <= max(LiveFor, time.Duration(3*e.BI*float64(time.Second)))
}

func (e *entry) snapshot(now time.Time) Live {
	l := e.Live
	l.Radios = make([]string, 0, len(e.radioSeen))
	for r, at := range e.radioSeen {
		if now.Sub(at) <= max(LiveFor, time.Duration(3*e.BI*float64(time.Second))) {
			l.Radios = append(l.Radios, r)
		}
	}
	sort.Strings(l.Radios)
	l.Trend = append([]TrendPoint(nil), e.Trend...)
	l.SNR, l.MaxSNR = round1(l.SNR), round1(l.MaxSNR)
	return l
}

// LiveOf returns one transmitter as currently heard.
func (t *Tracker) LiveOf(key string) (Live, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.byKey[key]
	now := t.now()
	if e == nil || !e.liveAt(now) {
		return Live{}, false
	}
	return e.snapshot(now), true
}

// Scope returns the pulses of the last seconds, oldest first.
func (t *Tracker) Scope(seconds float64) []ScopePulse {
	t.mu.Lock()
	defer t.mu.Unlock()
	from := float64(t.now().UnixNano())/1e9 - seconds
	i := sort.Search(len(t.scope), func(i int) bool { return t.scope[i].T >= from })
	return append([]ScopePulse(nil), t.scope[i:]...)
}

// Pending returns the hits of a detection not written yet.
func (t *Tracker) Pending(detectionID uint) []model.Hit {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []model.Hit
	for _, h := range t.pending {
		if e := t.byKey[h.Key]; e != nil && e.det != nil && e.det.ID == detectionID {
			h.DetectionID = detectionID
			out = append(out, h)
		}
	}
	for _, e := range t.byKey {
		if e.det != nil && e.det.ID == detectionID && e.agg != nil {
			h := *e.agg
			h.DetectionID = detectionID
			out = append(out, h)
		}
	}
	return out
}

// DropRadio forgets a radio's pulses and finder (it was handed to another tool).
func (t *Tracker) DropRadio(name string) {
	t.mu.Lock()
	delete(t.heard, name)
	delete(t.finders, name)
	t.mu.Unlock()
}

// ---------------------------------------------------------------- helpers

// NameOf is how a transmitter is called: its label, its Motus ID, or what identifies it.
func NameOf(l Live) string {
	switch {
	case l.Label != "":
		return l.Label
	case l.MotusID > 0:
		return fmt.Sprintf("Motus tag %d", l.MotusID)
	case strings.HasPrefix(l.Key, "coded/"):
		p := strings.Split(l.Key, "/")
		if len(p) == 4 {
			return fmt.Sprintf("Coded tag %s ms, every %s s", strings.ReplaceAll(p[2], "-", "/"), p[3])
		}
	case strings.HasPrefix(l.Key, "beacon/"):
		return "Beacon " + strings.TrimPrefix(l.Key, "beacon/") + " MHz"
	case l.Kind == model.KindBeacon:
		return "Collar " + strings.TrimPrefix(l.Key, "tag/")
	}
	return "Tag " + strings.TrimPrefix(l.Key, "tag/")
}

func describe(e *entry) string {
	s := e.Name
	var extra []string
	if e.Species != "" {
		extra = append(extra, e.Species)
	}
	if e.Kind == model.KindBeacon && e.PPM > 0 {
		extra = append(extra, fmtRate(e.PPM)+" pulses a minute")
	}
	extra = append(extra, fmt.Sprintf("%.0f dB", e.SNR))
	return s + " (" + strings.Join(extra, ", ") + ")"
}

func parseGaps(s string) []float64 {
	var out []float64
	for _, p := range strings.Split(s, ",") {
		if f, err := strconv.ParseFloat(strings.TrimSpace(p), 64); err == nil {
			out = append(out, f)
		}
	}
	return out
}

func unix(ts float64) time.Time {
	s, f := math.Modf(ts)
	return time.Unix(int64(s), int64(math.Round(f*1e9)))
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

func fmtRate(r float64) string { return strconv.FormatFloat(math.Round(r), 'f', 0, 64) }

func fmtDuration(d time.Duration) string {
	if d < time.Minute {
		return "less than a minute"
	}
	h, m := int(d.Hours()), int(d.Minutes())%60
	if h == 0 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", h, m)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
