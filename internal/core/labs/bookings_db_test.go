// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"diphy/internal/core/booking"
	"diphy/internal/core/broker"
	"diphy/internal/core/events"
	"diphy/internal/core/models"
	"diphy/internal/core/sdr"
)

func newBookingBench(t *testing.T) *watchBench {
	b := newWatchBench(t)
	if err := MigrateBookings(b.s.DB); err != nil {
		t.Fatal(err)
	}
	if err := b.s.DB.Exec("TRUNCATE bookings, booking_runs RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatal(err)
	}
	b.s.Events.OnHeard(b.s.NoteHeard)
	return b
}

// caller calls the API: it sends body and reads the answer into out.
func caller(t *testing.T, h http.Handler) func(method, path string, body, out any) int {
	return func(method, path string, body, out any) int {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(raw)))
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
			}
		}
		return w.Code
	}
}

// Bookings from the API to the loan and the Receiver's report, on PostgreSQL (see
// watch_db_test.go for the database these tests may empty).
func TestBookings(t *testing.T) {
	s := newBookingBench(t).s
	s.Broker = broker.New(nil)
	found := []broker.Found{{Kind: "hackrf", Serial: "0a", Args: "driver=remote"}, {Kind: "hackrf", Serial: "0b", Args: "driver=remote"}}
	if err := s.Broker.Discovered(models.RadioHost{ID: 1, Name: "shack"}, found, true); err != nil {
		t.Fatal(err)
	}
	s.Broker.Assign("hackrf-0a", "observatory")
	s.Broker.Assign("hackrf-0b", "observatory")
	s.Broker.Tag("hackrf-0b", "loop", "")
	mux := http.NewServeMux()
	s.Register(mux)
	call := caller(t, mux)

	start := time.Now().UTC().Truncate(time.Second).Add(30 * time.Second)
	fax := map[string]any{"name": "Fax", "freq_hz": 7878100, "mode": "usb", "decoder": "fax", "start": start, "minutes": 20, "repeat": "daily"}
	var b BookingView
	if code := call("POST", "/api/labs/bookings", fax, &b); code != 200 || b.Radio != "hackrf-0b" || b.Next == nil {
		t.Fatalf("%d %+v", code, b)
	}
	// Another at the same time needs a yes, and gets the other radio.
	net := map[string]any{"name": "Net", "freq_hz": 14300000, "mode": "usb", "start": start, "minutes": 10}
	var no struct {
		Error string
		Plan  booking.Plan
	}
	if code := call("POST", "/api/labs/bookings", net, &no); code != 409 || no.Plan.Radio != "hackrf-0a" || len(no.Plan.Overlaps) != 1 {
		t.Fatalf("%d %+v", code, no)
	}
	net["accept"] = []uint{no.Plan.Overlaps[0].ID}
	var b2 BookingView
	if code := call("POST", "/api/labs/bookings", net, &b2); code != 200 || b2.Radio != "hackrf-0a" {
		t.Fatalf("%d %+v", code, b2)
	}

	// Within the minute before, the radios are the Receiver's.
	if err := s.bookingPass(time.Now()); err != nil {
		t.Fatal(err)
	}
	got := s.assigned("receiver")
	if len(got) != 2 || got[1].Booking == nil || got[1].Booking.Name != "Fax" || !got[1].Booking.Start.Equal(start) || len(s.assigned("observatory")) != 0 {
		t.Fatalf("lent: %+v", got)
	}
	run := got[1].Booking.Run
	if err := s.bookingPass(time.Now()); err != nil || s.assigned("receiver")[1].Booking.Run != run {
		t.Fatalf("a second look made another run: %v", err)
	}
	path := fmt.Sprintf("/api/labs/runs/%d", run)
	for _, rep := range []booking.Report{{State: "recording", Decodes: 2}, {State: "recording", Decodes: 3, Pictures: 1, File: "/x.png"}} {
		if code := call("POST", path, rep, nil); code != 204 {
			t.Fatalf("report: %d", code)
		}
	}
	list := func() (v []BookingView) {
		var out struct{ Bookings []BookingView }
		call("GET", "/api/labs/bookings", nil, &out)
		return out.Bookings
	}
	if l := list(); len(l) != 2 || l[0].Last == nil || l[0].Last.Decodes != 5 || l[0].Last.Pictures != 1 || l[0].Last.File != "/x.png" {
		t.Fatalf("%+v", l)
	}
	// Done: the radio goes back before the end.
	call("POST", path, booking.Report{State: "done"}, nil)
	if err := s.bookingPass(time.Now()); err != nil || len(s.assigned("observatory")) != 1 {
		t.Fatalf("not back after it was done: %v", err)
	}
	// Deleted while it is on: the radio goes back at once, and there is nothing to report on.
	other := s.assigned("receiver")[0].Booking.Run
	if code := call("DELETE", fmt.Sprintf("/api/labs/bookings/%d", b2.ID), nil, nil); code != 204 || len(s.assigned("observatory")) != 2 {
		t.Fatalf("deleted: %d", code)
	}
	if code := call("POST", fmt.Sprintf("/api/labs/runs/%d", other), booking.Report{State: "done"}, nil); code != 404 {
		t.Errorf("report on a deleted booking: %d", code)
	}
	// Tomorrow's, with nobody to run it, is missed once its time has passed.
	if err := s.bookingPass(start.Add(24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.bookingPass(start.Add(24*time.Hour + 20*time.Minute + bookingGrace + time.Second)); err != nil {
		t.Fatal(err)
	}
	if l := list(); len(l) != 1 || l[0].Last.State != booking.Missed || l[0].Last.Note == "" {
		t.Fatalf("%+v", l[0].Last)
	}
}

// One radio through a day: a concert, vessels right after it, then the tool it is to
// stay with. Each tool gets it with the booking's settings.
func TestBookingChain(t *testing.T) {
	bench := newBookingBench(t)
	s := bench.s
	s.tools = map[string]*registration{}
	for _, x := range []Tool{{ID: "receiver", Name: "Receiver"}, {ID: "vessels", Name: "Vessels", Covers: "161.9M-162.1M", RadioSettings: []Field{{Key: "location"}, {Key: "gain"}}},
		{ID: "observatory", Name: "Observatory", RadioSettings: []Field{{Key: "ranges", Label: "Ranges"}, {Key: "gain"}}}} {
		s.tools[x.ID] = &registration{tool: x, beat: time.Now().Add(time.Hour)}
	}
	s.Broker = broker.New(nil)
	if err := s.Broker.Discovered(models.RadioHost{ID: 1, Name: "shack"}, []broker.Found{{Kind: "hackrf", Serial: "0a"}, {Kind: "hackrf", Serial: "0b"}}, true); err != nil {
		t.Fatal(err)
	}
	s.Broker.Assign("hackrf-0a", "observatory")
	s.Broker.Assign("hackrf-0b", "vessels")
	own, place := `{"ranges":"24M-2000M","gain":"10"}`, `{"location":"52,4"}`
	s.Broker.Configure("hackrf-0a", nil, &own)
	s.Broker.Configure("hackrf-0b", nil, &place)
	mux := http.NewServeMux()
	s.Register(mux)
	call := caller(t, mux)

	start := time.Now().UTC().Truncate(time.Second)
	concert := map[string]any{"name": "Concert", "freq_hz": 99.1e6, "mode": "wfm", "start": start, "minutes": 60, "radio": "hackrf-0a"}
	ships := map[string]any{"tool": "vessels", "start": start.Add(time.Hour), "minutes": 120, "radio": "hackrf-0a", "then": "vessels"}
	var a, v BookingView
	if code := call("POST", "/api/labs/bookings", concert, &a); code != 200 {
		t.Fatal(code)
	}
	if code := call("POST", "/api/labs/bookings", ships, &v); code != 200 || v.Name != "Vessels" || v.LoHz != 161.9e6 {
		t.Fatalf("right after it: %d %+v", code, v)
	}
	for why, bad := range map[string]map[string]any{
		"a tool without radios": {"tool": "logbook"}, "no such tool": {"tool": "x"}, "no such setting": {"tool": "vessels", "settings": map[string]string{"x": "1"}},
		"nowhere to listen": {"tool": "observatory"}, "not a range": {"tool": "observatory", "settings": map[string]string{"ranges": "88M"}}, "then nobody": {"tool": "vessels", "then": "x"},
	} {
		bad["start"], bad["minutes"] = start.Add(24*time.Hour), 10
		if code := call("POST", "/api/labs/bookings/plan", bad, nil); code != 400 {
			t.Errorf("%s: %d", why, code)
		}
	}

	pass := func(at time.Time) {
		t.Helper()
		if err := s.bookingPass(at); err != nil {
			t.Fatal(err)
		}
	}
	// A minute before the vessels' time the concert still has the radio.
	pass(start.Add(59*time.Minute + 30*time.Second))
	if got := s.assigned("receiver"); len(got) != 1 || got[0].Booking.Name != "Concert" {
		t.Fatalf("during the concert: %+v", got)
	}
	// It runs over: half an hour more is not free, but it can be shorter, and that reaches the run.
	concert["minutes"] = 90
	if code := call("PUT", fmt.Sprintf("/api/labs/bookings/%d", a.ID), concert, nil); code != 409 {
		t.Errorf("longer than there is room for: %d", code)
	}
	concert["minutes"], concert["then"] = 50, ""
	if code := call("PUT", fmt.Sprintf("/api/labs/bookings/%d", a.ID), concert, nil); code != 200 {
		t.Errorf("shorter while it is on: %d", code)
	}
	concert["freq_hz"] = 100e6
	if code := call("PUT", fmt.Sprintf("/api/labs/bookings/%d", a.ID), concert, nil); code != 409 {
		t.Errorf("another station while it is on: %d", code)
	}
	s.DB.Exec("UPDATE bookings SET start = start - interval '1 hour'") // the vessels' time
	s.DB.Exec("UPDATE booking_runs SET start = start - interval '1 hour', \"end\" = \"end\" - interval '1 hour'")
	pass(time.Now())
	got := s.assigned("vessels")
	if len(got) != 2 || got[0].Settings["location"] != "52,4" || got[0].Settings["ranges"] != "" || got[0].Booking.Name != "Vessels" {
		t.Fatalf("vessels' turn: %+v", got)
	}
	// The tool says how it does; what it hears is counted from the record.
	s.Broker.Acquire("hackrf-0a", "vessels", "")
	s.Broker.Report("vessels", []sdr.Status{{Name: "hackrf-0a", State: "decoding", LastRow: time.Now()}})
	pass(time.Now())
	bench.send(events.Event{Time: time.Now(), Kind: "vessel.new", Source: "vessels", Entity: &events.Entity{Kind: "vessel", Key: "v/1", Source: "vessels"}})
	view := func() (out struct {
		Bookings []BookingView
		Slots    []BookedSlot
	}) {
		call("GET", "/api/labs/bookings?from="+start.Add(-3*time.Hour).Format(time.RFC3339)+"&to="+start.Add(20*time.Hour).Format(time.RFC3339), nil, &out)
		return
	}
	x := view()
	if l := x.Bookings[1].Last; l == nil || l.State != booking.Listening || l.Decodes != 1 || l.Began == nil {
		t.Fatalf("%+v", l)
	}
	if len(x.Slots) != 2 || x.Slots[1].Run == nil || x.Slots[1].Radio != "hackrf-0a" {
		t.Fatalf("%+v", x.Slots)
	}
	// Stopped by hand, it goes where it is to stay.
	if code := call("POST", fmt.Sprintf("/api/labs/bookings/%d/skip", v.ID), map[string]any{"start": x.Slots[1].Start}, nil); code != 204 {
		t.Fatalf("stop: %d", code)
	}
	pass(time.Now())
	if l := view().Bookings[1].Last; l.State != booking.Done {
		t.Errorf("stopped: %+v", l)
	}
	for _, d := range s.Broker.Devices() {
		if d.AssignedTo != "vessels" || d.Loan != nil {
			t.Errorf("handed over: %s %q %+v", d.Name, d.AssignedTo, d.Loan)
		}
	}
	// One day of a repeat left out, and back.
	var daily BookingView
	call("POST", "/api/labs/bookings", map[string]any{"tool": "observatory", "name": "Pagers", "settings": map[string]string{"ranges": "169M-170M:5k:10s"}, "start": start.Add(5 * time.Hour), "minutes": 30, "repeat": "daily", "alert": true}, &daily)
	if daily.HiHz != 170e6 || daily.Watch == 0 {
		t.Fatalf("%+v", daily)
	}
	skip := fmt.Sprintf("/api/labs/bookings/%d/skip", daily.ID)
	call("POST", skip, map[string]any{"start": daily.Next.Start}, nil)
	if x := view().Slots; x[len(x)-1].Run == nil || x[len(x)-1].Run.State != booking.Skipped {
		t.Errorf("skipped: %+v", x)
	}
	// Its radio is free then; once booked for something else, the day cannot come back.
	var instead BookingView
	again := map[string]any{"tool": "observatory", "name": "Instead", "settings": map[string]string{"ranges": "169M-170M:5k:10s"}, "start": daily.Next.Start, "minutes": 30, "radio": daily.Radio}
	if code := call("POST", "/api/labs/bookings", again, &instead); code != 200 {
		t.Errorf("booking the radio of a skipped day: %d", code)
	}
	if code := call("POST", skip, map[string]any{"start": daily.Next.Start, "undo": true}, nil); code != 409 {
		t.Errorf("a skipped day came back over another booking: %d", code)
	}
	call("DELETE", fmt.Sprintf("/api/labs/bookings/%d", instead.ID), nil, nil)
	call("POST", skip, map[string]any{"start": daily.Next.Start, "undo": true}, nil)
	if x := view().Slots; x[len(x)-1].Run != nil {
		t.Errorf("back: %+v", x)
	}
}

// A booking's watch alerts only while it is on, and goes with it.
func TestBookingAlerts(t *testing.T) {
	b := newBookingBench(t)
	s := b.s
	s.tools = map[string]*registration{
		"observatory": {tool: Tool{ID: "observatory", Name: "Observatory", RadioSettings: []Field{{Key: "ranges"}}}, beat: time.Now().Add(time.Hour)},
		"satellites":  {tool: Tool{ID: "satellites", Name: "Satellites", RadioSettings: []Field{{Key: "satellites"}}}, beat: time.Now().Add(time.Hour)}}
	s.Broker = broker.New(nil)
	if err := s.Broker.Discovered(models.RadioHost{ID: 1, Name: "shack"}, []broker.Found{{Kind: "hackrf", Serial: "0a"}, {Kind: "hackrf", Serial: "0b"}}, true); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Register(mux)
	call := caller(t, mux)
	alerts := func() (out []string) {
		s.watchPass()
		s.Events.Flush()
		var evs []events.Event
		s.DB.Where("source = 'watch' AND id > ?", b.seen).Order("id").Find(&evs)
		for _, e := range evs {
			out, b.seen = append(out, e.Summary), max(b.seen, e.ID)
		}
		return
	}
	start := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	var band, sat BookingView
	call("POST", "/api/labs/bookings", map[string]any{"tool": "observatory", "name": "Pagers", "settings": map[string]string{"ranges": "169M-170M"}, "start": start, "minutes": 60, "alert": true}, &band)
	if code := call("POST", "/api/labs/bookings", map[string]any{"tool": "satellites", "name": "Meteor", "lo_hz": 137.9e6, "hi_hz": 137.9e6, "settings": map[string]string{"satellites": "57166"}, "start": start, "minutes": 15,
		"alert": true, "accept": []uint{band.ID}}, &sat); code != 200 || sat.LoHz != 137.9e6 {
		t.Fatalf("%d %+v", code, sat)
	}
	key := events.BandKey(169e6, 170e6)
	signal := func(what string) {
		b.send(events.Event{Time: time.Now(), Kind: "band.signal", Source: "observatory", FreqHz: 169.65e6, Data: events.JSON(map[string]any{"what": what}),
			Entity: &events.Entity{Kind: "band", Key: key, Name: "Pagers", Source: "observatory", Attrs: events.BandAttrs(169e6, 170e6)}})
	}
	signal("before its time")
	if a := alerts(); len(a) != 0 {
		t.Fatalf("before it is on: %v", a)
	}
	// Its time comes; the entry it was made with is no news.
	s.DB.Exec("UPDATE events SET time = time - interval '1 hour'")
	s.DB.Exec("UPDATE bookings SET start = start - interval '125 minutes'")
	if a := alerts(); len(a) != 0 {
		t.Errorf("nothing heard yet: %v", a)
	}
	signal("has a new signal: 169.6500 MHz")
	if a := alerts(); len(a) != 1 || a[0] != "“Pagers”: Pagers has a new signal: 169.6500 MHz" {
		t.Errorf("a signal in the band: %q", a)
	}
	passed := func(kind, sum string) {
		b.send(events.Event{Time: time.Now(), Kind: kind, Source: "satellites", Summary: sum, Entity: &events.Entity{Kind: "satellite", Key: "satellite/57166", Name: "METEOR-M2 4", Source: "satellites"}})
	}
	passed("satellite.pass", "METEOR-M2 4: rising")
	if a := alerts(); len(a) != 0 {
		t.Errorf("that it rose: %q", a)
	}
	passed("satellite.pictures", "METEOR-M2 4: 3 pictures from LRPT")
	if a := alerts(); len(a) != 1 || a[0] != "“Meteor”: METEOR-M2 4 3 pictures from LRPT" {
		t.Errorf("its pictures: %q", a)
	}
	call("DELETE", fmt.Sprintf("/api/labs/bookings/%d", band.ID), nil, nil)
	var ws []events.Watch
	if s.DB.Find(&ws); len(ws) != 1 || ws[0].Booking != sat.ID {
		t.Errorf("watches left: %+v", ws)
	}
}

// A booking and its watch are one: paused, renamed and deleted together, whichever of the
// two someone does it to.
func TestBookingAndWatchAreOne(t *testing.T) {
	s := newBookingBench(t).s
	s.Broker = broker.New(nil)
	if err := s.Broker.Discovered(models.RadioHost{ID: 1, Name: "shack"}, []broker.Found{{Kind: "hackrf", Serial: "0a"}}, true); err != nil {
		t.Fatal(err)
	}
	s.Broker.Assign("hackrf-0a", "observatory")
	mux := http.NewServeMux()
	s.Register(mux)
	call := caller(t, mux)
	start := time.Now().UTC().Truncate(time.Second).Add(30 * time.Second)
	body := map[string]any{"name": "Net", "freq_hz": 145.5e6, "mode": "nfm", "start": start, "minutes": 60, "repeat": "daily", "alert": true, "paused": true}
	var b BookingView
	if code := call("POST", "/api/labs/bookings", body, &b); code != 200 || b.Watch == 0 || b.Paused {
		t.Fatalf("%d %+v", code, b)
	}
	booked, watched := fmt.Sprintf("/api/labs/bookings/%d", b.ID), fmt.Sprintf("/api/labs/watches/%d", b.Watch)
	state := func() (bk booking.Booking, w events.Watch, lent int) {
		t.Helper()
		s.DB.Limit(1).Find(&bk, b.ID)
		s.DB.Limit(1).Find(&w, b.Watch)
		if err := s.bookingPass(time.Now()); err != nil {
			t.Fatal(err)
		}
		return bk, w, len(s.assigned("receiver"))
	}
	if _, _, lent := state(); lent != 1 {
		t.Fatal("not lent")
	}
	// Paused as a watch: the radio goes back too, and nothing is planned.
	if code := call("PATCH", watched, map[string]any{"paused": true}, nil); code != 200 {
		t.Fatalf("pause: %d", code)
	}
	if bk, w, lent := state(); !bk.Paused || !w.Paused || lent != 0 {
		t.Fatalf("paused: %v %v, lent %d", bk.Paused, w.Paused, lent)
	}
	var view struct{ Slots []BookedSlot }
	call("GET", "/api/labs/bookings?from="+start.Add(-time.Hour).Format(time.RFC3339)+"&to="+start.Add(72*time.Hour).Format(time.RFC3339), nil, &view)
	if len(view.Slots) != 0 {
		t.Errorf("planned while paused: %+v", view.Slots)
	}
	// Changing it does not resume it.
	body["name"] = "Evening net"
	if code := call("PUT", booked, body, nil); code != 200 {
		t.Fatalf("change: %d", code)
	}
	if bk, w, _ := state(); !bk.Paused || !w.Paused || w.Name != "Evening net" {
		t.Fatalf("changed while paused: %+v %+v", bk, w)
	}
	// Its radio is free meanwhile; it cannot be resumed over what took it.
	var other BookingView
	if code := call("POST", "/api/labs/bookings", map[string]any{"name": "Other", "freq_hz": 99e6, "mode": "wfm", "start": start.Add(24 * time.Hour), "minutes": 10}, &other); code != 200 {
		t.Fatalf("its radio while paused: %d", code)
	}
	for _, path := range []string{booked, watched} {
		if code := call("PATCH", path, map[string]any{"paused": false}, nil); code != 409 {
			t.Errorf("resumed over another: %d", code)
		}
	}
	if bk, w, _ := state(); !bk.Paused || !w.Paused {
		t.Fatal("half resumed")
	}
	call("DELETE", fmt.Sprintf("/api/labs/bookings/%d", other.ID), nil, nil)
	if code := call("PATCH", booked, map[string]any{"paused": false}, nil); code != 204 {
		t.Fatalf("resume: %d", code)
	}
	if bk, w, lent := state(); bk.Paused || w.Paused || lent != 1 { // it had not begun, so today's is still on
		t.Fatalf("resumed: %v %v, lent %d", bk.Paused, w.Paused, lent)
	}
	// One going on stops, and does not start again when it is resumed.
	run := s.assigned("receiver")[0].Booking.Run
	call("POST", fmt.Sprintf("/api/labs/runs/%d", run), booking.Report{State: "recording"}, nil)
	call("PATCH", booked, map[string]any{"paused": true}, nil)
	call("PATCH", booked, map[string]any{"paused": false}, nil)
	var r booking.Run
	if s.DB.First(&r, run); r.State != booking.Done {
		t.Errorf("stopped by a pause: %+v", r)
	}
	if _, _, lent := state(); lent != 0 {
		t.Error("it started again")
	}
	// What it watches is the booking's; its name is both's.
	if code := call("PATCH", watched, map[string]any{"query": "kind=vessel"}, nil); code != 409 {
		t.Errorf("another query: %d", code)
	}
	if code := call("PATCH", watched, map[string]any{"name": "Net again", "quiet": true}, nil); code != 200 {
		t.Errorf("another name: %d", code)
	}
	if bk, w, _ := state(); bk.Name != "Net again" || !w.Quiet {
		t.Errorf("renamed: %q %+v", bk.Name, w)
	}
	if code := call("PATCH", booked, map[string]any{}, nil); code != 400 {
		t.Errorf("neither paused nor resumed: %d", code)
	}
	if code := call("DELETE", watched, nil, nil); code != 204 {
		t.Errorf("delete: %d", code)
	}
	if bk, w, _ := state(); bk.ID != 0 || w.ID != 0 {
		t.Errorf("left after deleting the watch: %+v %+v", bk, w)
	}
	if code := call("PATCH", booked, map[string]any{"paused": true}, nil); code != 404 {
		t.Errorf("pause a deleted one: %d", code)
	}
}
