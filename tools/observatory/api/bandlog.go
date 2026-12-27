// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"diphy/internal/core/events"
	"diphy/tools/observatory/model"
)

// logBand saves a band someone locked as a Logbook entry (kind "band"):
// {"lo", "hi", "name", "lock"} in Hz, lock being the lock's id. The same range saved
// again updates the entry. Saving it is not hearing it: the band is heard while a
// signal in it is on the air (band.active, cmd/observatory/bands.go), so a watch on
// it alerts on any activity there, identified or not.
func (s *Server) logBand(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lo, Hi float64
		Name   string
		Lock   uint
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	lo, hi := math.Round(req.Lo), math.Round(req.Hi)
	if lo <= 0 || hi <= lo {
		writeErr(w, 400, errors.New("which band? {\"lo\": Hz, \"hi\": Hz}, with hi above lo"))
		return
	}
	name := bandName(req.Name, lo, hi)
	if s.Emit == nil {
		writeErr(w, 503, errors.New("the Observatory is not connected to Labs"))
		return
	}
	s.Emit(events.BandLogged(name, lo, hi, time.Now()))
	if req.Lock != 0 {
		s.DB.Model(&model.Lock{ID: req.Lock}).Updates(map[string]any{"logged": true, "name": name})
	}
	writeJSON(w, 200, map[string]any{"key": events.BandKey(lo, hi), "lo": lo, "hi": hi, "name": name})
}

// bandName is what a band is called: the name given, tidied, or its range.
func bandName(name string, lo, hi float64) string {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		name = fmt.Sprintf("%.4f – %.4f MHz", lo/1e6, hi/1e6)
	}
	for utf8.RuneCountInString(name) > 128 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	return name
}

// unlogBand takes a band out of the Logbook: {"lo": Hz, "hi": Hz}. Its locks stop being
// logged, so nothing more is reported on it, then band.unlogged follows what was already
// sent on it, and Labs removes the entry when it arrives (with the watches on it).
func (s *Server) unlogBand(w http.ResponseWriter, r *http.Request) {
	var req struct{ Lo, Hi float64 }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	lo, hi := math.Round(req.Lo), math.Round(req.Hi)
	if lo <= 0 || hi <= lo {
		writeErr(w, 400, errors.New("which band? {\"lo\": Hz, \"hi\": Hz}, with hi above lo"))
		return
	}
	if s.Emit == nil {
		writeErr(w, 503, errors.New("the Observatory is not connected to Labs"))
		return
	}
	key := events.BandKey(lo, hi)
	var ls []model.Lock
	if err := s.DB.Where("logged").Find(&ls).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	name := ""
	for _, l := range ls {
		if events.BandKey(l.Lo, l.Hi) == key {
			s.DB.Model(&model.Lock{ID: l.ID}).Update("logged", false)
			name = l.Name
		}
	}
	if s.BandUnlogged != nil {
		s.BandUnlogged(key)
	}
	if name == "" {
		name = fmt.Sprintf("%.4f – %.4f MHz", lo/1e6, hi/1e6)
	}
	s.Emit(events.Event{
		Time: time.Now(), Kind: "band.unlogged", Source: "observatory", FreqHz: (lo + hi) / 2, Summary: "Band unlogged: " + name,
		Entity: &events.Entity{Kind: "band", Key: key, Name: name, Source: "observatory", FreqHz: (lo + hi) / 2},
	})
	writeJSON(w, 200, map[string]any{"key": key, "lo": lo, "hi": hi})
}
