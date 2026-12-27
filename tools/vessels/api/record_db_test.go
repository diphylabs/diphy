// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/db"
	"diphy/internal/core/reach"
	"diphy/tools/vessels/decoder"
	"diphy/tools/vessels/model"
	"diphy/tools/vessels/track"
)

// The record's queries, on PostgreSQL. DIPHY_TEST_DATABASE_URL names a database these
// tests may empty.
func testDB(t *testing.T) *gorm.DB {
	dsn := os.Getenv("DIPHY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DIPHY_TEST_DATABASE_URL not set: the record's queries need PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gdb, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := model.Migrate(gdb, 14); err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec("TRUNCATE vessels, vessel_passages, vessel_positions RESTART IDENTITY").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if db, err := gdb.DB(); err == nil {
			db.Close()
		}
	})
	return gdb
}

func get(t *testing.T, s *Server, path string, want int, out any) {
	t.Helper()
	mux := http.NewServeMux()
	s.Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != want {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
}

func create(t *testing.T, gdb *gorm.DB, rows any) {
	t.Helper()
	if err := gdb.Create(rows).Error; err != nil {
		t.Fatal(err)
	}
}

func TestRecord(t *testing.T) {
	gdb := testDB(t)
	s := &Server{DB: gdb, Tracker: track.New(gdb), PositionDays: 14}
	now := time.Now().UTC().Truncate(time.Second)
	day := now.Add(-20 * time.Hour)
	old := now.AddDate(0, 0, -40)
	create(t, gdb, &[]model.Vessel{
		{MMSI: 244000001, Class: "A", Name: "NOORD", ShipType: 70, Length: 120, FirstSeen: old, LastSeen: now, Passages: 3},
		{MMSI: 244000002, Class: "A", Name: "ZUID", ShipType: 79, Length: 1022, IMO: 9074729, FirstSeen: day, LastSeen: day, Passages: 1},
		{MMSI: 636000003, Class: "A", Name: "BIG ONE", ShipType: 80, Length: 330, Destination: "NLRTM", FirstSeen: day, LastSeen: day, Passages: 1},
		{MMSI: 2442000, Class: "base", FirstSeen: old, LastSeen: now, Passages: 9},
	})
	create(t, gdb, &[]model.Passage{
		{MMSI: 244000001, Name: "NOORD", Start: old, End: old.Add(time.Hour), Draught: 5.1},
		{MMSI: 244000001, Name: "NOORD", Start: day, End: day.Add(time.Hour), Draught: 7.4},
		{MMSI: 636000003, Name: "BIG ONE", Start: day, End: day.Add(time.Hour)},
		{MMSI: 2442000, Start: old, End: now},
	})
	sog := 11.26
	var pts []model.Position
	for i := range 40 { // every 30 s for 20 minutes
		pts = append(pts, model.Position{Time: day.Add(time.Duration(i) * 30 * time.Second), PassageID: 2, MMSI: 244000001, Lat: 52, Lon: 4 + float64(i)/1000, SOG: &sog})
	}
	create(t, gdb, &pts)

	var c struct {
		Types   []TypeRow
		Flags   []FlagRow
		Vessels int
		Since   time.Time
	}
	get(t, s, "/api/collection", 200, &c)
	if len(c.Types) != 2 || c.Types[0].TypeName != "Cargo" || c.Types[0].Vessels != 2 || c.Types[0].Passages != 4 || c.Types[0].Longest != 120 ||
		!c.Types[0].FirstSeen.Equal(old) || !c.Types[0].LastSeen.Equal(now) {
		t.Errorf("types: %+v", c.Types)
	}
	if len(c.Flags) != 2 || c.Flags[0].CountryCode != "NL" || c.Flags[1].CountryCode != "LR" || c.Vessels != 3 || !c.Since.Equal(old) {
		t.Errorf("flags: %+v, %d ships since %v", c.Flags, c.Vessels, c.Since)
	}

	for q, want := range map[string][]string{
		"":                    {"NOORD", "BIG ONE", "ZUID"},
		"?sort=length":        {"BIG ONE", "NOORD"},
		"?type=Cargo":         {"NOORD", "ZUID"},
		"?type=nothing":       {},
		"?country=LR":         {"BIG ONE"},
		"?q=9074":             {"ZUID"},
		"?q=rtm":              {"BIG ONE"},
		"?q=noord&country=LR": {},
	} {
		var l struct {
			Vessels []VesselRow
			Total   int
		}
		get(t, s, "/api/vessels"+q, 200, &l)
		got := map[string]bool{}
		for _, v := range l.Vessels {
			got[v.Name] = true
		}
		if len(got) != len(want) || l.Total != len(want) {
			t.Errorf("%q: %+v (total %d), want %v", q, l.Vessels, l.Total, want)
		}
		for _, n := range want {
			if !got[n] {
				t.Errorf("%q: %s missing", q, n)
			}
		}
		if q == "?sort=length" && l.Vessels[0].Name != "BIG ONE" {
			t.Errorf("longest first: %+v", l.Vessels)
		}
	}

	var d struct{ Passages []DayPassage }
	from, to := day.Add(-time.Hour).Format(time.RFC3339), day.Add(3*time.Hour).Format(time.RFC3339)
	get(t, s, "/api/day?"+url.Values{"from": {from}, "to": {to}}.Encode(), 200, &d)
	if len(d.Passages) != 2 { // not the one of 40 days ago, nor the base station
		t.Fatalf("day: %+v", d.Passages)
	}
	for _, p := range d.Passages {
		if p.ID == 2 && (len(p.Points) < 20 || len(p.Points) > 21 || p.Points[0] != [4]float64{3600, 52, 4, 11.3} || p.TypeName != "Cargo" || p.CountryCode != "NL") {
			t.Errorf("thinned track: %d points, %+v", len(p.Points), p)
		}
		if p.ID == 3 && p.Points == nil {
			t.Error("no positions must be an empty list")
		}
	}
	for _, q := range []string{"", "?from=x&to=y", "?from=" + from + "&to=" + from, "?from=2026-01-01T00:00:00Z&to=2026-01-09T00:00:00Z"} {
		get(t, s, "/api/day"+q, 400, nil)
	}

	var one struct {
		ByMonth  []MonthCount `json:"by_month"`
		Passages []model.Passage
	}
	get(t, s, "/api/vessels/244000001", 200, &one)
	n := 0
	for _, m := range one.ByMonth {
		n += m.Count
	}
	if n != 2 || len(one.Passages) != 2 || one.Passages[0].Draught != 7.4 {
		t.Errorf("one ship: %+v", one)
	}
	get(t, s, "/api/passages/2", 200, nil)
	get(t, s, "/api/passages?q=noord", 200, nil)

	var far reach.Reach
	get(t, s, "/api/reach", 200, &far)
	if len(far.Km) != 0 {
		t.Errorf("reach without a location: %+v", far)
	}
	create(t, gdb, &[]model.Position{ // the base station is no ship: it does not count
		{Time: now, PassageID: 4, MMSI: 2442000, Lat: 53, Lon: 4.1}, {Time: now, PassageID: 3, MMSI: 636000003, Lat: 51.8, Lon: 4.1},
	})
	lat, lon := 52.0, 4.1
	s.Tracker.Receivers = func() []track.Receiver { return []track.Receiver{{Radio: "rtl", Lat: &lat, Lon: &lon}} }
	get(t, s, "/api/reach", 200, &far)
	if len(far.Km) != 36 || far.Km[0] != 0 || far.Km[18] != 22 || far.Km[27] != 7 {
		t.Errorf("reach (south 22, west 7, nothing north): %+v", far)
	}
}

// What the record says makes a ship worth a look, and its draught is kept with the passage.
func TestLiveAgainstRecord(t *testing.T) {
	gdb := testDB(t)
	old := time.Now().AddDate(0, 0, -40)
	create(t, gdb, &[]model.Vessel{
		{MMSI: 244000001, Class: "A", ShipType: 70, Length: 200, FirstSeen: old, LastSeen: old, Passages: 30, Draught: 9},
		{MMSI: 244000002, Class: "A", ShipType: 70, Length: 180, FirstSeen: old, LastSeen: old, Passages: 30},
	})
	tr := track.New(gdb)
	hear := func(mmsi uint32, draught float64) {
		at, lat, lon := float64(time.Now().UnixNano())/1e9, 52.0, 4.0
		for range 2 {
			tr.Ingest(decoder.Config{Name: "rtl"}, decoder.Message{Type: 1, MMSI: mmsi, RxTime: at, Lat: &lat, Lon: &lon})
		}
		if draught > 0 {
			tr.Ingest(decoder.Config{Name: "rtl"}, decoder.Message{Type: 5, MMSI: mmsi, RxTime: at, Draught: &draught})
		}
	}
	hear(244000001, 0)
	hear(244000002, 6.5)
	tr.Flush(false)
	why := map[uint32]string{}
	for _, l := range tr.View().Vessels {
		if l.Notable != nil {
			why[l.MMSI] = l.Notable.Kind
		}
	}
	if len(why) != 1 || why[244000001] != "biggest" {
		t.Errorf("%v, want 244000001 the biggest", why)
	}
	var ps []model.Passage
	gdb.Order("mmsi").Find(&ps)
	if len(ps) != 2 || ps[0].Draught != 0 || ps[1].Draught != 6.5 {
		t.Errorf("draught must be this passage's own: %+v", ps)
	}
}
