// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import (
	"math"
	"testing"
	"time"

	"diphy/tools/aircraft/acdb"
	"diphy/tools/aircraft/decoder"
)

func TestNotable(t *testing.T) {
	now := time.Unix(1760650000, 0)
	seen := now.Add(-10 * time.Minute)
	rec := func(days int, flights int, first time.Time) record {
		return record{since: now.AddDate(0, 0, -days), types: map[string]typeRecord{"A388": {"A388", flights, first}}}
	}
	old := now.AddDate(0, 0, -50)
	airline := Live{Operator: "Emirates", TypeCode: "A388", FirstSeen: seen}
	own := Live{TypeCode: "A388", FirstSeen: seen}
	for name, c := range map[string]struct {
		l    Live
		rec  record
		want string
	}{
		"common":                     {airline, rec(60, 90, old), ""},
		"rare":                       {airline, rec(60, 3, old), "rare_type"},
		"too early to say rare":      {airline, rec(20, 3, old), ""},
		"first, by this very flight": {airline, rec(60, 1, seen), "new_type"},
		"first, not in the record":   {Live{Operator: "X", TypeCode: "A337", FirstSeen: seen}, rec(60, 9, old), "new_type"},
		"a new station":              {airline, rec(2, 1, seen), ""},
		"nothing heard yet":          {airline, record{}, ""},
		"unknown type":               {Live{Operator: "X", FirstSeen: seen}, rec(60, 9, old), ""},
		"private, however rare":      {own, rec(60, 1, seen), ""},
		"military":                   {Live{Military: true, FirstSeen: seen}, rec(60, 9, old), "military"},
		"emergency beats the rest":   {Live{Military: true, Squawk: "7700"}, rec(60, 9, old), "emergency"},
		"emergency of a private one": {Live{Squawk: "7600"}, record{}, "emergency"},
	} {
		got := ""
		if n := notableOf(&entry{Live: c.l}, c.rec, now); n != nil {
			got = n.Kind
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestCircling(t *testing.T) {
	start := time.Unix(1760650000, 0)
	fly := func(l Live, degPerSec float64, d time.Duration) (*entry, time.Time) {
		e, at := &entry{Live: l}, start
		for ; at.Sub(start) < d; at = at.Add(time.Second) {
			e.Track = f(math.Mod(3600+degPerSec*at.Sub(start).Seconds(), 360))
			e.noteTurn(at)
		}
		return e, at
	}
	heli := Live{Category: "A7"}
	if e, now := fly(heli, 3, 5*time.Minute); notableOf(e, record{}, now) == nil || !e.circling(now) {
		t.Error("two and a half turns: not circling")
	} else if e.circling(now.Add(circleWindow)) {
		t.Error("still circling long after")
	}
	if e, now := fly(heli, -3, 5*time.Minute); !e.circling(now) {
		t.Error("to the left: not circling")
	}
	if e, now := fly(heli, 3, 2*time.Minute); e.circling(now) {
		t.Error("one turn: circling")
	}
	if e, now := fly(Live{TypeDesc: "L1P"}, 3, 5*time.Minute); notableOf(e, record{}, now) != nil {
		t.Error("a private light aircraft is pointed at")
	}
	e := &entry{Live: heli} // weaving left and right
	for k := range 300 {
		e.Track = f(math.Mod(360+80*math.Sin(float64(k)/9), 360))
		e.noteTurn(start.Add(time.Duration(k) * time.Second))
	}
	if e.circling(start.Add(5 * time.Minute)) {
		t.Error("weaving: circling")
	}
}

func TestRouteAt(t *testing.T) {
	ams, lis, jfk := acdb.Airport{Code: "AMS", Lat: 52.31, Lon: 4.76}, acdb.Airport{Code: "LIS", Lat: 38.78, Lon: -9.13}, acdb.Airport{Code: "JFK", Lat: 40.64, Lon: -73.78}
	name := func(r *Route) string {
		if r == nil {
			return ""
		}
		return r.From.Code + "-" + r.To.Code
	}
	back := []acdb.Airport{ams, lis, ams}
	for _, c := range []struct {
		what            string
		stops           []acdb.Airport
		lat, lon, track *float64
		want            string
	}{
		{"on its way", []acdb.Airport{ams, lis}, f(48), f(0), f(215), "AMS-LIS"},
		{"no position", []acdb.Airport{ams, lis}, nil, nil, nil, "AMS-LIS"},
		{"far off: the route is wrong", []acdb.Airport{ams, lis}, f(60), f(25), f(90), ""},
		{"out", back, f(48), f(0), f(215), "AMS-LIS"},
		{"and back", back, f(48), f(0), f(35), "LIS-AMS"},
		{"stops, no position", back, nil, nil, nil, ""},
		{"second leg", []acdb.Airport{ams, lis, jfk}, f(42), f(-40), f(285), "LIS-JFK"},
		{"none", nil, f(48), f(0), nil, ""},
	} {
		if got := name(routeAt(c.stops, c.lat, c.lon, c.track)); got != c.want {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
}

func TestViewSaysWhy(t *testing.T) {
	now := time.Unix(1760650000, 0)
	tr := New(nil, nil)
	tr.now = func() time.Time { return now }
	tr.Ingest(decoder.Config{Name: "rtl"}, decoder.Snapshot{Now: float64(now.Unix()), Aircraft: []decoder.Aircraft{{Hex: "4ca2d1", Squawk: "7700", Messages: 5}}})
	if v := tr.View(); len(v.Aircraft) != 1 || v.Aircraft[0].Notable == nil || v.Aircraft[0].Notable.Text != "Emergency (7700)" {
		t.Errorf("%+v", v.Aircraft)
	}
	if l, ok := tr.LiveOf("4CA2D1"); !ok || l.Notable == nil {
		t.Errorf("one aircraft: %+v", l)
	}
}
