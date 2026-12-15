// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import (
	"strings"
	"testing"
	"time"

	"diphy/internal/core/events"
	"diphy/tools/wildlife/decoder"
	"diphy/tools/wildlife/model"
)

func TestBeaconMortalityAndGone(t *testing.T) {
	tr := New(nil)
	now := time.Unix(1.8e9, 0)
	tr.now = func() time.Time { return now }
	tr.SetRegistry([]model.Tag{{ID: 7, Kind: model.KindBeacon, Label: "Fox F12", Species: "Red fox", FreqHz: 150.15e6, PPM: 40, MortPPM: 80}})
	var evs []events.Event
	tr.Emit = func(e events.Event) { evs = append(evs, e) }
	cfg := decoder.Config{Name: "sim-a"}
	at := float64(now.Unix())
	pulse := func() {
		now = time.Unix(0, int64(at*1e9))
		tr.Ingest(cfg, decoder.Pulse{TS: at, Freq: 150.1501e6, WidthMs: 20, SNR: 9, Sig: -70})
	}
	for k := 0; k < 30; k++ { // 40 a minute
		pulse()
		at += 1.5
	}
	for k := 0; k < 120; k++ { // 80 a minute: mortality mode
		pulse()
		at += 0.75
	}
	v := tr.View()
	if len(v.Live) != 1 || v.Live[0].Name != "Fox F12" || !v.Live[0].Mortality || v.Live[0].PPM < 78 || v.Live[0].Species != "Red fox" {
		t.Fatalf("live %+v", v.Live)
	}
	now = now.Add(BeaconGap + time.Minute)
	tr.Flush(false)
	var kinds []string
	for _, e := range evs {
		kinds = append(kinds, e.Kind)
		if e.Entity == nil || e.Entity.Key != "wildlife/tag/7" || e.Entity.Kind != "wildlife" {
			t.Errorf("event %+v", e)
		}
	}
	if strings.Join(kinds, " ") != "wildlife.seen wildlife.mortality wildlife.gone" {
		t.Errorf("events %v", kinds)
	}
	if len(tr.View().Live) != 0 {
		t.Error("still live after it went silent")
	}
}

func TestScopeMarksPulsesOfATag(t *testing.T) {
	tr := New(nil)
	now := time.Unix(1.8e9, 0)
	tr.now = func() time.Time { return now }
	gaps := []float64{0, 31.7, 75.9, 103.4} // ms from the first pulse
	at := float64(now.Unix())
	for k := 0; k < 4; k++ {
		for _, g := range gaps {
			ts := at + float64(k)*9.7 + g/1000
			now = time.Unix(0, int64(ts*1e9))
			tr.Ingest(decoder.Config{Name: "sim-a"}, decoder.Pulse{TS: ts, Freq: 150.1012e6, WidthMs: 2.4, SNR: 14, Sig: -60})
		}
	}
	v := tr.View()
	if len(v.Live) != 1 || !strings.HasPrefix(v.Live[0].Key, "coded/150.101/31.7-44.2-27.5/9.7") || v.Live[0].Hits != 4 {
		t.Fatalf("live %+v", v.Live)
	}
	marked := 0
	for _, p := range tr.Scope(60) {
		if p.Key == v.Live[0].Key {
			marked++
		}
	}
	if marked != 16 {
		t.Errorf("%d of 16 pulses marked", marked)
	}
}

func TestRegisteringALearnedBeacon(t *testing.T) {
	tr := New(nil)
	now := time.Unix(1.8e9, 0)
	tr.now = func() time.Time { return now }
	cfg := decoder.Config{Name: "sim-a"}
	at := float64(now.Unix())
	pulses := func(n int) {
		for k := 0; k < n; k++ {
			now = time.Unix(0, int64(at*1e9))
			tr.Ingest(cfg, decoder.Pulse{TS: at, Freq: 150.0605e6, WidthMs: 20, SNR: 9, Sig: -70})
			at += 1.5
		}
	}
	pulses(12)
	if v := tr.View(); len(v.Live) != 1 || v.Live[0].Key != "beacon/150.0605" {
		t.Fatalf("learned %+v", v.Live)
	}
	tr.SetRegistry([]model.Tag{{ID: 2, Kind: model.KindBeacon, Label: "Fox F12", FreqHz: 150.0605e6, PPM: 40, MortPPM: 80}})
	pulses(8)
	l, ok := tr.LiveOf("tag/2")
	if !ok || l.Name != "Fox F12" || l.Hits < 3 {
		t.Errorf("registered beacon %+v %v", l, ok)
	}
}
