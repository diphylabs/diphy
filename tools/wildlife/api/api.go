// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Wildlife tool's JSON API (under /tools/wildlife/ in Labs).
package api

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"diphy/tools/wildlife/model"
	"diphy/tools/wildlife/receivers"
	"diphy/tools/wildlife/track"
)

type Server struct {
	DB      *gorm.DB
	Tracker *track.Tracker
	Radios  *receivers.Manager
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/pulses", s.pulses)
	mux.HandleFunc("GET /api/radios", s.radios)
	mux.HandleFunc("GET /api/transmitter", s.transmitter)
	mux.HandleFunc("GET /api/known", s.known)
	mux.HandleFunc("GET /api/detections", s.detections)
	mux.HandleFunc("GET /api/detections/{id}", s.detection)
	mux.HandleFunc("GET /api/hits.csv", s.hitsCSV)
	mux.HandleFunc("GET /api/tags", s.tags)
	mux.HandleFunc("POST /api/tags", s.saveTag)
	mux.HandleFunc("PUT /api/tags/{id}", s.saveTag)
	mux.HandleFunc("DELETE /api/tags/{id}", s.deleteTag)
	mux.HandleFunc("POST /api/tags/import", s.importTags)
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

// pulses: the pulses of the last ?seconds (default 60, at most the 5 minutes
// kept), each with the tag it belongs to, and where the radios listen.
func (s *Server) pulses(w http.ResponseWriter, r *http.Request) {
	sec, _ := strconv.ParseFloat(r.URL.Query().Get("seconds"), 64)
	if sec <= 0 || sec > track.ScopeFor.Seconds() {
		sec = 60
	}
	rs := []track.Receiver{}
	if s.Radios != nil {
		rs = append(rs, s.Radios.Receivers()...)
	}
	writeJSON(w, 200, map[string]any{"now": float64(time.Now().UnixNano()) / 1e9, "seconds": sec, "pulses": s.Tracker.Scope(sec), "receivers": rs})
}

func (s *Server) radios(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"radios": s.Radios.Statuses()})
}

// registry reads the registry, by key.
func (s *Server) registry() map[string]model.Tag {
	var all []model.Tag
	s.DB.Find(&all)
	out := make(map[string]model.Tag, len(all))
	for _, t := range all {
		out[t.Key()] = t
	}
	return out
}

// Named is a stored transmitter with what the registry says of it.
type Named struct {
	model.Transmitter
	Name    string `json:"name"`
	Label   string `json:"label,omitempty"`
	Species string `json:"species,omitempty"`
	Project string `json:"project,omitempty"`
	MotusID int    `json:"motus_id,omitempty"`
	TagID   uint   `json:"tag_id,omitempty"`
}

func named(x model.Transmitter, reg map[string]model.Tag) Named {
	n := Named{Transmitter: x}
	if t, ok := reg[x.Key]; ok {
		n.Label, n.Species, n.Project, n.MotusID, n.TagID = t.Label, t.Species, t.Project, t.MotusID, t.ID
	}
	n.Name = track.NameOf(track.Live{Key: x.Key, Kind: x.Kind, Label: n.Label, MotusID: n.MotusID})
	return n
}

// known lists every transmitter heard, the latest first, matching ?q (name,
// species, project, key).
func (s *Server) known(w http.ResponseWriter, r *http.Request) {
	var txs []model.Transmitter
	if err := s.DB.Order("last_seen DESC").Limit(2000).Find(&txs).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	reg := s.registry()
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	out := []Named{}
	for _, x := range txs {
		n := named(x, reg)
		if q == "" || strings.Contains(strings.ToLower(n.Name+" "+n.Species+" "+n.Project+" "+n.Key), q) {
			out = append(out, n)
		}
	}
	writeJSON(w, 200, map[string]any{"transmitters": out})
}

const maxHits = 20000

// hits returns a detection's stored hits plus those not written yet.
func (s *Server) hits(detectionID uint) []model.Hit {
	hs := []model.Hit{}
	s.DB.Where("detection_id = ?", detectionID).Order("time").Limit(maxHits).Find(&hs)
	return append(hs, s.Tracker.Pending(detectionID)...)
}

