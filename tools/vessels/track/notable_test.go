// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import (
	"testing"
	"time"

	"diphy/tools/vessels/decoder"
)

func TestNotable(t *testing.T) {
	now := time.Unix(1760650000, 0)
	rec := func(days int) record {
		r := record{since: now.AddDate(0, 0, -days), types: map[string]int{"Cargo": 90, "Tanker": 2, "Passenger": 40, "Towing": 40, "Military": 9, "Sailing": 20}}
		r.longest[0].MMSI, r.longest[0].Length = 1, 300
		r.longest[1].MMSI, r.longest[1].Length = 2, 250
		return r
	}
	ship := func(code, length int) Live {
		l := Live{MMSI: 9, Class: "A", ShipType: code, Length: length}
		l.TypeName, l.Group = ShipType(code)
		return l
	}
	with := func(l Live, change func(*Live)) Live { change(&l); return l }
	status := func(n int) func(*Live) { return func(l *Live) { l.Status = &n } }
	for name, c := range map[string]struct {
		l       Live
		earlier int
		days    int
		pilot   bool
		want    string
	}{
		"common":                       {ship(70, 120), 4, 60, false, ""},
		"first visit":                  {ship(70, 120), 0, 60, false, "first_visit"},
		"first visit of a small one":   {ship(70, 60), 0, 60, false, ""},
		"first visit, a new station":   {ship(70, 120), 0, 2, false, ""},
		"rare":                         {ship(80, 90), 4, 60, false, "rare_type"},
		"too early to say rare":        {ship(80, 90), 4, 20, false, ""},
		"unknown type is not rare":     {ship(0, 90), 4, 60, false, ""},
		"biggest":                      {ship(70, 320), 4, 60, false, "biggest"},
		"as long as the longest":       {ship(70, 300), 4, 60, false, ""},
		"itself the longest on record": {with(ship(70, 300), func(l *Live) { l.MMSI = 1 }), 4, 60, false, "biggest"},
		"impossible length":            {ship(70, 1022), 0, 60, false, ""},
		"pilot":                        {ship(70, 120), 4, 60, true, "pilot"},
		"warship":                      {ship(35, 120), 4, 60, false, "warship"},
		"cruise ship":                  {ship(60, 230), 4, 60, false, "cruise"},
		"ferry":                        {ship(60, 130), 4, 60, false, ""},
		"tall ship":                    {ship(36, 60), 4, 60, false, "tall_ship"},
		"yacht":                        {ship(36, 14), 0, 60, false, ""},
		"pleasure craft, however long": {ship(37, 180), 0, 60, false, ""},
		"yacht aground":                {with(ship(37, 14), status(6)), 0, 60, false, "trouble"},
		"not under command":            {with(ship(70, 120), status(2)), 4, 60, false, "trouble"},
		"towing":                       {with(ship(31, 30), func(l *Live) { l.SOG = f(5) }), 4, 60, false, "towing"},
		"a towing vessel, moored":      {ship(31, 30), 4, 60, false, ""},
		"distress":                     {Live{Class: "sart", Distress: true}, 0, 0, false, "distress"},
		"base station":                 {Live{Class: "base"}, 0, 60, false, ""},
	} {
		got := ""
		if n := notableOf(&entry{Live: c.l, earlier: c.earlier}, rec(c.days), now, c.pilot); n != nil {
			got = n.Kind
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestPilotAlongside(t *testing.T) {
	now := time.Unix(1760650000, 0)
	tr := New(nil)
	tr.now = func() time.Time { return now }
	sail := func(mmsi uint32, code, length int, lat, sog float64) {
		m := msg(now, 1, mmsi)
		m.Lat, m.Lon, m.Speed = f(lat), f(4), f(sog)
		tr.Ingest(decoder.Config{Name: "rtl"}, m)
		st := msg(now, 5, mmsi)
		st.ShipType, st.ToBow, st.ToStern = i(code), i(length-5), i(5)
		tr.Ingest(decoder.Config{Name: "rtl"}, st)
	}
	sail(244000001, 70, 200, 52, 9)
	sail(244000002, 50, 20, 52.001, 10) // 110 m off
	sail(244000003, 70, 200, 52.02, 9)  // 2 km off
	sail(244000004, 70, 200, 52.001, 0) // moored
	why := map[uint32]string{}
	for _, l := range tr.View().Vessels {
		if l.Notable != nil {
			why[l.MMSI] = l.Notable.Kind
		}
	}
	if len(why) != 1 || why[244000001] != "pilot" {
		t.Errorf("%v, want a pilot alongside 244000001 only", why)
	}
	if l, ok := tr.LiveOf(244000001); !ok || l.Notable == nil {
		t.Errorf("one ship: %+v", l)
	}
}

func TestPort(t *testing.T) {
	for d, want := range map[string]string{
		"NLRTM": "Rotterdam", "nl rtm": "Rotterdam", "GBHUL>NLAMS": "Amsterdam", "NLRTM/MAASVLAKTE": "Rotterdam", ">DEHAM": "Hamburg",
		"IJMUIDEN": "", "NL": "", "": "", ">": "", "FISHING GROUNDS": "", "GBHUL>": "",
	} {
		if got := Port(d); got != want {
			t.Errorf("%q: %q, want %q", d, got, want)
		}
	}
	for code := range ports {
		if len(code) != 5 {
			t.Errorf("%q is no UN/LOCODE", code)
		}
	}
}
