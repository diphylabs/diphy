// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/events"
)

// A band's history: which frequencies in a band saved from the Observatory were on
// the air, and when. The Observatory reports a busy band every minute (band.active,
// naming each signal on the air in it, "on_air") and each signal coming on the air
// in it (band.signal); older band.active name only the strongest signal.
const (
	bandHistFine    = 2000 // the band is cut into this many slices to tell signals apart
	bandHistMaxSpan = 90 * 24 * time.Hour
	bandHistSignals = 500 // the most frequencies listed
)

// bandHistCell is one slice of the band in one stretch of time, as the query sums it.
type bandHistCell struct {
	T, Fb    int // the stretch of time, the slice of the band
	Minutes  int64
	Arrivals int64
	N        int64   // readings
	Fsum     float64 // their frequencies, summed
	Bw       *float64
	Snr      *float64
	First    time.Time
	Last     time.Time
	Label    *string
}

// BandFreq is a frequency seen in a band: the readings near it taken together.
type BandFreq struct {
	FreqHz   float64   `json:"freq_hz"`
	BwHz     float64   `json:"bw_hz,omitempty"`
	Label    string    `json:"label,omitempty"`
	Minutes  int64     `json:"minutes"`  // the minutes it was heard on the air
	Arrivals int64     `json:"arrivals"` // the times it came on the air
	SNRDb    *float64  `json:"snr_db,omitempty"`
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`

	n, bwN  int64
	fsum    float64
	bwSum   float64
	lastBin float64 // the mean frequency of its highest slice
	lastBw  float64
	labelAt time.Time
}

// bandFreqs takes the slices of the band with readings in them (fine, by slice) and
// joins neighbours into the frequencies seen: a slice joins the one below when they
// are closer than a quarter of the signal's width (so a measurement wobbling within
// its channel stays one frequency), and never further than two slices or 2 kHz apart
// for signals of unknown width.
func bandFreqs(fine map[int]*bandHistCell, step float64) []BandFreq {
	keys := make([]int, 0, len(fine))
	for k := range fine {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []BandFreq
	for _, k := range keys {
		c := fine[k]
		f := c.Fsum / float64(c.N)
		bw := 0.0
		if c.Bw != nil {
			bw = *c.Bw
		}
		if n := len(out); n > 0 {
			p := &out[n-1]
			gap := max(2*step, 2e3)
			if bw > 0 && p.lastBw > 0 {
				gap = max(gap, min(bw, p.lastBw)/4)
			}
			if f-p.lastBin <= gap {
				p.add(c, f, bw)
				continue
			}
		}
		out = append(out, BandFreq{First: c.First, Last: c.Last})
		out[len(out)-1].add(c, f, bw)
	}
	for i := range out {
		p := &out[i]
		p.FreqHz = math.Round(p.fsum / float64(p.n))
		if p.bwN > 0 {
			p.BwHz = math.Round(p.bwSum / float64(p.bwN))
		}
	}
	return out
}

func (p *BandFreq) add(c *bandHistCell, f, bw float64) {
	p.n += c.N
	p.fsum += c.Fsum
	if bw > 0 {
		p.bwSum += bw * float64(c.N)
		p.bwN += c.N
	}
	p.Minutes += c.Minutes
	p.Arrivals += c.Arrivals
	if c.Snr != nil && (p.SNRDb == nil || *c.Snr > *p.SNRDb) {
		v := *c.Snr
		p.SNRDb = &v
	}
	if c.First.Before(p.First) {
		p.First = c.First
	}
	if c.Last.After(p.Last) {
		p.Last = c.Last
	}
	if c.Label != nil && *c.Label != "" && !c.Last.Before(p.labelAt) {
		p.Label, p.labelAt = *c.Label, c.Last
	}
	p.lastBin, p.lastBw = f, bw
}

// bandHistory answers GET /api/labs/entities/{id}/band?since=24h&rows=&cols=&lo=&hi=:
// for a band (or lo–hi in it, in Hz), a grid of time (rows, the oldest first) by frequency (cols, lo to hi), each
// cell [row, col, minutes on the air, best SNR or null] for the busiest signal in it,
// and the frequencies seen, lo to hi.
func (s *Server) bandHistory(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var e events.Entity
	if err := s.DB.First(&e, id).Error; err != nil {
		code := 500
		if errors.Is(err, gorm.ErrRecordNotFound) {
			code = http.StatusNotFound
		}
		writeErr(w, code, err)
		return
	}
	var a struct {
		Lo float64 `json:"lo_hz"`
		Hi float64 `json:"hi_hz"`
	}
	if e.Kind != "band" || json.Unmarshal([]byte(e.Attrs), &a) != nil || a.Hi <= a.Lo {
		writeErr(w, http.StatusBadRequest, errors.New("this entry is not a band saved from the Observatory"))
		return
	}
	// A part of the band, zoomed in on: lo–hi inside it, at least 1 kHz.
	band := a
	if lo, hi := qFloat(r, "lo"), qFloat(r, "hi"); hi-lo >= 1e3 {
		a.Lo, a.Hi = max(lo, band.Lo), min(hi, band.Hi)
		if a.Hi-a.Lo < 1e3 {
			a = band
		}
	}
	rows := min(max(qInt(r, "rows", 120), 10), 500)
	cols := min(max(qInt(r, "cols", 240), 20), 1000)
	until := time.Now().Truncate(time.Minute).Add(time.Minute)
	since := qTime(r, "since")
	if since.IsZero() {
		since = until.Add(-24 * time.Hour)
	}
	span := min(max(until.Sub(since), time.Hour), bandHistMaxSpan)
	// A row is whole minutes (the Observatory reports a busy band once a minute).
	bucket := max(time.Minute, (span/time.Duration(rows) + time.Minute - 1).Truncate(time.Minute))
	rows = int((span + bucket - 1) / bucket)
	from := until.Add(-time.Duration(rows) * bucket)
	step := max((a.Hi-a.Lo)/bandHistFine, 10)

	var cells []bandHistCell
	err = s.DB.Raw(`WITH sig AS (
		SELECT e.time, e.kind, (x->>'freq_hz')::float8 AS f,
			CASE WHEN jsonb_typeof(x->'bw_hz') = 'number' THEN (x->>'bw_hz')::float8 END AS bw,
			CASE WHEN jsonb_typeof(x->'snr_db') = 'number' THEN (x->>'snr_db')::float8 END AS snr,
			nullif(x->>'label', '') AS label
		FROM events e CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(e.data->'on_air') = 'array' THEN e.data->'on_air'
			ELSE jsonb_build_array(jsonb_build_object('freq_hz', e.freq_hz, 'snr_db', nullif(e.level_db, 0), 'label', e.data->>'label')) END) x
		WHERE e.entity_id = @id AND e.kind IN ('band.active', 'band.signal') AND e.time >= CAST(@from AS timestamptz) AND e.time < CAST(@until AS timestamptz)
			AND jsonb_typeof(x->'freq_hz') = 'number')
	SELECT floor(extract(epoch FROM time - CAST(@from AS timestamptz)) / CAST(@bucket AS float8))::int AS t,
		floor((f - CAST(@lo AS float8)) / CAST(@step AS float8))::int AS fb,
		count(DISTINCT date_trunc('minute', time)) AS minutes, count(*) FILTER (WHERE kind = 'band.signal') AS arrivals,
		count(*) AS n, sum(f) AS fsum, avg(bw) AS bw, max(snr) AS snr, min(time) AS first, max(time) AS last,
		(array_agg(label ORDER BY time DESC) FILTER (WHERE label IS NOT NULL))[1] AS label
	FROM sig WHERE f >= CAST(@lo AS float8) AND f <= CAST(@hi AS float8) GROUP BY 1, 2`,
		map[string]any{"id": e.ID, "from": from, "until": until, "bucket": bucket.Seconds(), "lo": a.Lo, "hi": a.Hi, "step": step}).
		Scan(&cells).Error
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	// The grid: in each cell, the busiest slice of the band in it.
	type gridCell struct {
		minutes int64
		snr     *float64
	}
	grid := map[[2]int]*gridCell{}
	fine := map[int]*bandHistCell{}
	for i := range cells {
		c := &cells[i]
		if c.N == 0 || c.T < 0 || c.T >= rows {
			continue
		}
		col := min(int((c.Fsum/float64(c.N)-a.Lo)/(a.Hi-a.Lo)*float64(cols)), cols-1)
		g := grid[[2]int{c.T, col}]
		if g == nil {
			g = &gridCell{}
			grid[[2]int{c.T, col}] = g
		}
		g.minutes = max(g.minutes, c.Minutes)
		if c.Snr != nil && (g.snr == nil || *c.Snr > *g.snr) {
			g.snr = c.Snr
		}
		f := fine[c.Fb]
		if f == nil {
			cp := *c
			fine[c.Fb] = &cp
			continue
		}
		if c.Bw != nil { // the mean width, by readings
			v := *c.Bw
			if f.Bw != nil {
				v = (*f.Bw*float64(f.N) + *c.Bw*float64(c.N)) / float64(f.N+c.N)
			}
			f.Bw = &v
		}
		f.Minutes += c.Minutes
		f.Arrivals += c.Arrivals
		f.N += c.N
		f.Fsum += c.Fsum
		if c.Snr != nil && (f.Snr == nil || *c.Snr > *f.Snr) {
			f.Snr = c.Snr
		}
		if c.First.Before(f.First) {
			f.First = c.First
		}
		if c.Last.After(f.Last) {
			f.Last = c.Last
			if c.Label != nil {
				f.Label = c.Label
			}
		} else if f.Label == nil {
			f.Label = c.Label
		}
	}
	out := make([][4]any, 0, len(grid))
	for k, g := range grid {
		var snr any
		if g.snr != nil {
			snr = math.Round(*g.snr*10) / 10
		}
		out = append(out, [4]any{k[0], k[1], g.minutes, snr})
	}
	freqs := bandFreqs(fine, step)
	if len(freqs) > bandHistSignals { // the busiest
		slices.SortFunc(freqs, func(x, y BandFreq) int { return cmp.Compare(y.Minutes, x.Minutes) })
		freqs = freqs[:bandHistSignals]
		slices.SortFunc(freqs, func(x, y BandFreq) int { return cmp.Compare(x.FreqHz, y.FreqHz) })
	}
	if freqs == nil {
		freqs = []BandFreq{}
	}
	writeJSON(w, 200, map[string]any{"lo": a.Lo, "hi": a.Hi, "band_lo": band.Lo, "band_hi": band.Hi, "from": from, "until": until, "row_s": bucket.Seconds(),
		"rows": rows, "cols": cols, "cells": out, "signals": freqs})
}

// bandOnAir names the signals on the air in band id at its latest report since t, as
// the Observatory wrote it ("FM broadcast on 90.4418 MHz, 94.2000 MHz and 2 more"),
// or "" when no report since says.
func (s *Server) bandOnAir(id uint, since time.Time) string {
	var sum []string
	s.DB.Model(&events.Event{}).Where("entity_id = ? AND kind = 'band.active' AND time > ?", id, since).
		Order("time DESC").Limit(1).Pluck("summary", &sum)
	if len(sum) == 0 {
		return ""
	}
	rest, _ := strings.CutPrefix(sum[0], "Active: ")
	if rest == sum[0] {
		return ""
	}
	return rest
}

// qFloat reads a number from the query; 0 when there is none.
func qFloat(r *http.Request, k string) float64 {
	v, _ := strconv.ParseFloat(r.URL.Query().Get(k), 64)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
