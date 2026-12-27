// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Aircraft tool's JSON API (under /tools/aircraft/ in Labs).
package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/httpx"
	"diphy/internal/core/maptiles"
	"diphy/tools/aircraft/model"
	"diphy/tools/aircraft/receivers"
	"diphy/tools/aircraft/track"
)

type Server struct {
	DB      *gorm.DB
	Tracker *track.Tracker
	Radios  *receivers.Manager
	Tiles   maptiles.Tiles
	// PositionDays is how long positions are kept (0: for good), so how far back a day can be replayed.
	PositionDays int

	reachMu   sync.Mutex
	reached   Reach
	reachAt   string // the location it is for
	reachRead time.Time
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/aircraft/{hex}", s.aircraft)
	mux.HandleFunc("GET /api/aircraft", s.aircraftList)
	mux.HandleFunc("GET /api/collection", s.collection)
	mux.HandleFunc("GET /api/day", s.day)
	mux.HandleFunc("GET /api/reach", s.reach)
	mux.HandleFunc("GET /api/flights", s.flights)
	mux.HandleFunc("GET /api/flights/{id}", s.flight)
	mux.HandleFunc("GET /api/radios", s.radios)
	mux.HandleFunc("GET /api/config", s.config)
	mux.HandleFunc("GET /api/beast", s.beast)
}

func (s *Server) config(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, map[string]any{"tiles": s.Tiles, "position_days": s.PositionDays})
}

func (s *Server) live(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, s.Tracker.View())
}

func (s *Server) radios(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, map[string]any{"radios": s.Radios.Statuses()})
}

// beast streams one radio's Mode S messages in the Beast binary format, as dump1090
// sends them, for the connectors that forward them to aircraft trackers: ?radio=name,
// or the first real radio decoding. A simulated radio has none. The stream ends when
// the radio's dump1090 stops (its settings changed, the radio was taken away).
func (s *Server) beast(w http.ResponseWriter, r *http.Request) {
	port, radio, err := s.Radios.Beast(r.URL.Query().Get("radio"))
	if err != nil {
		code := http.StatusNotFound
		if errors.Is(err, receivers.ErrSimulated) {
			code = http.StatusConflict
		}
		httpx.WriteErr(w, code, err)
		return
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 3*time.Second)
	if err != nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("radio "+radio+": dump1090 is not sending yet"))
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(r.Context(), func() { conn.Close() })
	defer stop()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Radio", radio)
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	buf := make([]byte, 32<<10)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil || rc.Flush() != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

const maxTrack = 20000

// track returns a flight's stored positions plus those not written yet.
func (s *Server) track(flightID uint) []model.Position {
	var pts []model.Position
	s.DB.Where("flight_id = ?", flightID).Order("time").Limit(maxTrack).Find(&pts)
	return append(pts, s.Tracker.Pending(flightID)...)
}

// aircraft: what is known about one aircraft, its recent flights, and the
// track of the current (or latest) one.
func (s *Server) aircraft(w http.ResponseWriter, r *http.Request) {
	hex := strings.ToUpper(r.PathValue("hex"))
	out := map[string]any{"hex": hex}
	var a model.Aircraft
	if err := s.DB.First(&a, "hex = ?", hex).Error; err == nil {
		out["aircraft"] = a
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		httpx.WriteErr(w, 500, err)
		return
	}
	if l, ok := s.Tracker.LiveOf(hex); ok {
		out["live"] = l
	}
	var flights []model.Flight
	s.DB.Where("hex = ?", hex).Order("start DESC").Limit(25).Find(&flights)
	out["flights"], out["by_month"] = flights, s.byMonth(hex)
	if len(flights) > 0 {
		out["track"] = s.track(flights[0].ID)
	} else {
		out["track"] = []model.Position{}
	}
	if out["aircraft"] == nil && out["live"] == nil {
		httpx.WriteErr(w, 404, errors.New("aircraft "+hex+" not heard"))
		return
	}
	httpx.WriteJSON(w, 200, out)
}

// FlightRow is a flight with what is known about its aircraft.
type FlightRow struct {
	model.Flight
	Registration string `json:"registration"`
	TypeCode     string `json:"type_code"`
	TypeDesc     string `json:"type_desc"`
	TypeName     string `json:"type_name"`
}

// flightRows selects flights (f) with what is known about their aircraft (a).
func (s *Server) flightRows() *gorm.DB {
	return s.DB.Table("aircraft_flights f").
		Select("f.*, coalesce(a.registration, '') AS registration, coalesce(a.type_code, '') AS type_code, coalesce(a.type_desc, '') AS type_desc, coalesce(a.type_name, '') AS type_name").
		Joins("LEFT JOIN aircraft a ON a.hex = f.hex")
}

// flights lists flights that ended within ?hours (default 24), newest first,
// optionally matching ?q (callsign, operator, hex, registration or type).
func (s *Server) flights(w http.ResponseWriter, r *http.Request) {
	hours, _ := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if hours <= 0 {
		hours = 24
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 300
	}
	q := s.flightRows().Where("f.\"end\" >= ?", time.Now().Add(-time.Duration(hours*float64(time.Hour))))
	if term := strings.TrimSpace(r.URL.Query().Get("q")); term != "" {
		like := "%" + strings.ToUpper(term) + "%"
		q = q.Where("upper(f.callsign) LIKE ? OR upper(f.operator) LIKE ? OR f.hex LIKE ? OR upper(a.registration) LIKE ? OR upper(a.type_code) LIKE ? OR upper(a.type_name) LIKE ?",
			like, like, like, like, like, like)
	}
	var rows []FlightRow
	if err := q.Order("f.start DESC").Limit(limit).Scan(&rows).Error; err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	if rows == nil {
		rows = []FlightRow{}
	}
	httpx.WriteJSON(w, 200, map[string]any{"flights": rows, "hours": hours})
}

// flight: one flight with its aircraft and track.
func (s *Server) flight(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		httpx.WriteErr(w, 400, errors.New("bad flight id"))
		return
	}
	var f model.Flight
	if err := s.DB.First(&f, id).Error; err != nil {
		httpx.WriteErr(w, 404, errors.New("no such flight"))
		return
	}
	pts := s.track(f.ID)
	out := map[string]any{"flight": f, "track": pts, "by_month": s.byMonth(f.Hex)}
	var lat, lon, trk *float64
	if len(pts) > 0 { // the route is checked against where the flight was halfway
		p := pts[len(pts)/2]
		lat, lon, trk = &p.Lat, &p.Lon, p.Track
	}
	if route := s.Tracker.RouteOf(f.Callsign, lat, lon, trk); route != nil {
		out["route"] = route
	}
	var a model.Aircraft
	if s.DB.First(&a, "hex = ?", f.Hex).Error == nil {
		out["aircraft"] = a
	}
	httpx.WriteJSON(w, 200, out)
}
