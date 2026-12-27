// SPDX-License-Identifier: AGPL-3.0-or-later

package orbit

import (
	"testing"
	"time"
)

func TestVisible(t *testing.T) {
	sats, _ := loadReference(t)
	iss := sats[25544]
	from := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	passes := iss.Passes(schiphol, from, from.AddDate(0, 0, 60), 3) // long enough for mornings and evenings
	seen, fades := 0, 0
	for _, p := range passes {
		v := iss.Visible(schiphol, p)
		if v == nil {
			continue
		}
		seen++
		if p.Daylight {
			t.Errorf("the pass of %s is by day", p.AOS)
		}
		if v.From.Before(p.AOS) || v.To.After(p.LOS) || !v.To.After(v.From) || v.MaxEl > p.MaxEl+.1 {
			t.Errorf("seen from %s to %s at most %.0f° up, in a pass from %s to %s, %.0f° up", v.From, v.To, v.MaxEl, p.AOS, p.LOS, p.MaxEl)
		}
		for _, l := range iss.Track(schiphol, v.From, v.To, 10*time.Second) {
			if !l.Sunlit || l.El < sightEl-.2 || SunElevation(schiphol, l.T) > sightSun {
				t.Errorf("at %s it is %.0f° up, sunlit %v", l.T, l.El, l.Sunlit)
			}
		}
		if v.Fades {
			fades++
			after, _ := iss.Look(schiphol, v.To.Add(10*time.Second))
			if after.Sunlit || after.El < sightEl {
				t.Errorf("it does not fade at %s: %.0f° up, sunlit %v", v.To, after.El, after.Sunlit)
			}
		}
	}
	if seen == 0 || seen == len(passes) {
		t.Errorf("%d of %d passes can be seen", seen, len(passes))
	}
	if fades == 0 {
		t.Error("the ISS never goes into the shadow")
	}
}

func TestNights(t *testing.T) {
	noon := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	ns := Nights(schiphol, noon, noon.Add(36*time.Hour))
	if len(ns) != 2 {
		t.Fatalf("%d nights in 36 hours from noon, want 2 (the second cut off)", len(ns))
	}
	// At Schiphol the Sun set at about 16:30 UTC and rose at about 6:20 UTC.
	if s := ns[0][0].Sub(noon).Hours(); s < 4.4 || s > 4.7 {
		t.Errorf("the Sun sets at %s", ns[0][0])
	}
	if s := ns[0][1].Sub(noon).Hours(); s < 18.2 || s > 18.5 {
		t.Errorf("the Sun rises at %s", ns[0][1])
	}
	if !ns[1][1].Equal(noon.Add(36 * time.Hour)) {
		t.Errorf("the last night ends at %s", ns[1][1])
	}
	pole := Nights(Station{Lat: 89}, noon.AddDate(0, 2, 0), noon.AddDate(0, 2, 1))
	if len(pole) != 1 || pole[0][1].Sub(pole[0][0]) != 24*time.Hour {
		t.Errorf("polar night: %v", pole)
	}
}
