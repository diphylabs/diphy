// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm/logger"

	"diphy/internal/core/db"
	"diphy/internal/core/events"
)

// The Watchlist's looks at the record, on PostgreSQL: events come in as the tools send
// them (through the event log), watches are made and changed through the API, and time
// passes by moving the record back. DIPHY_TEST_DATABASE_URL names a database these tests
// may empty, e.g. postgres://postgres:test@localhost:55439/watchtest?sslmode=disable.

type watchBench struct {
	t    *testing.T
	s    *Server
	seen uint64 // the last alert taken
}

func newWatchBench(t *testing.T) *watchBench {
	dsn := os.Getenv("DIPHY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DIPHY_TEST_DATABASE_URL not set: the Watchlist's looks need PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gdb, err := db.Open(ctx, dsn) // the core tables, as Labs starts
	if err != nil {
		t.Fatal(err)
	}
	gdb.Logger = logger.Default.LogMode(logger.Silent)
	st, err := events.Migrate(gdb, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec("TRUNCATE watches, watch_entities, events, entities RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if db, err := gdb.DB(); err == nil {
			db.Close()
		}
	})
	return &watchBench{t: t, s: &Server{DB: gdb, Events: events.NewLog(gdb, st)}}
}

// send puts events on the record as a tool's batch reaches Labs.
func (b *watchBench) send(evs ...events.Event) {
	for _, ev := range evs {
		b.s.Events.Emit(ev)
	}
	b.s.Events.Flush()
}

// heard: e was heard at, as a tool reports it.
func (b *watchBench) heard(e events.Entity, at time.Time) {
	e.LastSeen = at
	b.send(events.Event{Time: at, Kind: events.Heard, Source: e.Source, Entity: &e})
}

func (b *watchBench) entity(key string) events.Entity {
	var e events.Entity
	if err := b.s.DB.Where("key = ?", key).First(&e).Error; err != nil {
		b.t.Fatalf("entity %s: %v", key, err)
	}
	return e
}

// add makes a watch through the API, as the Watchlist's form does.
func (b *watchBench) add(body map[string]any) *events.Watch {
	j, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	b.s.addWatch(rec, httptest.NewRequest("POST", "/api/labs/watches", strings.NewReader(string(j))))
	if rec.Code != 200 {
		b.t.Fatalf("add watch %s: %d %s", j, rec.Code, rec.Body)
	}
	var w events.Watch
	if err := json.Unmarshal(rec.Body.Bytes(), &w); err != nil {
		b.t.Fatal(err)
	}
	return &w
}

func (b *watchBench) change(w *events.Watch, body map[string]any) {
	j, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("PATCH", fmt.Sprintf("/api/labs/watches/%d", w.ID), strings.NewReader(string(j)))
	r.SetPathValue("id", fmt.Sprint(w.ID))
	b.s.changeWatch(rec, r)
	if rec.Code != 200 {
		b.t.Fatalf("change watch %s: %d %s", j, rec.Code, rec.Body)
	}
}

// look runs the Watchlist's loop once, as RunWatch does, and returns the alerts it raised.
func (b *watchBench) look() []events.Event {
	b.s.watchPass()
	b.s.Events.Flush()
	var out []events.Event
	b.s.DB.Where("source = ? AND id > ?", watchSource, b.seen).Order("id").Find(&out)
	for _, a := range out {
		b.seen = max(b.seen, a.ID)
	}
	return out
}

// pass moves the whole record back by d, as if d went by.
func (b *watchBench) pass(d time.Duration) {
	for _, q := range []string{
		"UPDATE entities SET first_seen = first_seen - ?::interval, last_seen = last_seen - ?::interval",
		"UPDATE events SET time = time - ?::interval",
		"UPDATE watch_entities SET told_at = told_at - ?::interval",
		"UPDATE watches SET checked_at = checked_at - ?::interval, created_at = created_at - ?::interval",
	} {
		iv := fmt.Sprintf("%d milliseconds", d.Milliseconds())
		args := []any{iv}
		if strings.Count(q, "?") == 2 {
			args = append(args, iv)
		}
		if err := b.s.DB.Exec(q, args...).Error; err != nil {
			b.t.Fatal(err)
		}
	}
}

