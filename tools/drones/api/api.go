// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Drones tool's JSON API (under /tools/drones/ in Labs).
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"diphy/tools/drones/model"
	"diphy/tools/drones/odid"
	"diphy/tools/drones/receivers"
	"diphy/tools/drones/track"
)

type Server struct {
	DB      *gorm.DB
	Tracker *track.Tracker
	Radios  *receivers.Manager
	Tiles   Tiles
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/drone", s.drone)
	mux.HandleFunc("GET /api/flights", s.flights)
	mux.HandleFunc("GET /api/flights/{id}", s.flight)
	mux.HandleFunc("GET /api/radios", s.radios)
	mux.HandleFunc("GET /api/config", s.config)
}

// Tiles is the map's base map, for the page: a MapLibre GL style (vector tiles),
// or a raster tile server when Style is empty. The same as the Aircraft tool's.
type Tiles struct {
	Style       string `json:"style,omitempty"` // MapLibre GL style URL
	URL         string `json:"url"`             // {z}/{x}/{y} template
	Attribution string `json:"attribution"`     // HTML
	DarkFilter  bool   `json:"dark_filter"`     // darken light tiles in the dark theme
}

func (s *Server) config(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"tiles": s.Tiles})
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
	writeJSON(w, 200, s.Tracker.View())
}

func (s *Server) radios(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"radios": s.Radios.Statuses()})
}

// DroneRow is a stored drone with its codes named.
type DroneRow struct {
	model.Drone
	IDTypeName string `json:"id_type_name"`
	UATypeName string `json:"ua_type_name"`
}

func rowOf(d model.Drone) DroneRow {
	return DroneRow{Drone: d, IDTypeName: odid.IDTypeName(d.IDType), UATypeName: odid.UATypeName(d.UAType)}
}

const maxTrack = 20000

// track returns a flight's stored positions plus those not written yet.
func (s *Server) track(flightID uint) []model.Position {
	pts := []model.Position{}
	s.DB.Where("flight_id = ?", flightID).Order("time").Limit(maxTrack).Find(&pts)
	return append(pts, s.Tracker.Pending(flightID)...)
}

// drone: what is known about one drone (?key=serial:..., as in the Logbook
// without its rid/ prefix), its recent flights, and the track of the current
// (or latest) one.
func (s *Server) drone(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Query().Get("key"), "rid/")
	if key == "" {
		writeErr(w, 400, errors.New("want ?key=<drone key>"))
		return
	}
	out := map[string]any{"key": key}
	var d model.Drone
	if err := s.DB.First(&d, "key = ?", key).Error; err == nil {
		out["drone"] = rowOf(d)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		writeErr(w, 500, err)
		return
	}
	if l, ok := s.Tracker.LiveOf(key); ok {
		out["live"] = l
	}
	flights := []model.Flight{}
	s.DB.Where("drone_key = ?", key).Order("start DESC").Limit(25).Find(&flights)
	out["flights"] = flights
	if len(flights) > 0 {
		out["track"] = s.track(flights[0].ID)
	} else {
		out["track"] = []model.Position{}
	}
	if out["drone"] == nil && out["live"] == nil {
		writeErr(w, 404, errors.New(key+" not heard"))
		return
	}
	writeJSON(w, 200, out)
}

// FlightRow is a flight with what is known about its drone.
type FlightRow struct {
	model.Flight
	UAType     int    `json:"ua_type"`
	UATypeName string `json:"ua_type_name"`
	ClassEU    string `json:"class_eu"`
}

// flights lists flights that ended within ?hours (default 24), newest first,
// optionally matching ?q (ID, operator ID or description).
func (s *Server) flights(w http.ResponseWriter, r *http.Request) {
	hours, _ := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if hours <= 0 {
		hours = 24
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 300
	}
	q := s.DB.Table("drone_flights f").
		Select("f.*, coalesce(d.ua_type, 0) AS ua_type, coalesce(d.class_eu, '') AS class_eu").
		Joins("LEFT JOIN drones d ON d.key = f.drone_key").
		Where("f.\"end\" >= ?", time.Now().Add(-time.Duration(hours*float64(time.Hour))))
	if term := strings.TrimSpace(r.URL.Query().Get("q")); term != "" {
		like := "%" + strings.ToUpper(term) + "%"
		q = q.Where("upper(f.uas_id) LIKE ? OR upper(f.operator_id) LIKE ? OR upper(f.description) LIKE ? OR upper(f.drone_key) LIKE ?", like, like, like, like)
	}
	rows := []FlightRow{}
	if err := q.Order("f.start DESC").Limit(limit).Scan(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	for i := range rows {
		rows[i].UATypeName = odid.UATypeName(rows[i].UAType)
	}
	writeJSON(w, 200, map[string]any{"flights": rows, "hours": hours})
}

// flight: one flight with its drone and track.
func (s *Server) flight(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 400, errors.New("bad flight id"))
		return
	}
	var f model.Flight
	if err := s.DB.First(&f, id).Error; err != nil {
		writeErr(w, 404, errors.New("no such flight"))
		return
	}
	out := map[string]any{"flight": f, "track": s.track(f.ID)}
	var d model.Drone
	if s.DB.First(&d, "key = ?", f.DroneKey).Error == nil {
		out["drone"] = rowOf(d)
	}
	writeJSON(w, 200, out)
}
