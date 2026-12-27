// SPDX-License-Identifier: AGPL-3.0-or-later

package sdr

import (
	"math"
	"testing"

	"diphy/internal/core/config"
)

// A band is recorded whole: all of it inside what the radio's filter passes, away from
// the DC spike when there is room, at a rate the radio has.
func TestPlanBand(t *testing.T) {
	hackrf, rtl := config.Scanner{Name: "h", Driver: "hackrf"}, config.Scanner{Name: "r", Driver: "rtlsdr"}
	soapy := config.Scanner{Name: "s", Driver: "soapy", Kind: "hackrf"}
	for _, c := range []struct {
		s      config.Scanner
		lo, hi float64
		rate   float64 // 0: too wide
	}{
		{hackrf, 801e6, 811e6, 13.4e6}, // a 10 MHz LTE carrier
		{soapy, 801e6, 811e6, 13.4e6},
		{hackrf, 800e6, 814e6, 18.7e6},
		{hackrf, 791e6, 821e6, 0},
		{hackrf, 433.05e6, 434.79e6, 2.4e6},
		{hackrf, 169.4e6, 169.8e6, 2.4e6},
		{rtl, 433.05e6, 434.79e6, 2.175e6},
		{rtl, 100e6, 102e6, 2.4e6},
		{rtl, 801e6, 811e6, 0},
		{rtl, 169.4e6, 169.8125e6, 1.024e6},
		{rtl, 145.8e6, 145.82e6, 240e3},
		{rtl, 145e6, 145.15e6, 240e3},
		{rtl, 145e6, 145e6, 0},
	} {
		p, err := PlanBand(c.s, c.lo, c.hi)
		if c.rate == 0 {
			if err == nil {
				t.Errorf("%s %v–%v: %+v, want an error", c.s.Name, c.lo, c.hi, p)
			}
			continue
		}
		if err != nil || math.Abs(p.RateHz-c.rate) > 1 {
			t.Errorf("%s %v–%v: %+v %v, want %v S/s", c.s.Name, c.lo, c.hi, p, err, c.rate)
			continue
		}
		if fc := p.TuneHz + p.OffsetHz; math.Abs(fc-(c.lo+c.hi)/2) > 1 {
			t.Errorf("%s %v–%v: centred on %v", c.s.Name, c.lo, c.hi, fc)
		}
		pass := 0.84 * p.RateHz // an RTL-SDR's sides; a HackRF's filter is 3/4 of the rate
		if c.s.Hardware() == "hackrf" {
			pass = 0.75 * p.RateHz
		}
		if c.lo < p.TuneHz-pass/2 || c.hi > p.TuneHz+pass/2 {
			t.Errorf("%s %v–%v: not all of it inside %+v", c.s.Name, c.lo, c.hi, p)
		}
		if p.OffsetHz != 0 && c.lo < p.TuneHz && c.hi > p.TuneHz {
			t.Errorf("%s %v–%v: tuned aside, yet the DC spike is in it: %+v", c.s.Name, c.lo, c.hi, p)
		}
		if p.Samples <= 0 || p.Samples > maxCaptureSamples {
			t.Errorf("%s %v–%v: %d samples", c.s.Name, c.lo, c.hi, p.Samples)
		}
	}
}
