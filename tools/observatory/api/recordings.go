// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"diphy/tools/observatory/recordings"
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
