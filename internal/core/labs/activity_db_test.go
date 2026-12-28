// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"diphy/internal/core/booking"
	"diphy/internal/core/events"
)

// What the tasks captured, from the runs and the files on the record (on PostgreSQL, see
// watch_db_test.go).
func TestActivity(t *testing.T) {
	b := newBookingBench(t)
	mux := http.NewServeMux()
	b.s.Register(mux)
	call := caller(t, mux)
	now := time.Now().UTC().Truncate(time.Second)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	book := func(x booking.Booking, start time.Time, min int, radio, state string) (booking.Booking, booking.Run) {
		x.Start, x.Minutes, x.Zone, x.Radio = start, min, "UTC", radio
		if err := b.s.DB.Create(&x).Error; err != nil {
			t.Fatal(err)
		}
		r := booking.Run{BookingID: x.ID, Start: start, End: start.Add(time.Duration(min) * time.Minute), Radio: radio, State: state, Began: &start}
		if err := b.s.DB.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
		return x, r
	}
	file := func(at time.Time, source, kind string, hz float64, data map[string]any) {
		b.send(events.Event{Time: at, Kind: kind, Source: source, FreqHz: hz, Summary: kind, Data: events.JSON(data),
			Entity: &events.Entity{Kind: "channel", Key: source + "/x", Name: "X", Source: source}})
	}
	net, run := book(booking.Booking{Name: "Net", Tool: "receiver", FreqHz: 145.5e6, Trigger: "time"}, ago(60), 10, "sim-a", booking.Done)
	// At the same time on another radio, under the same name.
	twin, twinRun := book(booking.Booking{Name: "Net", Tool: "receiver", FreqHz: 7.1e6, Trigger: "time"}, ago(60), 10, "sim-b", booking.Done)
	old, oldRun := book(booking.Booking{Name: "Old", Tool: "receiver", FreqHz: 98e6, Trigger: "time"}, ago(300), 5, "sim-a", booking.Done)
	sat, _ := book(booking.Booking{Name: "Meteor", Tool: "satellites"}, ago(120), 12, "sim-a", booking.Done)
	band, _ := book(booking.Booking{Name: "Pagers", Tool: "observatory", LoHz: 169e6, HiHz: 170e6}, ago(30), 20, "sim-a", booking.Done)
	book(booking.Booking{Name: "Skipped", Tool: "receiver", Trigger: "time"}, ago(20), 5, "sim-a", booking.Skipped)
	book(booking.Booking{Name: "Later", Tool: "receiver", Trigger: "time"}, now.Add(time.Hour), 5, "sim-a", booking.Waiting)

	rec := func(name string, run uint, started time.Time) map[string]any {
		d := map[string]any{"url": "/tools/receiver/api/recordings/" + name, "file": name, "booking": "Net", "started": started, "seconds": 61.5, "bytes": 1000}
		if run != 0 {
			d["run"] = run
		}
		return d
	}
	file(ago(50), "receiver", "channel.recording", 145.5e6, rec("a.wav", run.ID, ago(60))) // kept as it ended
	file(ago(55), "receiver", "channel.picture", 145.5e6, rec("b.png", run.ID, ago(58)))
	file(ago(52), "receiver", "channel.recording", 7.1e6, rec("twin.wav", twinRun.ID, ago(59)))
	file(ago(57), "receiver", "channel.recording", 98e6, map[string]any{"url": "/tools/receiver/api/recordings/hand.wav", "file": "hand.wav"}) // by hand
	was := rec("old.wav", 0, ago(299))                                                                                                         // before files said their run
	was["booking"] = "Old"
	file(ago(295), "receiver", "channel.recording", 98e6, was)
	file(ago(90), "satellites", "satellite.pictures", 137.9e6, map[string]any{"pass": 7, "radio": "sim-a"}) // decoded after the pass
	file(ago(90), "satellites", "satellite.pictures", 137.1e6, map[string]any{"pass": 8, "radio": "sim-b"}) // by another radio
	iq := func(name string, more map[string]any) map[string]any {
		d := map[string]any{"url": "/tools/observatory/api/recordings/" + name, "file": name}
		for k, v := range more {
			d[k] = v
		}
		return d
	}
	file(ago(25), "observatory", "signal.recording", 169.6e6, iq("in.sigmf", nil))
	file(ago(25), "observatory", "signal.recording", 433.9e6, iq("out.sigmf", nil))
	// A watch that looks all the time: two close together, on two entries each; one much later.
	w := events.Watch{Name: "ISM", Query: "kind=rf.signal", Record: true, RecordPerHour: 6, QuietMin: 15, CreatedAt: now}
	if err := b.s.DB.Create(&w).Error; err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		at   int
		name string
	}{{500, "w1.sigmf"}, {500, "w1.sigmf"}, {470, "w2.sigmf"}, {400, "w3.sigmf"}} {
		file(ago(x.at), "observatory", "signal.recording", 433.9e6, iq(x.name, map[string]any{"recorded_for": w.ID}))
	}
	file(ago(480), "observatory", "signal.recording", 433.9e6, iq("gone.sigmf", map[string]any{"recorded_for": 999}))

	list := func(q string) (got []string, more bool) {
		t.Helper()
		var out struct {
			Activity []Activity
			More     bool
			Error    string
		}
		if code := call("GET", "/api/labs/activity"+q, nil, &out); code != 200 {
			t.Fatalf("%s: %d %s", q, code, out.Error)
		}
		for _, a := range out.Activity {
			s := fmt.Sprintf("%s/%d%d:", a.Name, a.Booking, a.Watch)
			for _, f := range a.Files {
				if f.Kind == "pass" {
					s += fmt.Sprintf(" pass %d", f.Pass)
				} else {
					s += " " + f.File
				}
			}
			if a.Total != len(a.Files) || (a.Run == nil) != (a.Watch != 0) {
				t.Errorf("%s: total %d, run %v", s, a.Total, a.Run)
			}
			got = append(got, s)
		}
		return got, out.More
	}
	is := func(q string, more bool, want ...string) {
		t.Helper()
		if got, m := list(q); fmt.Sprint(got) != fmt.Sprint(want) || m != more {
			t.Errorf("%s:\n got %q %v\nwant %q %v", q, got, m, want, more)
		}
	}
	id := func(x uint) string { return fmt.Sprint(x) }
	pagers, net2, net1, meteor, first := "Pagers/"+id(band.ID)+"0: in.sigmf", "Net/"+id(twin.ID)+"0: twin.wav", "Net/"+id(net.ID)+"0: a.wav b.png",
		"Meteor/"+id(sat.ID)+"0: pass 7", "Old/"+id(old.ID)+"0: old.wav"
	ism1, ism2 := "ISM/0"+id(w.ID)+": w1.sigmf w2.sigmf", "ISM/0"+id(w.ID)+": w3.sigmf"
	is("", false, pagers, net2, net1, meteor, first, ism2, ism1)
	is("?limit=2", true, pagers, net2)
	is("?booking="+id(net.ID), false, net1)
	is("?watch="+id(w.ID), false, ism2, ism1)
	is("?watch=999", false)

	// Only some of them. The Receiver counts what it made; the other tools' files say it.
	count := func(r booking.Run, recordings, pictures, decodes int) {
		t.Helper()
		if err := b.s.DB.Model(&booking.Run{}).Where("id = ?", r.ID).Updates(map[string]any{"recordings": recordings, "pictures": pictures, "decodes": decodes}).Error; err != nil {
			t.Fatal(err)
		}
	}
	count(run, 1, 1, 0)
	count(twinRun, 1, 0, 4)
	count(oldRun, 1, 0, 0)
	is("?task=NE", false, net2, net1)
	is("?task=%25", false) // no wildcard
	is("?tool=observatory", false, pagers, ism2, ism1)
	is("?tool=satellites,observatory&limit=2", true, pagers, meteor)
	is("?made=recording", false, net2, net1, first)
	is("?made=recording&limit=1", true, net2)
	is("?made=picture", false, net1, meteor)
	is("?made=iq", false, pagers, ism2, ism1)
	is("?made=iq&task=ism", false, ism2, ism1)
	is("?made=data", false, pagers, net2)
	is("?made=picture,iq&tool=satellites", false, meteor)
	is("?made=picture&booking="+id(twin.ID), false)
	is("?made=nothing", false)
	// Behind more runs that made nothing than are looked through at a time.
	hourly, _ := book(booking.Booking{Name: "Hourly", Tool: "satellites"}, ago(5), 1, "sim-c", booking.Done)
	many := make([]booking.Run, 2*runsPage)
	for i := range many {
		at := ago(5).Add(-time.Duration(i+1) * 10 * time.Second)
		many[i] = booking.Run{BookingID: hourly.ID, Start: at, End: at.Add(5 * time.Second), Radio: "sim-c", State: booking.Done, Began: &at}
	}
	if err := b.s.DB.Create(&many).Error; err != nil {
		t.Fatal(err)
	}
	is("?made=picture", false, net1, meteor)

	// The alerts, by the name of the task and by the tool that heard it.
	for i, x := range []struct{ task, tool string }{{"Net on air", "receiver"}, {"Planes", "aircraft"}} {
		b.send(events.Event{Time: ago(9 - i), Kind: "watch.appeared", Source: watchSource, Summary: x.task, Data: events.JSON(map[string]any{"watch": 50 + i, "watch_name": x.task}),
			Entity: &events.Entity{Kind: "channel", Key: x.tool + "/alert", Name: "X", Source: x.tool}})
	}
	for q, want := range map[string]string{"": "[Planes Net on air]", "&task=net": "[Net on air]", "&tool=aircraft": "[Planes]", "&tool=aircraft&task=net": "[]", "&task=_": "[]"} {
		var out struct{ Events []events.Event }
		got := []string{}
		if code := call("GET", "/api/labs/events?source=watch"+q, nil, &out); code != 200 {
			t.Fatalf("%s: %d", q, code)
		}
		for _, e := range out.Events {
			got = append(got, e.Summary)
		}
		if fmt.Sprint(got) != want {
			t.Errorf("alerts %s: got %v, want %s", q, got, want)
		}
	}
}

