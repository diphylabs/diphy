// SPDX-License-Identifier: AGPL-3.0-or-later

package ident

import (
	"testing"

	"diphy/internal/core/iq"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		in   Input
		want string
	}{
		// RTL-SDR on the loop, 1 kHz bins: carrier with sidebands on the 9 kHz raster.
		{"MW AM", Input{Fc: 909e3, Bw: 9e3, Bw3: 1e3, Bw20: 7e3, Step: 1e3, CarrierDb: 12, Duty: 1, Sweeps: 50}, "MW AM broadcast"},
		// A 10 kHz flat-topped block in the 41 m band is DRM, not AM.
		{"DRM", Input{Fc: 7.325e6, Bw: 10e3, Bw3: 9e3, Bw20: 10e3, Step: 1e3, CarrierDb: 1, Duty: 1, Sweeps: 50}, "DRM broadcast"},
		{"NAVTEX", Input{Fc: 518.1e3, Bw: 1e3, Bw3: 1e3, Bw20: 1e3, Step: 1e3, Duty: 0.5, Sweeps: 50}, "NAVTEX"},
		{"FT8", Input{Fc: 14.0755e6, Bw: 2e3, Bw3: 1e3, Bw20: 2e3, Step: 1e3, Duty: 0.8, Sweeps: 50}, "FT8"},
		// HackRF, 98 kHz bins.
		{"FM", Input{Fc: 95.7e6, Bw: 294e3, Bw3: 98e3, Bw20: 196e3, Step: 98e3, CarrierDb: 4, Duty: 1, Sweeps: 50}, "FM broadcast"},
		{"DAB", Input{Fc: 225.648e6, Bw: 1.57e6, Bw3: 1.47e6, Bw20: 1.57e6, Step: 98e3, Duty: 1, Sweeps: 50}, "DAB+"},
		{"DVB-T", Input{Fc: 626e6, Bw: 7.84e6, Bw3: 7.6e6, Bw20: 7.8e6, Step: 98e3, Duty: 1, Sweeps: 50}, "DVB-T / T2"},
		{"ADS-B", Input{Fc: 1090e6, Bw: 196e3, Bw3: 98e3, Bw20: 196e3, Step: 98e3, Duty: 0.4, Sweeps: 50}, "ADS-B / Mode S"},
		// IQ evidence decides between profiles sharing a band.
		{"DMR (iq)", Input{Fc: 446.5e6, Bw: 98e3, Bw3: 98e3, Bw20: 98e3, Step: 98e3, Duty: 0.5, Sweeps: 50,
			IQ: &iq.Features{Mod: "4FSK", SymRate: 4800, FSKLevels: 4, FSKShiftHz: 3800}}, "Digital PMR (DMR / P25 / NXDN)"},
		{"HFDL (iq)", Input{Fc: 8.942e6, Bw: 3e3, Bw3: 2e3, Bw20: 3e3, Step: 1e3, Duty: 0.3, Sweeps: 50,
			IQ: &iq.Features{Mod: "8PSK", SymRate: 1800}}, "HFDL"},
		// A measured chirp in SRD868 is LoRa; one sideband of speech on 40 m is SSB.
		{"LoRa (iq)", Input{Fc: 868.1e6, Bw: 196e3, Bw3: 98e3, Bw20: 196e3, Step: 98e3, Duty: 0.2, Sweeps: 50,
			IQ: &iq.Features{Mod: "Chirp", ChirpHzPerSec: 125e3 / 4.096e-3, LoRaSF: 9}}, "LoRa / SRD868"},
		{"SSB (iq)", Input{Fc: 7.150e6, Bw: 3e3, Bw3: 2e3, Bw20: 3e3, Step: 1e3, Duty: 0.5, Sweeps: 50,
			IQ: &iq.Features{Mod: "SSB", Sideband: "LSB"}}, "Amateur SSB"},
	}
	for _, c := range cases {
		r := Classify(c.in)
		if r.Label != c.want {
			t.Errorf("%s: got %q (score %.0f, %s), candidates %+v", c.name, r.Label, r.Score, r.Source, r.Candidates)
		}
	}
	// Nowhere in the plan.
	if r := Classify(Input{Fc: 1.31e9, Bw: 300e3, Bw3: 200e3, Bw20: 300e3, Step: 98e3}); r.Service != "unknown" || r.Source != "band" {
		t.Errorf("unallocated: got %+v", r)
	}
}
