// SPDX-License-Identifier: AGPL-3.0-or-later

// Package catalog is what the Satellites tool knows about the satellites it can
// receive: their downlinks (frequency, modulation, how wide), how each is
// decoded (a SatDump pipeline, or kept as audio), and groups to pick them by.
// The built-in list is a starting point: frequencies change, so the team edits
// them (and adds satellites) from the page, and the edits are kept in the database.
package catalog

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"diphy/tools/satellites/orbit"
)

// How a downlink is decoded.
const (
	SatDump = "satdump" // a SatDump pipeline on the recorded baseband
	Audio   = "audio"   // FM-demodulated and kept as a recording to play
)

// The groups a radio's Satellites setting picks from.
const (
	Weather   = "weather"   // VHF weather satellites (137 MHz): any radio, a V-dipole or QFH
	WeatherL  = "weather-l" // L-band weather satellites (1.7 GHz): a dish or helix, an LNA, mostly a HackRF
	Amateur   = "amateur"   // the ISS and FM amateur satellites (145 / 435 MHz)
	Simulator = "simulator" // the simulated radio's own satellites
)

// Groups lists them with what they need, in the order offered.
var Groups = []struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Needs string `json:"needs"`
}{
	{Weather, "Weather, VHF", "137 MHz: a V-dipole or QFH antenna, any radio"},
	{WeatherL, "Weather, L-band", "1.7 GHz: a tracked dish or helix, an LNA and a fast radio (HackRF)"},
	{Amateur, "Amateur and the ISS", "145 and 435 MHz: a vertical or a small Yagi"},
	{Simulator, "Simulator", "the simulated radio's satellites"},
}

// Downlink is one thing a satellite sends.
type Downlink struct {
	ID        string  `json:"id"`        // short, unique per satellite: lrpt, hrpt, voice …
	Name      string  `json:"name"`      // as people call it: "LRPT"
	Freq      float64 `json:"freq"`      // Hz
	Bandwidth float64 `json:"bandwidth"` // Hz occupied
	Mode      string  `json:"mode"`      // modulation, in words
	Decoder   string  `json:"decoder"`   // satdump | audio
	Pipeline  string  `json:"pipeline,omitempty"`
	Rate      float64 `json:"rate"` // baseband sample rate to record at (Hz)
	Enabled   bool    `json:"enabled"`
	Gives     string  `json:"gives,omitempty"` // what comes out: "weather pictures, 6 channels"
}

// Satellite is one entry.
type Satellite struct {
	Norad     int        `json:"norad"`
	Name      string     `json:"name"`
	Group     string     `json:"group"`
	Downlinks []Downlink `json:"downlinks"`
	Note      string     `json:"note,omitempty"`
	Builtin   bool       `json:"builtin"`
	Edited    bool       `json:"edited"`
}

// Sim says whether it is one of the simulated radio's satellites.
func (s Satellite) Sim() bool { return s.Group == Simulator }

// Bright says whether it is one people see with the naked eye, crossing the evening sky as
// a bright star: the ISS, the Chinese space station (Tianhe) and Hubble.
func (s Satellite) Bright() bool { return s.Norad == 25544 || s.Norad == 48274 || s.Norad == 20580 }

// Downlink returns one by id.
func (s Satellite) Downlink(id string) (Downlink, bool) {
	for _, d := range s.Downlinks {
		if d.ID == id {
			return d, true
		}
	}
	return Downlink{}, false
}

// Check says what is wrong with an entry, if anything.
func (s Satellite) Check() error {
	if s.Norad <= 0 || s.Norad > 339999 {
		return fmt.Errorf("catalogue number %d: want the satellite's NORAD number, e.g. 57166", s.Norad)
	}
	if strings.TrimSpace(s.Name) == "" {
		return fmt.Errorf("a name is needed")
	}
	known := false
	for _, g := range Groups {
		known = known || g.ID == s.Group
	}
	if !known {
		return fmt.Errorf("group %q: want weather, weather-l or amateur", s.Group)
	}
	if len(s.Downlinks) == 0 {
		return fmt.Errorf("at least one downlink is needed")
	}
	seen := map[string]bool{}
	for _, d := range s.Downlinks {
		switch {
		case d.ID == "" || seen[d.ID]:
			return fmt.Errorf("downlink ids must be set and differ")
		case d.Freq < 24e6 || d.Freq > 6e9:
			return fmt.Errorf("%s: frequency %.4f MHz is outside 24 MHz – 6 GHz", d.Name, d.Freq/1e6)
		case d.Decoder != SatDump && d.Decoder != Audio:
			return fmt.Errorf("%s: decoder %q: want satdump or audio", d.Name, d.Decoder)
		case d.Decoder == SatDump && d.Pipeline == "":
			return fmt.Errorf("%s: a SatDump pipeline is needed, e.g. meteor_m2-x_lrpt_80k", d.Name)
		case d.Rate < 20e3 || d.Rate > 20e6:
			return fmt.Errorf("%s: recording rate %.0f: want 20 kS/s to 20 MS/s", d.Name, d.Rate)
		}
		seen[d.ID] = true
	}
	return nil
}

