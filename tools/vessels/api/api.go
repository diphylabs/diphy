// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Vessels tool's JSON API (under /tools/vessels/ in Labs).
package api

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/httpx"
	"diphy/internal/core/maptiles"
	"diphy/internal/core/reach"
	"diphy/tools/vessels/flag"
	"diphy/tools/vessels/model"
	"diphy/tools/vessels/nmea"
	"diphy/tools/vessels/receivers"
	"diphy/tools/vessels/track"
)

type Server struct {
	DB      *gorm.DB
	Tracker *track.Tracker
	Radios  *receivers.Manager
	NMEA    *nmea.Hub
	Tiles   maptiles.Tiles
	// PositionDays is how long positions are kept (0: for good), so how far back a day can be replayed.
	PositionDays int

	reached reach.Reader
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/vessels/{mmsi}", s.vessel)
	mux.HandleFunc("GET /api/vessels", s.vesselList)
	mux.HandleFunc("GET /api/collection", s.collection)
	mux.HandleFunc("GET /api/day", s.day)
	mux.HandleFunc("GET /api/reach", s.reach)
	mux.HandleFunc("GET /api/passages", s.passages)
	mux.HandleFunc("GET /api/passages/{id}", s.passage)
	mux.HandleFunc("GET /api/radios", s.radios)
	mux.HandleFunc("GET /api/config", s.config)
	mux.HandleFunc("GET /api/nmea", s.nmea)
}

