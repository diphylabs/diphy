// SPDX-License-Identifier: AGPL-3.0-or-later

package plan

import (
	"os"
	"testing"
	"time"

	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/orbit"
)

func refSats(t *testing.T) map[int]*orbit.Satellite {
	b, err := os.ReadFile("../orbit/testdata/reference.tle")
	if err != nil {
		t.Fatal(err)
	}
	sats, _ := orbit.ParseAll(string(b))
	m := map[int]*orbit.Satellite{}
	for _, s := range sats {
		m[s.Norad] = s
	}
	return m
}

var day = time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)

func TestOneRadioNoOverlaps(t *testing.T) {
	sats := refSats(t)
	cat, _ := catalog.ForGroups(catalog.Builtin, "weather,amateur")
	r := Radio{Name: "rtl", Kind: "rtlsdr", Station: orbit.Station{Lat: 52.31, Lon: 4.77}, Sats: cat, MinEl: 20, MaxRate: MaxRate("rtlsdr")}
	items := Make([]Radio{r}, func(n int) *orbit.Satellite { return sats[n] }, nil, nil, day, day.Add(24*time.Hour))
	var rec []Item
	states := map[string]int{}
	for _, it := range items {
		states[it.State]++
		if it.State == Record {
			rec = append(rec, it)
		}
		if it.Downlink.ID == "hrpt" {
			t.Errorf("an RTL-SDR cannot record HRPT, but %s is planned", it.Key)
		}
		if it.State == Low && it.MaxEl >= 20 {
			t.Errorf("%s at %.0f° marked low", it.Key, it.MaxEl)
		}
	}
	for i := range rec {
		for j := i + 1; j < len(rec); j++ {
			if rec[i].AOS.Before(rec[j].LOS) && rec[j].AOS.Before(rec[i].LOS) {
				t.Errorf("%s and %s overlap on one radio", rec[i].Key, rec[j].Key)
			}
		}
	}
	if len(rec) < 4 {
		t.Errorf("only %d passes recorded in a day: %v", len(rec), states)
	}
	t.Logf("%v", states)
}

func TestChoicesAndTwoRadios(t *testing.T) {
	sats := refSats(t)
	cat, _ := catalog.ForGroups(catalog.Builtin, "weather")
	st := orbit.Station{Lat: 52.31, Lon: 4.77}
	a := Radio{Name: "a", Kind: "rtlsdr", Station: st, Sats: cat, MinEl: 20, MaxRate: MaxRate("rtlsdr")}
	get := func(n int) *orbit.Satellite { return sats[n] }
	one := Make([]Radio{a}, get, nil, nil, day, day.Add(24*time.Hour))
	var low, rec *Item
	for i, it := range one {
		if it.State == Low && low == nil {
			low = &one[i]
		}
		if it.State == Record && rec == nil {
			rec = &one[i]
		}
	}
	if low == nil || rec == nil {
		t.Fatal("want a low pass and a recorded one")
	}
	ch := Choices{low.Key: "record", rec.Key: "skip"}
	for _, it := range Make([]Radio{a}, get, ch, nil, day, day.Add(24*time.Hour)) {
		if it.Key == low.Key && it.State != Record {
			t.Errorf("chosen low pass: %s (%s)", it.State, it.Why)
		}
		if it.Key == rec.Key && it.State != Skipped {
			t.Errorf("skipped pass: %s", it.State)
		}
	}
	// two radios: each pass recorded once
	b := a
	b.Name = "b"
	seen := map[string]bool{}
	for _, it := range Make([]Radio{a, b}, get, nil, nil, day, day.Add(24*time.Hour)) {
		k := it.Key
		if seen[k] {
			t.Errorf("%s listed twice", k)
		}
		seen[k] = true
	}
}

func TestRadioRate(t *testing.T) {
	for _, c := range []struct {
		kind string
		rate float64
		want float64
	}{{"rtlsdr", 256e3, 1.024e6}, {"hackrf", 256e3, 2e6}, {"hackrf", 3e6, 6e6}, {"hackrf", 6e6, 12e6}, {"diphysim", 96e3, 240e3}} {
		if got := RadioRate(c.kind, c.rate); got != c.want {
			t.Errorf("RadioRate(%s, %g) = %g, want %g", c.kind, c.rate, got, c.want)
		}
	}
}