const kHz, MHz = 1e3, 1e6

// Builtin is the list a new installation starts with (October 2026). Meteor-M N2-3
// and N2-4 send LRPT at 80 kbit/s on 137.900 MHz, sometimes 137.100 MHz; the NOAA
// satellites' APT ended in 2025.
var Builtin = []Satellite{
	{Norad: 57166, Name: "METEOR-M2 3", Group: Weather, Note: "Russian weather satellite. Its antenna did not fully unfold, so it is weaker than N2-4.",
		Downlinks: []Downlink{
			{ID: "lrpt", Name: "LRPT", Freq: 137.9 * MHz, Bandwidth: 150 * kHz, Mode: "OQPSK 80 kbit/s", Decoder: SatDump, Pipeline: "meteor_m2-x_lrpt_80k", Rate: 256 * kHz, Enabled: true,
				Gives: "pictures in three channels of MSU-MR, visible and infrared"},
			{ID: "hrpt", Name: "HRPT", Freq: 1700 * MHz, Bandwidth: 1.4 * MHz, Mode: "BPSK 665 kbit/s", Decoder: SatDump, Pipeline: "meteor_hrpt", Rate: 3 * MHz, Enabled: true,
				Gives: "full-resolution pictures in six MSU-MR channels"},
		}},
	{Norad: 59051, Name: "METEOR-M2 4", Group: Weather, Note: "Russian weather satellite, launched in 2024.",
		Downlinks: []Downlink{
			{ID: "lrpt", Name: "LRPT", Freq: 137.9 * MHz, Bandwidth: 150 * kHz, Mode: "OQPSK 80 kbit/s", Decoder: SatDump, Pipeline: "meteor_m2-x_lrpt_80k", Rate: 256 * kHz, Enabled: true,
				Gives: "pictures in three channels of MSU-MR, visible and infrared"},
			{ID: "hrpt", Name: "HRPT", Freq: 1700 * MHz, Bandwidth: 1.4 * MHz, Mode: "BPSK 665 kbit/s", Decoder: SatDump, Pipeline: "meteor_hrpt", Rate: 3 * MHz, Enabled: true,
				Gives: "full-resolution pictures in six MSU-MR channels"},
		}},
	{Norad: 38771, Name: "METOP-B", Group: WeatherL, Note: "European weather satellite (EUMETSAT).",
		Downlinks: []Downlink{
			{ID: "ahrpt", Name: "AHRPT", Freq: 1701.3 * MHz, Bandwidth: 3 * MHz, Mode: "QPSK 2.33 Msym/s", Decoder: SatDump, Pipeline: "metop_ahrpt", Rate: 6 * MHz, Enabled: true,
				Gives: "AVHRR pictures in five channels, and the sounders' data"},
		}},
	{Norad: 43689, Name: "METOP-C", Group: WeatherL, Note: "European weather satellite (EUMETSAT).",
		Downlinks: []Downlink{
			{ID: "ahrpt", Name: "AHRPT", Freq: 1701.3 * MHz, Bandwidth: 3 * MHz, Mode: "QPSK 2.33 Msym/s", Decoder: SatDump, Pipeline: "metop_ahrpt", Rate: 6 * MHz, Enabled: true,
				Gives: "AVHRR pictures in five channels, and the sounders' data"},
		}},
	{Norad: 25544, Name: "ISS (ZARYA)", Group: Amateur, Note: "The International Space Station: ARISS voice contacts with schools, SSTV pictures on special events, and an APRS digipeater.",
		Downlinks: []Downlink{
			{ID: "voice", Name: "Voice and SSTV", Freq: 145.8 * MHz, Bandwidth: 15 * kHz, Mode: "FM", Decoder: Audio, Rate: 48 * kHz, Enabled: true,
				Gives: "a recording: school contacts, and SSTV pictures during events"},
			{ID: "aprs", Name: "APRS digipeater", Freq: 145.825 * MHz, Bandwidth: 15 * kHz, Mode: "FM, AFSK 1200 Bd", Decoder: Audio, Rate: 48 * kHz,
				Gives: "a recording of the packets"},
		}},
	{Norad: 27607, Name: "SAUDISAT 1C (SO-50)", Group: Amateur, Note: "An FM voice repeater for radio amateurs; it has to be switched on with a 74.4 Hz tone.",
		Downlinks: []Downlink{
			{ID: "fm", Name: "FM repeater", Freq: 436.795 * MHz, Bandwidth: 15 * kHz, Mode: "FM", Decoder: Audio, Rate: 48 * kHz, Enabled: true,
				Gives: "a recording of the contacts"},
		}},
}

