// SPDX-License-Identifier: AGPL-3.0-or-later

// Package meter estimates the cellular field around the antenna from the
// Observatory's sweeps. It never touches a radio: it asks the Observatory for
// the power in each cellular band, referenced to the receiver's own noise floor
// (whose level in dBm follows from the receiver's noise figure), and turns that
// into a field with the antenna's gain. Averages follow each standard's window
// (6 or 30 minutes); every minute is stored, so history follows calibration changes.
package meter

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/auth"
	"diphy/internal/core/events"
	"diphy/tools/exposure/model"
	"diphy/tools/exposure/norms"
)

// Settings is how the estimate is calibrated, and what it is compared with.
type Settings struct {
	Standard      string   `json:"standard"`         // primary standard (headline and alerts)
	AntennaGain   float64  `json:"antenna_gain_dbi"` // gain of the Observatory's antenna in the cellular bands
	LossDb        float64  `json:"loss_db"`          // cable, splitter, filter between antenna and radio
	NoiseFigure   *float64 `json:"noise_figure_db"`  // receiver noise figure; nil: from the radio kind and gain
	OffsetDb      float64  `json:"offset_db"`        // correction from a reference measurement
	UncertaintyDb float64  `json:"uncertainty_db"`   // ± on the field
	AlertPct      float64  `json:"alert_pct"`        // alert above this share of the primary standard's field limit
	Uplinks       bool     `json:"include_uplinks"`  // count phones' uplink bands in the total
}

// DefaultSettings: an unknown wideband antenna (0 dBi), no cable loss, no
// reference measurement, hence the wide ±9 dB.
func DefaultSettings() Settings {
	return Settings{Standard: "eu", UncertaintyDb: 9, AlertPct: 50, Uplinks: true}
}

// Normalize keeps settings in sane ranges.
func (s *Settings) Normalize() error {
	s.Standard = norms.StandardByID(s.Standard).ID
	switch {
	case s.AntennaGain < -30 || s.AntennaGain > 30:
		return fmt.Errorf("antenna gain %.1f dBi is out of range (−30…30)", s.AntennaGain)
	case s.LossDb < 0 || s.LossDb > 60:
		return fmt.Errorf("loss %.1f dB is out of range (0…60)", s.LossDb)
	case s.NoiseFigure != nil && (*s.NoiseFigure < 0 || *s.NoiseFigure > 40):
		return fmt.Errorf("noise figure %.1f dB is out of range (0…40)", *s.NoiseFigure)
	case math.Abs(s.OffsetDb) > 40:
		return fmt.Errorf("offset %.1f dB is out of range (−40…40)", s.OffsetDb)
	case s.UncertaintyDb < 0 || s.UncertaintyDb > 30:
		return fmt.Errorf("uncertainty %.1f dB is out of range (0…30)", s.UncertaintyDb)
	case s.AlertPct <= 0 || s.AlertPct > 1000:
		return fmt.Errorf("alert level %.0f %% is out of range", s.AlertPct)
	}
	return nil
}

// Receiver describes the radio behind a band's data.
type Receiver struct {
	Scanner string  `json:"scanner"`
	Kind    string  `json:"kind"` // hackrf | hackrf+amp | rtlsdr | diphysim | other
	NF      float64 `json:"noise_figure_db"`
	Rate    float64 `json:"-"` // sweep sample rate (diphy-soapy only), for the overload check
}

// receiverOf: the noise figure a radio has at its sweep settings. The HackRF's
// is high without its RF amplifier; these are typical values, not measured ones.
func receiverOf(name, kind, driver, gain string) Receiver {
	if kind == "" {
		kind = driver
	}
	r := Receiver{Scanner: name, Kind: kind}
	switch kind {
	case "hackrf":
		r.NF, r.Rate = 20, 20e6
		for _, part := range strings.Split(gain, ",") {
			k, v, _ := strings.Cut(part, "=")
			if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); strings.EqualFold(strings.TrimSpace(k), "AMP") && err == nil && n > 0 {
				r.Kind, r.NF = "hackrf+amp", 11
			}
		}
	case "rtlsdr":
		r.NF, r.Rate = 8, 2.4e6
	case "diphysim", "simulator":
		r.Kind, r.NF, r.Rate = "diphysim", 10, 2.4e6
	default:
		r.Kind, r.NF = "other", 12
	}
	if driver != "soapy" {
		r.Rate = 0 // levels in dBFS (full scale 0 dB) come only from diphy-soapy
	}
	return r
}

