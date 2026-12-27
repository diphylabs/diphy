// SPDX-License-Identifier: AGPL-3.0-or-later

package booking

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"diphy/internal/core/antenna"
)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestNext(t *testing.T) {
	once := Booking{Start: at("2026-12-26 14:00"), Minutes: 20}
	if s, ok := once.Next(at("2026-12-26 14:19")); !ok || !s.Start.Equal(once.Start) {
		t.Errorf("during it: %v %v", s, ok)
	}
	if _, ok := once.Next(at("2026-12-26 14:20")); ok {
		t.Error("once, and over: it is on again")
	}
	daily := Booking{Start: at("2026-12-26 14:00"), Minutes: 20, Repeat: Daily, Zone: "UTC"}
	if s, _ := daily.Next(at("2026-12-28 14:20")); !s.Start.Equal(at("2026-12-29 14:00")) {
		t.Errorf("daily: %v", s)
	}
	if s, _ := daily.Next(at("2027-12-28 13:00")); !s.Start.Equal(at("2027-12-28 14:00")) {
		t.Errorf("a year on: %v", s)
	}
	// Past midnight: yesterday's is still on.
	night := Booking{Start: at("2026-12-26 23:50"), Minutes: 30, Repeat: Daily, Zone: "UTC"}
	if s, _ := night.Next(at("2026-12-28 00:10")); !s.Start.Equal(at("2026-12-27 23:50")) {
		t.Errorf("past midnight: %v", s)
	}
	// 20:00 in Brussels is 19:00 UTC in winter and 18:00 UTC in summer.
	net := Booking{Start: at("2027-03-24 19:00"), Minutes: 60, Repeat: Weekly, Zone: "Europe/Brussels"}
	if s, _ := net.Next(at("2027-03-25 00:00")); !s.Start.Equal(at("2027-03-31 18:00")) {
		t.Errorf("a weekly net over the clock change: %v", s)
	}
	net.Zone = "UTC"
	if s, _ := net.Next(at("2027-03-25 00:00")); !s.Start.Equal(at("2027-03-31 19:00")) {
		t.Errorf("a weekly broadcast in UTC: %v", s)
	}
}

// Every so many minutes or hours, from the first start on.
func TestEvery(t *testing.T) {
	b := Booking{Start: at("2027-03-27 22:00"), Minutes: 10, Repeat: "90m", Zone: "Europe/Brussels"}
	for from, want := range map[string]string{
		"2027-03-27 12:00": "2027-03-27 22:00", // before the first
		"2027-03-27 22:09": "2027-03-27 22:00", // during it
		"2027-03-27 22:10": "2027-03-27 23:30", // as it ends
		"2027-03-27 23:39": "2027-03-27 23:30",
		"2027-03-28 03:00": "2027-03-28 04:00", // over the clock change
	} {
		if s, ok := b.Next(at(from)); !ok || !s.Start.Equal(at(want)) || s.End.Sub(s.Start) != 10*time.Minute {
			t.Errorf("from %s: %v, want %s", from, s, want)
		}
	}
	if s := b.Slots(at("2027-03-27 22:00"), at("2027-03-28 22:00"), 100); len(s) != 16 {
		t.Errorf("%d in a day", len(s))
	}

	now := at("2026-12-25 12:00")
	for repeat, want := range map[string]string{"5m": "5m", "90m": "90m", "120m": "2h", "6h": "6h", "168h": "168h",
		"4m": "", "0m": "", "169h": "", "-5m": "", "1.5h": "", "6": "", "h": "", "6h ": "", "3d": "", "999999h": ""} {
		b := Booking{Tool: "observatory", Start: at("2026-12-26 14:00"), Minutes: 4, Repeat: repeat}
		if err := b.Check(now); (err == nil) != (want != "") || err == nil && b.Repeat != want {
			t.Errorf("%q: %q, %v", repeat, b.Repeat, err)
		}
	}
	for minutes, ok := range map[int]bool{59: true, 60: false, 61: false} { // it ends before it starts again
		b := Booking{Tool: "observatory", Start: at("2026-12-26 14:00"), Minutes: minutes, Repeat: "1h"}
		if err := b.Check(now); (err == nil) != ok {
			t.Errorf("%d minutes every hour: %v", minutes, err)
		}
	}
}

