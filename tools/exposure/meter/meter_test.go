// SPDX-License-Identifier: AGPL-3.0-or-later

package meter

import (
	"math"
	"strings"
	"testing"
	"time"

	"diphy/internal/core/events"
	"diphy/tools/exposure/norms"
)

func band(id string) norms.Band {
	for _, b := range norms.Bands {
		if b.ID == id {
			return b
		}
	}
	panic(id)
}

func TestFieldOf(t *testing.T) {
	// A half-wave dipole (2.15 dBi) at 100 MHz in 1 V/m delivers about +5 dBm.
	if e := norms.FieldOf(5.0, 100e6, 2.15); math.Abs(e-1) > 0.02 {
		t.Errorf("dipole at 100 MHz: %.3f V/m, want 1", e)
	}
}

func TestSettingsField(t *testing.T) {
	s := DefaultSettings()
	// −30 dBm into a HackRF (NF 20 dB): X = 10^((−30 + 173.98 − 20)/10) Hz.
	x := math.Pow(10, (-30+173.98-20)/10)
	b := band("dl900")
	e := s.Field(x, "hackrf", b)
	want := math.Pow(10, (-30+107+20*math.Log10(b.Fc()/1e6)-29.79-120)/20)
	if math.Abs(e-want)/want > 1e-9 {
		t.Errorf("field %.4f, want %.4f", e, want)
	}
	s.OffsetDb = 6 // +6 dB of power doubles the field
	if e2 := s.Field(x, "hackrf", b); math.Abs(e2/e-2) > 0.01 {
		t.Errorf("offset: %.4f / %.4f", e2, e)
	}
	if s.Field(0, "hackrf", b) != 0 {
		t.Error("no excess must be no field")
	}
}

func TestLimits(t *testing.T) {
	for _, c := range []struct {
		id   string
		f, e float64
	}{
		{"eu", 900e6, 41.25}, {"eu", 1800e6, 58.34},
		{"fcc", 900e6, 47.55}, {"fcc", 1800e6, 61.38}, // 6 W/m², then 10 W/m²
		{"cn", 900e6, 12}, {"cn", 1800e6, 12},
	} {
		if got := norms.StandardByID(c.id).LimitE(c.f); math.Abs(got-c.e) > 0.05 {
			t.Errorf("%s at %.0f MHz: %.2f V/m, want %.2f", c.id, c.f/1e6, got, c.e)
		}
	}
	if norms.StandardByID("brussels-in").ID != "eu" {
		t.Error("an unknown (old) standard must fall back to the EU")
	}
}

func TestReceiverOf(t *testing.T) {
	if r := receiverOf("h", "hackrf", "soapy", "LNA=32,VGA=20"); r.Kind != "hackrf" || r.NF != 20 || r.Rate != 20e6 {
		t.Errorf("%+v", r)
	}
	if r := receiverOf("h", "hackrf", "soapy", "LNA=32,VGA=20,AMP=14"); r.Kind != "hackrf+amp" || r.NF != 11 {
		t.Errorf("%+v", r)
	}
	if r := receiverOf("s", "", "simulator", ""); r.Kind != "diphysim" || r.Rate != 0 {
		t.Errorf("%+v", r)
	}
}

func TestIngestViewAndAlerts(t *testing.T) {
	var evs []events.Event
	m := New(nil, "http://x/", DefaultSettings())
	m.Emit = func(e events.Event) { evs = append(evs, e) }
	b := band("dl900")
	now := time.Now()
	// Pick X for 10 V/m at 900 MHz: about 24 % of the EU's 41 V/m, so no alert at 50 %.
	s := m.Settings()
	target := 10.0
	x := 1e9
	x *= math.Pow(target/s.Field(x, "hackrf", b), 2)
	reply := bandpowerReply{
		Scanners: []scannerStatus{{Name: "HackRF", Driver: "soapy", Kind: "hackrf", Gain: "LNA=32,VGA=20"}},
		Bands: []bandPower{{Scanner: "HackRF", Lo: b.Lo, Hi: b.Hi, Step: 78125, Covered: b.Hi - b.Lo,
			Excess: x / 78125, RowDb: 10*math.Log10(20e6/78125) - 30, Updated: now}},
	}
	m.Ingest(reply, now)
	v := m.View()
	if !v.Status.OK || v.Total == nil || math.Abs(v.Total.E-target) > 0.01 {
		t.Fatalf("view %+v total %+v", v.Status, v.Total)
	}
	for _, st := range v.Standards {
		want := 100 * target / st.LimitE(b.Fc())
		if st.Pct == nil || math.Abs(*st.Pct-want) > 0.1 {
			t.Errorf("%s: %v %%, want %.1f", st.ID, st.Pct, want)
		}
	}
	if len(evs) != 0 {
		t.Fatalf("no alert expected at 24 %%: %+v", evs)
	}
	// China's 12 V/m: 10 V/m is 83 %, over the 50 % alert: alert once, then back to normal.
	st := m.Settings()
	st.Standard = "cn"
	m.SetSettings(st)
	m.Ingest(reply, now) // same sweep: no new sample, but alerts are checked
	m.Ingest(reply, now)
	if len(evs) != 1 || evs[0].Kind != "exposure.high" {
		t.Fatalf("want one exposure.high, got %+v", evs)
	}
	st.Standard = "eu"
	m.SetSettings(st)
	m.Ingest(reply, now)
	if len(evs) != 2 || evs[1].Kind != "exposure.normal" {
		t.Fatalf("want exposure.normal, got %+v", evs)
	}
	// The radio near full scale: one overload event.
	reply.Bands[0].RowDb = 10*math.Log10(20e6/78125) - 5
	reply.Bands[0].Updated = now.Add(time.Second)
	m.Ingest(reply, now.Add(time.Second))
	m.Ingest(reply, now.Add(time.Second))
	if len(evs) != 3 || evs[2].Kind != "exposure.overload" {
		t.Fatalf("want exposure.overload, got %+v", evs)
	}
}

func TestStaleDataIsIgnored(t *testing.T) {
	m := New(nil, "http://x/", DefaultSettings())
	b := band("dl800")
	now := time.Now()
	m.Ingest(bandpowerReply{Bands: []bandPower{{Scanner: "a", Lo: b.Lo, Hi: b.Hi, Step: 1e5, Covered: 1e6, Excess: 10, Updated: now.Add(-time.Hour)}}}, now)
	if v := m.View(); v.Status.OK || v.Total != nil {
		t.Errorf("an hour-old sweep must not count: %+v", v.Status)
	}
}

func TestNoDataMessage(t *testing.T) {
	msg := noDataMessage(bandpowerReply{Scanners: []scannerStatus{{Name: "diphysim-sim-a", Lo: 500e3, Hi: 200e6, State: "scanning"}}})
	if !strings.Contains(msg, "diphysim-sim-a sweeps 0.5–200 MHz") || !strings.Contains(msg, "None reaches") {
		t.Errorf("%s", msg)
	}
	msg = noDataMessage(bandpowerReply{Scanners: []scannerStatus{{Name: "hackrf", Lo: 24e6, Hi: 2000e6, State: "scanning"}}})
	if !strings.Contains(msg, "no recent sweep") {
		t.Errorf("%s", msg)
	}
}