// nfFor is the noise figure for a stored receiver kind, unless the settings override it.
func (s Settings) nfFor(kind string) float64 {
	if s.NoiseFigure != nil {
		return *s.NoiseFigure
	}
	switch kind {
	case "hackrf":
		return 20
	case "hackrf+amp":
		return 11
	case "rtlsdr":
		return 8
	case "diphysim":
		return 10
	}
	return 12
}

// Field turns a band's noise-referenced power X (Hz: Σ over bins of
// (power/floor − 1) × bin width) into the field, V/m.
func (s Settings) Field(x float64, kind string, b norms.Band) float64 {
	if x <= 0 {
		return 0
	}
	p := norms.ThermalDbmHz + s.nfFor(kind) + 10*math.Log10(x) + s.LossDb + s.OffsetDb
	return norms.FieldOf(p, b.Fc(), s.AntennaGain)
}

type sample struct {
	t    time.Time
	x    float64 // noise-referenced power, Hz
	kind string
	dbfs float64 // the radio's input level on the busiest hop (NaN: unknown)
}

type bandState struct {
	band    norms.Band
	rx      *Receiver
	updated time.Time // the Observatory's row time of the last sample
	covered float64   // share of the band with data
	samples []sample  // the last 30 minutes
	minute  []sample  // since the last stored minute
}

// Meter polls the Observatory and keeps the estimate.
type Meter struct {
	DB       *gorm.DB
	Source   string // the Observatory's base URL, e.g. http://labs:8080/tools/observatory/
	Emit     func(events.Event)
	Interval time.Duration
	client   *http.Client

	mu       sync.RWMutex
	settings Settings
	bands    []*bandState
	status   Status
	alert    bool
	overload map[string]bool
}

// Status is how the data source is doing.
type Status struct {
	OK      bool       `json:"ok"`
	Message string     `json:"message,omitempty"`
	Polled  time.Time  `json:"polled"`
	Radios  []Receiver `json:"radios"`
}

func New(gdb *gorm.DB, source string, settings Settings) *Meter {
	m := &Meter{DB: gdb, Source: strings.TrimSuffix(source, "/") + "/", Interval: 5 * time.Second,
		client: &http.Client{Timeout: 8 * time.Second}, settings: settings, overload: map[string]bool{}}
	for _, b := range norms.Bands {
		m.bands = append(m.bands, &bandState{band: b})
	}
	return m
}

func (m *Meter) Settings() Settings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.settings
}

func (m *Meter) SetSettings(s Settings) {
	m.mu.Lock()
	m.settings = s
	m.mu.Unlock()
}

