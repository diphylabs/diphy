// SPDX-License-Identifier: AGPL-3.0-or-later

package recordings

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"diphy/internal/core/sdr"
	"diphy/tools/observatory/model"
)

func rec(start time.Time, n int) *sdr.Recording {
	return &sdr.Recording{Start: start, Datatype: "cu8", Hardware: "rtlsdr", Raw: bytes.Repeat([]byte{128, 127}, n),
		Plan: sdr.CapturePlan{TuneHz: 169.586e6, RateHz: 240000, OffsetHz: 40e3, Samples: n}}
}

func TestSaveListArchive(t *testing.T) {
	s := &Store{Dir: t.TempDir(), Recorder: "test"}
	sig := model.Signal{ID: 7, CenterHz: 169.626e6, BandwidthHz: 12e3, Label: "FSK telemetry", IdentSource: "iq", IQSummary: "2-FSK 4.8 kBd"}
	start := time.Date(2026, 10, 28, 10, 15, 0, 0, time.UTC)
	in, err := s.Save(rec(start, 1000), sig, "rtl-0")
	if err != nil {
		t.Fatal(err)
	}
	if !Valid(in.Name) || in.Bytes != 2000 || in.Seconds <= 0 {
		t.Fatalf("info %+v", in)
	}
	if _, err := s.Save(rec(start, 1000), model.Signal{ID: 8, CenterHz: 433.92e6}, "rtl-0"); err != nil {
		t.Fatal(err)
	}
	list := s.List(7)
	if len(list) != 1 || list[0].Name != in.Name || !list[0].Start.Equal(start) || list[0].RateHz != 240000 {
		t.Fatalf("list %+v", list)
	}
	if n := len(s.List()); n != 2 {
		t.Fatalf("all: %d recordings, want 2", n)
	}

	var buf bytes.Buffer
	if err := s.Archive(&buf, "export", list, map[uint]Notes{7: {Label: "Water meter", Tags: []string{"meters"}}}); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&buf)
	files := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		files[h.Name] = b
	}
	data, meta := files["export/"+in.Name+".sigmf-data"], files["export/"+in.Name+".sigmf-meta"]
	if len(data) != 2000 || len(files) != 2 {
		t.Fatalf("archive holds %d files, data %d bytes", len(files), len(data))
	}
	var m struct {
		Global      map[string]any   `json:"global"`
		Captures    []map[string]any `json:"captures"`
		Annotations []map[string]any `json:"annotations"`
	}
	if err := json.Unmarshal(meta, &m); err != nil {
		t.Fatal(err)
	}
	a := m.Annotations[0]
	if m.Global["core:datatype"] != "cu8" || m.Global["core:sample_rate"] != 240000.0 || m.Captures[0]["core:frequency"] != 169.586e6 {
		t.Fatalf("global %v captures %v", m.Global, m.Captures)
	}
	if a["core:label"] != "Water meter" || a["diphy:observatory_label"] != "FSK telemetry" || a["diphy:label_source"] != "logbook" {
		t.Fatalf("annotation %v", a)
	}
	if a["core:freq_lower_edge"] != 169.62e6 || a["core:freq_upper_edge"] != 169.632e6 || a["core:sample_count"] != 1000.0 {
		t.Fatalf("annotation edges %v", a)
	}
}

func TestPruneOldestFirst(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	t0 := time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)
	for i := range 3 {
		if _, err := s.Save(rec(t0.Add(time.Duration(i)*time.Minute), 5000), model.Signal{ID: uint(i + 1)}, "rtl-0"); err != nil {
			t.Fatal(err)
		}
	}
	s.MaxBytes = 25000 // room for two of 10 kB samples and their metadata
	s.mu.Lock()
	s.prune()
	s.mu.Unlock()
	list := s.List()
	if len(list) != 2 || list[0].SignalID != 2 || list[1].SignalID != 3 {
		var ids []string
		for _, in := range list {
			ids = append(ids, in.Name)
		}
		t.Fatalf("kept %s, want signals 2 and 3", strings.Join(ids, ", "))
	}
}

// A recording of a whole band is of no signal: it is found by its band, not by a signal's id.
func TestSaveBand(t *testing.T) {
	s := &Store{Dir: t.TempDir(), Recorder: "test"}
	r := rec(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC), 1000)
	r.Plan = sdr.CapturePlan{TuneHz: 806e6, RateHz: 13.4e6, Samples: 1000}
	in, err := s.SaveBand(r, "LTE", 801e6, 811e6, "hackrf")
	if err != nil {
		t.Fatal(err)
	}
	if !Valid(in.Name) || !strings.HasPrefix(in.Name, "band-") || in.SignalID != 0 {
		t.Fatalf("info %+v", in)
	}
	if l := s.List(); len(l) != 1 || l[0].Name != in.Name || l[0].CenterHz != 806e6 {
		t.Fatalf("all: %+v", l)
	}
	if l := s.List(7); len(l) != 0 {
		t.Errorf("of signal 7: %+v", l)
	}
	if l := s.InBands([][2]float64{{801e6, 811e6}}); len(l) != 1 {
		t.Errorf("in its band: %+v", l)
	}
	raw, err := os.ReadFile(filepath.Join(s.Dir, in.Name+".sigmf-meta"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Annotations []map[string]any `json:"annotations"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || len(m.Annotations) != 1 {
		t.Fatalf("%v %s", err, raw)
	}
	a := m.Annotations[0]
	if _, has := a["diphy:signal_id"]; has || a["diphy:whole_band"] != true || a["core:freq_lower_edge"] != 801e6 || a["core:freq_upper_edge"] != 811e6 {
		t.Errorf("annotation %v", a)
	}
}