// expect checks the alerts of one look: their kinds, and words their summaries have.
func (b *watchBench) expect(step string, got []events.Event, want ...string) {
	b.t.Helper()
	if len(got) != len(want) {
		b.t.Fatalf("%s: %d alerts, want %d: %v", step, len(got), len(want), summaries(got))
	}
	for i, w := range want {
		kind, words, _ := strings.Cut(w, " ")
		if got[i].Kind != kind || !strings.Contains(got[i].Summary, words) {
			b.t.Fatalf("%s: alert %d is %s %q, want %s with %q", step, i, got[i].Kind, got[i].Summary, kind, words)
		}
	}
}

func summaries(evs []events.Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Kind + ": " + e.Summary
	}
	return out
}

// A band saved from the Observatory, and the Observatory's reports on it.
const benchLo, benchHi = 97.8e6, 98.2e6

func benchBand(at time.Time) *events.Entity {
	return &events.Entity{Kind: "band", Key: "observatory/band/97800000-98200000", Name: "FM 98", Source: "observatory",
		FreqHz: (benchLo + benchHi) / 2, Attrs: fmt.Sprintf(`{"lo_hz":%g,"hi_hz":%g}`, benchLo, benchHi), FirstSeen: at, LastSeen: at}
}

func bandSignal(at time.Time, fc float64, back bool) events.Event {
	what := fmt.Sprintf("has a new signal: %.4f MHz", fc/1e6)
	if back {
		what = fmt.Sprintf("has a signal back on the air: %.4f MHz", fc/1e6)
	}
	return events.Event{Time: at, Kind: "band.signal", Source: "observatory", FreqHz: fc, Summary: "signal",
		Data: events.JSON(map[string]any{"what": what, "freq_hz": fc}), Entity: benchBand(at)}
}

func bandActive(at time.Time) events.Event {
	return events.Event{Time: at, Kind: "band.active", Source: "observatory", FreqHz: 98e6, Summary: "Active", Entity: benchBand(at)}
}

// A band alerts on each signal coming on the air in it, and when it goes quiet, however the
// Watchlist was given it: from its row in the Logbook (by id), from its own Logbook view
// (kind and range, as the Observatory's link opens it), or with every band.
func TestWatchBandWays(t *testing.T) {
	for _, way := range []string{"entity", "band view", "all bands"} {
		t.Run(way, func(t *testing.T) {
			b := newWatchBench(t)
			now := time.Now()
			b.send(events.Event{Time: now, Kind: "band.logged", Source: "observatory", Summary: "Band logged", Entity: benchBand(now)})
			band := b.entity("observatory/band/97800000-98200000")
			query := map[string]string{
				"entity":    fmt.Sprintf("entity=%d", band.ID),
				"band view": fmt.Sprintf("kind=band&lo=%.0f&hi=%.0f", benchLo, benchHi),
				"all bands": "kind=band",
			}[way]
			b.add(map[string]any{"name": "FM 98", "query": query, "appears": true, "quiet": true, "quiet_min": 2})
			b.expect("made", b.look(), "watch.appeared FM 98 has a signal on the air now")

			b.pass(20 * time.Second)
			b.send(bandSignal(time.Now(), 98.0e6, false))
			b.expect("a signal comes on", b.look(), "watch.appeared new signal: 98.0000 MHz")
			b.expect("it stays on", b.look())

			b.pass(30 * time.Second)
			b.send(bandActive(time.Now()))
			b.expect("the band is busy", b.look())

			b.pass(15 * time.Second)
			b.send(bandSignal(time.Now(), 97.9e6, false), bandSignal(time.Now(), 98.1e6, false))
			b.expect("two more come on", b.look(), "watch.appeared 97.9000 MHz", "watch.appeared 98.1000 MHz")

			b.pass(3 * time.Minute)
			b.expect("unheard for the quiet time", b.look(), "watch.quiet went quiet")
			b.expect("still quiet", b.look())

			b.send(bandSignal(time.Now(), 98.0e6, true))
			b.expect("back on the air", b.look(), "watch.appeared back on the air: 98.0000 MHz")
		})
	}
}

