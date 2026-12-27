// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/httpx"
	"diphy/tools/aircraft/model"
)

// TypeRow is an aircraft type the station has heard.
type TypeRow struct {
	TypeCode  string    `json:"type_code"`
	TypeName  string    `json:"type_name"`
	TypeDesc  string    `json:"type_desc"`
	WTC       string    `json:"wtc"`
	Aircraft  int       `json:"aircraft"`
	Flights   int       `json:"flights"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// AirlineRow is an operator the station has heard.
type AirlineRow struct {
	Operator  string    `json:"operator"`
	Aircraft  int       `json:"aircraft"`
	Flights   int       `json:"flights"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// collection: everything the station has heard since it started, by type and by airline.
func (s *Server) collection(w http.ResponseWriter, _ *http.Request) {
	types, airlines := []TypeRow{}, []AirlineRow{}
	var sum struct {
		Aircraft int        `json:"aircraft"`
		Since    *time.Time `json:"since"`
	}
	err := errors.Join(
		s.DB.Model(&model.Aircraft{}).Select(`type_code, max(type_name) AS type_name, max(type_desc) AS type_desc, max(wtc) AS wtc,
			count(*) AS aircraft, sum(flights) AS flights, min(first_seen) AS first_seen, max(last_seen) AS last_seen`).
			Where("type_code <> ''").Group("type_code").Order("flights DESC, type_code").Scan(&types).Error,
		s.DB.Model(&model.Flight{}).Select(`operator, count(DISTINCT hex) AS aircraft, count(*) AS flights,
			min(start) AS first_seen, max("end") AS last_seen`).
			Where("operator <> ''").Group("operator").Order("flights DESC, operator").Scan(&airlines).Error,
		s.DB.Model(&model.Aircraft{}).Select("count(*) AS aircraft, min(first_seen) AS since").Scan(&sum).Error)
	if err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"types": types, "airlines": airlines, "aircraft": sum.Aircraft, "since": sum.Since})
}

// AircraftRow is an aircraft and the operator it last flew for.
type AircraftRow struct {
	model.Aircraft
	Operator string `json:"operator"`
}

const maxAircraft = 200

// aircraftList: the aircraft heard most often, of a type (?type) or operator (?operator),
// or matching ?q (registration, address, callsign, type or operator).
func (s *Server) aircraftList(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query()
	q := s.DB.Table("aircraft a").Select("a.*, coalesce(l.operator, '') AS operator").
		Joins("LEFT JOIN LATERAL (SELECT operator FROM aircraft_flights f WHERE f.hex = a.hex ORDER BY f.start DESC LIMIT 1) l ON true")
	if v := p.Get("type"); v != "" {
		q = q.Where("a.type_code = ?", v)
	}
	if v := p.Get("operator"); v != "" {
		q = q.Where("a.hex IN (SELECT hex FROM aircraft_flights WHERE operator = ?)", v)
	}
	if term := strings.TrimSpace(p.Get("q")); term != "" {
		like := "%" + strings.ToUpper(term) + "%"
		q = q.Where(`a.hex LIKE ? OR upper(a.registration) LIKE ? OR upper(a.callsign) LIKE ? OR upper(a.type_code) LIKE ? OR upper(a.type_name) LIKE ?
			OR upper(l.operator) LIKE ?`, like, like, like, like, like, like)
	}
	var total int64
	rows := []AircraftRow{}
	if err := errors.Join(q.Session(&gorm.Session{}).Count(&total).Error,
		q.Order("a.flights DESC, a.last_seen DESC").Limit(maxAircraft).Scan(&rows).Error); err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"aircraft": rows, "total": total})
}

// MonthCount is how many flights began in a month.
type MonthCount struct {
	Month string `json:"month"` // 2026-12
	Count int    `json:"count"`
}

// byMonth counts an aircraft's flights in each of the last 12 months that has any.
func (s *Server) byMonth(hex string) []MonthCount {
	out := []MonthCount{}
	s.DB.Model(&model.Flight{}).Select("to_char(start, 'YYYY-MM') AS month, count(*) AS count").
		Where("hex = ? AND start >= date_trunc('month', now()) - interval '11 months'", hex).Group("month").Order("month").Scan(&out)
	return out
}

// DayFlight is a flight of a replayed day, with its track thinned out.
type DayFlight struct {
	FlightRow
	Points [][4]float64 `json:"points"` // seconds since from, latitude, longitude, altitude (ft; -1 unknown)
}

const maxDay = 26 * time.Hour // a day is 25 hours long when the clocks go back

// dayStep is how far apart a day's points are: a busy day is thinned out more, so
// that the whole of it stays quick to send and to draw.
func dayStep(flights int) time.Duration {
	switch {
	case flights <= 300:
		return 30 * time.Second
	case flights <= 1500:
		return time.Minute
	}
	return 2 * time.Minute
}

