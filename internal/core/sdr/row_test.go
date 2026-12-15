// SPDX-License-Identifier: AGPL-3.0-or-later

package sdr

import (
	"math"
	"testing"
)

func TestParsePlanLine(t *testing.T) {
	r, end, err := ParsePlanLine("@2/1/24, 2026-10-20, 12:00:00.5, 1000, 4000, 1000, 196608, -90, -80, -70, |, -85, -60, -65")
	if err != nil || end {
		t.Fatal(err, end)
	}
	if !r.Tagged || r.Layer != 2 || r.Phase != 1 || r.Frames != 24 || len(r.DB) != 3 || len(r.Max) != 3 || r.Max[1] != -60 {
		t.Fatalf("bad row %+v", r)
	}
	r.MaskOut([][2]float64{{2000, 3000}})
	if !math.IsNaN(float64(r.DB[1])) || !math.IsNaN(float64(r.Max[1])) || math.IsNaN(float64(r.DB[0])) {
		t.Errorf("mask: %v %v", r.DB, r.Max)
	}
	if !r.Clip(2500, 4000) || len(r.Max) != len(r.DB) || r.Lo != 2000 {
		t.Errorf("clip: lo %v db %v max %v", r.Lo, r.DB, r.Max)
	}

	r, end, err = ParsePlanLine("@3/2/24, end")
	if err != nil || !end || r.Layer != 3 || r.Phase != PhaseRevisit {
		t.Fatalf("end marker: %+v %v %v", r, end, err)
	}
	// Plain rtl_power / hackrf_sweep lines still parse.
	if r, err := ParseLine("2026-10-20, 12:00:00, 1000, 3000, 1000, 10, -90, -91"); err != nil || r.Tagged || len(r.DB) != 2 || r.Max != nil {
		t.Fatalf("plain line: %+v %v", r, err)
	}
}