// What a frequency range lets through: the entries in it, and the bands saved in it.
func TestWatchRangeEntries(t *testing.T) {
	b := newWatchBench(t)
	now := time.Now()
	b.send(events.Event{Time: now, Kind: "band.logged", Source: "observatory", Summary: "Band logged", Entity: benchBand(now)})
	b.add(map[string]any{"name": "98 MHz", "query": fmt.Sprintf("?lo=%.0f&hi=%.0f&sort=name", benchLo, benchHi), "appears": true})
	b.expect("made", b.look(), "watch.appeared FM 98 has a signal on the air now")

	b.pass(20 * time.Second)
	b.send(bandSignal(time.Now(), 98.0e6, false))
	sig := events.Entity{Kind: "rf.signal", Key: "observatory/signal/7", Name: "FM broadcast", Source: "observatory", FreqHz: 98.0e6, Attrs: `{}`}
	b.heard(sig, time.Now())
	b.heard(events.Entity{Kind: "rf.signal", Key: "observatory/signal/8", Source: "observatory", FreqHz: 99.5e6, Attrs: `{}`}, time.Now())
	b.expect("heard in and out of the range", b.look(), "watch.appeared FM broadcast was heard for the first time on 98 MHz",
		"watch.appeared FM 98 has a new signal: 98.0000 MHz")

	b.pass(3 * time.Minute)
	b.expect("the range goes quiet", b.look()) // the watch does not alert on quiet
	b.send(bandSignal(time.Now(), 98.0e6, true))
	b.expect("the band wakes up", b.look(), "watch.appeared FM 98 has a signal back on the air")

	// A range that misses the band leaves it out, from the start.
	b.add(map[string]any{"name": "100 MHz", "query": "lo=99000000&hi=101000000", "appears": true})
	b.pass(20 * time.Second)
	b.send(bandSignal(time.Now(), 98.1e6, false))
	b.expect("a band outside the range", b.look(), "watch.appeared “100 MHz”: observatory/signal/8 is on the air now on 99.5 MHz",
		"watch.appeared “98 MHz”: FM 98 has a new signal: 98.1000 MHz")
}

// An entry other than a band: it comes on the air, stays, goes quiet, comes back, changes and
// is identified, each alerted once and only when the watch asks for it.
func TestWatchEntryLife(t *testing.T) {
	b := newWatchBench(t)
	dev := events.Entity{Kind: "ism", Key: "sensors/acurite/42", Name: "Acurite 42", Source: "sensors", FreqHz: 433.92e6,
		Attrs: `{"modulation":"OOK"}`}
	b.heard(dev, time.Now())
	w := b.add(map[string]any{"name": "Weather", "query": "kind=ism", "appears": true, "quiet": true, "changes": true,
		"identified": true, "quiet_min": 2})
	b.expect("on the air when made", b.look(), "watch.appeared “Weather”: Acurite 42 is on the air now on 433.92 MHz")

	b.pass(30 * time.Second)
	b.heard(dev, time.Now())
	b.expect("heard again", b.look())

	b.pass(3 * time.Minute)
	b.expect("unheard for the quiet time", b.look(), "watch.quiet went quiet: not heard for 3 min")

	b.pass(time.Hour)
	b.heard(dev, time.Now())
	b.expect("heard after an hour", b.look(), "watch.appeared is back on the air on 433.92 MHz")

	b.pass(20 * time.Second)
	moved := dev
	moved.FreqHz, moved.Attrs = 433.95e6, `{"modulation":"FSK"}`
	b.heard(moved, time.Now())
	b.expect("moved and changed modulation", b.look(), "watch.changed moved 433.92 MHz → 433.95 MHz, modulation OOK → FSK")

	b.pass(20 * time.Second)
	moved.Attrs = `{"identity":"Weather station"}`
	b.heard(moved, time.Now())
	b.expect("identified by the tool", b.look(), "watch.identified identified as Weather station")

	// A new entry of the kind.
	b.pass(20 * time.Second)
	b.heard(events.Entity{Kind: "ism", Key: "sensors/oregon/7", Name: "Oregon 7", Source: "sensors", FreqHz: 433.92e6, Attrs: `{}`}, time.Now())
	b.expect("a new one", b.look(), "watch.appeared Oregon 7 was heard for the first time")

	// Paused, it misses what happens; resumed, what is on the air is not news.
	b.change(w, map[string]any{"paused": true})
	b.pass(10 * time.Minute)
	b.heard(dev, time.Now())
	b.expect("paused", b.look())
	b.change(w, map[string]any{"paused": false})
	b.expect("resumed", b.look())

	// New filters make a new watch: it tells what it hears now. A new quiet time does not.
	b.change(w, map[string]any{"quiet_min": 3})
	b.expect("new quiet time", b.look())
	b.change(w, map[string]any{"query": "kind=ism&source=sensors"})
	b.expect("new filters", b.look(), "watch.appeared Acurite 42 is on the air now on 433.92 MHz")
}

