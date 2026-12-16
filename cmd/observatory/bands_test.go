// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"testing"

	"diphy/tools/observatory/detect"
)

// What is on the air in a band, in short: the strongest signal, and how many there are.
func TestOnAirText(t *testing.T) {
	fm := detect.LiveSignal{Fc: 98e6, Label: "FM broadcast"}
	for _, c := range []struct {
		on   []detect.LiveSignal
		want string
	}{
		{[]detect.LiveSignal{fm}, "FM broadcast on 98.0000 MHz"},
		{[]detect.LiveSignal{{Fc: 92.01e6}}, "92.0100 MHz"},
		{[]detect.LiveSignal{fm, {Fc: 92.01e6}, {Fc: 90.4418e6, Label: "FM broadcast"}}, "3 signals, 2 identified; strongest FM broadcast on 98.0000 MHz"},
		{[]detect.LiveSignal{fm, fm}, "2 signals, all identified; strongest FM broadcast on 98.0000 MHz"},
		{[]detect.LiveSignal{{Fc: 92.01e6}, {Fc: 97.3e6}}, "2 signals; strongest 92.0100 MHz"},
	} {
		if got := onAirText(c.on); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
