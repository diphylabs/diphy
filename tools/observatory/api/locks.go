// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"time"

	"gorm.io/gorm"

	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
)

// The locked bands, shared by everyone using the Observatory. The tracker follows
// signals only inside them, so each change is passed on to it.

// SyncLocks gives the tracker the locked bands in the database.
func SyncLocks(db *gorm.DB, tr *detect.Tracker) error {
	var rows []model.Lock
	if err := db.Find(&rows).Error; err != nil {
		return err
	}
	ranges := make([][2]float64, len(rows))
	for i, l := range rows {
		ranges[i] = [2]float64{l.Lo, l.Hi}
	}
	tr.SetLocks(ranges)
	return nil
}

func (s *Server) syncLocks() {
	if err := SyncLocks(s.DB, s.Tracker); err != nil {
		slog.Error("locks: sync", "err", err)
	}
}

func (s *Server) locks(w http.ResponseWriter, _ *http.Request) {
	rows := []model.Lock{}
	if err := s.DB.Order("n").Find(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"locks": rows})
}

// addLock locks a band: {"lo", "hi", "notes"} in Hz. Narrower than 200 Hz is widened around its centre.
func (s *Server) addLock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lo, Hi float64
		Notes  string
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	lo, hi := math.Min(req.Lo, req.Hi), math.Max(req.Lo, req.Hi)
	if hi-lo < 200 {
		c := (lo + hi) / 2
		lo, hi = c-100, c+100
	}
	if lo <= 0 {
		writeErr(w, 400, errors.New("which band? {\"lo\": Hz, \"hi\": Hz}"))
		return
	}
	l := model.Lock{Lo: lo, Hi: hi, Notes: req.Notes, CreatedAt: time.Now()}
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var n int
		if err := tx.Model(&model.Lock{}).Select("coalesce(max(n), 0)").Scan(&n).Error; err != nil {
			return err
		}
		l.N = n + 1
		return tx.Create(&l).Error
	})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	s.syncLocks()
	writeJSON(w, 200, l)
}

// patchLock changes a lock's notes: {"notes"}.
func (s *Server) patchLock(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var req struct {
		Notes *string `json:"notes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	upd := map[string]any{}
	if req.Notes != nil {
		upd["notes"] = *req.Notes
	}
	var l model.Lock
	if err := s.DB.First(&l, id).Error; err != nil {
		code := 500
		if errors.Is(err, gorm.ErrRecordNotFound) {
			code = 404
		}
		writeErr(w, code, err)
		return
	}
	if len(upd) > 0 {
		if err := s.DB.Model(&l).Updates(upd).Error; err != nil {
			writeErr(w, 500, err)
			return
		}
	}
	writeJSON(w, 200, l)
}

// deleteLock unlocks a band. Its signals stay stored, and what was logged stays in the Logbook.
func (s *Server) deleteLock(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := s.DB.Delete(&model.Lock{}, id).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	s.syncLocks()
	w.WriteHeader(http.StatusNoContent)
}