// span reads ?from and ?to (RFC 3339), at most a day apart.
func span(r *http.Request) (from, to time.Time, err error) {
	from, err1 := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	to, err2 := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	if err1 != nil || err2 != nil || !to.After(from) || to.Sub(from) > maxDay {
		return from, to, errors.New("from and to must be times (2026-12-26T00:00:00Z), at most a day apart")
	}
	return from, to, nil
}

// day: every flight heard between ?from and ?to, with its track, to replay it.
func (s *Server) day(w http.ResponseWriter, r *http.Request) {
	from, to, err := span(r)
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	var rows []FlightRow
	if err := s.flightRows().Where("f.\"end\" >= ? AND f.start < ?", from, to).Order("f.start").Scan(&rows).Error; err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	step := dayStep(len(rows)).Seconds()
	var pts []struct {
		FlightID uint
		T        float64
		Lat, Lon float64
		AltFt    *int
	}
	err = s.DB.Raw(`SELECT DISTINCT ON (flight_id, b) flight_id, extract(epoch FROM time) - ? AS t, lat, lon, alt_ft
		FROM (SELECT *, floor(extract(epoch FROM time) / ?) AS b FROM aircraft_positions WHERE time >= ? AND time < ?) p
		ORDER BY flight_id, b, time`, from.Unix(), step, from, to).Scan(&pts).Error
	if err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	tracks := map[uint][][4]float64{}
	for _, p := range pts {
		alt := -1.0
		if p.AltFt != nil {
			alt = float64(*p.AltFt)
		}
		tracks[p.FlightID] = append(tracks[p.FlightID], [4]float64{math.Round(p.T), round4(p.Lat), round4(p.Lon), alt})
	}
	out := make([]DayFlight, 0, len(rows))
	for _, f := range rows {
		d := DayFlight{FlightRow: f, Points: tracks[f.ID]}
		if d.Points == nil {
			d.Points = [][4]float64{}
		}
		out = append(out, d)
	}
	httpx.WriteJSON(w, 200, map[string]any{"from": from, "to": to, "flights": out})
}

func round4(v float64) float64 { return math.Round(v*1e4) / 1e4 }

const (
	reachHours = 24
	reachEvery = 10 * time.Minute // it reads a day of positions: often enough for something that changes this slowly
	reachStep  = 10               // degrees
	reachMaxKm = 700              // farther than any aircraft can be heard: a wrong position
)

// Reach is how far the station heard in each direction, over the last day.
type Reach struct {
	Hours int       `json:"hours"`
	Step  int       `json:"step"` // degrees between bearings
	Km    []float64 `json:"km"`   // from north, clockwise; empty without an antenna location
}

// reach: the range by direction, from the first radio whose location is known.
func (s *Server) reach(w http.ResponseWriter, _ *http.Request) {
	s.reachMu.Lock()
	defer s.reachMu.Unlock()
	out := Reach{Hours: reachHours, Step: reachStep, Km: []float64{}}
	var lat, lon *float64
	for _, r := range s.Tracker.View().Receivers {
		if r.Lat != nil && r.Lon != nil {
			lat, lon = r.Lat, r.Lon
			break
		}
	}
	if lat == nil {
		httpx.WriteJSON(w, 200, out)
		return
	}
	at := strconv.FormatFloat(*lat, 'f', 4, 64) + "," + strconv.FormatFloat(*lon, 'f', 4, 64)
	if s.reachAt == at && time.Since(s.reachRead) < reachEvery {
		httpx.WriteJSON(w, 200, s.reached)
		return
	}
	var rows []struct {
		B  int
		Km float64
	}
	// Flat-earth distances: within 1 % at these ranges, and cheap over a day of positions.
	err := s.DB.Raw(`SELECT (floor((degrees(atan2(x, y)) + 360) / ?)::int % ?) AS b, max(sqrt(x * x + y * y)) AS km FROM (
			SELECT (lon - ?) * 111.32 * cos(radians(?)) AS x, (lat - ?) * 111.32 AS y FROM aircraft_positions WHERE time >= ?) p
		WHERE x * x + y * y < ? GROUP BY 1`,
		reachStep, 360/reachStep, *lon, *lat, *lat, time.Now().Add(-reachHours*time.Hour), reachMaxKm*reachMaxKm).Scan(&rows).Error
	if err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	out.Km = make([]float64, 360/reachStep)
	for _, r := range rows {
		out.Km[r.B] = math.Round(r.Km)
	}
	s.reached, s.reachAt, s.reachRead = out, at, time.Now()
	httpx.WriteJSON(w, 200, out)
}
