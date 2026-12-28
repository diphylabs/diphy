// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Sensors tool's JSON API (under /tools/sensors/ in Labs).
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/httpx"
	"diphy/tools/sensors/model"
	"diphy/tools/sensors/receivers"
	"diphy/tools/sensors/track"
)

type Server struct {
	DB      *gorm.DB
	Tracker *track.Tracker
	Radios  *receivers.Manager
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/sensors", s.sensors)
	mux.HandleFunc("GET /api/sensor", s.sensor)
	mux.HandleFunc("GET /api/trends", s.trends)
	mux.HandleFunc("POST /api/link", s.link)
	mux.HandleFunc("GET /api/radios", s.radios)
}

func (s *Server) live(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, s.Tracker.View())
}

func (s *Server) radios(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, map[string]any{"radios": s.Radios.Statuses()})
}

// SensorRow is a stored sensor with its last values decoded.
type SensorRow struct {
	model.Sensor
	Name   string         `json:"name"`
	Values map[string]any `json:"values"`
}

func rowOf(m model.Sensor) SensorRow {
	r := SensorRow{Sensor: m, Name: m.Model, Values: map[string]any{}}
	if m.SensorID != "" {
		r.Name += " #" + m.SensorID
	}
	_ = json.Unmarshal([]byte(m.Last), &r.Values)
	return r
}

// sensors lists the stored sensors heard within ?hours (default 24; 0: all),
// most recent first, optionally matching ?q (model, id or channel) and ?category.
// With ?key (repeated), those sensors instead, however long ago they were heard.
func (s *Server) sensors(w http.ResponseWriter, r *http.Request) {
	hours, err := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if err != nil {
		hours = 24
	}
	q := s.DB.Model(&model.Sensor{})
	if keys := r.URL.Query()["key"]; len(keys) > 0 {
		q, hours = q.Where("key IN ?", keys), 0
	}
	if hours > 0 {
		q = q.Where("last_seen >= ?", time.Now().Add(-time.Duration(hours*float64(time.Hour))))
	}
	if term := strings.TrimSpace(r.URL.Query().Get("q")); term != "" {
		like := "%" + strings.ToUpper(term) + "%"
		q = q.Where("upper(model) LIKE ? OR upper(sensor_id) LIKE ? OR upper(channel) LIKE ? OR upper(key) LIKE ?", like, like, like, like)
	}
	if c := r.URL.Query().Get("category"); c != "" {
		q = q.Where("category = ?", c)
	}
	var rows []model.Sensor
	if err := q.Order("last_seen DESC").Limit(1000).Find(&rows).Error; err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	out := make([]SensorRow, len(rows))
	for i, m := range rows {
		out[i] = rowOf(m)
	}
	httpx.WriteJSON(w, 200, map[string]any{"sensors": out, "hours": hours})
}

const maxPoints = 1500

// sensor: one device (?key=sensor/<model>/<id>), as stored and as heard now,
// with its readings over ?hours (default 24, at most 90 days), thinned to at
// most maxPoints evenly spread ones. A sensor linked to the ones it replaces
// brings their readings along; "before" lists them, the latest first.
func (s *Server) sensor(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if !strings.HasPrefix(key, "sensor/") {
		httpx.WriteErr(w, 400, errors.New("want ?key=sensor/<model>/<id>"))
		return
	}
	hours, err := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if err != nil || hours <= 0 {
		hours = 24
	}
	hours = min(hours, 90*24)
	out := map[string]any{"key": key, "hours": hours}
	keys, before := []string{key}, []SensorRow{}
	var m model.Sensor
	if err := s.DB.First(&m, "key = ?", key).Error; err == nil {
		out["sensor"] = rowOf(m)
		chain, err := s.replaced(m)
		if err != nil {
			httpx.WriteErr(w, 500, err)
			return
		}
		for _, b := range chain {
			keys, before = append(keys, b.Key), append(before, rowOf(b))
		}
		var by model.Sensor
		if s.DB.Where("replaces = ?", key).Limit(1).Find(&by); by.Key != "" {
			out["replaced_by"] = rowOf(by)
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		httpx.WriteErr(w, 500, err)
		return
	}
	out["before"] = before
	if l, ok := s.Tracker.LiveOf(key); ok {
		out["live"] = l
	}
	if out["sensor"] == nil && out["live"] == nil {
		httpx.WriteErr(w, 404, errors.New(key+" not heard"))
		return
	}
	var rows []model.Reading
	s.DB.Where("sensor_key IN ? AND time >= ?", keys, time.Now().Add(-time.Duration(hours*float64(time.Hour)))).
		Order("time").Limit(100000).Find(&rows)
	rows = append(rows, s.Tracker.Pending(key)...)
	total := len(rows)
	if len(rows) > maxPoints { // evenly spread, keeping the newest
		thin := make([]model.Reading, 0, maxPoints)
		step := float64(len(rows)-1) / float64(maxPoints-1)
		for i := 0; i < maxPoints; i++ {
			thin = append(thin, rows[int(float64(i)*step+0.5)])
		}
		rows = thin
	}
	type point struct {
		Time   time.Time       `json:"time"`
		Values json.RawMessage `json:"values"`
		SNR    *float64        `json:"snr,omitempty"`
		From   string          `json:"from,omitempty"` // the sensor it replaces that sent this, if not itself
	}
	pts := make([]point, len(rows))
	for i, rd := range rows {
		pts[i] = point{Time: rd.Time, Values: json.RawMessage(rd.Data), SNR: rd.SNR}
		if rd.SensorKey != key {
			pts[i].From = rd.SensorKey
		}
	}
	out["readings"], out["total"] = pts, total
	httpx.WriteJSON(w, 200, out)
}
