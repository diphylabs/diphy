// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"reflect"
	"testing"

	"diphy/internal/core/events"
)

func TestSnapChanges(t *testing.T) {
	was := watchSnap{Name: "PI3UTR", Freq: 145.575e6, BW: 12e3, Mod: "NFM"}
	for _, c := range []struct {
		now  watchSnap
		want []string
	}{
		{watchSnap{Name: "PI3UTR", Freq: 145.5755e6, BW: 11e3, Mod: "NFM"}, nil}, // wobbling within its channel
		{watchSnap{Name: "PI3UTR", Freq: 145.6e6, BW: 12e3, Mod: "NFM"}, []string{"moved 145.575 MHz → 145.6 MHz"}},
		{watchSnap{Name: "PI3UTR", Label: "Utrecht repeater", Freq: 145.575e6, Mod: "DMR"},
			[]string{"identified as Utrecht repeater", "modulation NFM → DMR"}},
		{watchSnap{Freq: 145.575e6, Mod: "NFM"}, []string{"named no longer PI3UTR"}},
	} {
		if got := was.changes(c.now); !reflect.DeepEqual(got, c.want) {
			t.Errorf("changes to %+v = %q, want %q", c.now, got, c.want)
		}
	}
}

func TestSnapOf(t *testing.T) {
	e := events.Entity{Name: "x", FreqHz: 433.92e6, Attrs: `{"service":"unknown","mode":"OOK","bandwidth_hz":20000}`}
	if got := snapOf(e, "Doorbell"); got != (watchSnap{Name: "x", Label: "Doorbell", Freq: 433.92e6, BW: 20000, Mod: "OOK", Ident: "Doorbell"}) {
		t.Errorf("snapOf = %+v", got)
	}
	// What the tool identified it as counts until someone identifies it in the Logbook.
	o := events.Entity{Name: "LoRa", FreqHz: 868.1e6, Attrs: `{"modulation":"CSS","identity":"LoRa"}`}
	if got := snapOf(o, ""); got.Ident != "LoRa" {
		t.Errorf("snapOf(tool identity).Ident = %q", got.Ident)
	}
	if got := snapOf(o, "Gate opener"); got.Ident != "Gate opener" {
		t.Errorf("snapOf(label over identity).Ident = %q", got.Ident)
	}
	if got := snapOf(events.Entity{Name: "70 cm amateur", Attrs: `{"identity":""}`}, ""); got.Ident != "" {
		t.Errorf("snapOf(only the band).Ident = %q", got.Ident)
	}
}

func TestFmtHz(t *testing.T) {
	for hz, want := range map[float64]string{145.575e6: "145.575 MHz", 612e3: "612 kHz", 1.2e9: "1.2 GHz", 50: "50 Hz", 7.07412345e6: "7.0741 MHz"} {
		if got := fmtHz(hz); got != want {
			t.Errorf("fmtHz(%g) = %q, want %q", hz, got, want)
		}
	}
}

func TestWatchQuery(t *testing.T) {
	if got := watchQuery("?kind=aircraft&sort=name&dir=asc&id=4&lo=1e6"); got != "kind=aircraft&lo=1e6" {
		t.Errorf("watchQuery = %q", got)
	}
}

func TestWatchApply(t *testing.T) {
	str, yes, no, n := func(s string) *string { return &s }, true, false, 30
	w := events.Watch{QuietMin: quietDefault}
	if _, err := (watchReq{Name: str("  Night   repeaters "), Query: str("lo=1")}).apply(&w); err == nil {
		t.Error("a watch that alerts on nothing was accepted")
	}
	if _, err := (watchReq{Appears: &yes}).apply(&w); err != nil || w.Name != "Night repeaters" || w.Query != "lo=1" {
		t.Errorf("apply: %+v, %v", w, err)
	}
	if restart, _ := (watchReq{Query: str("lo=2")}).apply(&w); !restart {
		t.Error("new filters must start the watch afresh")
	}
	if restart, _ := (watchReq{Changes: &yes, Appears: &no}).apply(&w); restart {
		t.Error("changing when it alerts must not start the watch afresh")
	}
	if _, err := (watchReq{Changes: &no, Ident: &yes}).apply(&w); err != nil || !w.Identified {
		t.Errorf("a watch on identification alone: %+v, %v", w, err)
	}
	if restart, _ := (watchReq{QuietMin: &n}).apply(&w); !restart {
		t.Error("a new quiet time must start the watch afresh")
	}
	big := quietMax + 1
	if _, err := (watchReq{QuietMin: &big}).apply(&w); err == nil {
		t.Error("a quiet time over a week was accepted")
	}
	w.QuietMin = quietDefault
	if _, err := (watchReq{Ident: &no, Record: &yes, PerHour: &n}).apply(&w); err != nil || !w.Record {
		t.Errorf("a watch that only records: %+v, %v", w, err)
	}
	few, many := remindMin-1, remindMax+1
	if _, err := (watchReq{Remind: &few}).apply(&w); err == nil {
		t.Error("a reminder more often than allowed was accepted")
	}
	if _, err := (watchReq{Remind: &many}).apply(&w); err == nil {
		t.Error("a reminder less often than a day was accepted")
	}
	w.RemindSec = 0
	over := recordMax + 1
	if _, err := (watchReq{PerHour: &over}).apply(&w); err == nil {
		t.Error("more recordings an hour than allowed were accepted")
	}
}

func TestIdentifiedWhat(t *testing.T) {
	e := events.Entity{Name: "70 cm amateur", FreqHz: 433.92e6}
	if got := identifiedWhat("LoRa", "", e); got != "identified as LoRa on 433.92 MHz" {
		t.Errorf("identifiedWhat = %q", got)
	}
	e.Name = "LoRa"
	if got := identifiedWhat("LoRa", "", e); got != "identified on 433.92 MHz" {
		t.Errorf("identifiedWhat, already called that = %q", got)
	}
}
