// SPDX-License-Identifier: AGPL-3.0-or-later

package owrx

import (
	"math"
	"testing"
)

// Every preset starts on a channel of its band, so stepping away and back returns to it.
func TestPresetsStartOnAChannel(t *testing.T) {
	for _, b := range Bands {
		s, ok := SpacingAt(b.Start)
		if !ok {
			t.Errorf("%s: no spacing at %.0f", b.ID, b.Start)
			continue
		}
		n := (b.Start - s.Base) / s.Step
		if off := math.Abs(n-math.Round(n)) * s.Step; off > 1 {
			t.Errorf("%s: %.0f is %.0f Hz off the channels of %s", b.ID, b.Start, off, s.Name)
		}
	}
}

func TestSpacings(t *testing.T) {
	for _, s := range Spacings {
		if s.Hi <= s.Lo || s.Step <= 0 || s.Name == "" {
			t.Errorf("%+v", s)
		}
	}
	// Channels people know: PMR446 channel 8, CB channel 19, an 8.33 kHz airband one, and ISM inside 70 cm.
	for _, c := range []struct {
		hz   float64
		name string
	}{{446.09375e6, "PMR446"}, {27.185e6, "CB 27 MHz"}, {121.508333e6, "Airband"}, {433.92e6, "ISM 433 MHz"}, {439.9875e6, "70 cm amateur"}} {
		s, ok := SpacingAt(c.hz)
		n := (c.hz - s.Base) / s.Step
		if !ok || s.Name != c.name || math.Abs(n-math.Round(n))*s.Step > 1 {
			t.Errorf("%.0f: %+v", c.hz, s)
		}
	}
	if _, ok := SpacingAt(300e6); ok {
		t.Error("300 MHz has no known channels")
	}
	if got := stepAt(300e6, "nfm"); got != 12500 {
		t.Errorf("stepAt falls back to the mode's step, got %d", got)
	}
}