// A watch that starts on a busy record tells the latest heard one by one, and counts the rest.
func TestWatchStartsOnBusyAir(t *testing.T) {
	b := newWatchBench(t)
	for i := range onAirNowMax + 5 {
		b.heard(events.Entity{Kind: "aircraft", Key: fmt.Sprintf("aircraft/%06x", i), Name: fmt.Sprintf("Flight %d", i),
			Source: "aircraft", Attrs: `{}`}, time.Now().Add(-time.Duration(i)*time.Second))
	}
	b.add(map[string]any{"name": "Aircraft", "query": "kind=aircraft", "appears": true})
	got := b.look()
	if len(got) != onAirNowMax+1 || !strings.Contains(got[0].Summary, "Flight 0 is on the air now") ||
		got[onAirNowMax].Summary != "“Aircraft”: and 5 more on the air now" || got[onAirNowMax].EntityID != nil {
		t.Fatalf("made on a busy record: %v", summaries(got))
	}
	b.expect("after", b.look())

	// A watch that does not alert on what appears says nothing when it starts.
	b.add(map[string]any{"name": "Quiet aircraft", "query": "kind=aircraft", "quiet": true})
	b.expect("quiet only", b.look())
}

// A tool's batch reaches Labs a few seconds after it was heard: the look still catches it.
func TestWatchLateBatch(t *testing.T) {
	b := newWatchBench(t)
	b.add(map[string]any{"name": "ISM", "query": "kind=ism", "appears": true})
	b.expect("made", b.look())
	b.pass(15 * time.Second)
	b.look()
	// Heard 20 s ago, before the last look, sent only now.
	b.heard(events.Entity{Kind: "ism", Key: "sensors/x/1", Name: "X", Source: "sensors", FreqHz: 433.92e6, Attrs: `{}`}, time.Now().Add(-20*time.Second))
	b.expect("late batch", b.look(), "watch.appeared X was heard for the first time")
}

// A tool that could not reach Labs for a while sends what it heard when it can again, with
// the times it heard it, while Labs kept looking: what it heard still alerts, once.
func TestWatchToolBackAfterOutage(t *testing.T) {
	b := newWatchBench(t)
	now := time.Now()
	b.send(events.Event{Time: now, Kind: "band.logged", Source: "observatory", Summary: "Band logged", Entity: benchBand(now)})
	band := b.entity("observatory/band/97800000-98200000")
	b.add(map[string]any{"name": "ISM", "query": "kind=ism", "appears": true})
	b.add(map[string]any{"name": "FM 98", "query": fmt.Sprintf("entity=%d", band.ID), "appears": true})
	b.expect("made", b.look(), "watch.appeared FM 98 has a signal on the air now")
	for range 6 { // 90 s of looks while the tools cannot reach Labs
		b.pass(15 * time.Second)
		b.expect("outage", b.look())
	}
	heard := time.Now().Add(-80 * time.Second)
	b.heard(events.Entity{Kind: "ism", Key: "sensors/x/9", Name: "X", Source: "sensors", FreqHz: 433.92e6, Attrs: `{}`}, heard)
	b.send(bandSignal(heard, 98.0e6, false))
	b.expect("sent after the outage", b.look(), "watch.appeared X was heard for the first time", "watch.appeared new signal: 98.0000 MHz")
	b.expect("once", b.look())
}

