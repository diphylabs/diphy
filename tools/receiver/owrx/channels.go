// SPDX-License-Identifier: AGPL-3.0-or-later

package owrx

import "math"

// Spacing is how the channels of a stretch of spectrum are laid out: every Step from
// Base. The page tunes by it, so scrolling and clicking land on channels (region 1
// flavoured, like the band plan).
type Spacing struct {
	Lo   float64 `json:"lo"` // Hz
	Hi   float64 `json:"hi"`
	Name string  `json:"name"`
	Step float64 `json:"step"`           // Hz between channels
	Base float64 `json:"base"`           // Hz, one of the channels (0: they are multiples of Step)
	View float64 `json:"view,omitempty"` // Hz to show on arriving there (0: all the radio hears)
}

// Spacings are looked up in order: a band inside another one comes first.
var Spacings = []Spacing{
	{148.5e3, 283.5e3, "Long wave", 9e3, 0, 0},
	{526.5e3, 1606.5e3, "Medium wave", 9e3, 0, 0},
	{1.81e6, 2e6, "160 m amateur", 500, 0, 150e3},
	{3.5e6, 3.8e6, "80 m amateur", 500, 0, 150e3},
	{5.9e6, 6.2e6, "49 m broadcast", 5e3, 0, 300e3},
	{7e6, 7.2e6, "40 m amateur", 500, 0, 150e3},
	{7.2e6, 7.45e6, "41 m broadcast", 5e3, 0, 300e3},
	{9.4e6, 9.9e6, "31 m broadcast", 5e3, 0, 300e3},
	{10.1e6, 10.15e6, "30 m amateur", 500, 0, 150e3},
	{11.6e6, 12.1e6, "25 m broadcast", 5e3, 0, 300e3},
	{13.57e6, 13.87e6, "22 m broadcast", 5e3, 0, 300e3},
	{14e6, 14.35e6, "20 m amateur", 500, 0, 150e3},
	{15.1e6, 15.83e6, "19 m broadcast", 5e3, 0, 300e3},
	{17.48e6, 17.9e6, "16 m broadcast", 5e3, 0, 300e3},
	{18.068e6, 18.168e6, "17 m amateur", 500, 0, 150e3},
	{21e6, 21.45e6, "15 m amateur", 500, 0, 150e3},
	{24.89e6, 24.99e6, "12 m amateur", 500, 0, 150e3},
	{26.96e6, 27.41e6, "CB 27 MHz", 10e3, 26.965e6, 500e3},
	{28e6, 29.7e6, "10 m amateur", 500, 0, 150e3},
	{87.5e6, 108e6, "FM broadcast", 100e3, 0, 0},
	{108e6, 117.975e6, "Air navigation", 50e3, 0, 600e3},
	{117.975e6, 137e6, "Airband", 25e3 / 3.0, 0, 600e3}, // 8.33 kHz channels; every third is a 25 kHz one
	{144e6, 146e6, "2 m amateur", 12.5e3, 0, 1e6},
	{156e6, 162.05e6, "Marine VHF", 25e3, 0, 600e3},
	{433.05e6, 434.79e6, "ISM 433 MHz", 10e3, 433.92e6, 600e3},
	{430e6, 440e6, "70 cm amateur", 12.5e3, 0, 1e6},
	{446e6, 446.2e6, "PMR446", 12.5e3, 446.00625e6, 240e3},
	{863e6, 870e6, "ISM 868 MHz", 25e3, 0, 1e6},
}

// SpacingAt is the channel spacing at a frequency, or false where none is known.
func SpacingAt(hz float64) (Spacing, bool) {
	for _, s := range Spacings {
		if hz >= s.Lo && hz <= s.Hi {
			return s, true
		}
	}
	return Spacing{}, false
}

// stepAt is OpenWebRX+'s tuning step at a frequency (whole Hz): the band's, or the mode's.
func stepAt(hz float64, mode string) int {
	if s, ok := SpacingAt(hz); ok {
		return int(math.Round(s.Step))
	}
	return stepFor(mode)
}
