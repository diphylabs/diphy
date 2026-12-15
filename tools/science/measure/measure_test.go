// SPDX-License-Identifier: AGPL-3.0-or-later

package measure

import (
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	az, el, lat, lon := 180.0, 60.0, 52.3, 4.77
	for _, tc := range []struct {
		name string
		c    Config
		want string // part of the command line; "" when it must be refused
	}{
		{"meteors", Config{Measurement: Meteors, Args: "driver=remote,remote=tcp://h:55132", SampleRate: 250000, Freq: 143.05e6, Up: 6, Gain: "40"},
			"meteors --args driver=remote,remote=tcp://h:55132,remote:prot=tcp --rate 250000 --freq 143050000 --up 6 --down 3 --gain 40"},
		{"hydrogen with pointing", Config{Measurement: Hydrogen, SampleRate: 2400000, Integrate: 60, Switch: 3e6, Lat: &lat, Lon: &lon, Az: &az, El: &el, Gain: "LNA=32, VGA=30"},
			"hline --args  --rate 2400000 --integrate 60 --switch 3000000 --lat 52.3 --lon 4.77 --az 180 --el 60 --gain LNA=32,VGA=30"},
		{"hydrogen switching inside the band", Config{Measurement: Hydrogen, SampleRate: 2400000, Integrate: 60, Switch: 1e6}, ""},
		{"doppler with a reference", Config{Measurement: Doppler, SampleRate: 250000, Carriers: []float64{10e6}, Ref: 10.06e6, DirectSampling: true},
			"doppler --args  --rate 250000 --carriers 10000000 --ref 10060000 --gain auto --direct-sampling"},
		{"doppler too wide", Config{Measurement: Doppler, SampleRate: 250000, Carriers: []float64{5e6, 10e6}}, ""},
		{"unknown", Config{Measurement: "radar", SampleRate: 250000}, ""},
		{"bad gain", Config{Measurement: Meteors, SampleRate: 250000, Freq: 143.05e6, Up: 6, Gain: "loud"}, ""},
	} {
		args, err := tc.c.Command()
		got := strings.Join(args, " ")
		if tc.want == "" {
			if err == nil {
				t.Errorf("%s: accepted: %s", tc.name, got)
			}
			continue
		}
		if err != nil || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
}

func TestParseLine(t *testing.T) {
	v, err := ParseLine([]byte(`{"type":"echo","start":"2026-10-22T03:14:15.926Z","freq":143050000,"duration":0.42,"peak_snr":31.5,"doppler":-12.2,"long":false,"img":"AAE=","img_w":2,"img_h":1,"img_dt":0.08}`))
	e, ok := v.(*Echo)
	if err != nil || !ok || e.Duration != 0.42 || e.Doppler != -12.2 || e.Start.Second() != 15 {
		t.Fatalf("echo: %+v, %v", v, err)
	}
	v, err = ParseLine([]byte(`{"type":"spectrum","start":"2026-10-22T03:00:00Z","end":"2026-10-22T03:01:00Z","rest":1420405751.768,"f0":1419.3e6,"df":4000,"ratio":[0,0.05,0],"peak":0.05,"peak_hz":1419.304e6,"coords":{"l":33.1,"b":2,"vlsr_corr":11.9}}`))
	s, ok := v.(*Spectrum)
	if err != nil || !ok || len(s.Ratio) != 3 || s.Coords == nil || s.Coords.L != 33.1 {
		t.Fatalf("spectrum: %+v, %v", v, err)
	}
	// The velocity of the rest frequency is 0, plus the correction to the LSR.
	if v := s.Velocity(s.Rest); v != 11.9 {
		t.Errorf("velocity at rest: %v", v)
	}
	if v, err := ParseLine([]byte("hline rtlsdr: 1420405752 Hz ...")); v != nil || err != nil {
		t.Errorf("log line: %v, %v", v, err)
	}
}
