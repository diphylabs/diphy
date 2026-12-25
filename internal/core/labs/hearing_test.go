// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"net/url"
	"slices"
	"testing"
	"time"

	"diphy/internal/core/booking"
	"diphy/internal/core/broker"
	"diphy/internal/core/events"
	"diphy/internal/core/models"
)

func TestHearing(t *testing.T) {
	now := time.Now()
	tools := []Tool{
		{ID: "observatory", Status: Available, RadioSettings: []Field{{Key: "ranges", Defaults: map[string]string{"rtlsdr": "500k-24M", "*": "88M-108M"}}}},
		{ID: "receiver", Status: Available}, {ID: "vessels", Status: Available, Covers: "161.9M-162.1M"}, {ID: "aircraft", Status: Offline, Covers: "1089M-1091M"},
		{ID: "sensors", Status: Available, Covers: "433.05M-434.79M", Radios: &RadioUse{Total: 1}}, {ID: "exposure", Status: Available, Radioless: true}}
	dev := func(name, driver, tool, set string, online bool) broker.Device {
		return broker.Device{Device: models.Device{Name: name, Driver: driver, AssignedTo: tool, Settings: set}, Online: online}
	}
	devs := []broker.Device{dev("wide", "hackrf", "observatory", `{"ranges":"24M-1000M, 1200M-1300M:5k:10s"}`, true), dev("hf", "rtlsdr", "observatory", "", true),
		dev("ais", "rtlsdr", "vessels", "", true), dev("rx", "rtlsdr", "receiver", "", true), dev("adsb", "rtlsdr", "aircraft", "", true), dev("off", "hackrf", "vessels", "", false)}
	at := now.Add(time.Hour)
	bs := []booking.Booking{
		{ID: 1, Tool: "receiver", FreqHz: 145.5e6, LoHz: 145.5e6, HiHz: 145.5e6, Start: at, Minutes: 10},
		{ID: 2, Tool: "receiver", LoHz: 146.5e6, HiHz: 146.5e6, Start: at, Minutes: 10, Paused: true},
		{ID: 3, Tool: "receiver", LoHz: 147.5e6, HiHz: 147.5e6, Start: now.Add(-time.Hour), Minutes: 10},
		{ID: 4, Tool: "observatory", LoHz: 2400e6, HiHz: 2480e6, Start: at, Minutes: 10},
	}
	ents := map[uint64]events.Entity{
		7: {Kind: "channel", Source: "receiver", FreqHz: 145.5e6}, 8: {Kind: "channel", Source: "receiver", FreqHz: 146.5e6}, 9: {Kind: "channel", Source: "receiver", FreqHz: 147.5e6},
		10: {Kind: "band", Source: "observatory", FreqHz: 1050e6, Attrs: events.BandAttrs(1040e6, 1060e6)}, 11: {Kind: "band", Source: "observatory", FreqHz: 7e6, Attrs: events.BandAttrs(7e6, 7.2e6)},
	}
	for q, want := range map[string]struct {
		nothing  bool // nobody can tell
		radios   []string
		bookings []uint
	}{
		"lo=144000000&hi=146000000":   {radios: []string{"wide"}, bookings: []uint{1}},
		"lo=162000000&hi=162100000":   {radios: []string{"wide", "ais"}},
		"lo=1100000000&hi=1150000000": {},
		"lo=2450000000&hi=2460000000": {bookings: []uint{4}},
		"entity=7":                    {bookings: []uint{1}},
		"entity=8":                    {}, // its booking is paused
		"entity=9":                    {}, // its booking is over
		"entity=10":                   {},
		"entity=11":                   {radios: []string{"hf"}},
		"kind=vessel":                 {radios: []string{"ais"}},
		"kind=aircraft":               {}, // the tool is not running
		"source=vessels&q=x":          {radios: []string{"ais"}},
		"kind=sensor":                 {nothing: true}, // on a radio of its own
		"source=exposure":             {nothing: true},
		"kind=measurement":            {nothing: true},
		"q=klara":                     {nothing: true},
		"entity=99":                   {nothing: true},
		"kind=%21vessel":              {nothing: true},
	} {
		v, _ := url.ParseQuery(q)
		h := hearing(wants(v, ents), tools, devs, bs, now)
		if (h == nil) != want.nothing {
			t.Errorf("%s: %+v", q, h)
			continue
		}
		if h != nil && (!slices.Equal(h.Radios, want.radios) || !slices.Equal(h.Bookings, want.bookings)) {
			t.Errorf("%s: %+v, want %+v", q, h, want)
		}
	}
}
