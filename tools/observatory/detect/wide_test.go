// SPDX-License-Identifier: AGPL-3.0-or-later

package detect

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// faded is a 10 MHz LTE carrier at 806 MHz as a HackRF heard it: MHz and dB, between
// which the level goes in a straight line. Its weakest part is 4 dB over the noise.
var faded = [][2]float64{{791, -42.5}, {801.2, -42.5}, {801.35, -28}, {802.6, -28.5}, {802.8, -34}, {803.5, -35.5}, {804.6, -32},
	{805.7, -33.5}, {806, -30.5}, {807.5, -32.5}, {808.6, -38.5}, {809.5, -37}, {810.4, -35.5}, {810.6, -32}, {810.75, -32},
	{810.85, -42.5}, {813, -42.5}, {814.5, -40.5}, {816.5, -41}, {818, -42.5}, {821, -42.5}}

// curve samples a level curve in bins of step, averaged over k FFT frames of noise.
func curve(pts [][2]float64, step float64, k int, rnd *rand.Rand) *Sweep {
	s := &Sweep{}
	for f, i := pts[0][0]*1e6, 0; f < pts[len(pts)-1][0]*1e6; f += step {
		for (f+step/2)/1e6 > pts[i+1][0] && i < len(pts)-2 {
			i++
		}
		a, b := pts[i], pts[i+1]
		db := a[1] + (b[1]-a[1])*((f+step/2)/1e6-a[0])/(b[0]-a[0])
		g := 0.0
		for j := 0; j < k; j++ {
			g += rnd.ExpFloat64() / float64(k)
		}
		s.Lo, s.W, s.P = append(s.Lo, f), append(s.W, step), append(s.P, float32(db+10*math.Log10(g)))
	}
	return s
}

func find(s *Sweep, k int) (pieces, joined []Detection) {
	fl := Floor(s.P)
	pieces = Find(s, fl, 12)
	return pieces, Join(s, fl, pieces, 12, k)
}

func TestJoinFadedCarrier(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for _, step := range []float64{78125, 39062.5, 19531.25} {
		broken, whole := 0, 0
		for i := 0; i < 100; i++ {
			pieces, d := find(curve(faded, step, 64, rnd), 64)
			if len(pieces) > 1 {
				broken++
			}
			if len(d) == 1 && d[0].Wide && math.Abs(d[0].Fc-806.05e6) < 0.2e6 && math.Abs(d[0].Bw-9.55e6) < 0.4e6 && d[0].Bw3 > 0.6*d[0].Bw {
				whole++
			}
		}
		if broken < 90 || whole < 95 {
			t.Errorf("%.0f Hz bins: in pieces %d times before, whole %d times of 100 after", step, broken, whole)
		}
	}
}

func TestJoinLeavesOthersAlone(t *testing.T) {
	for name, c := range map[string]struct {
		pts  [][2]float64
		want []float64 // widths, MHz; nil for "as found, none of them wide"
	}{
		// Two operators side by side, 10 MHz each: two carriers, not one of 19 MHz.
		"two carriers": {[][2]float64{{780, -90}, {791.45, -90}, {791.5, -60}, {800.5, -62}, {800.55, -88}, {801.45, -88}, {801.5, -65}, {810.5, -62}, {810.55, -90}, {825, -90}}, []float64{9, 9}},
		// The same, so strong that the gap between them does not reach the noise.
		"strong": {[][2]float64{{780, -90}, {791.45, -90}, {791.5, -40}, {800.5, -42}, {800.55, -70}, {801.45, -70}, {801.5, -45}, {810.5, -42}, {810.55, -90}, {825, -90}}, []float64{9, 9}},
		// Narrow signals with quiet between them.
		"narrow": {[][2]float64{{780, -90}, {799.8, -90}, {799.9, -70}, {800.1, -70}, {800.2, -90}, {802, -90}, {802.1, -70}, {802.3, -70}, {802.4, -90}, {825, -90}}, nil},
		// FM stations with skirts that meet: no wide carriers are there.
		"FM": {[][2]float64{{80, -90}, {94.8, -90}, {95, -50}, {95.3, -80}, {95.6, -48}, {95.9, -80}, {96.2, -52}, {96.5, -80}, {96.8, -50}, {97, -90}, {110, -90}}, nil},
	} {
		pieces, d := find(curve(c.pts, 78125, 64, rand.New(rand.NewSource(2))), 64)
		if c.want == nil {
			if len(d) != len(pieces) || len(d) < 2 {
				t.Errorf("%s: %d signals, %d as found", name, len(d), len(pieces))
			}
			for _, x := range d {
				if x.Wide {
					t.Errorf("%s: %+v", name, x)
				}
			}
			continue
		}
		if len(d) != len(c.want) {
			t.Errorf("%s: %+v", name, d)
			continue
		}
		for i, w := range c.want {
			if !d[i].Wide || math.Abs(d[i].Bw/1e6-w) > 0.3 {
				t.Errorf("%s: %+v, want %g MHz", name, d[i], w)
			}
		}
	}
}

// One signal for the carrier, whichever pieces of it a sweep shows; once it is off the
// air, a narrow signal in its place is one of its own.
func TestTrackerWideCarrier(t *testing.T) {
	tr := testTracker()
	tr.SetLocks([][2]float64{{791e6, 821e6}})
	at := time.Now()
	frame := func(d ...Detection) {
		at = at.Add(5 * time.Second)
		tr.HandleFrame(Frame{Scanner: "x", Start: at, End: at, Lo: 791e6, Hi: 821e6, Step: 78e3, Detections: d})
	}
	whole := Detection{Fc: 806e6, Bw: 9.5e6, Bw3: 9e6, Bw20: 9.5e6, Step: 78e3, PeakDbm: -25, FloorDbm: -42, SNR: 17, Lo: 801.25e6, Hi: 810.75e6, Wide: true}
	piece := func(fc float64) Detection { return det(fc, 17) }
	frame(piece(802e6), piece(805.9e6))
	frame(whole)
	frame(whole, piece(815e6))
	frame(piece(802e6), piece(805.9e6), piece(807e6))
	frame(piece(802e6), piece(805.9e6), piece(807e6))
	frame(whole)
	if len(tr.tracks) != 1 {
		t.Fatalf("%d signals", len(tr.tracks))
	}
	if m := tr.tracks[0].m; m.Label != "LTE downlink" || !m.Active || math.Abs(m.BandwidthHz-9.5e6) > 1 || m.CenterHz != 806e6 {
		t.Fatalf("%+v", m)
	}
	for i := 0; i < 8; i++ {
		frame()
	}
	frame(piece(805.9e6))
	frame(piece(805.9e6))
	if len(tr.tracks) != 2 || tr.tracks[1].m.Active || tr.tracks[1].m.BandwidthHz != 9.5e6 || !tr.tracks[0].m.Active {
		t.Fatalf("after it went off: %d signals", len(tr.tracks))
	}
}
