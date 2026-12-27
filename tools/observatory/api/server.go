// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Observatory's REST API, the live WebSocket feed for its
// page and the ingest WebSocket for remote agents. Pages are served by cmd/diphy.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/bandplan"
	"diphy/internal/core/broker"
	"diphy/internal/core/config"
	"diphy/internal/core/events"
	"diphy/internal/core/models"
	"diphy/internal/core/sdr"
	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
	"diphy/tools/observatory/recordings"
	"diphy/tools/observatory/scan"
	"diphy/tools/observatory/spectrum"
)

type Server struct {
	DB      *gorm.DB
	Cfg     config.Config
	Store   *spectrum.Store
	Tracker *detect.Tracker
	Scan    *scan.Manager
	Ident   *scan.Identifier
	// Recordings keeps the IQ of signals in the Logbook (none kept without a Dir).
	Recordings *recordings.Store
	// Emit sends an event to Labs (bands saved to the Logbook); nil when not connected.
	Emit func(events.Event)
	// BandUnlogged tells the band activity that a band (by its key) left the Logbook; nil when there is none.
	BandUnlogged func(key string)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/bands", s.bands)
	mux.HandleFunc("POST /api/bands/log", s.logBand)
	mux.HandleFunc("DELETE /api/bands/log", s.unlogBand)
	mux.HandleFunc("POST /api/bands/record", s.recordBand)
	mux.HandleFunc("GET /api/locks", s.locks)
	mux.HandleFunc("POST /api/locks", s.addLock)
	mux.HandleFunc("PATCH /api/locks/{id}", s.patchLock)
	mux.HandleFunc("DELETE /api/locks/{id}", s.deleteLock)
	mux.HandleFunc("GET /api/devices", s.devices)
	mux.HandleFunc("POST /api/devices/{name}/start", s.deviceAction(true))
	mux.HandleFunc("POST /api/devices/{name}/stop", s.deviceAction(false))
	mux.HandleFunc("GET /api/hardware", s.hardware)
	mux.HandleFunc("GET /api/coverage", s.coverage)
	mux.HandleFunc("GET /api/signals", s.signals)
	mux.HandleFunc("GET /api/signals/{id}", s.signal)
	mux.HandleFunc("PATCH /api/signals/{id}", s.patchSignal)
	mux.HandleFunc("GET /api/signals/{id}/observations", s.observations)
	mux.HandleFunc("POST /api/signals/{id}/identify", s.identify)
	mux.HandleFunc("POST /api/signals/{id}/record", s.recordForBand)
	mux.HandleFunc("GET /api/identify", s.identifyStatus)
	mux.HandleFunc("GET /api/signals/{id}/recordings", s.signalRecordings)
	mux.HandleFunc("GET /api/recordings/{file}", s.serveRecording)
	mux.HandleFunc("POST /api/recordings/archive", s.archiveRecordings)
	mux.HandleFunc("GET /api/sweeps", s.sweeps)
	mux.HandleFunc("GET /api/stats", s.stats)
	mux.HandleFunc("GET /api/bandpower", s.bandpower)
	mux.HandleFunc("GET /api/ingest", s.ingest)
	mux.HandleFunc("GET /ws", s.live)
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func qFloat(r *http.Request, k string) (float64, bool) {
	v, err := strconv.ParseFloat(r.URL.Query().Get(k), 64)
	return v, err == nil
}

func qInt(r *http.Request, k string, def, maxV int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(k))
	if err != nil || v <= 0 {
		return def
	}
	return min(v, maxV)
}

func pathID(r *http.Request) (uint, error) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 0)
	if err != nil {
		return 0, errors.New("bad id")
	}
	return uint(id), nil
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	sqlDB, err := s.DB.DB()
	if err == nil {
		err = sqlDB.PingContext(r.Context())
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, 200, map[string]any{"status": "ok", "signals": s.Cfg.Signals})
}

func (s *Server) bands(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"bands": bandplan.Bands})
}

func (s *Server) devices(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.Scan.Statuses())
}

func (s *Server) deviceAction(start bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		var err error
		if start {
			err = s.Scan.Start(name)
		} else {
			err = s.Scan.Stop(name)
		}
		if errors.Is(err, broker.ErrBusy) {
			writeErr(w, http.StatusConflict, err)
			return
		}
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, 200, s.Scan.Statuses())
	}
}

func (s *Server) hardware(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, sdr.Probe(r.Context()))
}

func (s *Server) coverage(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.Store.Coverage())
}

