// SPDX-License-Identifier: AGPL-3.0-or-later

package record

import (
	"math"
	"testing"
	"time"

	"diphy/internal/core/events"
	"diphy/tools/science/measure"
)

func TestCarrierReference(t *testing.T) {
	r := New(nil)
	cfg := measure.Config{Name: "sim-a", Measurement: measure.Doppler, Carriers: []float64{10e6}, Ref: 5e6}
	t0 := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	// The radio's clock is 1 ppm fast: the reference reads +5 Hz, the carrier +10 Hz
	// of it plus 0.3 Hz of Doppler.
	r.Carriers(cfg, []measure.Carrier{{T: t0, Freq: 10e6, Offset: 10.3, SNRDB: 30}, {T: t0, Freq: 5e6, Ref: true, Offset: 5, SNRDB: 30}})
	v := r.View()
	if len(v.Carriers) != 1 || v.Carriers[0].Now == nil {
		t.Fatalf("view: %+v", v)
	}
	if d := v.Carriers[0].Now.Doppler; math.Abs(d-0.3) > 1e-9 {
		t.Errorf("doppler %v, want 0.3", d)
	}
	if v.Carriers[0].Name != "WWV, WWVH, BPM" {
		t.Errorf("name %q", v.Carriers[0].Name)
	}
}

func TestCarrierHeardAndLost(t *testing.T) {
	r := New(nil)
	var got []string
	var last events.Event
	mentions := 0
	r.Emit = func(ev events.Event) {
		last = ev
		if ev.Kind == events.Heard {
			mentions++
			return
		}
		got = append(got, ev.Kind)
	}
	cfg := measure.Config{Name: "sim-a", Measurement: measure.Doppler, Carriers: []float64{10e6}}
	t0 := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	for s := 0; s < 20*60; s++ {
		snr := 25.0
		if s >= 5*60 { // fades out after five minutes
			snr = 2
		}
		r.Carriers(cfg, []measure.Carrier{{T: t0.Add(time.Duration(s) * time.Second), Freq: 10e6, SNRDB: snr}})
	}
	if len(got) != 2 || got[0] != "carrier.heard" || got[1] != "carrier.lost" {
		t.Errorf("events %v", got)
	}
	// Heard from the first minute to the fifth, mentioned every 30 s in between.
	if mentions != 7 {
		t.Errorf("%d mentions, want 7", mentions)
	}
	if want := t0.Add(5 * time.Minute); !last.Entity.LastSeen.Equal(want) {
		t.Errorf("lost: last heard %v, want %v", last.Entity.LastSeen, want)
	}
	if c := r.View().Carriers[0]; len(c.Points) > int(carrierLive/time.Second)+1 {
		t.Errorf("kept %d points", len(c.Points))
	}
}

func TestMeteorHours(t *testing.T) {
	now := time.Date(2026, 10, 22, 5, 20, 0, 0, time.Local)
	r := New(nil)
	r.now = func() time.Time { return now }
	var got []events.Event
	r.Emit = func(ev events.Event) { got = append(got, ev) }
	cfg := measure.Config{Name: "sim-a", Measurement: measure.Meteors, Freq: 143.05e6}
	r.Progress(cfg, measure.Progress{T: now.Add(-3 * time.Hour)}) // watching since 02:20
	for _, at := range []time.Duration{-150 * time.Minute, -90 * time.Minute, -80 * time.Minute, -10 * time.Minute} {
		r.Echo(cfg, measure.Echo{Start: now.Add(at), Freq: 143.05e6, Duration: 0.3, PeakSNR: 20})
	}
	r.Echo(cfg, measure.Echo{Start: now.Add(-5 * time.Minute), Freq: 143.05e6, Duration: 60, Long: true}) // interference: not counted
	r.Echo(cfg, measure.Echo{Start: now.Add(-2 * time.Minute), Freq: 143.05e6, Duration: 9.5, PeakSNR: 38})
	r.meteors[143.05e6].logged = hourOf(now) - 4*3600
	r.hourly()
	// 02:00 was not watched from its start; 03:00 and 04:00 were, with an echo each.
	var counts []string
	long := 0
	for _, ev := range got {
		switch ev.Kind {
		case "meteor.count":
			counts = append(counts, ev.Summary)
		case "meteor.long":
			long++
		}
	}
	if len(counts) != 2 || counts[0] != "1 meteor echo in an hour on 143.050 MHz" || counts[1] != counts[0] {
		t.Errorf("counts %q", counts)
	}
	if long != 1 {
		t.Errorf("%d long echoes, want 1", long)
	}
	v := r.View().Meteors[0]
	if v.ThisHour != 2 || v.Name != "GRAVES radar, France" || len(v.Hours) != 24 || len(v.Recent) != 6 {
		t.Errorf("view: this hour %d, name %q, %d hours, %d recent", v.ThisHour, v.Name, len(v.Hours), len(v.Recent))
	}
}

// The first echo puts the transmitter in the Logbook, without waiting for a whole hour.
func TestMeteorsInLogbookAtOnce(t *testing.T) {
	r := New(nil)
	var got []events.Event
	r.Emit = func(ev events.Event) { got = append(got, ev) }
	cfg := measure.Config{Name: "sim-a", Measurement: measure.Meteors, Freq: 143.05e6}
	t0 := time.Date(2026, 10, 22, 12, 5, 0, 0, time.UTC)
	r.Progress(cfg, measure.Progress{T: t0})
	r.Echo(cfg, measure.Echo{Start: t0.Add(time.Minute), Freq: 143.05e6, Duration: 60, Long: true}) // interference
	if len(got) != 0 {
		t.Fatalf("interference reported: %+v", got)
	}
	for _, s := range []int{120, 125, 160} { // the second comes too soon to mention
		r.Echo(cfg, measure.Echo{Start: t0.Add(time.Duration(s) * time.Second), Freq: 143.05e6, Duration: 0.3, PeakSNR: 20})
	}
	if len(got) != 2 {
		t.Fatalf("%d events, want 2: %+v", len(got), got)
	}
	e := got[0].Entity
	if got[0].Kind != events.Heard || got[0].Source != "science" || e == nil || e.Kind != "measurement" || e.Key != "science/meteors/143050000" {
		t.Errorf("event %+v, entity %+v", got[0], e)
	}
	if want := t0.Add(160 * time.Second); !got[1].Entity.LastSeen.Equal(want) {
		t.Errorf("last heard %v, want %v", got[1].Entity.LastSeen, want)
	}
}

// Between the hourly lines, each spectrum that shows the hydrogen line keeps its entry fresh.
func TestHydrogenKeptFresh(t *testing.T) {
	r := New(nil)
	var got []string
	r.Emit = func(ev events.Event) { got = append(got, ev.Kind) }
	cfg := measure.Config{Name: "sim-a", Measurement: measure.Hydrogen}
	t0 := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	for i, snr := range []float64{20, 20, 2} { // the last one does not show it
		at := t0.Add(time.Duration(i) * time.Minute)
		r.Spectrum(cfg, measure.Spectrum{Start: at, End: at.Add(time.Minute), Rest: measure.HIRest, PeakHz: measure.HIRest, Peak: 0.05, Noise: 0.001, SNR: snr})
	}
	if len(got) != 2 || got[0] != "hydrogen.spectrum" || got[1] != events.Heard {
		t.Errorf("events %v", got)
	}
}
