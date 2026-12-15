// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Vessel trackers connector's JSON API (under
// /tools/ship-feeds/ in Labs): its settings, and how each feed is doing.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/internal/core/auth"
	"diphy/tools/shipfeeds/model"
	"diphy/tools/shipfeeds/relay"
)

// Settings are the connector's: which of Vessels' radios is sent, and where each network takes it.
type Settings struct {
	Radio    string                `json:"radio"` // "": the first real radio decoding
	Networks map[string]relay.Dest `json:"networks"`
}

func DefaultSettings() Settings {
	st := Settings{Networks: map[string]relay.Dest{}}
	for _, n := range relay.Networks {
		st.Networks[n.ID] = relay.Dest{}
	}
	return st
}

func (s *Settings) Normalize() error {
	s.Radio = strings.TrimSpace(s.Radio)
	all := DefaultSettings().Networks
	for id, d := range s.Networks {
		if _, known := all[id]; !known {
			continue
		}
		if err := d.Normalize(relay.NameOf(id)); err != nil {
			return err
		}
		all[id] = d
	}
	s.Networks = all
	return nil
}

// LoadSettings reads the stored settings, or the defaults.
func LoadSettings(gdb *gorm.DB) Settings {
	st := DefaultSettings()
	var row model.Setting
	if gdb.Where("key = ?", "settings").Limit(1).Find(&row).Error == nil && row.Value != "" {
		_ = json.Unmarshal([]byte(row.Value), &st)
		if st.Normalize() != nil {
			st = DefaultSettings()
		}
	}
	return st
}

type Server struct {
	DB       *gorm.DB
	Relay    *relay.Relay
	Vessels  string         // Vessels' base URL, for its radios
	Apply    func(Settings) // puts settings to work
	mu       sync.Mutex     // one change of settings at a time
	settings Settings
}

// Start puts the stored settings to work.
func (s *Server) Start(st Settings) {
	s.mu.Lock()
	s.settings = st
	s.mu.Unlock()
	s.Apply(st)
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/status", s.status)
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

func (s *Server) current() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

func (s *Server) getSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.current())
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var st Settings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&st); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := st.Normalize(); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := json.Marshal(st)
	if err := s.DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&model.Setting{Key: "settings", Value: string(raw)}).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	s.settings = st
	s.Apply(st)
	writeJSON(w, 200, st)
}

// Radio is one of Vessels' radios, as the page offers them.
type Radio struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	Simulated bool   `json:"simulated,omitempty"`
}

// radios asks Vessels which radios it decodes with ("" and an error when it cannot be read).
func (s *Server) radios(ctx context.Context) ([]Radio, string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.Vessels+"api/radios", nil)
	auth.Authorize(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, "Vessels is not reachable"
	}
	defer resp.Body.Close()
	var out struct{ Radios []Radio }
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil {
		return nil, "Vessels did not list its radios"
	}
	return out.Radios, ""
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	radios, problem := s.radios(r.Context())
	stream, dests := s.Relay.Status()
	writeJSON(w, 200, map[string]any{
		"settings": s.current(),
		"networks": relay.Networks,
		"vessels":  map[string]any{"radios": radios, "error": problem},
		"stream":   stream,
		"feeds":    dests,
	})
}
