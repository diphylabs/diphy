// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Flight trackers connector's JSON API (under
// /tools/flight-feeds/ in Labs): its settings, and how each feed is doing.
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
	"diphy/tools/flightfeeds/bridge"
	"diphy/tools/flightfeeds/fr24"
	"diphy/tools/flightfeeds/model"
)

// Settings are the connector's: which of Aircraft's radios is forwarded, and each network.
type Settings struct {
	Radio string        `json:"radio"` // "": the first real radio decoding
	FR24  fr24.Settings `json:"fr24"`
}

func DefaultSettings() Settings { return Settings{FR24: fr24.DefaultSettings()} }

func (s *Settings) Normalize() error {
	s.Radio = strings.TrimSpace(s.Radio)
	return s.FR24.Normalize()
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
	Bridge   *bridge.Bridge
	FR24     *fr24.Feeder
	Aircraft string         // Aircraft's base URL, for its radios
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

// masked: the settings as the page sees them, the sharing key hidden.
func (s *Server) masked() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.settings
	st.FR24 = st.FR24.Masked()
	return st
}

func (s *Server) getSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.masked())
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	st := DefaultSettings()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&st); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The page never has the key: empty, or the masked one, keeps the stored key.
	if k := strings.TrimSpace(st.FR24.Key); k == "" || k == s.settings.FR24.Masked().Key {
		st.FR24.Key = s.settings.FR24.Key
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
	s.settings = st
	s.Apply(st)
	st.FR24 = st.FR24.Masked()
	writeJSON(w, 200, st)
}

// Radio is one of Aircraft's radios, as the page offers them.
type Radio struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	Simulated bool   `json:"simulated,omitempty"`
}

// radios asks Aircraft which radios it decodes with ("" and an error when it cannot be read).
func (s *Server) radios(ctx context.Context) ([]Radio, string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.Aircraft+"api/radios", nil)
	auth.Authorize(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, "Aircraft is not reachable"
	}
	defer resp.Body.Close()
	var out struct{ Radios []Radio }
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil {
		return nil, "Aircraft did not list its radios"
	}
	return out.Radios, ""
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	radios, problem := s.radios(r.Context())
	writeJSON(w, 200, map[string]any{
		"settings": s.masked(),
		"aircraft": map[string]any{"radios": radios, "error": problem},
		"bridge":   s.Bridge.Status(),
		"fr24":     s.FR24.Status(),
	})
}
