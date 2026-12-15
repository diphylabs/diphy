// SPDX-License-Identifier: AGPL-3.0-or-later

package geo

import (
	"math"
	"testing"
)

func TestHaversine(t *testing.T) {
	// Amsterdam Schiphol to London Heathrow: about 370 km.
	if d := Haversine(52.3105, 4.7683, 51.4700, -0.4543); math.Abs(d-370) > 5 {
		t.Errorf("got %.1f km", d)
	}
}

func TestParseLocation(t *testing.T) {
	if la, lo, err := ParseLocation(" 52.3105, 4.7683 "); err != nil || *la != 52.3105 || *lo != 4.7683 {
		t.Fatalf("got %v %v %v", la, lo, err)
	}
	if la, _, err := ParseLocation(""); la != nil || err != nil {
		t.Fatal("empty location should be none")
	}
	for _, bad := range []string{"52.3", "95,4", "a,b", "1,2,3", "52,181"} {
		if _, _, err := ParseLocation(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestFormatLocation(t *testing.T) {
	la, lo := 52.31054, 4.76831
	if got := FormatLocation(&la, &lo); got != "52.3105,4.7683" {
		t.Errorf("got %q", got)
	}
	if got := FormatLocation(nil, nil); got != "not set" {
		t.Errorf("got %q", got)
	}
}