// Until when a repeat goes on.
func TestUntil(t *testing.T) {
	now := at("2026-12-26 12:00")
	for _, c := range []struct {
		start, repeat, zone, until string
		times                      int
		last                       string
	}{
		{"2026-12-26 14:00", "20m", "UTC", "2026-12-26 15:00", 3, "2026-12-26 14:40"}, // not at 15:00
		{"2026-12-26 14:00", "20m", "UTC", "2026-12-26 15:01", 4, "2026-12-26 15:00"}, // it began, so it ends
		{"2026-12-26 14:00", "20m", "UTC", "2026-12-26 14:01", 1, "2026-12-26 14:00"},
		{"2026-12-26 14:00", Daily, "UTC", "2027-01-02 14:00", 7, "2027-01-01 14:00"},
		{"2026-12-26 14:00", Weekly, "UTC", "2027-01-02 23:59", 2, "2027-01-02 14:00"},
		{"2027-03-26 19:00", Daily, "Europe/Brussels", "2027-03-28 18:30", 3, "2027-03-28 18:00"}, // the clock changed
		{"2027-10-29 18:00", Daily, "Europe/Brussels", "2027-10-31 18:30", 2, "2027-10-30 18:00"}, // and back
	} {
		until := at(c.until)
		b := Booking{Tool: "observatory", Start: at(c.start), Minutes: 10, Repeat: c.repeat, Zone: c.zone, Until: &until}
		if err := b.Check(now); err != nil {
			t.Fatal(c, err)
		}
		last, n, ok := b.Last()
		if !ok || n != c.times || !last.Start.Equal(at(c.last)) {
			t.Errorf("%v: %d times, the last %v", c, n, last)
		}
		all := b.Slots(now, now.AddDate(2, 0, 0), 1000)
		if len(all) != n || all[n-1] != last {
			t.Errorf("%v: %d slots, the last %v", c, len(all), all[len(all)-1])
		}
		if s, ok := b.Next(last.End.Add(-time.Second)); !ok || s != last {
			t.Errorf("%v: during the last: %v %v", c, s, ok)
		}
		if s, ok := b.Next(last.End); ok {
			t.Errorf("%v: goes on: %v", c, s)
		}
		// Its radio is free for others from then on.
		if _, _, met := Meet(b, Booking{Start: last.Start.Add(b.step()), Minutes: 10}, now); met {
			t.Errorf("%v: still has its radio", c)
		}
	}

	b := Booking{Tool: "observatory", Start: at("2026-12-26 14:00"), Minutes: 10, Repeat: "1h"}
	if _, _, ok := b.Last(); ok {
		t.Error("one that goes on has a last time")
	}
	for until, ok := range map[string]bool{"2026-12-26 14:00": false, "2026-12-26 13:00": false, "2026-12-26 14:01": true, "2040-01-01 00:00": false} {
		b, u := b, at(until)
		b.Until = &u
		if err := b.Check(now); (err == nil) != ok {
			t.Errorf("until %s: %v", until, err)
		}
	}
	u := at("2026-12-26 11:30") // it stopped
	b.Start, b.Until = at("2026-12-26 09:00"), &u
	if b.Check(now) == nil {
		t.Error("one that is over: accepted")
	}
	b.Start, b.Repeat = at("2026-12-26 14:00"), Once
	if err := b.Check(now); err != nil || b.Until != nil {
		t.Errorf("once: %v until %v", err, b.Until)
	}
}

func TestMeetEvery(t *testing.T) {
	now := at("2026-12-25 12:00")
	hourly := Booking{Start: at("2026-12-26 00:00"), Minutes: 10, Repeat: "1h"}
	for _, c := range []struct {
		name string
		b    Booking
		want string // when b's slot that meets it starts ("": none)
	}{
		{"half past, every hour", Booking{Start: at("2026-12-26 00:30"), Minutes: 30, Repeat: "1h"}, ""},
		{"half past, for longer", Booking{Start: at("2026-12-26 00:30"), Minutes: 31, Repeat: "1h"}, "2026-12-26 00:30"},
		{"every 50 minutes", Booking{Start: at("2026-12-26 00:10"), Minutes: 5, Repeat: "50m"}, "2026-12-26 01:00"},
		{"every day in between", Booking{Start: at("2026-12-26 14:10"), Minutes: 50, Repeat: Daily, Zone: "UTC"}, ""},
		{"every day at one of them", Booking{Start: at("2026-12-26 14:55"), Minutes: 10, Repeat: Daily, Zone: "UTC"}, "2026-12-26 14:55"},
		{"once, in months", Booking{Start: at("2027-06-01 09:05"), Minutes: 1}, "2027-06-01 09:05"},
	} {
		_, s, ok := Meet(hourly, c.b, now)
		if ok != (c.want != "") || ok && !s.Start.Equal(at(c.want)) {
			t.Errorf("%s: %v %v", c.name, s, ok)
		}
		if _, _, back := Meet(c.b, hourly, now); back != ok {
			t.Errorf("%s: not the same the other way round", c.name)
		}
	}
}

