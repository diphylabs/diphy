// SPDX-License-Identifier: AGPL-3.0-or-later

package spectrum

import (
	"math"
	"testing"

	"diphy/internal/core/sdr"
	"diphy/tools/observatory/detect"
)

func mkRow(lo float64, vals ...float32) *sdr.Row {
	return &sdr.Row{Lo: lo, Step: 1e3, Hi: lo + float64(len(vals))*1e3, DB: vals}
}

func TestSweepWrapAndPool(t *testing.T) {
	s := NewStore()
	var frames []detect.Frame
	s.OnFrame = func(f detect.Frame) { frames = append(frames, f) }

	flat := make([]float32, 100)
	for i := range flat {
		flat[i] = -100
	}
	withSig := append([]float32(nil), flat...)
	withSig[50] = -60
	for pass := 0; pass < 2; pass++ {
		s.Ingest(sdr.Event{Scanner: "x", Row: mkRow(1e6, flat...)})
		s.Ingest(sdr.Event{Scanner: "x", Row: mkRow(1.1e6, withSig...)})
	}
	if len(frames) != 1 {
		t.Fatalf("want 1 completed sweep after the wrap, got %d", len(frames))
	}
	f := frames[0]
	if f.Lo != 1e6 || f.Hi != 1.2e6 || f.Bins != 200 || len(f.Detections) != 1 {
		t.Fatalf("unexpected frame %+v", f)
	}
	if got := f.Detections[0].Fc; math.Abs(got-1.1505e6) > 1 {
		t.Errorf("detection fc = %v", got)
	}

	// Pool onto 4 display bins: the second half of the range holds the -60 peak,
	// and a bin beyond the data must be NaN.
	live, noise, _ := s.Pool([]float64{1e6, 1.05e6, 1.1e6, 1.2e6, 1.3e6})
	if live[0] != -100 || live[2] != -60 {
		t.Errorf("pooled live = %v", live)
	}
	if !math.IsNaN(float64(live[3])) || !math.IsNaN(float64(noise[3])) {
		t.Errorf("uncovered bin should be NaN, got live %v noise %v", live[3], noise[3])
	}

	// A narrow view inside one native bin still gets that bin's value.
	live, _, _ = s.Pool([]float64{1.1502e6, 1.1504e6, 1.1506e6})
	if live[0] != -60 || live[1] != -60 {
		t.Errorf("sub-bin pooling = %v", live)
	}
}

func TestBands(t *testing.T) {
	s := NewStore()
	flat := make([]float32, 100)
	for i := range flat {
		flat[i] = -100
	}
	sig := append([]float32(nil), flat...)
	for i := 40; i < 50; i++ {
		sig[i] = -90 // 10 bins 10 dB over the floor: excess 9 each
	}
	for pass := 0; pass < 3; pass++ {
		s.Ingest(sdr.Event{Scanner: "x", Row: mkRow(1e6, flat...)})
		s.Ingest(sdr.Event{Scanner: "x", Row: mkRow(1.1e6, sig...)})
	}
	bs := s.Bands([][2]float64{{1.12e6, 1.17e6}, {5e6, 6e6}})
	if len(bs) != 1 {
		t.Fatalf("want one band with data, got %+v", bs)
	}
	b := bs[0]
	if math.Abs(b.Excess-90) > 1 || b.Covered != 50e3 || math.Abs(b.FloorDb+100) > 0.5 || b.PeakDb != -90 {
		t.Errorf("band = %+v", b)
	}
}

// A burst taking a small part of the look is lost in the mean but found by the
// max detector; the frame reports it as a burst, with its scan-plan phase.
func TestMaxDetectorFindsBursts(t *testing.T) {
	s := NewStore()
	s.PFA = 1e-9
	var frames []detect.Frame
	s.OnFrame = func(f detect.Frame) { frames = append(frames, f) }
	for pass := 0; pass < 2; pass++ {
		for h := 0; h < 10; h++ {
			mean, peak := make([]float32, 64), make([]float32, 64)
			for i := range mean {
				mean[i], peak[i] = -100, -92 // the max of many noise frames sits ~8 dB up
			}
			if h == 4 {
				mean[20], peak[20] = -97, -60 // a short burst: 3 dB in the mean, 32 dB in the max
			}
			r := mkRow(1e6+float64(h)*64e3, mean...)
			r.Max, r.Frames, r.Tagged = peak, 100, true
			s.Ingest(sdr.Event{Scanner: "x", Phase: 1, Row: r})
		}
		s.Ingest(sdr.Event{Scanner: "x", Phase: 1, End: true})
	}
	if len(frames) != 2 {
		t.Fatalf("want 2 frames, got %d", len(frames))
	}
	f := frames[1]
	if !f.Phased || f.Phase != 1 || len(f.Detections) != 1 || !f.Detections[0].Burst {
		t.Fatalf("frame %+v", f)
	}
	if fc := f.Detections[0].Fc; math.Abs(fc-(1e6+4*64e3+20.5e3)) > 1e3 {
		t.Errorf("burst at %v", fc)
	}
}

// Revisit hops go to their own trace, one frame each, and are not offered to
// band power measurements.
func TestRevisitTrace(t *testing.T) {
	s := NewStore()
	var frames []detect.Frame
	s.OnFrame = func(f detect.Frame) { frames = append(frames, f) }
	flat := make([]float32, 64)
	for i := range flat {
		flat[i] = -100
	}
	r := mkRow(5e6, flat...)
	r.Tagged = true
	s.Ingest(sdr.Event{Scanner: "x", Phase: sdr.PhaseRevisit, Row: r})
	s.Ingest(sdr.Event{Scanner: "x", Phase: sdr.PhaseRevisit, End: true})
	if len(frames) != 1 || !frames[0].Revisit || frames[0].Phase != sdr.PhaseRevisit {
		t.Fatalf("frames %+v", frames)
	}
	if b := s.Bands([][2]float64{{5e6, 5.05e6}}); len(b) != 0 {
		t.Errorf("revisit rows measured as band power: %+v", b)
	}
}