// What a run heard is counted again while more can come of it, once when it is over, and
// again when an entry is removed.
func TestCountHeardOnce(t *testing.T) {
	b := newBookingBench(t)
	now := time.Now().UTC().Truncate(time.Second)
	bk := booking.Booking{Name: "Vessels", Tool: "vessels", Start: now.Add(-24 * time.Hour), Minutes: 60, Zone: "UTC", Radio: "sim-a"}
	if err := b.s.DB.Create(&bk).Error; err != nil {
		t.Fatal(err)
	}
	heard := func(at time.Time, key string) {
		b.send(events.Event{Time: at, Kind: "vessel.new", Source: "vessels", Entity: &events.Entity{Kind: "vessel", Key: key, Name: key, Source: "vessels"}})
	}
	run := func(start time.Time) func(want int, when string) {
		r := booking.Run{BookingID: bk.ID, Start: start, End: start.Add(time.Hour), Radio: "sim-a", State: booking.Done, Began: &start}
		if err := b.s.DB.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
		return func(want int, when string) {
			t.Helper()
			runs := []booking.Run{r}
			if err := b.s.countHeard(runs); err != nil || runs[0].Decodes != want {
				t.Errorf("%s: %d heard, %v; want %d", when, runs[0].Decodes, err, want)
			}
		}
	}
	over, on := now.Add(-24*time.Hour), now.Add(-30*time.Minute)
	was, is := run(over), run(on)
	heard(over.Add(time.Minute), "vessel/1")
	heard(over.Add(2*time.Minute), "vessel/2")
	heard(on.Add(time.Minute), "vessel/1")
	was(2, "over")
	is(1, "on now")
	heard(over.Add(3*time.Minute), "vessel/3")
	heard(on.Add(2*time.Minute), "vessel/3")
	was(2, "over, kept")
	is(2, "on now, counted again")
	var e events.Entity
	if err := b.s.DB.Where("key = ?", "vessel/1").First(&e).Error; err != nil {
		t.Fatal(err)
	}
	if err := b.s.removeEntity(e, ""); err != nil {
		t.Fatal(err)
	}
	was(2, "after an entry was removed") // 2 and 3
	is(1, "on now, after an entry was removed")
}