// The simulated radio's satellites: polar orbits like the weather satellites'
// (about 820 km high, 98.7°), in three planes, sending NOAA-style APT. Their
// catalogue numbers are not given to any real satellite. The simulator works out
// where they are with the same SGP4 from these same elements, so its Doppler and
// passes agree with what the tool predicts.
var simEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// SimElements are the simulated satellites' element sets, built from simEpoch.
type simSat struct {
	norad    int
	name     string
	freq     float64
	raan, ma float64 // degrees
}

var sims = []simSat{
	{99901, "DIPHY SIM-1", 137.1 * MHz, 0, 0},
	{99902, "DIPHY SIM-2", 137.62 * MHz, 60, 120},
	{99903, "DIPHY SIM-3", 137.9125 * MHz, 120, 240},
}

// SimMeanMotion is their revolutions per day: 14.25, about 820 km up.
const SimMeanMotion = 14.25

func init() {
	for _, s := range sims {
		Builtin = append(Builtin, Satellite{Norad: s.norad, Name: s.name, Group: Simulator,
			Note: "A satellite of the simulated radio: it sends APT, as the NOAA satellites did until 2025, with a made-up picture of the Earth under it.",
			Downlinks: []Downlink{{ID: "apt", Name: "APT", Freq: s.freq, Bandwidth: 40 * kHz, Mode: "FM, 2400 Hz AM subcarrier", Decoder: SatDump,
				Pipeline: "noaa_apt", Rate: 96 * kHz, Enabled: true, Gives: "a picture in two channels"}}})
	}
}

// SimTLEs are the element sets of the simulated satellites.
func SimTLEs() []orbit.TLE {
	out := make([]orbit.TLE, 0, len(sims))
	for _, s := range sims {
		l1, l2 := orbit.FormatTLE(s.norad, simEpoch, 98.7, s.raan, 0.0001, 0, s.ma, SimMeanMotion)
		out = append(out, orbit.TLE{Name: s.name, Norad: s.norad, Line1: l1, Line2: l2, Epoch: simEpoch})
	}
	return out
}

// ForGroups picks the satellites of the groups named in a radio's setting
// ("weather,amateur"; satellites can be named too, by number or name).
func ForGroups(all []Satellite, setting string) ([]Satellite, error) {
	want := map[string]bool{}
	for _, w := range strings.Split(setting, ",") {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			want[w] = true
		}
	}
	var out []Satellite
	matched := map[string]bool{}
	for _, s := range all {
		keys := []string{s.Group, fmt.Sprint(s.Norad), strings.ToLower(s.Name), "all"}
		for _, k := range keys {
			if want[k] {
				if k == "all" && s.Sim() {
					continue
				}
				out = append(out, s)
				matched[k] = true
				break
			}
		}
	}
	for w := range want {
		if !matched[w] {
			if w == "all" {
				continue
			}
			ok := false
			for _, g := range Groups {
				ok = ok || g.ID == w
			}
			if !ok {
				return nil, fmt.Errorf("satellites %q: want groups (weather, weather-l, amateur) or satellites by name or number", w)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Norad < out[j].Norad })
	return out, nil
}

// FormatFreq writes a frequency as people say it: 137.9 MHz, 1701.3 MHz.
func FormatFreq(f float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", f/1e6), "0"), ".") + " MHz"
}
