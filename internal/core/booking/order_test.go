// SPDX-License-Identifier: AGPL-3.0-or-later

package booking

import (
	"fmt"
	"testing"
)

func TestReorder(t *testing.T) {
	yes, no := true, false
	for _, x := range []struct {
		id     uint
		first  *bool
		shared []uint
		want   string
	}{
		{5, nil, []uint{2}, "[1 2 3 4 5]"},
		{5, &no, []uint{2}, "[1 2 3 4 5]"}, // a new one is last already
		{5, &yes, []uint{2, 4}, "[1 5 2 3 4]"},
		{5, &yes, nil, "[1 2 3 4 5]"},
		{2, &yes, []uint{4}, "[1 2 3 4 5]"}, // first already
		{2, &no, []uint{1, 4}, "[1 3 4 2 5]"},
		{9, &yes, []uint{1}, "[1 2 3 4 5]"},
	} {
		if got := fmt.Sprint(Reorder([]uint{1, 2, 3, 4, 5}, x.id, x.first, x.shared)); got != x.want {
			t.Errorf("%d among %v: %s, want %s", x.id, x.shared, got, x.want)
		}
	}
}

func TestHolder(t *testing.T) {
	turn := func(place int, from, to string) Turn {
		return Turn{Booking{ID: uint(place), Place: place}, Slot{at("2026-12-26 " + from), at("2026-12-26 " + to)}}
	}
	long, pass := turn(2, "09:00", "12:00"), turn(1, "10:00", "10:10")
	for _, x := range []struct {
		why   string
		now   string
		turns []Turn
		want  int
	}{
		{"nobody", "09:30", nil, -1},
		{"a minute early for one that goes first", "09:59", []Turn{long, pass}, 1},
		{"during it", "10:05", []Turn{long, pass}, 1},
		{"one that gives way waits", "09:59", []Turn{long, turn(3, "10:00", "10:10")}, 0},
		{"and has nothing while the first is on", "10:05", []Turn{turn(3, "10:00", "10:10"), long}, 1},
		{"back to back: until its end, whoever goes first", "11:59", []Turn{long, turn(1, "12:00", "13:00")}, 0},
		{"alone, early", "09:59", []Turn{pass}, 0},
		// The one that starts as the first of the two on now ends meets only the other one.
		{"one of the two on now", "11:59", []Turn{turn(2, "11:00", "12:00"), turn(3, "11:00", "12:30"), turn(1, "12:00", "13:00")}, 0},
	} {
		if got := Holder(x.turns, at("2026-12-26 "+x.now)); got != x.want {
			t.Errorf("%s: %d, want %d", x.why, got, x.want)
		}
	}
}

func TestPlanOrder(t *testing.T) {
	now, yes, no := at("2026-12-25 12:00"), true, false
	radios := []Radio{{Name: "a", Kind: "hackrf", Online: true}}
	long := Booking{ID: 1, Place: 1, Name: "Vessels", Tool: "vessels", Radio: "a", Start: at("2026-12-26 09:00"), Minutes: 180, Repeat: Daily, Zone: "UTC"}
	pass := Booking{Name: "Pass", Tool: "satellites", Start: at("2026-12-26 10:00"), Minutes: 10}
	see := func(why string, b Booking, others []Booking, want string) {
		t.Helper()
		p := Make(b, radios, others, now)
		got := fmt.Sprintf("%s never=%v", p.Radio, p.Never)
		for _, o := range p.Overlaps {
			got += fmt.Sprintf(" %s first=%v never=%v %s-%s", o.Name, o.First, o.Never, o.Both.Start.Format("15:04"), o.Both.End.Format("15:04"))
		}
		if got != want {
			t.Errorf("%s:\n got %s\nwant %s", why, got, want)
		}
	}
	see("a new one gives way, here all the time", pass, []Booking{long}, "a never=true Vessels first=false never=false 10:00-10:10")
	pass.First = &yes
	see("asked to go first", pass, []Booking{long}, "a never=false Vessels first=true never=false 10:00-10:10")
	pass.First, pass.ID, pass.Place = nil, 2, 2
	first := pass
	first.Place = 0
	see("one that is there keeps its place", first, []Booking{long, pass}, "a never=false Vessels first=true never=false 10:00-10:10")
	pass.Radio = "a"
	see("it takes all of a shorter one", Booking{ID: 1, Place: 1, First: &yes, Name: "Vessels", Tool: "vessels", Start: long.Start, Minutes: 180}, []Booking{long, pass},
		"a never=false Pass first=true never=true 10:00-10:10")
	see("and gives way to it", Booking{ID: 1, Place: 1, First: &no, Name: "Vessels", Tool: "vessels", Start: long.Start, Minutes: 180}, []Booking{long, pass},
		"a never=false Pass first=false never=false 10:00-10:10")
	// Two together leave it nothing; one of them alone does.
	half := Booking{ID: 3, Place: 3, Name: "Half", Tool: "vessels", Radio: "a", Start: at("2026-12-26 12:00"), Minutes: 60}
	see("between them", Booking{Name: "Net", Tool: "receiver", Start: at("2026-12-26 11:30"), Minutes: 60}, []Booking{long, half}, "a never=true Vessels first=false never=false 11:30-12:00 Half first=false never=false 12:00-12:30")
	see("one of them", Booking{Name: "Net", Tool: "receiver", Start: at("2026-12-26 11:30"), Minutes: 60}, []Booking{half}, "a never=false Half first=false never=false 12:00-12:30")

	// A free radio that suits it before one in turns, and that before one with the wrong antenna.
	free := []Radio{{Name: "a", Kind: "hackrf", Online: true}, {Name: "poor", Kind: "hackrf", Online: true, Antenna: "loop"}, {Name: "b", Kind: "hackrf", Online: true, Tool: "satellites"}}
	tower := Booking{Name: "Tower", FreqHz: 118.1e6, Mode: "am", Start: at("2026-12-26 10:00"), Minutes: 10}
	if err := tower.Check(now); err != nil {
		t.Fatal(err)
	}
	if p := Make(tower, free, []Booking{long}, now); names(p) != "b a poor" || p.Radio != "b" {
		t.Errorf("order: %s", names(p))
	}
	if p := Make(tower, free[:2], []Booking{long}, now); p.Radio != "a" || len(p.Overlaps) != 1 || !p.Overlaps[0].Shared {
		t.Errorf("in turns: %+v", p)
	}
	if n := len(Shared(long, []Booking{long, pass, half}, now)); n != 1 { // back to back is not shared
		t.Errorf("%d shared", n)
	}
}