// Run polls until ctx ends, storing a row per band every minute.
func (m *Meter) Run(ctx context.Context) {
	tk := time.NewTicker(m.Interval)
	defer tk.Stop()
	lastMinute := time.Now().Truncate(time.Minute)
	for {
		m.poll(ctx)
		if now := time.Now().Truncate(time.Minute); now.After(lastMinute) {
			m.flush(lastMinute)
			lastMinute = now
		}
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

type bandPower struct {
	Scanner string    `json:"scanner"`
	Lo      float64   `json:"lo"`
	Hi      float64   `json:"hi"`
	Step    float64   `json:"step"`
	Covered float64   `json:"covered"`
	Excess  float64   `json:"excess"`
	RowDb   float64   `json:"row_db"`
	Updated time.Time `json:"updated"`
}

type scannerStatus struct {
	Name   string  `json:"name"`
	Driver string  `json:"driver"`
	Kind   string  `json:"kind"`
	Gain   string  `json:"gain"`
	Lo     float64 `json:"lo"`
	Hi     float64 `json:"hi"`
	State  string  `json:"state"`
}

type bandpowerReply struct {
	Bands    []bandPower     `json:"bands"`
	Scanners []scannerStatus `json:"scanners"`
}

func (m *Meter) fetch(ctx context.Context) (bandpowerReply, error) {
	rs := make([]string, len(norms.Bands))
	for i, b := range norms.Bands {
		rs[i] = strconv.FormatFloat(b.Lo, 'f', 0, 64) + "-" + strconv.FormatFloat(b.Hi, 'f', 0, 64)
	}
	var out bandpowerReply
	req, err := http.NewRequestWithContext(ctx, "GET", m.Source+"api/bandpower?r="+url.QueryEscape(strings.Join(rs, ",")), nil)
	if err != nil {
		return out, err
	}
	auth.Authorize(req)
	resp, err := m.client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return out, fmt.Errorf("the Observatory answered %s", resp.Status)
	}
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

// fresh: a band's data older than this is not used (a full HackRF sweep takes seconds).
const fresh = 2 * time.Minute

func (m *Meter) poll(ctx context.Context) {
	reply, err := m.fetch(ctx)
	now := time.Now()
	if err != nil {
		if ctx.Err() == nil {
			m.mu.Lock()
			if m.status.OK || m.status.Message == "" {
				slog.Warn("Observatory not reachable", "url", m.Source, "err", err)
			}
			m.status = Status{Message: "The Observatory is not reachable: " + err.Error(), Polled: now}
			m.mu.Unlock()
		}
		return
	}
	m.Ingest(reply, now)
}

// Ingest takes one answer from the Observatory.
func (m *Meter) Ingest(reply bandpowerReply, now time.Time) {
	rxs := map[string]Receiver{}
	for _, s := range reply.Scanners {
		rxs[s.Name] = receiverOf(s.Name, s.Kind, s.Driver, s.Gain)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	used := map[string]bool{}
	for _, bs := range m.bands {
		// The scanner that covers most of the band, then the most recent.
		var best *bandPower
		for i := range reply.Bands {
			bp := &reply.Bands[i]
			if bp.Lo != bs.band.Lo || bp.Hi != bs.band.Hi || now.Sub(bp.Updated) > fresh {
				continue
			}
			if best == nil || bp.Covered > best.Covered*1.05 || (bp.Covered >= best.Covered*0.95 && bp.Updated.After(best.Updated)) {
				best = bp
			}
		}
		cut := now.Add(-30 * time.Minute)
		for len(bs.samples) > 0 && bs.samples[0].t.Before(cut) {
			bs.samples = bs.samples[1:]
		}
		if best == nil {
			bs.rx, bs.covered = nil, 0
			continue
		}
		rx := rxs[best.Scanner]
		if rx.Scanner == "" {
			rx = receiverOf(best.Scanner, "", "", "")
		}
		bs.rx, bs.covered = &rx, best.Covered/(bs.band.Hi-bs.band.Lo)
		used[rx.Scanner] = true
		if !best.Updated.After(bs.updated) {
			continue // the same sweep as last time
		}
		bs.updated = best.Updated
		dbfs := math.NaN()
		if rx.Rate > 0 && best.Step > 0 && !math.IsInf(best.RowDb, 0) {
			dbfs = best.RowDb - 10*math.Log10(rx.Rate/best.Step)
		}
		// Scale to the whole band when part of it has no data.
		x := best.Excess * best.Step / math.Max(bs.covered, 0.01)
		smp := sample{t: now, x: x, kind: rx.Kind, dbfs: dbfs}
		bs.samples = append(bs.samples, smp)
		bs.minute = append(bs.minute, smp)
	}
	m.status = Status{OK: len(used) > 0, Polled: now}
	for _, s := range reply.Scanners {
		if used[s.Name] {
			m.status.Radios = append(m.status.Radios, rxs[s.Name])
		}
	}
	if !m.status.OK {
		m.status.Message = noDataMessage(reply)
	}
	m.checkAlerts(now)
}

// noDataMessage says why no band has data: what the Observatory's radios sweep instead.
func noDataMessage(reply bandpowerReply) string {
	const fix = " In Diphy Labs (Radios, R), give the Observatory a radio that reaches 2000 MHz (a HackRF on 24M-2000M), or extend its Ranges under Settings for Observatory."
	if len(reply.Scanners) == 0 {
		return "The Observatory has no radio." + fix
	}
	var parts []string
	reaches := false
	for _, s := range reply.Scanners {
		parts = append(parts, fmt.Sprintf("%s sweeps %s–%s MHz (%s)", s.Name, mhz(s.Lo), mhz(s.Hi), s.State))
		if s.Hi > norms.Bands[0].Lo && s.Lo < norms.Bands[len(norms.Bands)-1].Hi {
			reaches = true
		}
	}
	msg := "The Observatory's radios: " + strings.Join(parts, "; ") + "."
	if reaches {
		return msg + " Its range covers the cellular bands but no recent sweep reached them (the last 2 minutes): wait for a full sweep, or check the radio is scanning."
	}
	return msg + " None reaches the cellular bands (700–2000 MHz)." + fix
}

func mhz(hz float64) string { return strconv.FormatFloat(hz/1e6, 'f', -1, 64) }

// flush stores the minute that ended at t (one row per band with data).
func (m *Meter) flush(t time.Time) {
	m.mu.Lock()
	var rows []model.Sample
	for _, bs := range m.bands {
		if len(bs.minute) == 0 {
			continue
		}
		var sum, mx float64
		for _, s := range bs.minute {
			sum += s.x
			mx = math.Max(mx, s.x)
		}
		rows = append(rows, model.Sample{Time: t, Band: bs.band.ID, Rx: bs.minute[len(bs.minute)-1].kind,
			X: sum / float64(len(bs.minute)), XMax: mx, N: len(bs.minute)})
		bs.minute = nil
	}
	m.mu.Unlock()
	if len(rows) > 0 && m.DB != nil {
		if err := m.DB.Create(&rows).Error; err != nil {
			slog.Error("store exposure minute", "err", err)
		}
	}
}

// avgX is the mean noise-referenced power over the last d (0: the latest sample).
func (bs *bandState) avgX(now time.Time, d time.Duration) (x float64, kind string, ok bool) {
	if len(bs.samples) == 0 {
		return 0, "", false
	}
	last := bs.samples[len(bs.samples)-1]
	if d == 0 {
		return last.x, last.kind, now.Sub(last.t) < fresh
	}
	n := 0
	for i := len(bs.samples) - 1; i >= 0 && now.Sub(bs.samples[i].t) <= d; i-- {
		x += bs.samples[i].x
		n++
	}
	if n == 0 {
		return 0, "", false
	}
	return x / float64(n), last.kind, true
}

func (m *Meter) counted(b norms.Band) bool { return b.Link == "down" || m.settings.Uplinks }

// ratio is a standard's exposure ratio in power, Σ S/S_limit over the bands,
// over its own averaging window.
func (m *Meter) ratio(st norms.Standard, now time.Time) (r float64, ok bool) {
	for _, bs := range m.bands {
		if !m.counted(bs.band) {
			continue
		}
		x, kind, has := bs.avgX(now, time.Duration(st.AvgMin)*time.Minute)
		if !has {
			continue
		}
		ok = true
		e := m.settings.Field(x, kind, bs.band)
		q := (e * e) / math.Pow(st.LimitE(bs.band.Fc()), 2)
		r += q
	}
	return r, ok
}

func (m *Meter) checkAlerts(now time.Time) {
	if m.Emit == nil {
		return
	}
	st := norms.StandardByID(m.settings.Standard)
	if r, ok := m.ratio(st, now); ok {
		pct := 100 * math.Sqrt(r)
		data := events.JSON(map[string]any{"standard": st.ID, "field_pct": round(pct, 1), "uncertainty_db": m.settings.UncertaintyDb})
		switch {
		case !m.alert && pct >= m.settings.AlertPct:
			m.alert = true
			m.Emit(events.Event{Time: now, Kind: "exposure.high", Source: "exposure", LevelDb: 20 * math.Log10(pct/100), Data: data,
				Summary: fmt.Sprintf("Cellular field estimated at %s of the %s limit (alert at %s)", pctText(pct), st.Name, pctText(m.settings.AlertPct))})
		case m.alert && pct < m.settings.AlertPct*0.8:
			m.alert = false
			m.Emit(events.Event{Time: now, Kind: "exposure.normal", Source: "exposure", LevelDb: 20 * math.Log10(pct/100), Data: data,
				Summary: fmt.Sprintf("Cellular field back to %s of the %s limit", pctText(pct), st.Name)})
		}
	}
	for _, bs := range m.bands {
		if len(bs.samples) == 0 {
			continue
		}
		d := bs.samples[len(bs.samples)-1].dbfs
		over := d > OverloadDbfs
		if over && !m.overload[bs.band.ID] {
			m.Emit(events.Event{Time: now, Kind: "exposure.overload", Source: "exposure", FreqHz: bs.band.Fc(), LevelDb: d,
				Summary: fmt.Sprintf("The radio is near overload in the %s %slink band (%.0f dBFS): the estimate there reads low", bs.band.Name, bs.band.Link, d),
				Data:    events.JSON(map[string]any{"band": bs.band.ID, "dbfs": round(d, 1)})})
		}
		if over || d < OverloadDbfs-3 {
			m.overload[bs.band.ID] = over
		}
	}
}

// OverloadDbfs: the input level (RMS, dBFS) above which cellular signals, with
// their ~10 dB peaks, start to clip the radio's converter.
const OverloadDbfs = -12

// pctText writes a share with the digits that matter: 0.35 %, 4.2 %, 37 %.
func pctText(p float64) string {
	switch {
	case p < 1:
		return strconv.FormatFloat(p, 'f', 2, 64) + " %"
	case p < 10:
		return strconv.FormatFloat(p, 'f', 1, 64) + " %"
	}
	return strconv.FormatFloat(p, 'f', 0, 64) + " %"
}

func round(v float64, d int) float64 {
	p := math.Pow(10, float64(d))
	return math.Round(v*p) / p
}

// ---------------------------------------------------------------- the live view

// BandView is one band in the live view. Fields are V/m.
type BandView struct {
	norms.Band
	Now     *float64 `json:"e_now"`
	Avg6    *float64 `json:"e_6min"`
	Avg30   *float64 `json:"e_30min"`
	Share   float64  `json:"share"`   // of the counted total (6-minute power)
	Covered float64  `json:"covered"` // share of the band with data
	Dbfs    *float64 `json:"dbfs"`    // the radio's input level
	Counted bool     `json:"counted"`
	Radio   string   `json:"radio,omitempty"`
}

// StandardView is how the estimate compares with one standard.
type StandardView struct {
	norms.Standard
	Pct   *float64 `json:"field_pct"` // estimate as a share of the field limit, %
	PctHi *float64 `json:"field_pct_hi"`
	Limit float64  `json:"limit_e"` // field limit at the strongest band (or 900 MHz), V/m
}

// View is the live state the page polls.
type View struct {
	Time       time.Time      `json:"time"`
	Status     Status         `json:"status"`
	Settings   Settings       `json:"settings"`
	Total      *Total         `json:"total"`
	Bands      []BandView     `json:"bands"`
	Standards  []StandardView `json:"standards"`
	Unmeasured []string       `json:"unmeasured"`
	Alert      bool           `json:"alert"`
}

// Total is the counted bands together (6-minute average), V/m.
type Total struct {
	E   float64 `json:"e"`
	Lo  float64 `json:"e_lo"`
	Hi  float64 `json:"e_hi"`
	Now float64 `json:"e_now"`
}

func ptr(v float64) *float64 { return &v }

func (m *Meter) View() View {
	m.mu.RLock()
	defer m.mu.RUnlock()
	now := time.Now()
	s := m.settings
	v := View{Time: now, Status: m.status, Settings: s, Unmeasured: norms.Unmeasured, Alert: m.alert}
	var s6, sNow float64
	have := false
	strongest := 900 * norms.MHz
	var strongestS float64
	for _, bs := range m.bands {
		bv := BandView{Band: bs.band, Covered: bs.covered, Counted: m.counted(bs.band)}
		if bs.rx != nil {
			bv.Radio = bs.rx.Scanner
		}
		if x, kind, ok := bs.avgX(now, 0); ok {
			bv.Now = ptr(s.Field(x, kind, bs.band))
			if d := bs.samples[len(bs.samples)-1].dbfs; !math.IsNaN(d) {
				bv.Dbfs = ptr(round(d, 1))
			}
		}
		if x, kind, ok := bs.avgX(now, 6*time.Minute); ok {
			bv.Avg6 = ptr(s.Field(x, kind, bs.band))
		}
		if x, kind, ok := bs.avgX(now, 30*time.Minute); ok {
			bv.Avg30 = ptr(s.Field(x, kind, bs.band))
		}
		if bv.Counted && bv.Avg6 != nil {
			have = true
			d := norms.Density(*bv.Avg6)
			s6 += d
			if d > strongestS {
				strongestS, strongest = d, bs.band.Fc()
			}
			if bv.Now != nil {
				sNow += norms.Density(*bv.Now)
			}
		}
		v.Bands = append(v.Bands, bv)
	}
	if have {
		for i := range v.Bands {
			if v.Bands[i].Counted && v.Bands[i].Avg6 != nil && s6 > 0 {
				v.Bands[i].Share = norms.Density(*v.Bands[i].Avg6) / s6
			}
		}
		e := math.Sqrt(s6 * norms.Z0)
		k := math.Pow(10, s.UncertaintyDb/20)
		v.Total = &Total{E: e, Lo: e / k, Hi: e * k, Now: math.Sqrt(sNow * norms.Z0)}
	}
	k := math.Pow(10, s.UncertaintyDb/20)
	for _, st := range norms.Standards {
		sv := StandardView{Standard: st, Limit: st.LimitE(strongest)}
		if r, ok := m.ratio(st, now); ok {
			sv.Pct, sv.PctHi = ptr(100*math.Sqrt(r)), ptr(100*math.Sqrt(r)*k)
		}
		v.Standards = append(v.Standards, sv)
	}
	return v
}

// ---------------------------------------------------------------- history

// Point is the counted bands' field over one bucket, V/m, and its share of the
// primary standard's limit (%).
type Point struct {
	T   time.Time `json:"t"`
	E   float64   `json:"e"`
	Max float64   `json:"e_max"`
	Pct float64   `json:"pct"`
}

// History buckets the stored minutes over the last hours, with today's calibration.
func (m *Meter) History(hours int) ([]Point, int, error) {
	bucket := 60 // seconds
	switch {
	case hours > 24*7:
		bucket = 3600
	case hours > 48:
		bucket = 900
	case hours > 6:
		bucket = 300
	}
	type row struct {
		T    time.Time
		Band string
		Rx   string
		X    float64
		XMax float64
	}
	var rows []row
	err := m.DB.Raw(`SELECT to_timestamp(floor(extract(epoch FROM time) / ?) * ?) AS t, band, max(rx) AS rx, avg(x) AS x, max(x_max) AS x_max
		FROM exposure_samples WHERE time > ? GROUP BY 1, 2 ORDER BY 1`, bucket, bucket, time.Now().Add(-time.Duration(hours)*time.Hour)).Scan(&rows).Error
	if err != nil {
		return nil, bucket, err
	}
	s := m.Settings()
	st := norms.StandardByID(s.Standard)
	byID := map[string]norms.Band{}
	for _, b := range norms.Bands {
		if b.Link == "down" || s.Uplinks {
			byID[b.ID] = b
		}
	}
	type acc struct{ s, smax, r float64 }
	sums := map[time.Time]*acc{}
	for _, r := range rows {
		b, ok := byID[r.Band]
		if !ok {
			continue
		}
		a := sums[r.T]
		if a == nil {
			a = &acc{}
			sums[r.T] = a
		}
		e := s.Field(r.X, r.Rx, b)
		a.s += norms.Density(e)
		a.smax += norms.Density(s.Field(r.XMax, r.Rx, b))
		q := e * e / math.Pow(st.LimitE(b.Fc()), 2)
		a.r += q
	}
	out := make([]Point, 0, len(sums))
	for t, a := range sums {
		out = append(out, Point{T: t, E: math.Sqrt(a.s * norms.Z0), Max: math.Sqrt(a.smax * norms.Z0), Pct: 100 * math.Sqrt(a.r)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	return out, bucket, nil
}