// nmea streams one radio's AIS sentences as received (!AIVDM lines), for the
// connector that forwards them to vessel trackers: ?radio=name, or the first real
// radio decoding. A simulated radio has none. The stream ends when the radio
// stops decoding for Vessels (its settings changed, it was taken away).
func (s *Server) nmea(w http.ResponseWriter, r *http.Request) {
	radio, err := s.Radios.Feed(r.URL.Query().Get("radio"))
	if err != nil {
		code := http.StatusNotFound
		if errors.Is(err, receivers.ErrSimulated) {
			code = http.StatusConflict
		}
		httpx.WriteErr(w, code, err)
		return
	}
	sub := s.NMEA.Subscribe(radio)
	defer s.NMEA.Unsubscribe(sub)
	w.Header().Set("Content-Type", "text/plain; charset=us-ascii")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Radio", radio)
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case line, open := <-sub.C:
			if !open {
				return
			}
			if _, err := io.WriteString(w, line+"\r\n"); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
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

// VesselRow is a stored vessel with what its MMSI and type say.
type VesselRow struct {
	model.Vessel
	TypeName    string `json:"type_name"`
	Group       string `json:"group"`
	Country     string `json:"country"`
	CountryCode string `json:"country_code"`
}

func rowOf(v model.Vessel) VesselRow {
	r := VesselRow{Vessel: v}
	st := flag.Of(v.MMSI)
	r.Country, r.CountryCode = st.Country, st.Code
	if v.Class == "aton" {
		r.Group = "aton"
	} else {
		r.TypeName, r.Group = track.ShipType(v.ShipType)
	}
	return r
}

const maxTrack = 20000

// track returns a passage's stored positions plus those not written yet.
func (s *Server) track(passageID uint) []model.Position {
	var pts []model.Position
	s.DB.Where("passage_id = ?", passageID).Order("time").Limit(maxTrack).Find(&pts)
	return append(pts, s.Tracker.Pending(passageID)...)
}

// vessel: what is known about one station, its recent passages, and the track
// of the current (or latest) one.
func (s *Server) vessel(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.ParseUint(r.PathValue("mmsi"), 10, 32)
	if err != nil {
		httpx.WriteErr(w, 400, errors.New("bad MMSI"))
		return
	}
	mmsi := uint32(n)
	out := map[string]any{"mmsi": mmsi}
	var v model.Vessel
	if err := s.DB.First(&v, "mmsi = ?", mmsi).Error; err == nil {
		out["vessel"] = rowOf(v)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		httpx.WriteErr(w, 500, err)
		return
	}
	if l, ok := s.Tracker.LiveOf(mmsi); ok {
		out["live"] = l
	}
	var passages []model.Passage
	s.DB.Where("mmsi = ?", mmsi).Order("start DESC").Limit(25).Find(&passages)
	out["passages"], out["by_month"] = passages, s.byMonth(mmsi)
	if len(passages) > 0 {
		out["track"] = s.track(passages[0].ID)
	} else {
		out["track"] = []model.Position{}
	}
	if out["vessel"] == nil && out["live"] == nil {
		httpx.WriteErr(w, 404, errors.New("MMSI "+r.PathValue("mmsi")+" not heard"))
		return
	}
	httpx.WriteJSON(w, 200, out)
}

// PassageRow is a passage with what is known about its vessel.
type PassageRow struct {
	model.Passage
	Class       string `json:"class"`
	ShipType    int    `json:"ship_type"`
	TypeName    string `json:"type_name"`
	Group       string `json:"group"`
	Length      int    `json:"length"`
	Beam        int    `json:"beam"`
	Callsign    string `json:"callsign"`
	CountryCode string `json:"country_code"`
	Port        string `json:"port"` // the destination's port, when it is a known code
}

// passageRows selects passages (p) with what is known about their vessel (v).
func (s *Server) passageRows() *gorm.DB {
	return s.DB.Table("vessel_passages p").
		Select("p.*, coalesce(v.class, '') AS class, coalesce(v.ship_type, 0) AS ship_type, coalesce(v.length, 0) AS length, coalesce(v.beam, 0) AS beam, coalesce(v.callsign, '') AS callsign").
		Joins("LEFT JOIN vessels v ON v.mmsi = p.mmsi")
}

// describe adds what the vessel's MMSI, type and destination say.
func (p *PassageRow) describe() {
	p.CountryCode = flag.Of(p.MMSI).Code
	p.Port = track.Port(p.Destination)
	if p.Class == "aton" {
		p.Group = "aton"
	} else {
		p.TypeName, p.Group = track.ShipType(p.ShipType)
	}
}

// passages lists passages that ended within ?hours (default 24), newest first,
// optionally matching ?q (name, MMSI, call sign or destination).
func (s *Server) passages(w http.ResponseWriter, r *http.Request) {
	hours, _ := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if hours <= 0 {
		hours = 24
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 300
	}
	q := s.passageRows().Where("p.\"end\" >= ?", time.Now().Add(-time.Duration(hours*float64(time.Hour))))
	if term := strings.TrimSpace(r.URL.Query().Get("q")); term != "" {
		like := "%" + strings.ToUpper(term) + "%"
		q = q.Where("upper(p.name) LIKE ? OR p.mmsi::text LIKE ? OR upper(v.callsign) LIKE ? OR upper(p.destination) LIKE ?", like, like, like, like)
	}
	var rows []PassageRow
	if err := q.Order("p.start DESC").Limit(limit).Scan(&rows).Error; err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	if rows == nil {
		rows = []PassageRow{}
	}
	for i := range rows {
		rows[i].describe()
	}
	httpx.WriteJSON(w, 200, map[string]any{"passages": rows, "hours": hours})
}

// passage: one passage with its vessel and track.
func (s *Server) passage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		httpx.WriteErr(w, 400, errors.New("bad passage id"))
		return
	}
	var p model.Passage
	if err := s.DB.First(&p, id).Error; err != nil {
		httpx.WriteErr(w, 404, errors.New("no such passage"))
		return
	}
	out := map[string]any{"passage": p, "track": s.track(p.ID), "by_month": s.byMonth(p.MMSI), "port": track.Port(p.Destination)}
	var v model.Vessel
	if s.DB.First(&v, "mmsi = ?", p.MMSI).Error == nil {
		out["vessel"] = rowOf(v)
	}
	httpx.WriteJSON(w, 200, out)
}
