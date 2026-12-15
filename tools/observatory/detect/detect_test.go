// SPDX-License-Identifier: AGPL-3.0-or-later

package detect

import (
	"math"
	"math/rand"
	"testing"
)

// sweep builds a flat -100 dB floor with rectangular emitters of the given level.
func sweep(n int, step float64, emit map[[2]int]float32) *Sweep {
	s := &Sweep{Lo: make([]float64, n), W: make([]float64, n), P: make([]float32, n)}
	for i := range s.P {
		s.Lo[i] = 100e6 + float64(i)*step
		s.W[i] = step
		s.P[i] = -100 + float32(i%3)*0.5
	}
	for r, v := range emit {
		for i := r[0]; i <= r[1]; i++ {
			s.P[i] = v
		}
	}
	return s
}

func TestFindSeparatesAdjacentEmitters(t *testing.T) {
	// Two strong channels joined by a skirt 30 dB down, and one weak narrow carrier.
	s := sweep(2000, 25e3, map[[2]int]float32{{500, 507}: -40, {508, 509}: -70, {510, 517}: -42, {1500, 1500}: -85})
	d := Find(s, Floor(s.P), 10)
	if len(d) != 3 {
		t.Fatalf("want 3 detections, got %d: %+v", len(d), d)
	}
	if got := d[0].Bw; got != 8*25e3 {
		t.Errorf("first emitter bandwidth = %v, want 200 kHz", got)
	}
	if math.Abs(d[2].Fc-(100e6+1500.5*25e3)) > 1 {
		t.Errorf("weak carrier fc = %v", d[2].Fc)
	}
	if d[2].SNR < 13 || d[2].SNR > 16 {
		t.Errorf("weak carrier SNR = %v, want ~15", d[2].SNR)
	}
}

func TestFloorToleratesWideEmitter(t *testing.T) {
	// An 8 MHz-wide OFDM block (320 bins) must not lift the floor under itself.
	s := sweep(4000, 25e3, map[[2]int]float32{{1800, 2119}: -60})
	f := Floor(s.P)
	if f[1960] > -95 {
		t.Fatalf("floor under wide emitter = %v, want near -100", f[1960])
	}
	d := Find(s, f, 10)
	if len(d) != 1 || d[0].Bw != 320*25e3 {
		t.Fatalf("want one 8 MHz detection, got %+v", d)
	}
}

// HackRF-like sweep: every 5 MHz row carries the same ripple (+-8 dB, edge droop).
// Without flattening the ripple peaks read as emitters; with it only the real one remains.
func TestFlattenRemovesRowPattern(t *testing.T) {
	const rows, per = 40, 51
	rnd := rand.New(rand.NewSource(3))
	pattern := make([]float32, per)
	for i := range pattern {
		pattern[i] = float32(8 * math.Sin(float64(i)*0.9))
		if i < 3 || i > per-4 {
			pattern[i] -= 6
		}
	}
	s := &Sweep{}
	var raw [][]float32
	for r := 0; r < rows; r++ {
		row := make([]float32, per)
		for i := range row {
			row[i] = -80 + pattern[i] + float32(rnd.NormFloat64())
			s.Lo = append(s.Lo, 24e6+float64(r*per+i)*98e3)
			s.W = append(s.W, 98e3)
		}
		raw = append(raw, row)
	}
	raw[17][20] += 30 // the real emitter
	shape := Flatten(raw)
	for _, row := range raw {
		for i, v := range row {
			s.P = append(s.P, v-shape[i])
		}
	}
	d := Find(s, Floor(s.P), 12)
	if len(d) != 1 || math.Abs(d[0].Fc-(24e6+float64(17*per+20)*98e3+49e3)) > 1e3 {
		t.Fatalf("want only the real emitter, got %d detections", len(d))
	}

	// Without flattening the pattern produces many false emitters.
	s.P = s.P[:0]
	for _, row := range raw {
		s.P = append(s.P, row...)
	}
	if n := len(Find(s, Floor(s.P), 12)); n < 10 {
		t.Logf("note: unflattened sweep gave only %d detections", n)
	}
}