// transmitter: one transmitter (?key=, as in the Logbook without its wildlife/
// prefix), its registry entry, its detections, and the hits of the current (or
// latest) one.
func (s *Server) transmitter(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Query().Get("key"), "wildlife/")
	if key == "" {
		writeErr(w, 400, errors.New("want ?key=<transmitter key>"))
		return
	}
	out := map[string]any{"key": key}
	reg := s.registry()
	var x model.Transmitter
	if err := s.DB.First(&x, "key = ?", key).Error; err == nil {
		out["transmitter"] = named(x, reg)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		writeErr(w, 500, err)
		return
	}
	if t, ok := reg[key]; ok {
		out["tag"] = t
	}
	if l, ok := s.Tracker.LiveOf(key); ok {
		out["live"] = l
	}
	dets := []model.Detection{}
	s.DB.Where("key = ?", key).Order("start DESC").Limit(50).Find(&dets)
	out["detections"] = dets
	if len(dets) > 0 {
		out["hits"] = s.hits(dets[0].ID)
	} else {
		out["hits"] = []model.Hit{}
	}
	if out["transmitter"] == nil && out["live"] == nil && out["tag"] == nil {
		writeErr(w, 404, errors.New(key+" not heard"))
		return
	}
	writeJSON(w, 200, out)
}

// DetectionRow is a detection with its transmitter's name.
type DetectionRow struct {
	model.Detection
	Name    string  `json:"name"`
	Species string  `json:"species,omitempty"`
	FreqHz  float64 `json:"freq_hz"`
	MeanSNR float64 `json:"mean_snr"`
}

// detections lists detections that ended within ?hours (default 24), newest
// first, optionally of one ?kind and matching ?q.
func (s *Server) detections(w http.ResponseWriter, r *http.Request) {
	rows, hours, err := s.findDetections(r, 1000)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"detections": rows, "hours": hours})
}

func (s *Server) findDetections(r *http.Request, limit int) ([]DetectionRow, float64, error) {
	hours, _ := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if hours <= 0 {
		hours = 24
	}
	q := s.DB.Model(&model.Detection{}).Where(`"end" >= ?`, time.Now().Add(-time.Duration(hours*float64(time.Hour))))
	if k := r.URL.Query().Get("kind"); k == model.KindCoded || k == model.KindBeacon {
		q = q.Where("kind = ?", k)
	}
	var dets []model.Detection
	if err := q.Order("start DESC").Limit(limit).Find(&dets).Error; err != nil {
		return nil, hours, err
	}
	reg := s.registry()
	var txs []model.Transmitter
	keys := make([]string, 0, len(dets))
	for _, d := range dets {
		keys = append(keys, d.Key)
	}
	s.DB.Where("key IN ?", keys).Find(&txs)
	byKey := map[string]model.Transmitter{}
	for _, x := range txs {
		byKey[x.Key] = x
	}
	term := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	rows := []DetectionRow{}
	for _, d := range dets {
		x, ok := byKey[d.Key]
		if !ok {
			x = model.Transmitter{Key: d.Key, Kind: d.Kind}
		}
		n := named(x, reg)
		row := DetectionRow{Detection: d, Name: n.Name, Species: n.Species, FreqHz: x.FreqHz}
		if d.Hits > 0 {
			row.MeanSNR = math.Round(d.SumSNR/float64(d.Hits)*10) / 10
		}
		if term == "" || strings.Contains(strings.ToLower(n.Name+" "+n.Species+" "+n.Project+" "+d.Key+" "+d.Radios), term) {
			rows = append(rows, row)
		}
	}
	return rows, hours, nil
}

// detection: one detection with its transmitter and hits.
func (s *Server) detection(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 400, errors.New("bad detection id"))
		return
	}
	var d model.Detection
	if err := s.DB.First(&d, id).Error; err != nil {
		writeErr(w, 404, errors.New("no such detection"))
		return
	}
	out := map[string]any{"detection": d, "hits": s.hits(d.ID)}
	var x model.Transmitter
	if s.DB.First(&x, "key = ?", d.Key).Error == nil {
		out["transmitter"] = named(x, s.registry())
	}
	writeJSON(w, 200, out)
}