// A device known for a while is only mentioned as still on the air, which leaves no event:
// a run counts it all the same, and only its own tool's, in its own time.
func TestCountStillHeard(t *testing.T) {
	b := newBookingBench(t)
	start := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	bk := booking.Booking{Name: "868.3 MHz", Tool: "sensors", Start: start, Minutes: 5, Zone: "UTC", Radio: "sim-a"}
	if err := b.s.DB.Create(&bk).Error; err != nil {
		t.Fatal(err)
	}
	r := booking.Run{BookingID: bk.ID, Start: start, End: start.Add(5 * time.Minute), Radio: "sim-a", State: booking.Done, Began: &start}
	if err := b.s.DB.Create(&r).Error; err != nil {
		t.Fatal(err)
	}
	say := func(at time.Duration, kind, source, key string) {
		b.send(events.Event{Time: start.Add(at), Kind: kind, Source: source, Entity: &events.Entity{Kind: "sensor", Key: key, Name: key, Source: "sensors"}})
	}
	is := func(want int, when string) {
		t.Helper()
		runs := []booking.Run{r}
		if err := b.s.countHeard(runs); err != nil || runs[0].Decodes != want {
			t.Errorf("%s: %d heard, %v; want %d", when, runs[0].Decodes, err, want)
		}
	}
	say(-time.Hour, "sensor.seen", "sensors", "sensors/a/1")
	say(-time.Minute, events.Heard, "sensors", "sensors/a/1")
	say(time.Minute, events.Heard, "vessels", "sensors/a/1") // another tool's word
	is(0, "before its time")
	say(time.Minute, events.Heard, "sensors", "sensors/a/1")
	say(2*time.Minute, events.Heard, "sensors", "sensors/a/1")
	is(1, "still on the air")
	say(3*time.Minute, "sensor.reading", "sensors", "sensors/a/1")
	is(1, "with an event too")
	say(4*time.Minute, "sensor.seen", "sensors", "sensors/b/2")
	say(6*time.Minute, events.Heard, "sensors", "sensors/c/3")
	is(2, "a new one, and one after its end")
	var n int64
	if b.s.DB.Model(&events.Event{}).Where("kind = ?", events.Heard).Count(&n); n != 0 {
		t.Errorf("%d mentions kept as events", n)
	}
	var e events.Entity
	if err := b.s.DB.Where("key = ?", "sensors/a/1").First(&e).Error; err != nil {
		t.Fatal(err)
	}
	if err := b.s.removeEntity(e, ""); err != nil {
		t.Fatal(err)
	}
	is(1, "after its entry was removed")
}
