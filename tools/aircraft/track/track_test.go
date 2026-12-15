// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"diphy/tools/aircraft/acdb"
	"diphy/tools/aircraft/decoder"
)

func f(v float64) *float64 { return &v }
func i(v int) *int         { return &v }

func TestIngestMergesRadios(t *testing.T) {
	now := time.Unix(1760650000, 0)
	tr := New(nil, nil)
	tr.now = func() time.Time { return now }
	lat, lon := 52.3105, 4.7683
	a := decoder.Config{Name: "rtl", Lat: &lat, Lon: &lon}
	b := decoder.Config{Name: "hackrf"}
	snap := func(msgs int64, seen float64, alt int, plat float64) decoder.Snapshot {
		return decoder.Snapshot{Now: float64(now.Unix()), Messages: 100, Aircraft: []decoder.Aircraft{{
			Hex: "f0d101", Flight: "DPH101 ", AltBaro: decoder.Alt{Ft: i(alt)}, Lat: f(plat), Lon: f(4.7683), SeenPos: f(seen),
			Messages: msgs, Seen: seen, RSSI: -10}}}
	}
	tr.Ingest(a, snap(10, 0.5, 4000, 52.4))
	tr.Ingest(b, snap(4, 0.2, 4100, 52.41)) // fresher, from another radio
	tr.Ingest(a, snap(15, 0.1, 4200, 52.42))
	tr.Ingest(a, snap(3, 0.1, 4200, 52.42)) // dump1090 restarted: its counter starts over

	v := tr.View()
	if len(v.Aircraft) != 1 {
		t.Fatalf("aircraft: %+v", v.Aircraft)
	}
	ac := v.Aircraft[0]
	if ac.Hex != "F0D101" || ac.Callsign != "DPH101" || *ac.AltFt != 4200 || *ac.Lat != 52.42 {
		t.Errorf("merged: %+v", ac)
	}
	if ac.Messages != 10+4+5+3 {
		t.Errorf("messages %d, want 22", ac.Messages)
	}
	if len(ac.Radios) != 2 || ac.RangeKm == nil || math.Abs(*ac.RangeKm-12.15) > 0.1 {
		t.Errorf("radios %v range %v", ac.Radios, ac.RangeKm)
	}
	if len(v.Receivers) != 2 || v.Stats.WithPosition != 1 {
		t.Errorf("view: %+v", v)
	}
	// Silent for longer than LiveFor: off the map.
	now = now.Add(LiveFor + time.Second)
	if v := tr.View(); len(v.Aircraft) != 0 {
		t.Errorf("stale aircraft shown: %+v", v.Aircraft)
	}
}

func TestIdentify(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"4.json":       `{"CA2D1":{"r":"EI-DCL","t":"B738"}}`,
		"doc8643.json": `[{"Designator":"B738","ManufacturerCode":"BOEING","ModelFullName":"737-800"}]`,
		"airlines.csv": "Code,Name,ICAO,IATA\nFR,Ryanair,RYR,FR\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Unix(1760650000, 0)
	tr := New(nil, acdb.Open(dir))
	snap := func(cs string) decoder.Snapshot {
		return decoder.Snapshot{Now: float64(now.Unix()), Aircraft: []decoder.Aircraft{{Hex: "4ca2d1", Flight: cs, Messages: 5}}}
	}
	tr.Ingest(decoder.Config{Name: "rtl"}, snap("RYR4AB  "))
	ac, _ := tr.LiveOf("4CA2D1")
	if ac.Registration != "EI-DCL" || ac.TypeName != "Boeing 737-800" || ac.Country != "Ireland" || ac.Operator != "Ryanair" {
		t.Errorf("identified: %+v", ac)
	}
	now = now.Add(time.Second)
	tr.Ingest(decoder.Config{Name: "rtl"}, snap("EIDCL"))
	if ac, _ := tr.LiveOf("4CA2D1"); ac.Operator != "" {
		t.Errorf("operator %q kept for callsign %s", ac.Operator, ac.Callsign)
	}
}

func TestStoreThrottle(t *testing.T) {
	tr := New(nil, nil)
	base := time.Unix(1760650000, 0)
	cfg := decoder.Config{Name: "rtl"}
	for s := 0; s < 30; s++ { // one position a second, flying straight and level
		tr.Ingest(cfg, decoder.Snapshot{Now: float64(base.Unix() + int64(s)), Aircraft: []decoder.Aircraft{{
			Hex: "abc123", AltBaro: decoder.Alt{Ft: i(30000)}, Track: f(90), Lat: f(50), Lon: f(4 + float64(s)/100), SeenPos: f(0), Messages: int64(s + 1)}}})
	}
	if n := len(tr.pending); n != 3 {
		t.Errorf("stored %d positions in 30 s, want 3 (one per %s)", n, StoreEvery)
	}
	// A turn is stored at once.
	tr.Ingest(cfg, decoder.Snapshot{Now: float64(base.Unix() + 31), Aircraft: []decoder.Aircraft{{
		Hex: "abc123", AltBaro: decoder.Alt{Ft: i(30000)}, Track: f(140), Lat: f(50.01), Lon: f(4.31), SeenPos: f(0), Messages: 32}}})
	if n := len(tr.pending); n != 4 {
		t.Errorf("turn not stored: %d", n)
	}
}

func TestHaversine(t *testing.T) {
	// Amsterdam Schiphol to London Heathrow: about 370 km.
	if d := Haversine(52.3105, 4.7683, 51.4700, -0.4543); math.Abs(d-370) > 5 {
		t.Errorf("got %.1f km", d)
	}
}
