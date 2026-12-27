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
	"diphy/tools/aircraft/acdb"
	"diphy/tools/aircraft/decoder"
	"diphy/tools/aircraft/model"
	"diphy/tools/aircraft/track"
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
	if err := gdb.Exec("TRUNCATE aircraft, aircraft_flights, aircraft_positions RESTART IDENTITY").Error; err != nil {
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
	s := &Server{DB: gdb, Tracker: track.New(gdb, acdb.Open("")), PositionDays: 14}
	now := time.Now().UTC().Truncate(time.Second)
	day := now.Add(-20 * time.Hour)
	old := now.AddDate(0, 0, -40)
	create(t, gdb, &[]model.Aircraft{
		{Hex: "484001", Registration: "PH-AAA", TypeCode: "B738", TypeName: "Boeing 737-800", FirstSeen: old, LastSeen: now, Flights: 3},
		{Hex: "484002", Registration: "PH-BBB", TypeCode: "B738", TypeName: "Boeing 737-800", FirstSeen: day, LastSeen: day, Flights: 1},
		{Hex: "896001", TypeCode: "A388", TypeName: "Airbus A-380-800", FirstSeen: day, LastSeen: day, Flights: 1},
		{Hex: "484003", FirstSeen: day, LastSeen: day, Flights: 1}, // type unknown
	})
	create(t, gdb, &[]model.Flight{
		{Hex: "484001", Callsign: "KLM1", Operator: "KLM", Start: old, End: old.Add(time.Hour)},
		{Hex: "484001", Callsign: "TRA1", Operator: "Transavia", Start: day, End: day.Add(time.Hour)},
		{Hex: "896001", Callsign: "UAE1", Operator: "Emirates", Start: day.Add(time.Hour), End: day.Add(2 * time.Hour)},
		{Hex: "484003", Start: day, End: day.Add(time.Minute)},
	})
	alt := 3000
	var pts []model.Position
	for i := range 120 { // every 10 s for 20 minutes, 0.1° of latitude north of the antenna and going east
		pts = append(pts, model.Position{Time: day.Add(time.Duration(i) * 10 * time.Second), FlightID: 2, Hex: "484001", Lat: 52.1, Lon: 4.5 + float64(i)/1000, AltFt: &alt})
	}
	pts = append(pts, model.Position{Time: day.Add(time.Hour), FlightID: 3, Hex: "896001", Lat: 52, Lon: 3.5}, model.Position{Time: day, FlightID: 3, Hex: "896001", Lat: 0, Lon: 0})
	create(t, gdb, &pts)

	var c struct {
		Types    []TypeRow
		Airlines []AirlineRow
		Aircraft int
		Since    time.Time
	}
	get(t, s, "/api/collection", 200, &c)
	if len(c.Types) != 2 || c.Types[0].TypeCode != "B738" || c.Types[0].Aircraft != 2 || c.Types[0].Flights != 4 || !c.Types[0].FirstSeen.Equal(old) {
		t.Errorf("types: %+v", c.Types)
	}
	if len(c.Airlines) != 3 || c.Aircraft != 4 || !c.Since.Equal(old) {
		t.Errorf("airlines: %+v, %d aircraft since %v", c.Airlines, c.Aircraft, c.Since)
	}

	for q, want := range map[string][]string{
		"":                  {"484001", "484002", "484003", "896001"},
		"?type=B738":        {"484001", "484002"},
		"?operator=KLM":     {"484001"}, // flown for once, though it last flew for Transavia
		"?q=ph-b":           {"484002"},
		"?q=emirates":       {"896001"},
		"?q=transa&type=XX": {},
	} {
		var l struct {
			Aircraft []AircraftRow
			Total    int
		}
		get(t, s, "/api/aircraft"+q, 200, &l)
		got := map[string]bool{}
		for _, a := range l.Aircraft {
			got[a.Hex] = true
		}
		if len(got) != len(want) || l.Total != len(want) {
			t.Errorf("%q: %+v (total %d), want %v", q, l.Aircraft, l.Total, want)
		}
		for _, h := range want {
			if !got[h] {
				t.Errorf("%q: %s missing", q, h)
			}
		}
		if q == "" && l.Aircraft[0].Operator != "Transavia" {
			t.Errorf("operator %q, want the last one flown for", l.Aircraft[0].Operator)
		}
	}

	var d struct{ Flights []DayFlight }
	from, to := day.Add(-time.Hour).Format(time.RFC3339), day.Add(3*time.Hour).Format(time.RFC3339)
	get(t, s, "/api/day?"+url.Values{"from": {from}, "to": {to}}.Encode(), 200, &d)
	if len(d.Flights) != 3 { // not the one of 40 days ago
		t.Fatalf("day: %+v", d.Flights)
	}
	for _, f := range d.Flights {
		if f.ID == 2 && (len(f.Points) < 40 || len(f.Points) > 41 || f.Points[0] != [4]float64{3600, 52.1, 4.5, 3000} || f.Registration != "PH-AAA") {
			t.Errorf("thinned track: %d points, %+v", len(f.Points), f)
		}
		if f.ID == 3 && f.Points[len(f.Points)-1][3] != -1 {
			t.Errorf("unknown altitude: %+v", f.Points)
		}
	}
	for _, q := range []string{"", "?from=x&to=y", "?from=" + from + "&to=" + from, "?from=2026-01-01T00:00:00Z&to=2026-01-09T00:00:00Z"} {
		get(t, s, "/api/day"+q, 400, nil)
	}

	var one struct {
		ByMonth []MonthCount `json:"by_month"`
	}
	get(t, s, "/api/aircraft/484001", 200, &one)
	n := 0
	for _, m := range one.ByMonth {
		n += m.Count
	}
	if n != 2 {
		t.Errorf("by month: %+v", one.ByMonth)
	}
	get(t, s, "/api/flights/2", 200, &one)

	var reach reach.Reach
	get(t, s, "/api/reach", 200, &reach)
	if len(reach.Km) != 0 {
		t.Errorf("reach without a location: %+v", reach)
	}
	lat, lon := 52.0, 4.5
	s.Tracker.Ingest(decoder.Config{Name: "rtl", Lat: &lat, Lon: &lon}, decoder.Snapshot{Now: float64(time.Now().Unix())})
	get(t, s, "/api/reach", 200, &reach)
	if len(reach.Km) != 36 || reach.Km[0] < 11 || reach.Km[0] > 12 || reach.Km[27] < 68 || reach.Km[27] > 69 || reach.Km[18] != 0 {
		t.Errorf("reach (north 11, west 68, and not the wrong position at 0, 0): %+v", reach)
	}
}
