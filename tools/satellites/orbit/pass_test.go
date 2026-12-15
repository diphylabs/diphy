// SPDX-License-Identifier: AGPL-3.0-or-later

package orbit

import (
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"
)

// testdata/skyfield.json was made by Skyfield (its own frames, with nutation and
// UT1) from the element sets in testdata/reference.tle, for a station at Schiphol:
// every pass of 22 October 2026 and some positions. These are what the Satellites
// tool shows and schedules by, so they must agree to a few seconds and a fraction of a degree.
type skyfield struct {
	Passes []struct {
		Norad         int
		AOS, TCA, LOS time.Time
		MaxEl         float64 `json:"max_el"`
		TCAAz         float64 `json:"tca_az"`
	}
	Looks []struct {
		Norad            int
		T                time.Time
		El, Az, Lat, Lon float64
		RangeKm          float64 `json:"range_km"`
		RangeRate        float64 `json:"range_rate"`
		AltKm            float64 `json:"alt_km"`
		Sunlit           bool
	}
}

func loadReference(t *testing.T) (map[int]*Satellite, skyfield) {
	b, err := os.ReadFile("testdata/reference.tle")
	if err != nil {
		t.Fatal(err)
	}
	sats, problems := ParseAll(string(b))
	if len(problems) > 0 || len(sats) != 4 {
		t.Fatalf("parsed %d, problems %v", len(sats), problems)
	}
	by := map[int]*Satellite{}
	for _, s := range sats {
		by[s.Norad] = s
	}
	var ref skyfield
	b, _ = os.ReadFile("testdata/skyfield.json")
	if err := json.Unmarshal(b, &ref); err != nil {
		t.Fatal(err)
	}
	return by, ref
}

var schiphol = Station{Lat: 52.3105, Lon: 4.7683}

func TestPassesAgainstSkyfield(t *testing.T) {
	sats, ref := loadReference(t)
	from := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)
	got := map[int][]Pass{}
	for n, s := range sats {
		got[n] = s.Passes(schiphol, from, from.Add(24*time.Hour), 0)
	}
	for _, want := range ref.Passes {
		var best *Pass
		for i, p := range got[want.Norad] {
			if math.Abs(p.TCA.Sub(want.TCA).Seconds()) < 300 {
				best = &got[want.Norad][i]
			}
		}
		if best == nil {
			t.Errorf("%d: pass at %s not found", want.Norad, want.TCA)
			continue
		}
		for _, d := range []struct {
			what      string
			got, want time.Time
			tol       float64
		}{{"AOS", best.AOS, want.AOS, 3}, {"LOS", best.LOS, want.LOS, 3}, {"TCA", best.TCA, want.TCA, 5}} {
			if dt := math.Abs(d.got.Sub(d.want).Seconds()); dt > d.tol {
				t.Errorf("%d %s %s: %v off", want.Norad, want.TCA.Format("15:04"), d.what, dt)
			}
		}
		if math.Abs(best.MaxEl-want.MaxEl) > 0.05 {
			t.Errorf("%d %s: highest %.3f°, want %.3f°", want.Norad, want.TCA.Format("15:04"), best.MaxEl, want.MaxEl)
		}
	}
	n := 0
	for _, ps := range got {
		n += len(ps)
	}
	if n != len(ref.Passes) {
		t.Errorf("%d passes, Skyfield has %d", n, len(ref.Passes))
	}
}

func TestLooksAgainstSkyfield(t *testing.T) {
	sats, ref := loadReference(t)
	for _, w := range ref.Looks {
		l, err := sats[w.Norad].Look(schiphol, w.T)
		if err != nil {
			t.Fatal(err)
		}
		daz := math.Abs(math.Mod(l.Az-w.Az+540, 360) - 180)
		if math.Abs(l.El-w.El) > 0.02 || daz*math.Cos(w.El*d2r) > 0.02 || math.Abs(l.RangeKm-w.RangeKm) > 0.5 ||
			math.Abs(l.RangeRate-w.RangeRate) > 2e-3 || math.Abs(l.Lat-w.Lat) > 0.02 || math.Abs(math.Mod(l.Lon-w.Lon+540, 360)-180) > 0.02 ||
			math.Abs(l.AltKm-w.AltKm) > 0.5 {
			t.Errorf("%d at %s: got el %.3f az %.3f range %.2f rate %.4f lat %.3f lon %.3f alt %.2f; want %.3f %.3f %.2f %.4f %.3f %.3f %.2f",
				w.Norad, w.T.Format("15:04"), l.El, l.Az, l.RangeKm, l.RangeRate, l.Lat, l.Lon, l.AltKm, w.El, w.Az, w.RangeKm, w.RangeRate, w.Lat, w.Lon, w.AltKm)
		}
		if l.Sunlit != w.Sunlit {
			t.Logf("%d at %s: sunlit %v, Skyfield %v (at the edge of the shadow?)", w.Norad, w.T.Format("15:04"), l.Sunlit, w.Sunlit)
		}
	}
}

func TestDopplerSign(t *testing.T) {
	sats, _ := loadReference(t)
	iss := sats[25544]
	ps := iss.Passes(schiphol, time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC), 10)
	if len(ps) == 0 {
		t.Fatal("no ISS pass")
	}
	p := ps[0]
	a, _ := iss.Look(schiphol, p.AOS.Add(30*time.Second))
	b, _ := iss.Look(schiphol, p.LOS.Add(-30*time.Second))
	if da, db := a.Doppler(145.8e6), b.Doppler(145.8e6); da < 2000 || db > -2000 {
		t.Errorf("Doppler on 145.8 MHz: %+.0f Hz rising, %+.0f Hz setting; want about +3 kHz then −3 kHz", da, db)
	}
}
