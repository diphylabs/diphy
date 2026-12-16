// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"testing"
	"time"
)

// Readings of one station wobble across neighbouring slices of the band and stay one
// frequency; stations a channel apart stay apart.
func TestBandFreqs(t *testing.T) {
	const lo, step = 87.6e6, 4.9e3
	t0 := time.Date(2026, 12, 16, 19, 0, 0, 0, time.UTC)
	fine := map[int]*bandHistCell{}
	read := func(f, bw float64, minutes int64, at time.Time, label string) {
		fb := int((f - lo) / step)
		c := fine[fb]
		if c == nil {
			c = &bandHistCell{Fb: fb, First: at, Last: at}
			fine[fb] = c
		}
		c.N++
		c.Fsum += f
		c.Minutes += minutes
		if bw > 0 {
			c.Bw = &bw
		}
		if label != "" {
			c.Label = &label
		}
		c.Last = at
	}
	// 90.4 MHz, wide FM, wobbling by ±6 kHz, named later on.
	read(90.394e6, 180e3, 10, t0, "")
	read(90.400e6, 180e3, 20, t0.Add(time.Hour), "")
	read(90.406e6, 180e3, 10, t0.Add(2*time.Hour), "FM broadcast")
	// 90.5 MHz, a channel up.
	read(90.500e6, 180e3, 5, t0, "")
	// Two narrow signals of unknown width, 3 kHz apart: one; then one 30 kHz on.
	read(92.000e6, 0, 1, t0, "")
	read(92.003e6, 0, 1, t0, "")
	read(92.030e6, 0, 1, t0, "")

	got := bandFreqs(fine, step)
	want := []struct {
		f       float64
		minutes int64
		label   string
	}{{90.4e6, 40, "FM broadcast"}, {90.5e6, 5, ""}, {92.0015e6, 2, ""}, {92.03e6, 1, ""}}
	if len(got) != len(want) {
		t.Fatalf("got %d frequencies, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.FreqHz != w.f || g.Minutes != w.minutes || g.Label != w.label {
			t.Errorf("frequency %d: got %.0f Hz, %d min, %q; want %.0f Hz, %d min, %q", i, g.FreqHz, g.Minutes, g.Label, w.f, w.minutes, w.label)
		}
	}
	if got[0].BwHz != 180e3 || !got[0].Last.Equal(t0.Add(2*time.Hour)) {
		t.Errorf("90.4 MHz: width %.0f, last %v", got[0].BwHz, got[0].Last)
	}
}