// hitsCSV exports the hits of the last ?hours (default 24) as CSV, one line a
// burst (coded tags) or a few seconds of pulses (beacons), with what the
// registry says of each transmitter.
func (s *Server) hitsCSV(w http.ResponseWriter, r *http.Request) {
	hours, _ := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if hours <= 0 || hours > 24*400 {
		hours = 24
	}
	var hs []model.Hit
	if err := s.DB.Where("time >= ?", time.Now().Add(-time.Duration(hours*float64(time.Hour)))).Order("time").Limit(500000).Find(&hs).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	reg := s.registry()
	var txs []model.Transmitter
	s.DB.Find(&txs)
	byKey := map[string]Named{}
	for _, x := range txs {
		byKey[x.Key] = named(x, reg)
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="wildlife-hits-%s.csv"`, time.Now().Format("2006-01-02")))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"time_utc", "key", "name", "motus_id", "species", "project", "kind", "radio", "freq_mhz", "snr_db", "sig_dbfs",
		"pulses", "pulses_per_min", "detection_id"})
	for _, h := range hs {
		n := byKey[h.Key]
		mid := ""
		if n.MotusID > 0 {
			mid = strconv.Itoa(n.MotusID)
		}
		ppm := ""
		if h.PPM > 0 {
			ppm = strconv.FormatFloat(h.PPM, 'f', 1, 64)
		}
		_ = cw.Write([]string{h.Time.UTC().Format("2006-01-02T15:04:05.0000Z"), h.Key, n.Name, mid, n.Species, n.Project, n.Kind, h.Radio,
			strconv.FormatFloat(h.FreqHz/1e6, 'f', 6, 64), strconv.FormatFloat(h.SNR, 'f', 1, 64), strconv.FormatFloat(h.Sig, 'f', 1, 64),
			strconv.Itoa(h.Pulses), ppm, strconv.FormatUint(uint64(h.DetectionID), 10)})
	}
	cw.Flush()
}

// ---------------------------------------------------------------- the registry

func (s *Server) tags(w http.ResponseWriter, _ *http.Request) {
	all := []model.Tag{}
	if err := s.DB.Order("kind, freq_hz, motus_id, id").Find(&all).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	type row struct {
		model.Tag
		Key string `json:"key"`
	}
	out := make([]row, len(all))
	for i, t := range all {
		out[i] = row{Tag: t, Key: t.Key()}
	}
	writeJSON(w, 200, map[string]any{"tags": out})
}

// Check validates a registry tag.
func Check(t *model.Tag) error {
	t.Label, t.Species, t.Project, t.Notes = clip(t.Label, 64), clip(t.Species, 96), clip(t.Project, 96), clip(t.Notes, 255)
	t.MfgID = clip(t.MfgID, 32)
	if t.FreqHz < 1e6 || t.FreqHz > 6e9 {
		return errors.New("frequency: want MHz, e.g. 150.1")
	}
	switch t.Kind {
	case model.KindCoded:
		for _, g := range []float64{t.Gap1, t.Gap2, t.Gap3} {
			if g < 2 || g > 1000 {
				return errors.New("gaps: want the three gaps between the pulses, in ms, e.g. 22.0, 19.6, 24.4")
			}
		}
		if t.BI < 1 || t.BI > 600 {
			return errors.New("burst interval: want seconds, e.g. 19.9942")
		}
		if t.OffsetKHz != nil && math.Abs(*t.OffsetKHz) > 20 {
			return errors.New("offset: want kHz from the nominal frequency, within 20")
		}
		t.PPM, t.MortPPM = 0, 0
	case model.KindBeacon:
		if t.PPM < 0 || t.PPM > 300 || t.MortPPM < 0 || t.MortPPM > 300 {
			return errors.New("rates: want pulses a minute, up to 300")
		}
		t.Gap1, t.Gap2, t.Gap3, t.BI, t.OffsetKHz = 0, 0, 0, 0, nil
	default:
		return errors.New("kind: coded or beacon")
	}
	return nil
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

func (s *Server) reload() {
	var all []model.Tag
	if s.DB.Find(&all).Error == nil {
		s.Tracker.SetRegistry(all)
	}
}

// saveTag creates (POST) or replaces (PUT /api/tags/{id}) a registry tag.
func (s *Server) saveTag(w http.ResponseWriter, r *http.Request) {
	var t model.Tag
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&t); err != nil {
		writeErr(w, 400, errors.New("want a tag as JSON"))
		return
	}
	if err := Check(&t); err != nil {
		writeErr(w, 400, err)
		return
	}
	if idStr := r.PathValue("id"); idStr != "" {
		id, err := strconv.ParseUint(idStr, 10, 64)
		var old model.Tag
		if err != nil || s.DB.First(&old, id).Error != nil {
			writeErr(w, 404, errors.New("no such tag"))
			return
		}
		t.ID, t.CreatedAt = old.ID, old.CreatedAt
	} else {
		t.ID = 0
	}
	if t.MotusID > 0 {
		var other model.Tag
		if s.DB.Where("motus_id = ? AND id <> ?", t.MotusID, t.ID).First(&other).Error == nil {
			writeErr(w, 409, fmt.Errorf("Motus tag %d is already in the registry", t.MotusID))
			return
		}
	}
	if err := s.DB.Save(&t).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	s.reload()
	writeJSON(w, 200, map[string]any{"tag": t, "key": t.Key()})
}

func (s *Server) deleteTag(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 400, errors.New("bad tag id"))
		return
	}
	if res := s.DB.Delete(&model.Tag{}, id); res.Error != nil || res.RowsAffected == 0 {
		writeErr(w, 404, errors.New("no such tag"))
		return
	}
	s.reload()
	writeJSON(w, 200, map[string]any{"deleted": id})
}

// importTags reads a CSV of tags (the body) and adds or updates them: the
// columns of a Motus tag database (tagID, mfgID, type, nomFreq in MHz,
// offsetFreq in kHz, param1-3 in ms, period in s, with species and project if
// present), or the registry's own (kind, freq_mhz, gap1-3, bi, ppm, mort_ppm,
// label, species, project, notes). Motus BEEPER tags become beacons.
func (s *Server) importTags(w http.ResponseWriter, r *http.Request) {
	tags, skipped, err := ParseCSV(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	added, updated := 0, 0
	for _, t := range tags {
		var old model.Tag
		found := false
		switch {
		case t.MotusID > 0:
			found = s.DB.Where("motus_id = ?", t.MotusID).First(&old).Error == nil
		case t.Kind == model.KindBeacon:
			found = s.DB.Where("kind = ? AND abs(freq_hz - ?) < 500", model.KindBeacon, t.FreqHz).First(&old).Error == nil
		}
		if found {
			t.ID, t.CreatedAt = old.ID, old.CreatedAt
			if t.Label == "" {
				t.Label = old.Label
			}
			if t.Species == "" {
				t.Species = old.Species
			}
			if t.Project == "" {
				t.Project = old.Project
			}
			if t.Notes == "" {
				t.Notes = old.Notes
			}
		}
		if err := s.DB.Save(&t).Error; err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", t.Key(), err))
			continue
		}
		if found {
			updated++
		} else {
			added++
		}
	}
	s.reload()
	if skipped == nil {
		skipped = []string{}
	}
	if len(skipped) > 20 {
		skipped = append(skipped[:20], fmt.Sprintf("and %d more", len(skipped)-20))
	}
	writeJSON(w, 200, map[string]any{"added": added, "updated": updated, "skipped": skipped})
}

// ParseCSV reads tags from a CSV (see importTags). Lines that are not a tag
// are skipped, with why.
func ParseCSV(r io.Reader) ([]model.Tag, []string, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	head, err := cr.Read()
	if err != nil {
		return nil, nil, errors.New("the file is empty or not CSV")
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.ToLower(strings.Trim(strings.TrimSpace(h), `"`))] = i
	}
	pick := func(rec []string, names ...string) string {
		for _, n := range names {
			if i, ok := col[strings.ToLower(n)]; ok && i < len(rec) {
				if v := strings.TrimSpace(rec[i]); v != "" && !strings.EqualFold(v, "NA") {
					return v
				}
			}
		}
		return ""
	}
	num := func(rec []string, names ...string) (float64, bool) {
		f, err := strconv.ParseFloat(pick(rec, names...), 64)
		return f, err == nil
	}
	if _, ok := col["nomfreq"]; !ok {
		if _, ok := col["freq_mhz"]; !ok {
			return nil, nil, errors.New("no frequency column: want a Motus tag list (nomFreq, offsetFreq, param1-3, period) or freq_mhz")
		}
	}
	var out []model.Tag
	var skipped []string
	line := 1
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		line++
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("line %d: %v", line, err))
			continue
		}
		var t model.Tag
		mhz, ok := num(rec, "nomFreq", "freq_mhz")
		if !ok {
			skipped = append(skipped, fmt.Sprintf("line %d: no frequency", line))
			continue
		}
		t.FreqHz = math.Round(mhz * 1e6)
		if id, ok := num(rec, "tagID", "motus_id", "motusTagID"); ok {
			t.MotusID = int(id)
		}
		t.MfgID = pick(rec, "mfgID", "mfg_id")
		t.Label = pick(rec, "label", "name", "markerNumber")
		t.Species = pick(rec, "species", "speciesEN", "speciesEnglish", "english", "speciesName")
		t.Project = pick(rec, "project", "projectName", "projectID")
		t.Notes = pick(rec, "notes", "comments")
		kind := strings.ToLower(pick(rec, "kind", "type"))
		if kind == "beeper" || kind == model.KindBeacon {
			t.Kind = model.KindBeacon
			if off, ok := num(rec, "offsetFreq", "offset_khz"); ok {
				t.FreqHz += math.Round(off * 1e3)
			}
			if ppm, ok := num(rec, "ppm"); ok {
				t.PPM = ppm
			} else if p, ok := num(rec, "period"); ok && p > 0 {
				t.PPM = math.Round(600/p) / 10
			}
			t.MortPPM, _ = num(rec, "mort_ppm", "mortality_ppm")
		} else {
			t.Kind = model.KindCoded
			if off, ok := num(rec, "offsetFreq", "offset_khz"); ok {
				t.OffsetKHz = &off
			}
			t.Gap1, _ = num(rec, "param1", "gap1")
			t.Gap2, _ = num(rec, "param2", "gap2")
			t.Gap3, _ = num(rec, "param3", "gap3")
			t.BI, _ = num(rec, "period", "bi", "burst_interval")
		}
		if err := Check(&t); err != nil {
			skipped = append(skipped, fmt.Sprintf("line %d: %v", line, err))
			continue
		}
		out = append(out, t)
	}
	return out, skipped, nil
}
