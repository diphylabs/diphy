// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"strings"
	"testing"

	"diphy/tools/assistant/station"
)

func TestDirect(t *testing.T) {
	book := []Section{
		{Title: "Aircraft: what it is for", Text: "Planes overhead on a live map, from ADS-B on 1090 MHz."},
		{Title: "Aircraft: getting started", Text: "1. Give a radio to Aircraft.\n2. Open Aircraft."},
		{Title: "Aircraft: if something is wrong", Text: "No aircraft: The radio needs a 1090 MHz antenna.\nAircraft without a position: Normal at first."},
	}
	got := Direct("Why does Aircraft show no planes?", book, nil)
	if !strings.Contains(got, "**No aircraft**: The radio needs a 1090 MHz antenna.") || !strings.HasSuffix(got, "[3]") {
		t.Fatalf("%q", got)
	}
	if got := Direct("What is Aircraft for?", book, nil); !strings.HasSuffix(got, "[1]") {
		t.Fatalf("%q", got)
	}
	now := []station.Section{{Title: "Station now: the Watchlist", Text: "Read from the station at 05:30 UTC.\nThe Watchlist has 2 watches."}}
	if got := Direct("how many watches?", book, now); got != "The Watchlist has 2 watches. [4]" {
		t.Fatalf("%q", got)
	}
	if Direct("anything", nil, nil) != Unknown {
		t.Fatal("no sections, yet an answer")
	}
}
