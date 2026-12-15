// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import (
	"math"
	"testing"
	"time"

	"diphy/tools/vessels/decoder"
)

func f(v float64) *float64 { return &v }
func i(v int) *int         { return &v }

func msg(at time.Time, typ int, mmsi uint32) decoder.Message {
	return decoder.Message{Type: typ, MMSI: mmsi, RxTime: float64(at.UnixNano()) / 1e9, SignalPower: f(-20)}
}

func TestIngestMerges(t *testing.T) {
	now := time.Unix(1760650000, 0)
	tr := New(nil)
	tr.now = func() time.Time { return now }
	lat, lon := 52.3105, 4.7683
	a := decoder.Config{Name: "rtl", Lat: &lat, Lon: &lon}
	b := decoder.Config{Name: "hackrf"}
	tr.Receivers = func() []Receiver { return []Receiver{{Radio: "rtl", Lat: &lat, Lon: &lon}} }

	pos := msg(now.Add(-2*time.Second), 1, 244123456)
	pos.Lat, pos.Lon, pos.Speed, pos.Course, pos.Heading, pos.Status, pos.StatusText = f(52.4), f(4.7683), f(12.3), f(90), i(91), i(0), "Under way using engine"
	tr.Ingest(a, pos)
	st := msg(now.Add(-time.Second), 5, 244123456)
	st.ShipName, st.Callsign, st.ShipType, st.Destination = "DIPHY STAR@@@", "PD1234", i(70), "IJMUIDEN"
	st.ToBow, st.ToStern, st.ToPort, st.ToStarboard, st.Draught = i(90), i(30), i(12), i(10), f(7.2)
	st.Month, st.Day, st.Hour, st.Minute = i(10), i(17), i(18), i(0)
	tr.Ingest(b, st)
	old := msg(now.Add(-time.Minute), 1, 244123456) // late, from another radio: not the latest position
	old.Lat, old.Lon, old.Speed = f(52.3), f(4.7), f(1)
	tr.Ingest(b, old)

	v := tr.View()
	if len(v.Vessels) != 1 {
		t.Fatalf("vessels: %+v", v.Vessels)
	}
	s := v.Vessels[0]
	if s.Name != "DIPHY STAR" || s.Callsign != "PD1234" || s.Class != "A" || s.TypeName != "Cargo" || s.Group != "cargo" ||
		s.Length != 120 || s.Beam != 22 || s.Destination != "IJMUIDEN" || s.ETA != "10-17 18:00" || s.Country != "Netherlands" {
		t.Errorf("static data: %+v", s)
	}
	if *s.Lat != 52.4 || *s.SOG != 12.3 || *s.Heading != 91 || s.Messages != 3 {
		t.Errorf("motion: %+v", s)
	}
	if len(s.Radios) != 2 || s.RangeKm == nil || math.Abs(*s.RangeKm-9.95) > 0.1 {
		t.Errorf("radios %v range %v", s.Radios, s.RangeKm)
	}
	if v.Stats.Ships != 1 || v.Stats.Moving != 1 || v.Stats.WithPosition != 1 || v.Stats.MsgRate != 3 || len(v.Receivers) != 1 {
		t.Errorf("stats: %+v", v.Stats)
	}
	// Silent for longer than LiveFor: off the map.
	now = now.Add(LiveFor + time.Second)
	if v := tr.View(); len(v.Vessels) != 0 {
		t.Errorf("stale vessel shown: %+v", v.Vessels)
	}
}

func TestStations(t *testing.T) {
	now := time.Unix(1760650000, 0)
	tr := New(nil)
	tr.now = func() time.Time { return now }
	cfg := decoder.Config{Name: "rtl"}
	aton := msg(now, 21, 992441234)
	aton.Name, aton.AidType, aton.AidTypeTxt, aton.Lat, aton.Lon = "IJM-N", i(20), "Cardinal Mark N", f(52.46), f(4.5)
	tr.Ingest(cfg, aton)
	base := msg(now, 4, 2442000)
	base.Lat, base.Lon = f(52.4), f(4.6)
	tr.Ingest(cfg, base)
	sart := msg(now, 1, 970123456)
	sart.Lat, sart.Lon = f(52.5), f(4.4)
	tr.Ingest(cfg, sart)
	byMMSI := map[uint32]Live{}
	for _, l := range tr.View().Vessels {
		byMMSI[l.MMSI] = l
	}
	if l := byMMSI[992441234]; l.Class != "aton" || l.Group != "aton" || l.TypeName != "Cardinal Mark N" || l.Name != "IJM-N" {
		t.Errorf("aid to navigation: %+v", l)
	}
	if l := byMMSI[2442000]; l.Class != "base" || NameOf(l) != "Base station 002442000" || l.Country != "Netherlands" {
		t.Errorf("base station: %+v", l)
	}
	if l := byMMSI[970123456]; l.Class != "sart" || !l.Distress || NameOf(l) != "AIS-SART 970123456" {
		t.Errorf("SART: %+v", l)
	}
	if v := tr.View(); v.Stats.Ships != 1 || v.Stats.Stations != 3 {
		t.Errorf("stats: %+v", v.Stats)
	}
}

func TestStoreThrottle(t *testing.T) {
	tr := New(nil)
	base := time.Unix(1760650000, 0)
	cfg := decoder.Config{Name: "rtl"}
	report := func(s int, cog, sog float64) {
		m := msg(base.Add(time.Duration(s)*time.Second), 1, 244123456)
		m.Lat, m.Lon, m.Speed, m.Course = f(52), f(4+float64(s)/1000), f(sog), f(cog)
		tr.Ingest(cfg, m)
	}
	for s := 0; s < 90; s += 3 { // a report every 3 s, sailing straight
		report(s, 90, 12)
	}
	if n := len(tr.pending); n != 3 {
		t.Errorf("stored %d positions in 90 s, want 3 (one per %s)", n, StoreMoving)
	}
	report(91, 120, 12) // a turn is stored at once
	if n := len(tr.pending); n != 4 {
		t.Errorf("turn not stored: %d", n)
	}
	for s := 100; s < 900; s += 180 { // moored: a report every 3 min, stored 10 min after the last
		report(s, 0, 0)
	}
	if n := len(tr.pending); n != 5 {
		t.Errorf("still: stored %d, want 5 (one per %s)", n, StoreIdle)
	}
}

func TestShipType(t *testing.T) {
	for code, want := range map[int]string{30: "fishing", 37: "leisure", 52: "special", 61: "passenger", 79: "cargo", 84: "tanker", 0: "other"} {
		if _, g := ShipType(code); g != want {
			t.Errorf("%d: %s, want %s", code, g, want)
		}
	}
}
