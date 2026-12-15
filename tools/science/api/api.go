// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Science tool's JSON API (under /tools/science/ in Labs).
package api

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"gorm.io/gorm"

	"diphy/tools/science/measure"
	"diphy/tools/science/model"
	"diphy/tools/science/receivers"
	"diphy/tools/science/record"
)

type Server struct {
	DB       *gorm.DB
	Recorder *record.Recorder
	Radios   *receivers.Manager
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/radios", s.radios)
	mux.HandleFunc("GET /api/hydrogen", s.hydrogen)
	mux.HandleFunc("GET /api/meteors", s.meteors)
	mux.HandleFunc("GET /api/meteors/echo", s.echo)
	mux.HandleFunc("GET /api/meteors.csv", s.meteorsCSV)
	mux.HandleFunc("GET /api/doppler", s.doppler)
	mux.HandleFunc("GET /api/doppler.csv", s.dopplerCSV)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) live(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, struct {
		Radios []receivers.Status `json:"radios"`
		record.View
	}{s.Radios.Statuses(), s.Recorder.View()})
}

func (s *Server) radios(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"radios": s.Radios.Statuses()})
}

// hours reads ?hours (default def, at most 90 days).
func hours(r *http.Request, def float64) float64 {
	h, err := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if err != nil || h <= 0 {
		h = def
	}
	return min(h, 90*24)
}

func since(h float64) time.Time { return time.Now().Add(-time.Duration(h * float64(time.Hour))) }

// freq reads ?freq ("" or 0: any).
func freq(r *http.Request) (float64, error) {
	q := r.URL.Query().Get("freq")
	if q == "" {
		return 0, nil
	}
	return measure.ParseHz(q)
}

// ---------------------------------------------------------------- hydrogen

// The velocity grid spectra are put on: ±250 km/s holds all of the Milky Way's
// hydrogen seen from here, at 2 km/s (about the channels' own width).
const (
	vLo   = -250.0
	vStep = 2.0
	vN    = 251
	maxWF = 720 // waterfall rows at most
)

