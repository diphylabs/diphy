// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Relay's JSON API (under /tools/relay/ in Labs).
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/internal/core/auth"
	"diphy/tools/relay/feed"
	"diphy/tools/relay/link"
	"diphy/tools/relay/model"
)

type Server struct {
	DB      *gorm.DB
	Feed    *feed.Feed
	Manager *link.Manager
	// Firmware holds the displays' firmware, one folder per board with a manifest.json
	// (firmware/relay/parts.py); the page writes it to a board over USB.
	Firmware string
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("POST /api/links", s.addLink)
	mux.HandleFunc("DELETE /api/links/{address}", s.deleteLink)
	mux.HandleFunc("GET /api/firmware", s.firmware)
	mux.Handle("GET /firmware/", http.StripPrefix("/firmware/", http.FileServer(http.Dir(s.Firmware))))
}

// Firmware is one board's firmware, as parts.py describes it.
type Firmware struct {
	Env   string `json:"env"` // the folder: xiao_esp32s3
	Board string `json:"board"`
	Chip  string `json:"chip"` // esp32s3
	FW    string `json:"fw"`
	Parts []struct {
		File    string `json:"file"`
		Address int    `json:"address"`
		Size    int    `json:"size"`
	} `json:"parts"`
}

// firmware lists the firmware the page can write, one per board.
func (s *Server) firmware(w http.ResponseWriter, _ *http.Request) {
	out := []Firmware{}
	dirs, _ := os.ReadDir(s.Firmware)
	for _, d := range dirs {
		raw, err := os.ReadFile(filepath.Join(s.Firmware, d.Name(), "manifest.json"))
		if err != nil {
			continue
		}
		var f Firmware
		if json.Unmarshal(raw, &f) == nil && f.Env == d.Name() && len(f.Parts) > 0 {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Board < out[j].Board })
	writeJSON(w, 200, map[string]any{"firmware": out})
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

// linkView is a linked display with how sending to it goes.
type linkView struct {
	model.Link
	Nearby  bool          `json:"nearby"`
	RSSI    int16         `json:"rssi,omitempty"`
	Session *link.Session `json:"session,omitempty"`
}

// state is everything the page shows: Bluetooth, the displays linked and nearby,
// and what they are being sent.
func (s *Server) state(w http.ResponseWriter, _ *http.Request) {
	var links []model.Link
	if err := s.DB.Order("created_at").Find(&links).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	near := s.Manager.Nearby()
	sessions := s.Manager.Sessions()
	linked := map[string]bool{}
	views := make([]linkView, len(links))
	for i, l := range links {
		linked[l.Address] = true
		views[i].Link = l
		for _, n := range near {
			if n.Address == l.Address {
				views[i].Nearby, views[i].RSSI = true, n.RSSI
			}
		}
		if ss, ok := sessions[l.Address]; ok {
			views[i].Session = &ss
		}
	}
	others := []link.Nearby{}
	for _, n := range near {
		if !linked[n.Address] {
			others = append(others, n)
		}
	}
	bt, problem := s.Manager.State()
	items := s.Feed.Since(0, 25)
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	st, _ := s.Feed.Status()
	writeJSON(w, 200, map[string]any{
		"bluetooth": map[string]string{"state": bt, "problem": problem},
		"labs":      s.Feed.Problem(),
		"links":     views, "nearby": others,
		"items": items, "status": st,
	})
}

// addLink links a display, or gives a linked one a new code or name:
// {"address", "code", "name"}, under whoever is signed in.
func (s *Server) addLink(w http.ResponseWriter, r *http.Request) {
	var req struct{ Address, Code, Name string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Address = strings.TrimSpace(req.Address)
	if req.Address == "" || len(req.Address) > 64 {
		writeErr(w, http.StatusBadRequest, errors.New("which display? Its address is missing"))
		return
	}
	if _, err := link.Key(req.Code); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	l := model.Link{Address: req.Address, Name: clip(req.Name, 64), Code: link.NormalizeCode(req.Code), LinkedBy: auth.SignedIn(r), CreatedAt: time.Now()}
	err := s.DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "address"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "code", "linked_by"}),
	}).Create(&l).Error
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	s.Manager.Forget(req.Address) // a session with an old code ends; a new one starts now
	writeJSON(w, 200, l)
}

func (s *Server) deleteLink(w http.ResponseWriter, r *http.Request) {
	a := r.PathValue("address")
	if err := s.DB.Delete(&model.Link{}, "address = ?", a).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	s.Manager.Forget(a)
	w.WriteHeader(http.StatusNoContent)
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Store keeps the links in the database, for the Manager.
type Store struct{ DB *gorm.DB }

func (st Store) Links() ([]model.Link, error) {
	var out []model.Link
	return out, st.DB.Find(&out).Error
}

// Connected notes what a display said when a session started (or read it again).
func (st Store) Connected(address string, in link.Info) {
	now := time.Now()
	st.DB.Model(&model.Link{}).Where("address = ?", address).
		Updates(map[string]any{"last_seen": now, "id": clip(in.ID, 16), "ip": clip(in.IP, 64), "host": clip(in.Host, 96)})
}
