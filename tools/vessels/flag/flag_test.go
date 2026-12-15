// SPDX-License-Identifier: AGPL-3.0-or-later

package flag

import "testing"

func TestOf(t *testing.T) {
	for _, c := range []struct {
		mmsi       uint32
		kind, code string
	}{
		{244123456, "ship", "NL"},
		{636012345, "ship", "LR"},
		{366999999, "ship", "US"},
		{2442000, "base", "NL"},   // 002442000
		{992441234, "aton", "NL"}, // 99 MID xxxx
		{111232123, "sar_aircraft", "GB"},
		{970123456, "sart", ""},
		{200100001, "ship", ""}, // MID 200 is not allocated (the simulator's ships)
	} {
		st := Of(c.mmsi)
		if st.Kind != c.kind || st.Code != c.code {
			t.Errorf("%09d: got %+v, want %s %s", c.mmsi, st, c.kind, c.code)
		}
	}
	if !Of(972000001).Distress() || Of(244123456).Distress() {
		t.Error("distress beacons")
	}
	if Of(244123456).Country != "Netherlands" {
		t.Error("country name")
	}
}
