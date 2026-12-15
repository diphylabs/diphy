// SPDX-License-Identifier: AGPL-3.0-or-later

package detect

import (
	"math"
	"strings"
	"testing"
	"time"

	"diphy/internal/core/config"
	"diphy/tools/observatory/model"
)

func testTracker() *Tracker {
	cfg := config.Config{ConfirmHits: 2, ConfirmWindow: 10 * time.Minute, InactiveAfter: 3, InactiveMin: 15 * time.Second, MinSNRDb: 15,
		ObservationInterval: time.Minute, TrackRetain: time.Hour, LiveWindow: time.Hour, SweepLogInterval: time.Minute}
	tr := NewTracker(nil, cfg)
	tr.SetLocks([][2]float64{{100e6, 200e6}})
	return tr
}

func det(fc, snr float64) Detection {
	return Detection{Fc: fc, Bw: 100e3, Bw3: 100e3, Bw20: 100e3, Step: 100e3, PeakDbm: -70 + snr, FloorDbm: -70, SNR: snr}
}

// A bursty signal seen by a fast sweeper (4 sweeps/s), present every other second,
// must not flood observations or flap between active and idle.
func TestTrackerObservationRate(t *testing.T) {
	tr := testTracker()
	t0 := time.Unix(1_700_000_000, 0)
	activeChanges, wasActive := 0, false
	for i := 0; i < 4*120; i++ { // two minutes
		now := t0.Add(time.Duration(i) * 250 * time.Millisecond)
		f := Frame{Scanner: "x", Start: now, End: now, Lo: 100e6, Hi: 200e6, Step: 100e3}
		if (i/4)%2 == 0 {
			f.Detections = []Detection{det(150e6, 25)}
		}
		tr.HandleFrame(f)
		for _, k := range tr.tracks {
			k.m.ID = 1 // pretend it was stored
			if k.m.Active != wasActive {
				activeChanges++
				wasActive = k.m.Active
			}
		}
	}
	if len(tr.tracks) != 1 {
		t.Fatalf("want 1 signal, got %d", len(tr.tracks))
	}
	if n := len(tr.obs); n > 4 {
		t.Errorf("%d observations in 2 minutes, want at most ~2-3 (one per minute)", n)
	}
	if activeChanges > 1 {
		t.Errorf("signal flapped active/idle %d times", activeChanges)
	}
}

// Detections that never reach the minimum SNR are not stored.
func TestTrackerMinSNR(t *testing.T) {
	tr := testTracker()
	t0 := time.Unix(1_700_000_000, 0)
	for i := 0; i < 40; i++ {
		now := t0.Add(time.Duration(i) * 250 * time.Millisecond)
		tr.HandleFrame(Frame{Scanner: "x", Start: now, End: now, Lo: 100e6, Hi: 200e6, Step: 100e3,
			Detections: []Detection{det(120e6, 12), det(160e6, 30)}})
	}
	if len(tr.tracks) != 1 || tr.tracks[0].m.CenterHz != 160e6 {
		t.Fatalf("want only the strong signal stored, got %d tracks", len(tr.tracks))
	}
}

// A burst caught by one sweep in twenty is stored once it is caught again within
// the confirmation window; one caught only once, or too far apart, is not.
func TestTrackerConfirmWindow(t *testing.T) {
	tr := testTracker()
	t0 := time.Unix(1_700_000_000, 0)
	for i := 0; i < 200; i++ { // 6 s sweeps, 20 minutes
		now := t0.Add(time.Duration(i) * 6 * time.Second)
		f := Frame{Scanner: "x", Start: now, End: now, Lo: 100e6, Hi: 200e6, Step: 100e3}
		if i%20 == 7 { // every 2 minutes
			f.Detections = append(f.Detections, det(169.6e6, 18))
		}
		if i == 3 || i == 150 { // 14.7 minutes apart
			f.Detections = append(f.Detections, det(120e6, 30))
		}
		if i == 10 {
			f.Detections = append(f.Detections, det(140e6, 30))
		}
		tr.HandleFrame(f)
	}
	if len(tr.tracks) != 1 || tr.tracks[0].m.CenterHz != 169.6e6 {
		t.Fatalf("want only the burst at 169.6 MHz stored, got %d tracks", len(tr.tracks))
	}
}

// Only what is detected inside a locked band is tracked.
func TestTrackerOnlyInLocks(t *testing.T) {
	tr := testTracker()
	tr.SetLocks([][2]float64{{150e6, 155e6}})
	t0 := time.Unix(1_700_000_000, 0)
	for i := 0; i < 40; i++ {
		now := t0.Add(time.Duration(i) * 250 * time.Millisecond)
		tr.HandleFrame(Frame{Scanner: "x", Start: now, End: now, Lo: 100e6, Hi: 200e6, Step: 100e3,
			Detections: []Detection{det(120e6, 30), det(152e6, 30)}})
	}
	if len(tr.tracks) != 1 || tr.tracks[0].m.CenterHz != 152e6 {
		t.Fatalf("want only the signal in the lock tracked, got %d tracks", len(tr.tracks))
	}
	tr.SetLocks(nil)
	for i := 40; i < 80; i++ {
		now := t0.Add(time.Duration(i) * 250 * time.Millisecond)
		tr.HandleFrame(Frame{Scanner: "x", Start: now, End: now, Lo: 100e6, Hi: 200e6, Step: 100e3,
			Detections: []Detection{det(120e6, 30)}})
	}
	if len(tr.tracks) != 1 {
		t.Fatalf("with no locks nothing new is tracked, got %d tracks", len(tr.tracks))
	}
}

