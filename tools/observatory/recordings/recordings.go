// SPDX-License-Identifier: AGPL-3.0-or-later

// Package recordings keeps the IQ the Observatory records of signals in the
// Logbook, as SigMF (sigmf.org): one .sigmf-meta and one .sigmf-data file per
// recording, named sig<signal id>-<UTC start>-<kHz>-<random>, or band-… for one of a
// whole band. They are served one
// at a time or many together as a SigMF archive (a tar file), for the Logbook's
// export. The oldest go first beyond MaxBytes.
package recordings

import (
	"archive/tar"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"diphy/internal/core/sdr"
	"diphy/tools/observatory/model"
)

// sigmfVersion is the SigMF version the metadata follows.
const sigmfVersion = "1.2.0"

// nameRe is a recording's name (without its extension): signal (none for a whole band),
// start, frequency, random part.
var nameRe = regexp.MustCompile(`^(?:sig([0-9]+)|band)-([0-9]{8}-[0-9]{6})-([0-9]+)kHz-[0-9a-f]{6}$`)

// ErrNone is returned when the signals asked for have no recordings.
var ErrNone = errors.New("no IQ recordings for these signals")

// Store keeps the recordings in Dir. A Store with no Dir keeps nothing.
type Store struct {
	Dir      string
	MaxBytes int64  // the oldest recordings go first beyond this (0: no limit)
	Recorder string // core:recorder, what made them: "Diphy Labs Observatory <version>"

	mu sync.Mutex
}

// Enabled reports whether recordings are kept.
func (s *Store) Enabled() bool { return s != nil && s.Dir != "" }

// Info describes a kept recording.
type Info struct {
	Name     string    `json:"name"` // without extension
	SignalID uint      `json:"signal_id"`
	Start    time.Time `json:"start"`
	FreqHz   float64   `json:"freq_hz"`   // where the radio was tuned
	CenterHz float64   `json:"center_hz"` // the signal's centre
	RateHz   float64   `json:"rate_hz"`
	Seconds  float64   `json:"seconds"`
	Bytes    int64     `json:"bytes"` // of the samples
	Datatype string    `json:"datatype"`
}

// Save keeps rec, a recording of sig made on scanner, with what the Observatory
// knows of the signal now.
func (s *Store) Save(rec *sdr.Recording, sig model.Signal, scanner string) (Info, error) {
	if !s.Enabled() {
		return Info{}, errors.New("recordings are not kept here (RECORDINGS_DIR)")
	}
	if rec == nil || len(rec.Raw) == 0 || rec.Plan.RateHz <= 0 {
		return Info{}, errors.New("empty recording")
	}
	return s.save(rec, fmt.Sprintf("sig%d", sig.ID), sig.ID, sig.CenterHz, s.meta(rec, sig, scanner))
}

// SaveBand keeps rec, a recording of the whole band lo–hi made on scanner. name is
// what the band is called.
func (s *Store) SaveBand(rec *sdr.Recording, name string, lo, hi float64, scanner string) (Info, error) {
	if !s.Enabled() {
		return Info{}, errors.New("recordings are not kept here (RECORDINGS_DIR)")
	}
	if rec == nil || len(rec.Raw) == 0 || rec.Plan.RateHz <= 0 {
		return Info{}, errors.New("empty recording")
	}
	fc := (lo + hi) / 2
	m := s.meta(rec, model.Signal{CenterHz: fc, BandwidthHz: hi - lo, Band: name}, scanner)
	for _, a := range m["annotations"].([]map[string]any) { // it is of no signal in particular
		delete(a, "diphy:signal_id")
		delete(a, "diphy:label_source")
		delete(a, "diphy:snr_db")
		a["diphy:whole_band"] = true
	}
	return s.save(rec, "band", 0, fc, m)
}