// signals lists stored signals.
// Query: lo, hi (Hz, overlapping), active=true|false, service, q (label/band search),
// since (RFC3339 or duration like 1h: last seen after), order=freq|last|first|power, limit.
func (s *Server) signals(w http.ResponseWriter, r *http.Request) {
	q := s.DB.Model(&model.Signal{})
	if lo, ok := qFloat(r, "lo"); ok {
		q = q.Where("center_hz + bandwidth_hz / 2 >= ?", lo)
	}
	if hi, ok := qFloat(r, "hi"); ok {
		q = q.Where("center_hz - bandwidth_hz / 2 <= ?", hi)
	}
	if a := r.URL.Query().Get("active"); a != "" {
		q = q.Where("active = ?", a == "true" || a == "1")
	}
	if svc := r.URL.Query().Get("service"); svc != "" {
		q = q.Where("service = ?", svc)
	}
	if text := strings.TrimSpace(r.URL.Query().Get("q")); text != "" {
		like := "%" + text + "%"
		q = q.Where("label ILIKE ? OR band ILIKE ? OR notes ILIKE ? OR modulation ILIKE ?", like, like, like, like)
	}
	if since := r.URL.Query().Get("since"); since != "" {
		if d, err := time.ParseDuration(since); err == nil {
			q = q.Where("last_seen >= ?", time.Now().Add(-d))
		} else if t, err := time.Parse(time.RFC3339, since); err == nil {
			q = q.Where("last_seen >= ?", t)
		}
	}
	switch r.URL.Query().Get("order") {
	case "last":
		q = q.Order("last_seen DESC")
	case "first":
		q = q.Order("first_seen DESC")
	case "power":
		q = q.Order("avg_dbm DESC")
	default:
		q = q.Order("center_hz")
	}
	if r.URL.Query().Get("brief") != "" { // for tables: without the bulky fields they do not show
		q = q.Omit("iq_features", "notes")
	}
	var total int64
	q.Count(&total)
	var rows []model.Signal
	if err := q.Limit(qInt(r, "limit", 500, 5000)).Find(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	for i := range rows {
		if m, ok := s.Tracker.Snapshot(rows[i].ID); ok {
			rows[i] = m
		}
	}
	// "since" is what to pass back to get only the signals seen after this
	// answer. It reaches back past persistEvery: last_seen is written that late.
	writeJSON(w, 200, map[string]any{"total": total, "signals": rows, "since": time.Now().Add(-45 * time.Second).UTC().Format(time.RFC3339)})
}

func (s *Server) signal(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if m, ok := s.Tracker.Snapshot(id); ok {
		writeJSON(w, 200, m)
		return
	}
	var m model.Signal
	if err := s.DB.First(&m, id).Error; err != nil {
		writeErr(w, 404, err)
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) patchSignal(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var body struct {
		Label  *string `json:"label"`
		Notes  *string `json:"notes"`
		Logged *bool   `json:"logged"` // send it to the Logbook, or stop
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := s.Tracker.Annotate(id, body.Label, body.Notes); err != nil {
		writeErr(w, 500, err)
		return
	}
	if body.Logged != nil {
		if err := s.Tracker.SetLogged(id, *body.Logged); err != nil {
			code := 500
			if errors.Is(err, gorm.ErrRecordNotFound) {
				code = 404
			}
			writeErr(w, code, err)
			return
		}
	}
	s.signal(w, r)
}

func (s *Server) observations(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var rows []model.Observation
	if err := s.DB.Where("signal_id = ?", id).Order("time DESC").Limit(qInt(r, "limit", 200, 10000)).Find(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, rows)
}

func (s *Server) sweeps(w http.ResponseWriter, r *http.Request) {
	q := s.DB.Order("started_at DESC")
	if name := r.URL.Query().Get("device"); name != "" {
		q = q.Where("device_id = ?", s.Scan.DeviceID(name))
	}
	var rows []model.Sweep
	if err := q.Limit(qInt(r, "limit", 100, 5000)).Find(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, rows)
}

func (s *Server) stats(w http.ResponseWriter, _ *http.Request) {
	var total, active, unknown, obs, devices int64
	s.DB.Model(&model.Signal{}).Count(&total)
	s.DB.Model(&model.Signal{}).Where("active").Count(&active)
	s.DB.Model(&model.Signal{}).Where("service = ?", "unknown").Count(&unknown)
	s.DB.Model(&model.Observation{}).Count(&obs)
	s.DB.Model(&models.Device{}).Count(&devices)
	writeJSON(w, 200, map[string]int64{"signals": total, "active": active, "unidentified": unknown, "observations": obs, "devices": devices})
}

// identify queues an IQ capture of the signal; the result arrives on the signal (iq_summary, label).
func (s *Server) identify(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if !s.Cfg.Signals {
		writeErr(w, http.StatusConflict, errors.New("signals are off (OBSERVATORY_SIGNALS)"))
		return
	}
	if err := s.Ident.Request(id); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, s.Ident.Status())
}

func (s *Server) identifyStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.Ident.Status())
}

// bandpower measures bands in the latest sweeps: ?r=758e6-788e6,925e6-960e6 (Hz).
// The scanners come along (kind and gain), so a caller can turn levels into power.
func (s *Server) bandpower(w http.ResponseWriter, r *http.Request) {
	var ranges [][2]float64
	for _, part := range strings.Split(r.URL.Query().Get("r"), ",") {
		lo, hi, ok := strings.Cut(strings.TrimSpace(part), "-")
		a, errA := strconv.ParseFloat(lo, 64)
		b, errB := strconv.ParseFloat(hi, 64)
		if !ok || errA != nil || errB != nil || b <= a {
			writeErr(w, http.StatusBadRequest, errors.New("r: ranges in Hz, e.g. 925e6-960e6,1805e6-1880e6"))
			return
		}
		ranges = append(ranges, [2]float64{a, b})
	}
	if len(ranges) > 64 {
		writeErr(w, http.StatusBadRequest, errors.New("r: at most 64 ranges"))
		return
	}
	writeJSON(w, 200, map[string]any{"bands": s.Store.Bands(ranges), "scanners": s.Scan.Statuses()})
}
