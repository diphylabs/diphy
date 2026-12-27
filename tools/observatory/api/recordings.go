// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"diphy/tools/observatory/recordings"
	"diphy/tools/observatory/scan"
)

// signalRecordings lists the IQ recordings kept of a signal, and whether any are kept here.
func (s *Server) signalRecordings(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	list := s.Recordings.List(id)
	if list == nil {
		list = []recordings.Info{}
	}
	writeJSON(w, 200, map[string]any{"recordings": list, "kept": s.Recordings.Enabled()})
}

// serveRecording sends one recording as a SigMF archive: GET /api/recordings/<name>.sigmf.
func (s *Server) serveRecording(w http.ResponseWriter, r *http.Request) {
	if name, ok := strings.CutSuffix(r.PathValue("file"), ".wav"); ok {
		s.recordingAudio(w, r, name)
		return
	}
	name, ok := strings.CutSuffix(r.PathValue("file"), ".sigmf")
	if !ok || !recordings.Valid(name) || !s.Recordings.Enabled() {
		writeErr(w, 404, errors.New("no such recording"))
		return
	}
	var in []recordings.Info
	for _, x := range s.Recordings.List() {
		if x.Name == name {
			in = append(in, x)
		}
	}
	if len(in) == 0 {
		writeErr(w, 404, errors.New("no such recording (the oldest go first when there is no more room)"))
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.sigmf"`, name))
	_ = s.Recordings.Archive(w, name, in, nil)
}

// archiveName is what an export may be called.
var archiveName = regexp.MustCompile(`^[\w.-]{1,80}$`)

// archiveRecordings writes the recordings of the signals asked for as one SigMF
// archive, with what the Logbook adds to each: {"name": "logbook-…", "signals":
// [{"id", "label", "note", "tags"}], "bands": [[lo, hi]]}. A band brings the
// recordings of every signal in it. With "count": true it only says how many there
// are and how big. Labs calls it for the Logbook's IQ export.
func (s *Server) archiveRecordings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string `json:"name"`
		Count   bool   `json:"count"`
		Signals []struct {
			ID uint `json:"id"`
			recordings.Notes
		} `json:"signals"`
		Bands [][2]float64 `json:"bands"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	if !s.Recordings.Enabled() {
		writeErr(w, http.StatusConflict, errors.New("IQ recordings are not kept on this installation"))
		return
	}
	ids := make([]uint, 0, len(req.Signals))
	notes := map[uint]recordings.Notes{}
	for _, sg := range req.Signals {
		if sg.ID == 0 {
			continue
		}
		ids = append(ids, sg.ID)
		notes[sg.ID] = sg.Notes
	}
	var list []recordings.Info
	if len(ids) > 0 {
		list = s.Recordings.List(ids...)
	}
	if len(req.Bands) > 0 {
		seen := map[string]bool{}
		for _, in := range list {
			seen[in.Name] = true
		}
		for _, in := range s.Recordings.InBands(req.Bands) {
			if !seen[in.Name] {
				list = append(list, in)
			}
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Start.Before(list[j].Start) })
	}
	if req.Count {
		var n int64
		for _, in := range list {
			n += in.Bytes
		}
		writeJSON(w, 200, map[string]any{"recordings": len(list), "bytes": n})
		return
	}
	if len(list) == 0 {
		writeErr(w, 404, recordings.ErrNone)
		return
	}
	name := req.Name
	if !archiveName.MatchString(name) {
		name = "observatory-iq-" + time.Now().Format("2006-01-02-1504")
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.sigmf"`, name))
	_ = s.Recordings.Archive(w, name, list, notes)
}

// recordingAudio serves recording name demodulated to sound, as a WAV:
// ?mode=wfm|nfm|am|usb|lsb (what the Receiver would hear it in).
func (s *Server) recordingAudio(w http.ResponseWriter, r *http.Request, name string) {
	if !recordings.Valid(name) || !s.Recordings.Enabled() {
		writeErr(w, 404, errors.New("no such recording"))
		return
	}
	var buf bytes.Buffer
	if err := s.Recordings.Audio(&buf, name, r.URL.Query().Get("mode")); err != nil {
		code := 404
		if errors.Is(err, recordings.ErrMode) {
			code = 400
		}
		writeErr(w, code, err)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "private, max-age=86400") // a recording does not change
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s.wav"`, name))
	_, _ = w.Write(buf.Bytes())
}

// recordForBand records the IQ of signal {id} now, for the band it is in: {"lo", "hi"}
// in Hz. The recording goes on the band's Logbook entry, as a watch's on the band does.
func (s *Server) recordForBand(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	var req struct{ Lo, Hi float64 }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.Hi <= req.Lo {
		writeErr(w, 400, errors.New(`which band? {"lo": Hz, "hi": Hz}`))
		return
	}
	switch {
	case !s.Cfg.Signals:
		writeErr(w, http.StatusConflict, errors.New("signals are off (OBSERVATORY_SIGNALS)"))
		return
	case !s.Recordings.Enabled():
		writeErr(w, http.StatusConflict, errors.New("recordings are not kept here (RECORDINGS_DIR)"))
		return
	}
	if err := s.Ident.Record(id, scan.Ask{Band: &[2]float64{math.Round(req.Lo), math.Round(req.Hi)}}); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, s.Ident.Status())
}

// recordBand records the whole of a band now, edge to edge, whatever is on the air in
// it: {"lo", "hi", "name"} in Hz. It answers once it is recorded, with the recording,
// which goes on the band's Logbook entry (made when there is none).
func (s *Server) recordBand(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lo, Hi float64
		Name   string
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	lo, hi := math.Round(req.Lo), math.Round(req.Hi)
	if lo <= 0 || hi <= lo {
		writeErr(w, 400, errors.New(`which band? {"lo": Hz, "hi": Hz}, with hi above lo`))
		return
	}
	if !s.Cfg.Signals {
		writeErr(w, http.StatusConflict, errors.New("signals are off (OBSERVATORY_SIGNALS)"))
		return
	}
	in, err := s.Ident.RecordBand(r.Context(), [2]float64{lo, hi}, bandName(req.Name, lo, hi), 0)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, 200, in)
}
