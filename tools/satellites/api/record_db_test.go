// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"diphy/internal/core/db"
	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/elements"
	"diphy/tools/satellites/model"
	"diphy/tools/satellites/orbit"
	"diphy/tools/satellites/plan"
	"diphy/tools/satellites/receivers"
	"diphy/tools/satellites/record"
)

// The record's queries, on PostgreSQL. DIPHY_TEST_DATABASE_URL names a database these
// tests may empty.
func testServer(t *testing.T) *Server {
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
	if err := model.Migrate(gdb); err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec("TRUNCATE satellite_passes, satellite_choices, satellite_catalog, satellite_elements RESTART IDENTITY").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if db, err := gdb.DB(); err == nil {
			db.Close()
		}
	})
	book := &catalog.Book{DB: gdb}
	if err := book.Load(); err != nil {
		t.Fatal(err)
	}
	els := elements.New(gdb)
	if err := els.Load("../orbit/testdata/reference.tle", catalog.SimTLEs()); err != nil {
		t.Fatal(err)
	}
	store := record.New(gdb, t.TempDir(), "satdump")
	return &Server{DB: gdb, Store: store, Radios: receivers.New(context.Background(), nil, "", store, book, els), Catalog: book, Elements: els,
		Station: &orbit.Station{Lat: 52.31, Lon: 4.77}}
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

func TestRecord(t *testing.T) {
	s := testServer(t)
	now := time.Now().UTC().Truncate(time.Second)
	pass := func(norad int, name, decoder, status string, ago time.Duration, el, snr float64, lines int, day bool) model.Pass {
		at := now.Add(-ago)
		return model.Pass{Norad: norad, Name: name, Decoder: decoder, Status: status, AOS: at, TCA: at.Add(6 * time.Minute), LOS: at.Add(12 * time.Minute),
			MaxEl: el, PeakSNR: snr, Lines: lines, Daylight: day, Products: model.JSON("[]"), SNR: model.JSON("[]")}
	}
	const h = time.Hour
	if err := s.DB.Create(&[]model.Pass{
		pass(59051, "METEOR-M2 4", catalog.SatDump, model.Done, 50*h, 70, 15, 1400, true),
		pass(59051, "METEOR-M2 4", catalog.SatDump, model.Done, 40*h, 80, 18, 1600, false), // longer, but by night
		pass(59051, "METEOR-M2 4", catalog.SatDump, model.Done, 26*h, 25, 9, 700, true),
		pass(59051, "METEOR-M2 4", catalog.SatDump, model.Empty, 14*h, 21, 30, 0, true), // noise, not a record
		pass(25544, "ISS (ZARYA)", catalog.Audio, model.Done, 30*h, 60, 24, 0, true),
		pass(25544, "ISS (ZARYA)", catalog.Audio, model.Done, 28*h, 22, 11, 0, true),
		pass(12345, "GONE", catalog.Audio, model.Done, 60*h, 33, 5, 0, true),   // no longer in the catalogue
		pass(12346, "NEVER", catalog.Audio, model.Empty, 60*h, 33, 1, 0, true), // nor this one, and nothing came of it
	}).Error; err != nil {
		t.Fatal(err)
	}

	var c struct {
		Satellites []Kept
		Passes     int
		Received   int
		Since      time.Time
		Feats      []Feat
	}
	get(t, s, "/api/collection", 200, &c)
	by := map[int]Kept{}
	for _, k := range c.Satellites {
		by[k.Norad] = k
	}
	if m := by[59051]; m.Passes != 4 || m.Received != 3 || m.Pictures != 3 || m.PeakSNR != 18 || m.Best == nil || m.Best.Lines != 1400 {
		t.Errorf("Meteor: %+v, best %+v", m, m.Best)
	}
	if i := by[25544]; i.Recordings != 2 || i.Pictures != 0 || i.Best != nil {
		t.Errorf("ISS: %+v", i)
	}
	if m, ok := by[57166]; !ok || m.Received != 0 || m.First != nil {
		t.Errorf("a satellite not received yet: %+v", m)
	}
	if _, ok := by[12345]; !ok {
		t.Error("a satellite taken out of the catalogue is lost from the collection")
	}
	if _, ok := by[12346]; ok {
		t.Error("a satellite neither in the catalogue nor received is listed")
	}
	if _, ok := by[99901]; ok {
		t.Error("the simulator's satellites are listed without a simulated radio")
	}
	if c.Received != 6 || c.Passes != 7 || !c.Since.Equal(now.Add(-60*h)) {
		t.Errorf("%d of %d received since %s", c.Received, c.Passes, c.Since)
	}
	feats := map[string]float64{}
	for _, f := range c.Feats {
		feats[f.Kind] = f.Pass.MaxEl
	}
	if feats["strongest"] != 60 || feats["longest"] != 80 || feats["lowest"] != 22 {
		t.Errorf("feats: %v", feats)
	}

	var one struct {
		Passes, Received int
		Latest           []model.Pass
		ByMonth          []MonthCount `json:"by_month"`
		Satellite        catalog.Satellite
	}
	get(t, s, "/api/satellites/59051", 200, &one)
	n := 0
	for _, m := range one.ByMonth {
		n += m.Count
	}
	if one.Passes != 4 || one.Received != 3 || n != 3 || len(one.Latest) != 4 || one.Latest[0].Status != model.Empty || one.Satellite.Name != "METEOR-M2 4" {
		t.Errorf("one satellite: %+v", one)
	}
	get(t, s, "/api/satellites/12345", 200, &one)
	get(t, s, "/api/satellites/1", 404, nil)

	var ps struct{ Passes []model.Pass }
	for path, want := range map[string]int{
		"/api/passes?show=pictures": 3, "/api/passes?show=recordings": 3, "/api/passes?show=empty": 2, "/api/passes": 8, "/api/passes?norad=59051": 4,
		"/api/passes?show=pictures&before=" + now.Add(-26*h).Format(time.RFC3339): 2,
	} {
		if get(t, s, path, 200, &ps); len(ps.Passes) != want {
			t.Errorf("%s: %d passes, want %d", path, len(ps.Passes), want)
		}
	}
}

func TestSky(t *testing.T) {
	s := testServer(t)
	var sky struct {
		Passes []plan.Ahead
		Nights [][2]time.Time
	}
	get(t, s, "/api/sky", 200, &sky)
	if len(sky.Nights) == 0 {
		t.Error("no nights")
	}
	for _, a := range sky.Passes {
		if a.State != "" || a.Links == nil {
			t.Errorf("no radio is here, but %s is %q", a.Name, a.State)
		}
	}
	s.Station = nil
	get(t, s, "/api/sky", 200, &sky)
	if len(sky.Passes) != 0 {
		t.Errorf("%d passes over nowhere", len(sky.Passes))
	}
	var live struct{ Positions []Position }
	get(t, s, "/api/live", 200, &live)
	if len(live.Positions) == 0 {
		t.Error("without a station the map shows no satellites")
	}
	for _, p := range live.Positions {
		if p.El > 0 {
			t.Errorf("%s is up, seen from nowhere", p.Name)
		}
	}
}
