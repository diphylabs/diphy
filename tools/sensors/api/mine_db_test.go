// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"diphy/internal/core/db"
	"diphy/tools/sensors/model"
	"diphy/tools/sensors/track"
)

func call(t *testing.T, s *Server, method, path, body string, want int, out any) {
	t.Helper()
	mux := http.NewServeMux()
	s.Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	if w.Code != want {
		t.Fatalf("%s %s: %d, want %d: %s", method, path, w.Code, want, w.Body)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTrendsLimit(t *testing.T) {
	q := url.Values{}
	for i := 0; i <= maxTrends; i++ {
		q.Add("key", fmt.Sprintf("sensor/X/%d", i))
	}
	call(t, &Server{}, "GET", "/api/trends?"+q.Encode(), "", 400, nil)
	call(t, &Server{}, "GET", "/api/trends", "", 200, nil)
	call(t, &Server{}, "GET", "/api/trends?value=a'--", "", 400, nil)
}

func TestLinkOrigin(t *testing.T) {
	mux := http.NewServeMux()
	(&Server{}).Register(mux)
	r := httptest.NewRequest("POST", "/api/link", strings.NewReader(`{}`))
	r.Header.Set("Origin", "https://elsewhere.example")
	w := httptest.NewRecorder()
	if mux.ServeHTTP(w, r); w.Code != http.StatusForbidden {
		t.Errorf("a link from another site: %d, want 403", w.Code)
	}
}

func TestOpenings(t *testing.T) {
	for _, c := range []struct {
		name string
		rs   []contact
		want string
	}{
		{"nothing heard", nil, "[]"},
		{"closed throughout", []contact{{50, false}, {150, false}}, "[]"},
		{"open since before the period", []contact{{50, true}, {130, false}, {160, true}, {170, true}, {180, false}}, "[[100 130] [160 180]]"},
		{"open now", []contact{{50, false}, {190, true}}, "[[190 200]]"},
	} {
		if got := fmt.Sprint(openings(c.rs, 100, 200)); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// On PostgreSQL. DIPHY_TEST_DATABASE_URL names a database these tests may empty.
func TestLinkAndTrends(t *testing.T) {
	dsn := os.Getenv("DIPHY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DIPHY_TEST_DATABASE_URL not set: the readings' queries need PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gdb, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if d, err := gdb.DB(); err == nil {
			d.Close()
		}
	})
	if _, err := model.Migrate(gdb, 90); err != nil {
		t.Fatal(err)
	}
	if err := gdb.Exec("TRUNCATE sensors, sensor_readings").Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	const old, cur, other = "sensor/Nexus-TH/60", "sensor/Nexus-TH/113", "sensor/Toyota/0a1b"
	for _, m := range []model.Sensor{
		{Key: old, Model: "Nexus-TH", SensorID: "60", Category: "weather", FirstSeen: now.Add(-900 * time.Hour), LastSeen: now.Add(-5 * time.Hour), Last: `{"temperature_C":4,"rain_mm":10}`},
		{Key: cur, Model: "Nexus-TH", SensorID: "113", Category: "weather", FirstSeen: now.Add(-4 * time.Hour), LastSeen: now, Last: `{"temperature_C":6,"rain_mm":3}`},
		{Key: other, Model: "Toyota", SensorID: "0a1b", Category: "tyre", FirstSeen: now.Add(-990 * time.Hour), LastSeen: now, Last: `{"pressure_kPa":230}`},
	} {
		if err := gdb.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []model.Reading{
		{Time: now.Add(-6 * time.Hour), SensorKey: old, Data: `{"temperature_C":4,"rain_mm":10}`},
		{Time: now.Add(-3 * time.Hour), SensorKey: cur, Data: `{"temperature_C":5,"rain_mm":1}`},
		{Time: now.Add(-time.Hour), SensorKey: cur, Data: `{"temperature_C":6,"rain_mm":3}`},
	} {
		if err := gdb.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: gdb, Tracker: track.New(nil)}
	for body, want := range map[string]int{
		`{"key":"` + cur + `","replaces":"` + other + `"}`: 400, // another model
		`{"key":"` + old + `","replaces":"` + cur + `"}`:   400, // the wrong way round
		`{"key":"` + cur + `","replaces":"sensor/No/1"}`:   404,
		`{"key":"` + cur + `","replaces":"` + old + `"}`:   200,
	} {
		call(t, s, "POST", "/api/link", body, want, nil)
	}
	var d struct {
		Before []SensorRow
		Total  int
	}
	call(t, s, "GET", "/api/sensor?hours=24&key="+url.QueryEscape(cur), "", 200, &d)
	if len(d.Before) != 1 || d.Before[0].Key != old || d.Total != 3 {
		t.Errorf("the linked sensor: before %v, %d readings; want %s and 3", d.Before, d.Total, old)
	}
	var tr struct{ Trends map[string]Trend }
	call(t, s, "GET", "/api/trends?key="+url.QueryEscape(cur), "", 200, &tr)
	if got := tr.Trends[cur]; got.Value != "temperature_C" || len(got.Points) != 3 || got.Rain == nil || *got.Rain != 2 ||
		got.Min == nil || *got.Min != 4 || *got.Max != 6 || *got.Avg != 5 {
		t.Errorf("trend = %+v, want 3 points of temperature_C from 4 to 6 and 2 mm of rain", got)
	}
	call(t, s, "GET", "/api/trends?value=pressure_kPa&key="+url.QueryEscape(cur), "", 200, &tr)
	if got := tr.Trends[cur]; got.Value != "pressure_kPa" || len(got.Points) != 0 || got.Rain != nil {
		t.Errorf("a value it does not send: %+v, want no points", got)
	}
	// A door: closed, then open for the last two readings.
	if err := gdb.Create(&model.Sensor{Key: "sensor/DSC/1", Model: "DSC", SensorID: "1", Category: "security", FirstSeen: now.Add(-9 * time.Hour), LastSeen: now, Last: `{"contact_open":1}`}).Error; err != nil {
		t.Fatal(err)
	}
	opened := now.Add(-50 * time.Minute)
	for at, d := range map[time.Time]string{now.Add(-80 * time.Minute): `{"contact_open":0}`, opened: `{"contact_open":1}`, now.Add(-10 * time.Minute): `{"contact_open":1}`} {
		if err := gdb.Create(&model.Reading{Time: at, SensorKey: "sensor/DSC/1", Data: d}).Error; err != nil {
			t.Fatal(err)
		}
	}
	call(t, s, "GET", "/api/trends?key=sensor/DSC/1", "", 200, &tr)
	if got := tr.Trends["sensor/DSC/1"].Since; got == nil || got.Sub(opened).Abs() > time.Second {
		t.Errorf("open since %v, want %v", got, opened)
	}
	var l struct{ Sensors []SensorRow }
	call(t, s, "GET", "/api/sensors?hours=1&key="+url.QueryEscape(old), "", 200, &l)
	if len(l.Sensors) != 1 {
		t.Errorf("a pinned sensor silent for 5 h: %d rows, want 1", len(l.Sensors))
	}
	call(t, s, "POST", "/api/link", `{"key":"`+cur+`","replaces":""}`, 200, nil)
	call(t, s, "GET", "/api/sensor?hours=24&key="+url.QueryEscape(cur), "", 200, &d)
	if len(d.Before) != 0 || d.Total != 2 {
		t.Errorf("after taking the link back: before %v, %d readings", d.Before, d.Total)
	}
}