// hydrogen: the spectra of ?hours (default 24) from ?radio (default: all), as a
// list, as a waterfall on a common velocity grid (against the local standard of
// rest when every spectrum knows where it pointed), and their average, which is
// a longer integration of whatever the antenna saw over the period.
func (s *Server) hydrogen(w http.ResponseWriter, r *http.Request) {
	h := hours(r, 24)
	q := s.DB.Where("time >= ?", since(h))
	if radio := r.URL.Query().Get("radio"); radio != "" {
		q = q.Where("radio = ?", radio)
	}
	var rows []model.Spectrum
	if err := q.Order("time").Limit(20000).Find(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	lsr := len(rows) > 0
	for _, row := range rows {
		lsr = lsr && row.VLSRCorr != nil
	}
	type item struct {
		Time     time.Time `json:"time"`
		Radio    string    `json:"radio"`
		Peak     float64   `json:"peak"`
		Velocity float64   `json:"velocity"`
		SNR      float64   `json:"snr"`
		Area     float64   `json:"area"`
		L        *float64  `json:"l,omitempty"`
		B        *float64  `json:"b,omitempty"`
	}
	list := make([]item, len(rows))
	grid := make([][]float64, len(rows))
	for i, row := range rows {
		sp := record.SpectrumOf(row)
		if !lsr {
			sp.Coords = nil
		}
		list[i] = item{Time: row.Time, Radio: row.Radio, Peak: row.Peak, Velocity: sp.Velocity(row.PeakHz), SNR: row.SNR, Area: row.Area, L: row.L, B: row.B}
		grid[i] = OnGrid(sp)
	}
	// The waterfall: consecutive spectra averaged together down to maxWF rows.
	per := max(1, int(math.Ceil(float64(len(grid))/maxWF)))
	wf := [][]*float64{}
	times := []time.Time{}
	for i := 0; i < len(grid); i += per {
		j := min(len(grid), i+per)
		wf = append(wf, nulls(mean(grid[i:j])))
		times = append(times, rows[j-1].Time)
	}
	avg := nulls(mean(grid))
	noise := 0.0
	if len(rows) > 0 {
		for _, row := range rows {
			noise += row.Noise * row.Noise
		}
		noise = math.Sqrt(noise) / float64(len(rows))
	}
	frame := "topocentric"
	if lsr {
		frame = "lsr"
	}
	writeJSON(w, 200, map[string]any{"hours": h, "frame": frame, "spectra": list,
		"grid":      map[string]any{"v0": vLo, "dv": vStep, "n": vN},
		"waterfall": map[string]any{"times": times, "rows": wf, "per": per},
		"average":   map[string]any{"ratio": avg, "count": len(rows), "noise": noise}})
}

// OnGrid puts a spectrum's channels on the velocity grid, by linear interpolation
// (NaN outside the spectrum, written as null).
func OnGrid(sp measure.Spectrum) []float64 {
	out := make([]float64, vN)
	n := len(sp.Ratio)
	for k := range out {
		out[k] = math.NaN()
	}
	if n < 2 || sp.DF == 0 {
		return out
	}
	corr := 0.0
	if sp.Coords != nil {
		corr = sp.Coords.VLSRCorr
	}
	for k := range out {
		v := vLo + float64(k)*vStep
		hz := sp.Rest * (1 - (v-corr)/299792.458) // the inverse of Spectrum.Velocity
		x := (hz - sp.F0) / sp.DF
		i := int(math.Floor(x))
		if i < 0 || i+1 >= n {
			continue
		}
		f := x - float64(i)
		out[k] = sp.Ratio[i]*(1-f) + sp.Ratio[i+1]*f
	}
	return out
}

// nulls writes NaN as null (JSON has no NaN), to 5 decimals.
func nulls(v []float64) []*float64 {
	out := make([]*float64, len(v))
	for i, x := range v {
		if !math.IsNaN(x) {
			x = math.Round(x*1e5) / 1e5
			out[i] = &x
		}
	}
	return out
}

// mean averages rows channel by channel, leaving out NaNs.
func mean(rows [][]float64) []float64 {
	out := make([]float64, vN)
	for k := range out {
		sum, n := 0.0, 0
		for _, row := range rows {
			if !math.IsNaN(row[k]) {
				sum += row[k]
				n++
			}
		}
		out[k] = math.NaN()
		if n > 0 {
			out[k] = sum / float64(n)
		}
	}
	return out
}

// ---------------------------------------------------------------- meteors

// meteors: the echoes of ?hours (default 24) on ?freq (default: all), without
// their pictures, and the count per hour.
func (s *Server) meteors(w http.ResponseWriter, r *http.Request) {
	h := hours(r, 24)
	f, err := freq(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	q := func() *gorm.DB {
		q := s.DB.Model(&model.Echo{}).Where("time >= ?", since(h))
		if f > 0 {
			q = q.Where("freq_hz = ?", f)
		}
		return q
	}
	rows := []model.Echo{}
	if err := q().Omit("img").Order("time").Limit(20000).Find(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	counts := []struct {
		Hour time.Time `json:"hour"`
		N    int       `json:"n"`
		Long int       `json:"long"`
	}{}
	if err := q().Select("date_trunc('hour', time) AS hour, count(*) FILTER (WHERE NOT long) AS n, count(*) FILTER (WHERE long) AS long").
		Group("hour").Order("hour").Scan(&counts).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"hours": h, "echoes": rows, "per_hour": counts})
}

// echo: one echo with its picture (?time, RFC 3339, and ?freq).
func (s *Server) echo(w http.ResponseWriter, r *http.Request) {
	t, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("time"))
	if err != nil {
		writeErr(w, 400, errors.New("want ?time=<RFC 3339>"))
		return
	}
	f, err := freq(r)
	if err != nil || f == 0 {
		writeErr(w, 400, errors.New("want ?freq=<Hz>"))
		return
	}
	var row model.Echo
	err = s.DB.Where("time BETWEEN ? AND ? AND freq_hz = ?", t.Add(-time.Millisecond), t.Add(time.Millisecond), f).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeErr(w, 404, errors.New("no such echo"))
		return
	} else if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, record.EchoOf(row))
}

