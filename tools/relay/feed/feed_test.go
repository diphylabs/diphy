// SPDX-License-Identifier: AGPL-3.0-or-later

package feed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLabs answers the Labs API the feed reads, from fields a test changes.
type fakeLabs struct {
	mu       sync.Mutex
	tools    []map[string]any
	devices  []map[string]any
	events   []map[string]any
	favs     []map[string]any
	notes    map[string]any
	summary  map[string]any
	watches  []map[string]any
	lastPath []string
}

func (l *fakeLabs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastPath = append(l.lastPath, r.URL.Path)
	var out any
	switch r.URL.Path {
	case "/api/labs/tools":
		out = map[string]any{"tools": l.tools}
	case "/api/labs/devices":
		out = map[string]any{"devices": l.devices}
	case "/api/labs/events":
		since, _ := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
		var evs []map[string]any
		for _, e := range l.events {
			if !e["time"].(time.Time).Before(since) {
				evs = append(evs, e)
			}
		}
		out = map[string]any{"events": evs}
	case "/api/labs/entities":
		if r.URL.Query().Get("tag") != "favorite" {
			http.Error(w, "favorites only", 400)
			return
		}
		out = map[string]any{"entities": l.favs, "notes": l.notes}
	case "/api/labs/summary":
		out = l.summary
	case "/api/labs/watches":
		out = map[string]any{"watches": l.watches}
	default:
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (l *fakeLabs) set(f func(l *fakeLabs)) {
	l.mu.Lock()
	f(l)
	l.mu.Unlock()
}

func newLabs(now time.Time) *fakeLabs {
	return &fakeLabs{
		tools: []map[string]any{
			{"id": "aircraft", "name": "Aircraft", "status": "available", "path": "/tools/aircraft/"},
			{"id": "vessels", "name": "Vessels", "status": "offline", "path": "/tools/vessels/"},
			{"id": "logbook", "name": "Logbook", "status": "available", "path": "/logbook/"},
			{"id": "future", "name": "Future", "status": "planned"},
			{"id": "relay", "name": "Relay", "status": "available", "path": "/tools/relay/"},
		},
		devices: []map[string]any{
			{"name": "rtl-1", "label": "Roof RTL", "assigned_to": "aircraft", "online": true, "connected": true,
				"status": map[string]any{"state": "decoding"}},
		},
		events: []map[string]any{
			{"id": 7, "time": now.Add(-time.Hour), "kind": "watch.appeared", "source": "watch", "freq_hz": 145.5e6,
				"summary": "“Repeaters”: PI3UTR was heard for the first time on 145.5 MHz", "data": `{"watch":1,"watch_name":"Repeaters"}`},
			{"id": 6, "time": now.Add(-2 * time.Hour), "kind": "aircraft.seen", "source": "aircraft", "summary": "KLM1234 heard"},
		},
		summary: map[string]any{"events": map[string]int{"aircraft.seen": 40, "watch.appeared": 2}, "heard": 31, "first_heard": 4},
		watches: []map[string]any{{"id": 1, "name": "Repeaters", "on_air": 3, "alerts_24h": 2}},
	}
}

func TestFeed(t *testing.T) {
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	labs := newLabs(now)
	srv := httptest.NewServer(labs)
	defer srv.Close()
	f := New(srv.URL, "relay")
	f.now = func() time.Time { return now }
	ctx := context.Background()

	// The first look: where things stand, and the alerts already on the record.
	wake := f.Wait()
	if err := f.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("the first look did not wake the senders")
	}
	items := f.Since(0, 100)
	if len(items) != 1 || items[0].Src != "Watchlist" || items[0].Title != "Repeaters" || items[0].Level != "watch" {
		t.Fatalf("items after the first look = %+v", items)
	}
	st, v1 := f.Status()
	if len(st.Tools) != 2 || st.Tools[0].Name != "Aircraft" || !st.Tools[0].On || st.Tools[1].On {
		t.Errorf("tools = %+v (only the services, not Labs' pages, planned tools or the Relay)", st.Tools)
	}
	if len(st.Radios) != 1 || st.Radios[0].State != "working" || st.Radios[0].Tool != "Aircraft" || st.Radios[0].Name != "Roof RTL" {
		t.Errorf("radios = %+v", st.Radios)
	}
	if st.Metrics.Heard != 31 || st.Metrics.New != 4 || st.Metrics.Events != 42 || st.Metrics.Alerts != 2 {
		t.Errorf("metrics = %+v", st.Metrics)
	}
	if sum := st.Metrics.Hist[len(st.Metrics.Hist)-13]; sum != 1 {
		t.Errorf("the aircraft heard two hours ago is not in the histogram: %v", st.Metrics.Hist)
	}
	if len(st.Activity) != 1 || st.Activity[0].Tool != "Aircraft" {
		t.Errorf("activity = %+v", st.Activity)
	}
	if len(st.Watches) != 1 || st.Watches[0].OnAir != 3 || st.Watches[0].Today != 2 {
		t.Errorf("watches = %+v", st.Watches)
	}

	// Nothing changes: no new items, the same status.
	if err := f.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if _, v := f.Status(); v != v1 || len(f.Since(0, 100)) != 1 {
		t.Fatal("a look at an unchanged Labs changed the feed")
	}

	// A radio drops, a tool starts, a favorite comes on the air, an emergency.
	now = now.Add(5 * time.Second)
	labs.set(func(l *fakeLabs) {
		l.devices[0]["online"], l.devices[0]["connected"] = false, false
		l.tools[1]["status"] = "available"
		l.favs = []map[string]any{{"id": 12, "key": "receiver/channel/145500000", "name": "145.500 FM", "freq_hz": 145.5e6, "last_seen": now}}
		l.notes = map[string]any{"12": map[string]any{"label": "Calling channel"}}
		l.events = append([]map[string]any{{"id": 8, "time": now, "kind": "aircraft.emergency", "source": "aircraft",
			"summary": "KLM1234 squawks 7700"}}, l.events...)
	})
	last := f.Last()
	if err := f.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	got := map[string]Item{}
	for _, it := range f.Since(last, 100) {
		got[it.Title] = it
	}
	if it := got["Radio offline"]; it.Level != "alert" || !strings.Contains(it.Text, "Roof RTL") {
		t.Errorf("radio offline = %+v", it)
	}
	if it := got["Tool started"]; it.Level != "ok" || it.Text != "Vessels is running" {
		t.Errorf("tool started = %+v", it)
	}
	if it := got["Favorite heard"]; it.Text != "Calling channel is on the air on 145.5 MHz" {
		t.Errorf("favorite = %+v", it)
	}
	if it := got["Emergency"]; it.Level != "alert" || it.Src != "Aircraft" || it.Key != "e:8" {
		t.Errorf("emergency = %+v", it)
	}
	if len(got) != 4 {
		t.Errorf("items = %+v", got)
	}
	st, v2 := f.Status()
	if v2 == v1 || st.Radios[0].State != "offline" || len(st.Favs) != 1 {
		t.Errorf("status after the changes = %+v", st)
	}
	// Item ids grow, for the displays to ask for what they lack.
	all := f.Since(0, 100)
	for i := 1; i < len(all); i++ {
		if all[i].ID <= all[i-1].ID {
			t.Fatalf("ids do not grow: %d then %d", all[i-1].ID, all[i].ID)
		}
	}
	if n := len(f.Since(0, 2)); n != 2 {
		t.Errorf("Since(0, 2) gave %d items", n)
	}
	// The favorite still on the air is not news again.
	now = now.Add(5 * time.Second)
	last = f.Last()
	if err := f.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if its := f.Since(last, 100); len(its) != 0 {
		t.Errorf("repeats: %+v", its)
	}
}

// A full status must fit in a frame a display takes (12 kB, firmware/relay).
func TestStatusSize(t *testing.T) {
	st := Status{Metrics: Metrics{Hist: make([]int, histBuckets)}}
	for range 16 {
		st.Radios = append(st.Radios, Radio{Name: strings.Repeat("r", 20), Tool: "Observatory", State: "problem", Note: strings.Repeat("e", 80)})
	}
	for range 14 {
		st.Tools = append(st.Tools, ToolState{Name: strings.Repeat("t", 13), On: true})
	}
	for range 12 {
		st.Watches = append(st.Watches, Watch{Name: strings.Repeat("w", 40), OnAir: 120, Today: 400})
		st.Favs = append(st.Favs, Fav{Name: strings.Repeat("f", 60), Freq: 145.5e6, Time: 1e9})
		st.Activity = append(st.Activity, Activity{Time: 1e9, Tool: "Aircraft", Text: strings.Repeat("a", 90), Freq: 1090e6})
	}
	for range 8 {
		st.Metrics.Hour = append(st.Metrics.Hour, ToolCount{"Observatory", 9999})
	}
	for i := range st.Metrics.Hist {
		st.Metrics.Hist[i] = 99999
	}
	raw, _ := json.Marshal(st)
	if len(raw) > 9000 {
		t.Fatalf("the largest status is %d bytes", len(raw))
	}
}