// save writes rec and its metadata under a name that starts with prefix.
func (s *Store) save(rec *sdr.Recording, prefix string, id uint, fc float64, sigmf map[string]any) (Info, error) {
	var rnd [3]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("%s-%s-%.0fkHz-%s", prefix, rec.Start.UTC().Format("20060102-150405"), math.Round(fc/1e3), hex.EncodeToString(rnd[:]))
	meta, err := json.MarshalIndent(sigmf, "", "  ")
	if err != nil {
		return Info{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The samples first and the metadata last: a recording is listed by its metadata,
	// so one cut short by a failure is never listed.
	if err := writeFile(filepath.Join(s.Dir, name+".sigmf-data"), rec.Raw); err != nil {
		return Info{}, err
	}
	if err := writeFile(filepath.Join(s.Dir, name+".sigmf-meta"), meta); err != nil {
		os.Remove(filepath.Join(s.Dir, name+".sigmf-data"))
		return Info{}, err
	}
	s.prune()
	return Info{Name: name, SignalID: id, Start: rec.Start.UTC(), FreqHz: rec.Plan.TuneHz, CenterHz: rec.Plan.TuneHz + rec.Plan.OffsetHz, RateHz: rec.Plan.RateHz,
		Seconds: float64(len(rec.Raw)/2) / rec.Plan.RateHz, Bytes: int64(len(rec.Raw)), Datatype: rec.Datatype}, nil
}

// writeFile writes data to path through a temporary file, so path is whole or absent.
func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// meta is the SigMF metadata of a recording: the radio and how it was tuned
// (global, captures), and the signal in it (one annotation over the whole
// recording). What SigMF has no field for goes under diphy:.
func (s *Store) meta(rec *sdr.Recording, sig model.Signal, scanner string) map[string]any {
	fc := rec.Plan.TuneHz + rec.Plan.OffsetHz // the signal's centre
	bw := sig.BandwidthHz
	if bw <= 0 {
		bw = rec.Plan.RateHz / 10
	}
	n := len(rec.Raw) / 2
	desc := sig.Label
	if desc == "" {
		desc = sig.Band
	}
	desc = strings.TrimSpace(fmt.Sprintf("%s at %.4f MHz", desc, fc/1e6))
	ann := map[string]any{
		"core:sample_start": 0, "core:sample_count": n,
		"core:freq_lower_edge": math.Round(fc - bw/2), "core:freq_upper_edge": math.Round(fc + bw/2),
		"core:generator":     "Diphy Labs Observatory",
		"diphy:signal_id":    sig.ID,
		"diphy:label_source": labelSource(sig),
		"diphy:snr_db":       round1(sig.SNRDb),
		"diphy:center_hz":    math.Round(fc),
		"diphy:bandwidth_hz": math.Round(sig.BandwidthHz),
	}
	put := func(k, v string) {
		if v != "" {
			ann[k] = v
		}
	}
	put("core:label", sig.Label)
	put("core:comment", sig.IQSummary)
	put("diphy:service", sig.Service)
	put("diphy:band", sig.Band)
	put("diphy:modulation", sig.Modulation)
	if sig.IQFeatures != "" && json.Valid([]byte(sig.IQFeatures)) {
		ann["diphy:iq_features"] = json.RawMessage(sig.IQFeatures)
	}
	return map[string]any{
		"global": map[string]any{
			"core:datatype":     rec.Datatype,
			"core:sample_rate":  rec.Plan.RateHz,
			"core:version":      sigmfVersion,
			"core:num_channels": 1,
			"core:description":  desc,
			"core:recorder":     s.Recorder,
			"core:hw":           strings.TrimSpace(rec.Hardware + " (" + scanner + ")"),
			"core:extensions": []map[string]any{
				{"name": "diphy", "version": "0.1.0", "optional": true},
			},
			"diphy:scanner": scanner,
		},
		"captures": []map[string]any{{
			"core:sample_start": 0,
			"core:frequency":    math.Round(rec.Plan.TuneHz),
			"core:datetime":     rec.Start.UTC().Format("2006-01-02T15:04:05.000Z"),
		}},
		"annotations": []map[string]any{ann},
	}
}

// labelSource says who gave the signal its label: someone in the Observatory, or
// what the Observatory worked it out from (iq, spectrum, or band: only its allocation).
func labelSource(sig model.Signal) string {
	switch {
	case sig.Label == "":
		return ""
	case sig.LabelLocked:
		return "person"
	case sig.IdentSource != "":
		return sig.IdentSource
	}
	return "band"
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// Valid reports whether name is a recording's name (without extension).
func Valid(name string) bool { return nameRe.MatchString(name) }

// List returns the recordings of the signals given (all of them for none), oldest first.
func (s *Store) List(ids ...uint) []Info {
	if !s.Enabled() {
		return nil
	}
	want := map[uint]bool{}
	for _, id := range ids {
		want[id] = true
	}
	ents, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil
	}
	var out []Info
	for _, e := range ents {
		name, ok := strings.CutSuffix(e.Name(), ".sigmf-meta")
		m := nameRe.FindStringSubmatch(name)
		if !ok || m == nil {
			continue
		}
		id, _ := strconv.ParseUint(m[1], 10, 0)
		if len(want) > 0 && !want[uint(id)] {
			continue
		}
		if in, err := s.info(name, uint(id)); err == nil {
			out = append(out, in)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// info reads what Info needs from a recording's metadata and the size of its samples.
func (s *Store) info(name string, id uint) (Info, error) {
	raw, err := os.ReadFile(filepath.Join(s.Dir, name+".sigmf-meta"))
	if err != nil {
		return Info{}, err
	}
	fi, err := os.Stat(filepath.Join(s.Dir, name+".sigmf-data"))
	if err != nil {
		return Info{}, err
	}
	var m struct {
		Global struct {
			Datatype string  `json:"core:datatype"`
			Rate     float64 `json:"core:sample_rate"`
		} `json:"global"`
		Captures []struct {
			Freq float64   `json:"core:frequency"`
			Time time.Time `json:"core:datetime"`
		} `json:"captures"`
		Annotations []struct {
			Center float64 `json:"diphy:center_hz"`
		} `json:"annotations"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.Global.Rate <= 0 || len(m.Captures) == 0 {
		return Info{}, fmt.Errorf("%s: unreadable metadata", name)
	}
	in := Info{Name: name, SignalID: id, Start: m.Captures[0].Time, FreqHz: m.Captures[0].Freq, CenterHz: m.Captures[0].Freq, RateHz: m.Global.Rate,
		Seconds: float64(fi.Size()/2) / m.Global.Rate, Bytes: fi.Size(), Datatype: m.Global.Datatype}
	if len(m.Annotations) > 0 && m.Annotations[0].Center > 0 {
		in.CenterHz = m.Annotations[0].Center
	}
	return in, nil
}

// InBands returns the recordings of signals centred in any of the ranges (lo, hi in Hz), oldest first.
func (s *Store) InBands(bands [][2]float64) []Info {
	var out []Info
	for _, in := range s.List() {
		for _, b := range bands {
			if in.CenterHz >= b[0] && in.CenterHz <= b[1] {
				out = append(out, in)
				break
			}
		}
	}
	return out
}

// Notes is what the Logbook adds to a signal's recordings when they are exported:
// what someone identified it as there, their note and its tags.
type Notes struct {
	Label string   `json:"label,omitempty"`
	Note  string   `json:"note,omitempty"`
	Tags  []string `json:"tags,omitempty"`
}

// Archive writes the recordings named as one SigMF archive: a tar file holding
// a directory called dir with each recording's two files. notes (by signal id)
// go into each recording's annotation; a label given in the Logbook becomes its
// core:label, the Observatory's own staying as diphy:observatory_label.
func (s *Store) Archive(w io.Writer, dir string, recs []Info, notes map[uint]Notes) error {
	tw := tar.NewWriter(w)
	for _, in := range recs {
		meta, err := os.ReadFile(filepath.Join(s.Dir, in.Name+".sigmf-meta"))
		if err != nil {
			continue // pruned since it was listed
		}
		if n, ok := notes[in.SignalID]; ok {
			meta = withNotes(meta, n)
		}
		data, err := os.Open(filepath.Join(s.Dir, in.Name+".sigmf-data"))
		if err != nil {
			continue
		}
		fi, err := data.Stat()
		if err == nil {
			err = tw.WriteHeader(&tar.Header{Name: dir + "/" + in.Name + ".sigmf-meta", Mode: 0o644, Size: int64(len(meta)), ModTime: in.Start})
		}
		if err == nil {
			_, err = tw.Write(meta)
		}
		if err == nil {
			err = tw.WriteHeader(&tar.Header{Name: dir + "/" + in.Name + ".sigmf-data", Mode: 0o644, Size: fi.Size(), ModTime: in.Start})
		}
		if err == nil {
			_, err = io.CopyN(tw, data, fi.Size())
		}
		data.Close()
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

// withNotes adds the Logbook's notes to the metadata's annotations.
func withNotes(meta []byte, n Notes) []byte {
	var m map[string]any
	if json.Unmarshal(meta, &m) != nil {
		return meta
	}
	anns, _ := m["annotations"].([]any)
	for _, a := range anns {
		ann, ok := a.(map[string]any)
		if !ok {
			continue
		}
		if n.Label != "" {
			if l, ok := ann["core:label"]; ok {
				ann["diphy:observatory_label"] = l
			}
			ann["core:label"] = n.Label
			ann["diphy:label_source"] = "logbook"
		}
		if n.Note != "" {
			ann["diphy:logbook_note"] = n.Note
		}
		if len(n.Tags) > 0 {
			ann["diphy:logbook_tags"] = n.Tags
		}
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return meta
	}
	return out
}

// prune deletes the oldest recordings while they take more than MaxBytes. s.mu is held.
func (s *Store) prune() {
	if s.MaxBytes <= 0 {
		return
	}
	ents, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}
	type rec struct {
		name, start string
		size        int64
	}
	sizes := map[string]*rec{}
	var total int64
	for _, e := range ents {
		base := strings.TrimSuffix(strings.TrimSuffix(e.Name(), ".sigmf-meta"), ".sigmf-data")
		m := nameRe.FindStringSubmatch(base)
		if m == nil || base == e.Name() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		r := sizes[base]
		if r == nil {
			r = &rec{name: base, start: m[2]}
			sizes[base] = r
		}
		r.size += fi.Size()
		total += fi.Size()
	}
	recs := make([]*rec, 0, len(sizes))
	for _, r := range sizes {
		recs = append(recs, r)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].start < recs[j].start })
	for _, r := range recs {
		if total <= s.MaxBytes {
			break
		}
		os.Remove(filepath.Join(s.Dir, r.name+".sigmf-meta")) // the metadata first: it is what lists it
		if os.Remove(filepath.Join(s.Dir, r.name+".sigmf-data")) == nil {
			total -= r.size
			slog.Info("IQ recording deleted (RECORDINGS_MAX_MB)", "name", r.name)
		}
	}
}
