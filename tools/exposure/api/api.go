// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Exposure tool's JSON API (under /tools/exposure/ in Labs).
package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/tools/exposure/meter"
	"diphy/tools/exposure/model"
)

type Server struct {
	DB    *gorm.DB
	Meter *meter.Meter
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/history", s.history)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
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
	writeJSON(w, 200, s.Meter.View())
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	hours = max(1, min(hours, 24*90))
	if r.URL.Query().Get("hours") == "" {
		hours = 24
	}
	pts, bucket, err := s.Meter.History(hours)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"points": pts, "bucket": bucket, "hours": hours})
}

func (s *Server) getSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.Meter.Settings())
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	st := meter.DefaultSettings()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&st); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := st.Normalize(); err != nil {
		writeErr(w, 400, err)
		return
	}
	raw, _ := json.Marshal(st)
	if err := s.DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&model.Setting{Key: "settings", Value: string(raw)}).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	s.Meter.SetSettings(st)
	writeJSON(w, 200, st)
}

// LoadSettings reads the stored settings, or the defaults.
func LoadSettings(gdb *gorm.DB) meter.Settings {
	st := meter.DefaultSettings()
	var row model.Setting
	if gdb.Where("key = ?", "settings").Limit(1).Find(&row).Error == nil && row.Value != "" {
		_ = json.Unmarshal([]byte(row.Value), &st)
		if st.Normalize() != nil {
			st = meter.DefaultSettings()
		}
	}
	return st
}