// While an entry stays on the air, a watch that asks reminds of it as often as it says, and only
// when it was heard again since it last told of it; any alert on the entry starts the count again.
func TestWatchReminders(t *testing.T) {
	b := newWatchBench(t)
	dev := events.Entity{Kind: "ism", Key: "sensors/beacon/1", Name: "Beacon", Source: "sensors", FreqHz: 433.92e6, Attrs: `{}`}
	b.heard(dev, time.Now())
	b.add(map[string]any{"name": "Beacon", "query": "kind=ism", "appears": true, "quiet": true, "quiet_min": 5, "remind_sec": 60})
	b.expect("made", b.look(), "watch.appeared Beacon is on the air now")

	b.pass(30 * time.Second)
	b.heard(dev, time.Now())
	b.expect("half a minute on", b.look())
	b.pass(31 * time.Second)
	b.heard(dev, time.Now())
	b.expect("a minute on", b.look(), "watch.still “Beacon”: Beacon is still on the air on 433.92 MHz")
	b.expect("right after", b.look())

	b.pass(61 * time.Second)
	b.expect("a minute on, not heard since", b.look())
	b.heard(dev, time.Now())
	b.expect("heard again", b.look(), "watch.still Beacon is still on the air")

	// It goes quiet and comes back: the reminders count from its coming back.
	b.pass(6 * time.Minute)
	b.expect("quiet", b.look(), "watch.quiet went quiet")
	b.heard(dev, time.Now())
	b.expect("back", b.look(), "watch.appeared is back on the air")
	b.pass(40 * time.Second)
	b.heard(dev, time.Now())
	b.expect("40 s after coming back", b.look())
	b.pass(21 * time.Second)
	b.heard(dev, time.Now())
	b.expect("a minute after coming back", b.look(), "watch.still Beacon is still on the air")

	// A band busy all along: the Observatory's band.active is what keeps it heard.
	now := time.Now()
	b.send(events.Event{Time: now, Kind: "band.logged", Source: "observatory", Summary: "Band logged", Entity: benchBand(now)})
	band := b.entity("observatory/band/97800000-98200000")
	b.add(map[string]any{"name": "FM 98", "query": fmt.Sprintf("entity=%d", band.ID), "remind_sec": 120})
	b.expect("a watch that only reminds says nothing when made", b.look())
	b.pass(61 * time.Second)
	b.send(bandActive(time.Now()))
	b.expect("the busy band after a minute", b.look())
	b.pass(61 * time.Second)
	b.send(bandActive(time.Now()))
	b.expect("the busy band after two minutes", b.look(), "watch.still “FM 98”: FM 98 still has a signal on the air")
}