// Against looking at every minute: what Meet jumps over must not be a meeting.
func TestMeetEveryMinute(t *testing.T) {
	now := at("2026-12-26 00:00")
	rnd := rand.New(rand.NewPCG(1, 2))
	repeats := []string{"5m", "7m", "12m", "45m", "1h", "90m", "2h", "5h", Daily}
	for range 400 {
		var two [2]Booking
		for i := range two {
			b := Booking{Start: now.Add(time.Duration(rnd.IntN(300)) * time.Minute), Repeat: repeats[rnd.IntN(len(repeats))], Zone: "UTC"}
			b.Minutes = 1 + rnd.IntN(max(4, b.every()/3))
			if rnd.IntN(3) == 0 {
				u := b.Start.Add(time.Duration(1+rnd.IntN(600)) * time.Minute)
				b.Until = &u
			}
			for s, n := now, rnd.IntN(4); n > 0; n-- { // the first few are left out
				x, ok := b.Next(s)
				if !ok {
					break
				}
				b.Off, s = append(b.Off, x.Start), x.End
			}
			two[i] = b
		}
		on := func(b Booking, t time.Time) bool {
			s, ok := b.nextOn(t)
			return ok && !s.Start.After(t)
		}
		var want time.Time
		for m := now; m.Before(now.AddDate(0, 0, 8)); m = m.Add(time.Minute) {
			if on(two[0], m) && on(two[1], m) {
				want = m
				break
			}
		}
		sa, sb, ok := Meet(two[0], two[1], now)
		if ok != !want.IsZero() || ok && !later(sa.Start, sb.Start).Equal(want) {
			t.Fatalf("%+v\n%+v\n%v: %v %v, want %v", two[0], two[1], ok, sa, sb, want)
		}
	}
}

// The worst there is: two every few minutes that never meet, with a day of them over.
func BenchmarkMeet(b *testing.B) {
	now := at("2026-12-27 00:00")
	x := Booking{Start: at("2026-12-26 00:00"), Minutes: 1, Repeat: "5m"}
	y := Booking{Start: at("2026-12-26 00:02"), Minutes: 1, Repeat: "5m"}
	d := Booking{Start: at("2026-12-26 00:03"), Minutes: 1, Repeat: Daily, Zone: "Europe/Brussels"}
	for i := range 288 {
		x.Off = append(x.Off, x.Start.Add(time.Duration(i)*5*time.Minute))
	}
	for b.Loop() {
		Meet(x, y, now)
		Meet(x, d, now)
	}
}

func TestMeet(t *testing.T) {
	now := at("2026-12-25 12:00")
	fax := Booking{Start: at("2026-12-26 14:00"), Minutes: 20, Repeat: Daily, Zone: "UTC"}
	for _, c := range []struct {
		name string
		b    Booking
		want bool
	}{
		{"the same time once", Booking{Start: at("2027-02-01 14:10"), Minutes: 5}, true},
		{"right after", Booking{Start: at("2027-02-01 14:20"), Minutes: 5}, false},
		{"right before", Booking{Start: at("2027-02-01 13:55"), Minutes: 5}, false},
		{"before the fax began", Booking{Start: at("2026-12-25 14:00"), Minutes: 20}, false},
		{"weekly at another hour", Booking{Start: at("2026-12-27 09:00"), Minutes: 60, Repeat: Weekly, Zone: "UTC"}, false},
		// 16:00 in Brussels: 15:00 UTC in winter, and 14:00 UTC, with the fax, in summer.
		{"a local net that meets it only in summer", Booking{Start: at("2026-12-27 15:00"), Minutes: 20, Repeat: Daily, Zone: "Europe/Brussels"}, true},
	} {
		sa, sb, ok := Meet(fax, c.b, now)
		if ok != c.want {
			t.Errorf("%s: %v (%v, %v)", c.name, ok, sa, sb)
		}
		if _, _, back := Meet(c.b, fax, now); back != ok {
			t.Errorf("%s: not the same the other way round", c.name)
		}
	}
}