// A band in the Logbook and a channel saved from the Receiver are followed without a
// lock, and so is a signal in the Logbook, wherever it is.
func TestTrackerFollowsTheLogbook(t *testing.T) {
	tr := testTracker()
	tr.SetLocks(nil)
	tr.SetBands([][2]float64{{120e6, 125e6}})
	tr.SetChannels([][2]float64{{97.925e6, 98.075e6}})
	t0 := time.Unix(1_700_000_000, 0)
	frame := func(i int, ds ...Detection) {
		now := t0.Add(time.Duration(i) * 250 * time.Millisecond)
		tr.HandleFrame(Frame{Scanner: "x", Start: now, End: now, Lo: 80e6, Hi: 200e6, Step: 100e3, Detections: ds})
	}
	for i := 0; i < 40; i++ {
		frame(i, det(98e6, 30), det(122e6, 30), det(160e6, 30))
	}
	if len(tr.tracks) != 2 || tr.tracks[0].m.CenterHz != 98e6 || tr.tracks[1].m.CenterHz != 122e6 {
		t.Fatalf("want the signals in the channel and the band tracked, got %d tracks", len(tr.tracks))
	}
	tr.tracks[0].m.ID, tr.tracks[0].m.Logged = 1, true
	tr.SetBands(nil)
	tr.SetChannels(nil)
	before := tr.tracks[0].m.Hits
	for i := 40; i < 80; i++ {
		frame(i, det(98e6, 30))
	}
	if tr.tracks[0].m.Hits == before {
		t.Fatal("a signal in the Logbook is followed outside what is followed")
	}
}

func TestFit(t *testing.T) {
	m := model.Signal{Label: strings.Repeat("é", 200), Shape: "unresolved-and-more", SNRDb: math.NaN(), CarrierDb: math.Inf(1)}
	fit(&m)
	if n := len([]rune(m.Label)); n != 128 || len(m.Shape) != 16 || m.SNRDb != 0 || m.CarrierDb != 0 {
		t.Errorf("fit: label %d runes, shape %q, snr %v, carrier %v", n, m.Shape, m.SNRDb, m.CarrierDb)
	}
}

// A scan-plan candidate seen only on one hop grid is held back (DC residue and
// images follow the grid); a hit from the other grid or a revisit confirms it,
// and one confirming look is requested.
func TestTrackerPhaseDiversity(t *testing.T) {
	tr := testTracker()
	var asked []float64
	tr.Revisit = func(_ string, fc float64) { asked = append(asked, fc) }
	t0 := time.Unix(1_700_000_000, 0)
	frame := func(i, phase int, revisit bool, d ...Detection) {
		now := t0.Add(time.Duration(i) * 6 * time.Second)
		tr.HandleFrame(Frame{Scanner: "x", Start: now, End: now, Lo: 100e6, Hi: 200e6, Step: 100e3,
			Phased: true, Phase: phase, Revisit: revisit, Detections: d})
	}
	for i := 0; i < 10; i += 2 { // the artefact sits on grid 0 only
		frame(i, 0, false, det(150e6, 30))
		frame(i+1, 1, false)
	}
	if len(tr.tracks) != 0 {
		t.Fatalf("artefact on one grid stored")
	}
	if len(asked) != 1 || asked[0] != 150e6 {
		t.Fatalf("want one revisit of 150 MHz, got %v", asked)
	}
	frame(20, 0, false, det(170e6, 30))
	frame(21, 2, true, det(170e6, 28)) // the revisit sees it too
	if len(tr.tracks) != 1 || tr.tracks[0].m.CenterHz != 170e6 {
		t.Fatalf("want the confirmed signal stored, got %d tracks", len(tr.tracks))
	}
}

// A frame only counts misses where it had data: a signal in a band another
// layer owns is not aged by the survey passing over it.
func TestTrackerCoveredRanges(t *testing.T) {
	tr := testTracker()
	t0 := time.Unix(1_700_000_000, 0)
	for i := 0; i < 3; i++ {
		now := t0.Add(time.Duration(i) * time.Second)
		tr.HandleFrame(Frame{Scanner: "x", Start: now, End: now, Lo: 150e6, Hi: 151e6, Step: 5e3,
			Detections: []Detection{det(150.5e6, 30)}})
	}
	if len(tr.tracks) != 1 {
		t.Fatalf("want 1 track, got %d", len(tr.tracks))
	}
	before := tr.tracks[0].m.Sweeps
	for i := 0; i < 20; i++ {
		now := t0.Add(time.Duration(10+i) * 10 * time.Second)
		tr.HandleFrame(Frame{Scanner: "x", Start: now, End: now, Lo: 100e6, Hi: 200e6, Step: 100e3,
			Covered: [][2]float64{{100e6, 149e6}, {152e6, 200e6}}})
	}
	if s := tr.tracks[0].m; !s.Active || s.Sweeps != before {
		t.Errorf("signal outside the covered ranges was aged: active %v, sweeps %d", s.Active, s.Sweeps)
	}
}