// The Logbook's watched filter: entries a watch names are "yes", the rest "no", in the
// list, its counts and each entry's watches. A watch on filters names no entry.
func TestLogbookWatched(t *testing.T) {
	b := newWatchBench(t)
	now := time.Now()
	b.heard(events.Entity{Kind: "band", Key: "observatory/band/433050000-434790000", Name: "ISM 433", Source: "observatory", FreqHz: 433.9e6}, now)
	b.heard(events.Entity{Kind: "aircraft", Key: "aircraft/4ca2d1", Name: "PH-BXA", Source: "aircraft"}, now)
	b.heard(events.Entity{Kind: "aircraft", Key: "aircraft/484506", Name: "KLM1672", Source: "aircraft"}, now)
	band := b.entity("observatory/band/433050000-434790000")
	w := b.add(map[string]any{"name": "Band 433", "query": fmt.Sprintf("entity=%d", band.ID), "appears": true})
	b.add(map[string]any{"name": "All aircraft", "query": "kind=aircraft", "appears": true})

	list := func(watched string) (names []string, watches map[string][]watchRef) {
		rec := httptest.NewRecorder()
		b.s.entities(rec, httptest.NewRequest("GET", "/api/labs/entities?sort=name&watched="+watched, nil))
		var j struct {
			Entities []events.Entity       `json:"entities"`
			Watches  map[string][]watchRef `json:"watches"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &j); err != nil {
			t.Fatal(err, rec.Body)
		}
		for _, e := range j.Entities {
			names = append(names, e.Name)
		}
		return names, j.Watches
	}
	if got, ws := list("yes"); fmt.Sprint(got) != "[ISM 433]" || len(ws[fmt.Sprint(band.ID)]) != 1 || ws[fmt.Sprint(band.ID)][0] != (watchRef{w.ID, "Band 433"}) {
		t.Errorf("watched: %v %v", got, ws)
	}
	if got, _ := list("no"); fmt.Sprint(got) != "[KLM1672 PH-BXA]" {
		t.Errorf("not watched: %v", got)
	}
	if got, _ := list(""); len(got) != 3 {
		t.Errorf("everything: %v", got)
	}

	rec := httptest.NewRecorder()
	b.s.facets(rec, httptest.NewRequest("GET", "/api/labs/entities/facets?watched=yes", nil))
	var f struct {
		Watched []facet `json:"watched"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &f); err != nil {
		t.Fatal(err)
	}
	n := map[string]int64{}
	for _, x := range f.Watched {
		n[x.Value] = x.N
	}
	if n["yes"] != 1 || n["no"] != 2 { // its own filter is left out of its counts
		t.Errorf("counts: %v", f.Watched)
	}
}

// A band unlogged in the Observatory leaves the Logbook, even when a report on it comes
// in the same batch just before; a watch on it alone goes, one on more entries keeps the rest.
func TestBandUnlogged(t *testing.T) {
	b := newWatchBench(t)
	now := time.Now()
	key := "observatory/band/433050000-434790000"
	bandE := events.Entity{Kind: "band", Key: key, Name: "ISM 433", Source: "observatory", FreqHz: 433.9e6}
	b.heard(bandE, now)
	b.heard(events.Entity{Kind: "aircraft", Key: "aircraft/4ca2d1", Name: "PH-BXA", Source: "aircraft"}, now)
	band, plane := b.entity(key), b.entity("aircraft/4ca2d1")
	alone := b.add(map[string]any{"name": "Band 433", "query": fmt.Sprintf("entity=%d", band.ID), "appears": true})
	both := b.add(map[string]any{"name": "Both", "query": fmt.Sprintf("entity=%d,%d", band.ID, plane.ID), "appears": true})

	late := bandE
	late.LastSeen = now.Add(time.Second)
	batch, _ := json.Marshal([]events.Event{
		{Time: now, Kind: "band.active", Source: "observatory", Entity: &late},
		{Time: now, Kind: "band.unlogged", Source: "observatory", Entity: &events.Entity{Kind: "band", Key: key, Source: "observatory"}},
	})
	rec := httptest.NewRecorder()
	b.s.ingestEvents(rec, httptest.NewRequest("POST", "/api/labs/events", strings.NewReader(string(batch))))
	b.s.Events.Flush()

	var n int64
	b.s.DB.Model(&events.Entity{}).Where("key = ?", key).Count(&n)
	if n != 0 {
		t.Errorf("the band is still in the Logbook")
	}
	if b.s.DB.First(&events.Watch{}, alone.ID).Error == nil {
		t.Errorf("the watch on the band alone is still there")
	}
	var w events.Watch
	if err := b.s.DB.First(&w, both.ID).Error; err != nil || w.Query != fmt.Sprintf("entity=%d", plane.ID) {
		t.Errorf("the watch on both: %q %v", w.Query, err)
	}
	var removed int64
	b.s.DB.Model(&events.Event{}).Where("kind = 'band.removed'").Count(&removed)
	if removed != 1 {
		t.Errorf("band.removed on the timeline: %d", removed)
	}
}