func TestCheck(t *testing.T) {
	now := at("2026-12-25 12:00")
	good := Booking{FreqHz: 7878.1e3, Mode: "USB", Decoder: "fax", Start: at("2026-12-26 14:00"), Minutes: 20}
	b := good
	if err := b.Check(now); err != nil || b.Mode != "usb" || b.Trigger != AtTime || b.Zone != "UTC" || b.Name != "7.8781 MHz FAX" {
		t.Fatalf("%+v: %v", b, err)
	}
	for name, change := range map[string]func(*Booking){
		"past":          func(b *Booking) { b.Start = at("2026-12-25 11:00") },
		"far off":       func(b *Booking) { b.Start = at("2028-12-25 11:00") },
		"no frequency":  func(b *Booking) { b.FreqHz = 0 },
		"not a number":  func(b *Booking) { b.FreqHz = math.NaN() },
		"no mode":       func(b *Booking) { b.Mode = "" },
		"mode":          func(b *Booking) { b.Mode = "../x" },
		"decoder":       func(b *Booking) { b.Decoder = "a b" },
		"passband":      func(b *Booking) { b.LowHz, b.HighHz = 3000, 300 },
		"too long":      func(b *Booking) { b.Minutes = 241 },
		"no time":       func(b *Booking) { b.Minutes = 0 },
		"repeat":        func(b *Booking) { b.Repeat = "hourly" },
		"trigger":       func(b *Booking) { b.Trigger = "moon" },
		"zone":          func(b *Booking) { b.Zone = "Mars/Olympus" },
		"server's zone": func(b *Booking) { b.Zone = "Local" },
		"name":          func(b *Booking) { b.Name = strings.Repeat("x", 65) },
	} {
		b := good
		change(&b)
		if b.Check(now) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A repeat that began in the past goes on.
	b = good
	b.Start, b.Repeat = at("2026-12-01 14:00"), Daily
	if err := b.Check(now); err != nil {
		t.Error(err)
	}
}

func names(p Plan) string {
	var s []string
	for _, o := range p.Options {
		s = append(s, o.Radio)
	}
	return strings.Join(s, " ")
}

func TestPlanPicksTheAntenna(t *testing.T) {
	now := at("2026-12-25 12:00")
	fax := Booking{Name: "Hamburg fax", FreqHz: 7878.1e3, Mode: "usb", Decoder: "fax", Start: at("2026-12-26 14:00"), Minutes: 20}
	if err := fax.Check(now); err != nil {
		t.Fatal(err)
	}
	radios := []Radio{
		{Name: "rtl-adsb", Kind: "rtlsdr", Online: true, Antenna: "adsb", Tool: "aircraft", ToolName: "Aircraft"},
		{Name: "hackrf", Kind: "hackrf", Online: true},
		{Name: "rtl-v4", Kind: "rtlsdr", Online: true, Antenna: "loop", Tool: "observatory", ToolName: "Observatory"},
		{Name: "sim", Kind: "diphysim", Online: true},
	}
	// The one with the HF antenna, though another is free and untagged.
	p := Make(fax, radios, nil, now)
	if p.Radio != "rtl-v4" || p.Problem != "" || names(p) != "rtl-v4 hackrf sim rtl-adsb" {
		t.Fatalf("%+v", p)
	}
	if o := p.Options[3]; !strings.Contains(o.Why, "Blog V4") || o.Fit != antenna.Poor {
		t.Errorf("an RTL-SDR with an ADS-B antenna on HF: %+v", o)
	}
	// VHF: that loop does not do it, so not by itself, but someone may insist.
	air := Booking{Name: "Tower", FreqHz: 118.1e6, Mode: "am", Start: fax.Start, Minutes: 60}
	if err := air.Check(now); err != nil {
		t.Fatal(err)
	}
	if p := Make(air, radios[2:3], nil, now); p.Radio != "" || p.Problem == "" {
		t.Errorf("booked on a poor antenna unasked: %+v", p)
	}
	air.Radio = "rtl-v4"
	if p := Make(air, radios, nil, now); p.Radio != "rtl-v4" || p.Problem != "" {
		t.Errorf("picked by hand: %+v", p)
	}
	air.Radio = "gone"
	if p := Make(air, radios, nil, now); p.Radio != "" || p.Problem == "" {
		t.Errorf("a radio that is gone: %+v", p)
	}
	if p := Make(fax, nil, nil, now); p.Problem == "" {
		t.Error("no radios, no problem")
	}
	// Free before borrowed, and Satellites last.
	same := []Radio{{Name: "s", Kind: "hackrf", Online: true, Tool: "satellites"}, {Name: "o", Kind: "hackrf", Online: true, Tool: "observatory"},
		{Name: "r", Kind: "hackrf", Online: true, Tool: "receiver"}, {Name: "free", Kind: "hackrf", Online: true}, {Name: "off", Kind: "hackrf"}}
	if p := Make(fax, same, nil, now); names(p) != "free r o s off" {
		t.Errorf("order: %s", names(p))
	}
}

func TestPlanOverlaps(t *testing.T) {
	now := at("2026-12-25 12:00")
	radios := []Radio{{Name: "a", Kind: "hackrf", Online: true}, {Name: "b", Kind: "hackrf", Online: true}}
	fax := Booking{ID: 1, Name: "Fax", FreqHz: 7.878e6, Mode: "usb", Radio: "a", Start: at("2026-12-26 14:00"), Minutes: 20, Repeat: Daily, Zone: "UTC"}
	net := Booking{Name: "Net", FreqHz: 145.5e6, Mode: "nfm", Start: at("2026-12-28 14:10"), Minutes: 30}
	p := Make(net, radios, []Booking{fax}, now)
	if p.Radio != "b" || len(p.Overlaps) != 1 || p.Overlaps[0].ID != 1 || !p.Overlaps[0].Start.Equal(at("2026-12-28 14:00")) {
		t.Fatalf("%+v", p)
	}
	if p.Overlaps[0].Shared || p.Options[1].Busy != "“Fax” is on it then" {
		t.Errorf("on another radio: %+v", p)
	}
	net.Radio = "a" // one radio, in turns
	if p := Make(net, radios, []Booking{fax}, now); p.Radio != "a" || !p.Overlaps[0].Shared || p.Overlaps[0].First || p.Never || !p.Overlaps[0].Both.End.Equal(at("2026-12-28 14:20")) {
		t.Errorf("%+v", p)
	}
	net.Radio, net.Start = "a", at("2026-12-28 14:20") // back to back is fine
	if p := Make(net, radios, []Booking{fax}, now); p.Radio != "a" || len(p.Overlaps) != 0 {
		t.Errorf("back to back: %+v", p)
	}
	// Changing a booking is not an overlap with itself.
	if p := Make(fax, radios, []Booking{fax}, now); p.Radio != "a" || len(p.Overlaps) != 0 {
		t.Errorf("with itself: %+v", p)
	}
}

// Other tools are booked for bands, not for a frequency.
func TestPlanOtherTools(t *testing.T) {
	now := at("2026-12-25 12:00")
	b := Booking{Tool: "observatory", Name: "FM", Start: at("2026-12-26 14:00"), Minutes: 600, FreqHz: 99e6, Mode: "wfm"}
	if err := b.Check(now); err != nil || b.FreqHz != 0 || b.Mode != "" {
		t.Fatalf("%+v: %v", b, err)
	}
	b.Bands = []antenna.Range{{Lo: 88e6, Hi: 108e6}}
	radios := []Radio{
		{Name: "loop", Kind: "hackrf", Online: true, Antenna: "loop"},
		{Name: "rtl", Kind: "rtlsdr", Online: true, Antenna: "discone", Tool: "vessels", ToolName: "Vessels"},
	}
	p := Make(b, radios, nil, now)
	if p.Radio != "rtl" || p.Options[1].Fit != antenna.Poor || !strings.Contains(strings.Join(p.Options[1].Notes, " "), "88 MHz to 108 MHz") {
		t.Fatalf("%+v", p)
	}
	b.Bands = []antenna.Range{{Lo: 100e6, Hi: 2000e6}} // more than an RTL-SDR reaches
	if p := Make(b, radios, nil, now); p.Options[len(p.Options)-1].Why == "" && p.Radio == "rtl" {
		t.Errorf("out of reach: %+v", p)
	}
	b.Bands = nil // nobody knows where it listens: no word on the antenna
	if p := Make(b, radios, nil, now); p.Radio == "" || p.Options[0].Fit != antenna.Unknown {
		t.Errorf("unknown bands: %+v", p)
	}
	b.Minutes = 24*60 + 1
	if b.Check(now) == nil {
		t.Error("longer than a day: accepted")
	}
}

// A band recorded whole needs a radio that takes in all of it at once.
func TestPlanWholeBand(t *testing.T) {
	now := at("2026-12-25 12:00")
	b := Booking{Tool: "observatory", Name: "LTE", Start: at("2026-12-26 14:00"), Minutes: 10, Whole: true}
	if err := b.Check(now); err != nil {
		t.Fatal(err)
	}
	radios := []Radio{
		{Name: "rtl", Kind: "rtlsdr", Online: true, Antenna: "discone"},
		{Name: "hackrf", Kind: "hackrf", Online: true, Antenna: "discone"},
	}
	b.Bands = []antenna.Range{{Lo: 801e6, Hi: 811e6}}
	p := Make(b, radios, nil, now)
	if p.Radio != "hackrf" || p.Options[1].Why != "it records at most 2 MHz at once, and the band is 10 MHz wide" {
		t.Errorf("10 MHz: %+v", p)
	}
	b.Bands = []antenna.Range{{Lo: 791e6, Hi: 821e6}}
	if p := Make(b, radios, nil, now); p.Radio != "" {
		t.Errorf("30 MHz: %+v", p)
	}
	b.Whole = false
	if p := Make(b, radios, nil, now); p.Radio == "" {
		t.Errorf("only watched: %+v", p)
	}
}

func TestSlots(t *testing.T) {
	b := Booking{Start: at("2026-12-26 14:00"), Minutes: 20, Repeat: Daily, Zone: "UTC"}
	s := b.Slots(at("2026-12-27 14:10"), at("2026-12-30 14:00"), 10)
	if len(s) != 3 || !s[0].Start.Equal(at("2026-12-27 14:00")) {
		t.Errorf("%v", s)
	}
	if s := b.Slots(at("2026-12-27 14:10"), at("2027-12-30 14:00"), 10); len(s) != 10 {
		t.Errorf("not limited: %d", len(s))
	}
}

// A time that was stopped or skipped leaves the radio free: the next one does not.
func TestMeetOff(t *testing.T) {
	daily := Booking{Start: at("2026-12-26 14:00"), Minutes: 20, Repeat: Daily, Zone: "UTC"}
	once := Booking{Start: at("2026-12-26 14:10"), Minutes: 20}
	now := at("2026-12-26 12:00")
	if _, _, ok := Meet(once, daily, now); !ok {
		t.Fatal("they are on at the same time")
	}
	daily.Off = []time.Time{at("2026-12-26 14:00")}
	if _, _, ok := Meet(once, daily, now); ok {
		t.Error("the one left out still counts")
	}
	once.Repeat, once.Zone = Daily, "UTC"
	if _, s, ok := Meet(once, daily, now); !ok || !s.Start.Equal(at("2026-12-27 14:00")) {
		t.Errorf("the day after: %v %v", s, ok)
	}
}

// Where an antenna works, by its tag or by the operator's word.
func TestFit(t *testing.T) {
	for _, c := range []struct {
		id, ranges string
		hz         float64
		want       antenna.Fit
	}{
		{"", "", 145e6, antenna.Unknown},
		{"gone", "", 145e6, antenna.Unknown}, // a type no longer in the list
		{"loop", "", 518e3, antenna.Good},
		{"wire", "", 518e3, antenna.Poor},
		{"wire", "300k-30M", 518e3, antenna.Good}, // the operator knows their wire better
		{"dual-band", "", 145.5e6, antenna.Good},
		{"dual-band", "", 433.92e6, antenna.Good},
		{"dual-band", "", 156.8e6, antenna.Poor},
		{"adsb", "", 7.88e6, antenna.Poor},
		{"other", "50 MHz - 54 MHz", 51e6, antenna.Good},
	} {
		if got := fitOf(Radio{Antenna: c.id, AntennaRanges: c.ranges}, []antenna.Range{{Lo: c.hz, Hi: c.hz}}); got != c.want {
			t.Errorf("fitOf(%q, %q, %g) = %s, want %s", c.id, c.ranges, c.hz, got, c.want)
		}
	}
}
