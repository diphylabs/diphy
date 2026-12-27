// SPDX-License-Identifier: AGPL-3.0-or-later

package plan

import (
	"testing"
	"time"

	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/orbit"
)

func simSats(t *testing.T) ([]catalog.Satellite, func(int) *orbit.Satellite) {
	t.Helper()
	text := ""
	for _, e := range catalog.SimTLEs() {
		text += e.Name + "\n" + e.Line1 + "\n" + e.Line2 + "\n"
	}
	all, problems := orbit.ParseAll(text)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	by := map[int]*orbit.Satellite{}
	for _, s := range all {
		by[s.Norad] = s
	}
	sats, err := catalog.ForGroups(catalog.Builtin, catalog.Simulator)
	if err != nil {
		t.Fatal(err)
	}
	return sats, func(n int) *orbit.Satellite { return by[n] }
}

func TestLookAhead(t *testing.T) {
	sats, get := simSats(t)
	st := orbit.Station{Lat: 52.31, Lon: 4.77}
	from := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	radio := Radio{Name: "sim", Kind: "diphysim", Station: st, Sats: sats[:1], MinEl: 20, MaxRate: MaxRate("diphysim")}
	items := Make([]Radio{radio}, get, nil, nil, from, to)
	passes := LookAhead(st, sats, get, items, from, to)

	planned, others := 0, 0
	for i, a := range passes {
		if i > 0 && a.AOS.Before(passes[i-1].AOS) {
			t.Fatal("not in the order they rise")
		}
		switch {
		case a.Norad != sats[0].Norad:
			others++
			if a.State != "" || len(a.Links) != 0 {
				t.Errorf("%s: %q, although no radio may record it", a.Name, a.State)
			}
		case len(a.Links) != 1:
			t.Errorf("%s at %s: %d downlinks, want 1", a.Name, a.AOS, len(a.Links))
		default:
			planned++
			if want := a.MaxEl >= 20; a.Recorded() != want {
				t.Errorf("%.0f° up: state %q", a.MaxEl, a.State)
			}
		}
	}
	if planned != len(items) || planned == 0 || others == 0 {
		t.Errorf("%d passes planned of %d, %d others", planned, len(items), others)
	}

	// A radio far away records passes that are not over this station.
	far := radio
	far.Station = orbit.Station{Lat: -35, Lon: 150}
	items = Make([]Radio{far}, get, nil, nil, from, to)
	want, got := 0, 0
	for _, it := range items {
		if it.State == Record {
			want++
		}
	}
	for _, a := range LookAhead(st, sats, get, items, from, to) {
		if a.State == Record {
			got++
		}
	}
	if want == 0 || got != want {
		t.Errorf("%d of a far radio's %d recordings are listed", got, want)
	}
}

func TestAheadTakesTheRecordedDownlink(t *testing.T) {
	var a Ahead
	a.add(Item{State: Low, Why: "too low"})
	a.add(Item{State: Record, Radio: "dish"})
	a.add(Item{State: Overlap, Why: "busy"})
	if a.State != Record || a.Radio != "dish" || a.Why != "" || len(a.Links) != 3 {
		t.Errorf("%+v", a)
	}
}

func TestPoint(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	pass := func(norad int, hours, el float64, day bool, decoder string) Ahead {
		at := now.Add(time.Duration(hours * float64(time.Hour)))
		a := Ahead{Norad: norad, Pass: orbit.Pass{AOS: at, LOS: at.Add(12 * time.Minute), MaxEl: el, Daylight: day}}
		a.add(Item{State: Record, Downlink: catalog.Downlink{Decoder: decoder}})
		return a
	}
	seen := pass(9, 1, 50, false, catalog.Audio)
	seen.Seen = &orbit.Sight{}
	unplanned := pass(1, 9, 89, true, catalog.SatDump)
	unplanned.State = ""
	ps := []Ahead{
		seen,
		pass(1, 2, 50, true, catalog.SatDump),
		pass(1, 3, 70, true, catalog.SatDump),  // the best by day
		pass(1, 4, 85, false, catalog.SatDump), // higher, but at night
		pass(2, 5, 30, true, catalog.SatDump),  // the first of a satellite not received yet
		pass(2, 6, 30, true, catalog.SatDump),
		pass(1, 30, 79, true, catalog.SatDump), // tomorrow
		unplanned,
	}
	want := []string{"visible", "", "best", "overhead", "first", "", "", ""}
	kinds := func() (out []string) {
		for i := range ps {
			k := ""
			if ps[i].Notable != nil {
				k = ps[i].Notable.Kind
			}
			ps[i].Notable = nil
			out = append(out, k)
		}
		return
	}
	Point(ps, map[int]int{1: 3}, now)
	for i, k := range kinds() {
		if k != want[i] {
			t.Errorf("pass %d: %q, want %q", i, k, want[i])
		}
	}
	// Nothing received yet: every satellite would be a first, so none is.
	Point(ps, map[int]int{}, now)
	for i, k := range kinds() {
		if k == "first" {
			t.Errorf("pass %d is a first on a new station", i)
		}
	}
}