// meteorsCSV: echoes per hour (UTC) from ?from to ?to (dates, default this
// month), on ?freq, as a spreadsheet: what meteor networks such as RMOB collect.
func (s *Server) meteorsCSV(w http.ResponseWriter, r *http.Request) {
	from, to, err := dates(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	f, err := freq(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	q := s.DB.Model(&model.Echo{}).Where("time >= ? AND time < ? AND NOT long", from, to)
	if f > 0 {
		q = q.Where("freq_hz = ?", f)
	}
	var counts []struct {
		Hour time.Time
		N    int
	}
	if err := q.Select("date_trunc('hour', time AT TIME ZONE 'UTC') AS hour, count(*) AS n").Group("hour").Scan(&counts).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	by := map[string]int{}
	for _, c := range counts {
		by[c.Hour.Format("2006010215")] = c.N
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="meteors-%s.csv"`, from.Format("2006-01")))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"date", "hour_utc", "echoes"})
	for t := from; t.Before(to) && t.Before(time.Now()); t = t.Add(time.Hour) {
		_ = cw.Write([]string{t.Format("2006-01-02"), t.Format("15"), strconv.Itoa(by[t.Format("2006010215")])})
	}
	cw.Flush()
}

// dates reads ?from and ?to (YYYY-MM-DD, UTC; to is included); default: this month.
func dates(r *http.Request) (from, to time.Time, err error) {
	now := time.Now().UTC()
	from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to = from.AddDate(0, 1, 0)
	if v := r.URL.Query().Get("from"); v != "" {
		if from, err = time.Parse("2006-01-02", v); err != nil {
			return from, to, errors.New("from: want YYYY-MM-DD")
		}
		to = from.AddDate(0, 1, 0)
	}
	if v := r.URL.Query().Get("to"); v != "" {
		t, err := time.Parse("2006-01-02", v)
		if err != nil {
			return from, to, errors.New("to: want YYYY-MM-DD")
		}
		to = t.AddDate(0, 0, 1)
	}
	if !to.After(from) || to.Sub(from) > 400*24*time.Hour {
		return from, to, errors.New("want a period of a day to a year")
	}
	return from, to, nil
}

// ---------------------------------------------------------------- doppler

const maxPoints = 4000

// doppler: the stored readings (ten-second medians) of ?hours (default 24) for
// ?freq (default: all), thinned to at most maxPoints per carrier by averaging,
// and the carriers there are readings of.
func (s *Server) doppler(w http.ResponseWriter, r *http.Request) {
	h := hours(r, 24)
	f, err := freq(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var freqs []float64
	s.DB.Model(&model.Reading{}).Where("time >= ?", since(h)).Distinct("freq_hz").Order("freq_hz").Pluck("freq_hz", &freqs)
	q := s.DB.Where("time >= ?", since(h))
	if f > 0 {
		q = q.Where("freq_hz = ?", f)
	}
	var rows []model.Reading
	if err := q.Order("time").Limit(200000).Find(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	by := map[float64][]model.Reading{}
	for _, row := range rows {
		by[row.FreqHz] = append(by[row.FreqHz], row)
	}
	out := map[string][]model.Reading{}
	for fz, rs := range by {
		out[strconv.FormatFloat(fz, 'f', -1, 64)] = thin(rs)
	}
	writeJSON(w, 200, map[string]any{"hours": h, "carriers": freqs, "readings": out})
}

func thin(rs []model.Reading) []model.Reading {
	per := int(math.Ceil(float64(len(rs)) / maxPoints))
	if per <= 1 {
		return rs
	}
	out := make([]model.Reading, 0, len(rs)/per+1)
	for i := 0; i < len(rs); i += per {
		g := rs[i:min(len(rs), i+per)]
		a := g[len(g)/2]
		a.Doppler, a.Raw, a.LevelDB, a.SNRDB = 0, 0, 0, 0
		for _, x := range g {
			a.Doppler += x.Doppler / float64(len(g))
			a.Raw += x.Raw / float64(len(g))
			a.LevelDB += x.LevelDB / float64(len(g))
			a.SNRDB += x.SNRDB / float64(len(g))
		}
		out = append(out, a)
	}
	return out
}

// dopplerCSV: one carrier's readings (?freq) on ?from to ?to (default: this
// month), every ten seconds, as a spreadsheet.
func (s *Server) dopplerCSV(w http.ResponseWriter, r *http.Request) {
	from, to, err := dates(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	f, err := freq(r)
	if err != nil || f == 0 {
		writeErr(w, 400, errors.New("want ?freq=<Hz>"))
		return
	}
	var rows []model.Reading
	if err := s.DB.Where("time >= ? AND time < ? AND freq_hz = ?", from, to, f).Order("time").Limit(1000000).Find(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="doppler-%s-%s.csv"`, measure.FormatHz(f), from.Format("2006-01-02")))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"time_utc", "freq_hz", "doppler_hz", "measured_hz", "level_db", "snr_db"})
	for _, row := range rows {
		_ = cw.Write([]string{row.Time.UTC().Format(time.RFC3339), strconv.FormatFloat(row.FreqHz, 'f', -1, 64),
			strconv.FormatFloat(row.Doppler, 'f', 4, 64), strconv.FormatFloat(row.Raw, 'f', 4, 64),
			strconv.FormatFloat(row.LevelDB, 'f', 2, 64), strconv.FormatFloat(row.SNRDB, 'f', 2, 64)})
	}
	cw.Flush()
}
