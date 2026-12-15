// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"math"
	"testing"

	"diphy/tools/science/measure"
)

func TestOnGrid(t *testing.T) {
	// A spectrum with a line at the rest frequency, seen with a +10 km/s correction
	// to the LSR: on the grid it sits at +10 km/s.
	rest, df := measure.HIRest, 4000.0
	n := 501
	sp := measure.Spectrum{Rest: rest, F0: rest - 250*df, DF: df, Ratio: make([]float64, n), Coords: &measure.Coords{VLSRCorr: 10}}
	sp.Ratio[250] = 1
	g := OnGrid(sp)
	best, at := -1.0, 0.0
	for k, x := range g {
		if !math.IsNaN(x) && x > best {
			best, at = x, vLo+float64(k)*vStep
		}
	}
	if math.Abs(at-10) > vStep {
		t.Errorf("line at %v km/s, want 10", at)
	}
	// ±1 MHz holds ±211 km/s: the grid's ends are outside it.
	if !math.IsNaN(g[0]) || !math.IsNaN(g[vN-1]) {
		t.Errorf("ends %v %v, want NaN", g[0], g[vN-1])
	}
}
