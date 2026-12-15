// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"diphy/tools/observatory/detect"
)

func TestDiffSignals(t *testing.T) {
	sent := map[uint]sentSig{}
	a := detect.LiveSignal{ID: 1, Fc: 100e6, Bw: 200e3, Cur: -40, Active: true, Label: "FM"}
	b := detect.LiveSignal{ID: 2, Fc: 145e6, Bw: 12e3, Cur: -60, Label: "2 m"}
	if ch, rows, gone := diffSignals(sent, []detect.LiveSignal{a, b}); len(ch) != 2 || len(rows) != 0 || len(gone) != 0 {
		t.Fatalf("first: %d changed, %d rows, %d gone", len(ch), len(rows), len(gone))
	}
	a.Cur = -40.3 // below what the UI shows
	a.Last += 5000
	b.Duty = 0.02
	if ch, rows, _ := diffSignals(sent, []detect.LiveSignal{a, b}); len(ch) != 0 || len(rows) != 0 {
		t.Errorf("resent an unchanged display: %+v %v", ch, rows)
	}
	a.Cur = -35
	if ch, rows, gone := diffSignals(sent, []detect.LiveSignal{a}); len(ch) != 0 || len(rows) != 1 || rows[0][0] != 1 || rows[0][4] != -35 || len(gone) != 1 || gone[0] != 2 {
		t.Errorf("levels: changed %+v rows %v gone %v", ch, rows, gone)
	}
	a.Label = "FM broadcast"
	if ch, rows, _ := diffSignals(sent, []detect.LiveSignal{a}); len(ch) != 1 || len(rows) != 0 {
		t.Errorf("relabelled: changed %+v rows %v", ch, rows)
	}
}

func TestEncodeFrame(t *testing.T) {
	nan := float32(math.NaN())
	buf := &bytes.Buffer{}
	encodeFrame(buf, "spiral", 7, []float32{-60.2, -20, nan}, []float32{-70.6, nan, -71}, []float32{0, 0.5, nan})
	b := buf.Bytes()
	if b[0] != 2 || b[1] != 6 || string(b[2:8]) != "spiral" {
		t.Fatalf("header % x", b[:8])
	}
	ver, n := binary.LittleEndian.Uint32(b[8:]), binary.LittleEndian.Uint32(b[12:])
	base := math.Float32frombits(binary.LittleEndian.Uint32(b[16:]))
	q := b[20:]
	if ver != 7 || n != 3 || base != -71 || len(q) != 9 {
		t.Fatalf("ver %d n %d base %v len %d", ver, n, base, len(q))
	}
	if got := base + float32(q[0])/2; math.Abs(float64(got+60.2)) > 0.25 {
		t.Errorf("live[0] = %v", got)
	}
	if q[2] != 255 || q[4] != 255 || q[8] != 255 || q[7] != 127 {
		t.Errorf("values % x", q)
	}
}

func TestViewEdges(t *testing.T) {
	// Two parts of a log axis, 100 kHz to 1 GHz: 2 + 3 bins, meeting at u = 0.5 (10 MHz).
	e := viewEdges(100e3, 1e9, true, []viewPart{{0, 0.5, 2}, {0.5, 1, 3}})
	if len(e) != 6 || math.Abs(e[0]-100e3) > 1e-3 || math.Abs(e[2]-10e6) > 1e-3 || math.Abs(e[5]-1e9) > 1 {
		t.Fatalf("log edges %v", e)
	}
	if e := viewEdges(0, 100, false, []viewPart{{0, 1, 4}}); len(e) != 5 || e[1] != 25 || e[4] != 100 {
		t.Fatalf("linear edges %v", e)
	}
	for name, bad := range map[string][]viewPart{
		"gap":       {{0, 0.4, 2}, {0.5, 1, 2}},
		"no bins":   {{0, 1, 0}},
		"fraction":  {{0, 1, 2.5}},
		"past one":  {{0, 1.5, 2}},
		"too many":  {{0, 1, maxViewBins + 1}},
		"backwards": {{0.6, 0.2, 2}},
	} {
		if viewEdges(1e6, 2e6, true, bad) != nil {
			t.Errorf("%s accepted", name)
		}
	}
	if viewEdges(0, 1e6, true, []viewPart{{0, 1, 2}}) != nil {
		t.Error("log axis from 0 accepted")
	}
}
