// SPDX-License-Identifier: AGPL-3.0-or-later

package antenna

import "testing"

func TestFit(t *testing.T) {
	for _, c := range []struct {
		id, ranges string
		hz         float64
		want       Fit
	}{
		{"", "", 145e6, Unknown},
		{"gone", "", 145e6, Unknown}, // a type no longer in the list
		{"loop", "", 518e3, Good},
		{"wire", "", 518e3, Poor},
		{"wire", "300k-30M", 518e3, Good}, // the operator knows their wire better
		{"dual-band", "", 145.5e6, Good},
		{"dual-band", "", 433.92e6, Good},
		{"dual-band", "", 156.8e6, Poor},
		{"adsb", "", 7.88e6, Poor},
		{"other", "50 MHz - 54 MHz", 51e6, Good},
	} {
		if got := FitOf(c.id, c.ranges, c.hz); got != c.want {
			t.Errorf("FitOf(%q, %q, %g) = %s, want %s", c.id, c.ranges, c.hz, got, c.want)
		}
	}
}

func TestCheck(t *testing.T) {
	for _, ok := range [][2]string{{"", ""}, {"loop", ""}, {"other", "144M-148M, 430M-440M"}, {"discone", "100M-1.3G"}} {
		if err := Check(ok[0], ok[1]); err != nil {
			t.Errorf("Check(%q, %q): %v", ok[0], ok[1], err)
		}
	}
	for _, bad := range [][2]string{{"", "1M-2M"}, {"dish of the day", ""}, {"other", ""}, {"loop", "30M"}, {"loop", "30M-1M"}, {"loop", "a-b"}, {"loop", "NaN-3M"}} {
		if Check(bad[0], bad[1]) == nil {
			t.Errorf("Check(%q, %q) accepted", bad[0], bad[1])
		}
	}
}

func TestTypes(t *testing.T) {
	seen := map[string]bool{}
	for _, a := range Types {
		if seen[a.ID] || a.Name == "" {
			t.Errorf("type %+v", a)
		}
		seen[a.ID] = true
		for _, r := range a.Ranges {
			if !(r.Lo < r.Hi) {
				t.Errorf("%s: %+v", a.ID, r)
			}
		}
		if len(a.Ranges) == 0 && a.ID != Other {
			t.Errorf("%s has no range", a.ID)
		}
	}
}
