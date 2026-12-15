// SPDX-License-Identifier: AGPL-3.0-or-later

package owrx

import "diphy/internal/core/labs"

// Fields are what the Receiver tool asks for on each radio assigned to it.
var Fields = []labs.Field{
	{Key: "freq", Label: "Start frequency", Type: "text", Help: "Where the radio starts, e.g. 98M or 145.5M (the page tunes it anywhere; band presets are there too)",
		Defaults: map[string]string{"*": "98M"}},
	{Key: "mode", Label: "Start mode", Type: "text", Help: "wfm, nfm, am, usb, lsb or cw", Defaults: map[string]string{"*": "wfm"}},
	{Key: "rate", Label: "Sample rate", Type: "text", Help: "How wide the waterfall is, e.g. 2.4M (HackRF up to 10M; wider costs more CPU)",
		Defaults: map[string]string{"*": "2.4M"}},
	{Key: "gain", Label: "Gain", Type: "text", Help: "auto, a value in dB, or per stage: LNA=32,VGA=20,AMP=0",
		Defaults: map[string]string{"hackrf": "LNA=32,VGA=20", "*": "auto"}},
	{Key: "location", Label: "Antenna location", Type: "text",
		Help: "latitude,longitude, e.g. 52.31,4.77: for distances in decoded reports (empty: RECEIVER_LAT/RECEIVER_LON)"},
}

// Default returns a setting's default for a kind of radio.
func Default(key, kind string) string {
	for _, f := range Fields {
		if f.Key == key {
			if v, ok := f.Defaults[kind]; ok {
				return v
			}
			return f.Defaults["*"]
		}
	}
	return ""
}
