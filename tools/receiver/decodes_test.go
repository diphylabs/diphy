// SPDX-License-Identifier: AGPL-3.0-or-later

package receiver

import (
	"encoding/json"
	"testing"
	"time"

	"diphy/internal/core/events"
)

func msg(t *testing.T, s string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDecode(t *testing.T) {
	for _, c := range []struct {
		name, in          string
		dial              float64
		kind, key, entity string
		freq              float64
	}{
		{"ft8 cq", `{"mode":"FT8","msg":"CQ PA3XYZ JO22","db":-12,"dt":0.2,"freq":1234}`, 14.074e6, "station.heard", "station/PA3XYZ", "PA3XYZ", 14.075234e6},
		{"ft8 cq dx", `{"mode":"FT8","msg":"CQ DX K1ABC FN42","db":-3,"dt":0.1,"freq":800}`, 14.074e6, "station.heard", "station/K1ABC", "K1ABC", 14.0748e6},
		{"ft8 report", `{"mode":"FT8","msg":"W9XYZ <K1ABC> -10","db":-8,"dt":0.1,"freq":800}`, 7.074e6, "station.heard", "station/K1ABC", "K1ABC", 7.0748e6},
		{"wspr", `{"mode":"WSPR","callsign":"G4ABC","locator":"IO91","db":-20,"dbm":37,"freq":14097050}`, 14.0956e6, "station.heard", "station/G4ABC", "G4ABC", 14097050},
		{"fst4w", `{"mode":"FST4W","callsign":"PA3XYZ","locator":"JO22","db":-25,"dbm":30,"freq":474200}`, 474.2e3, "station.heard", "station/PA3XYZ", "PA3XYZ", 474200},
		{"aprs", `{"mode":"APRS","source":"PA3XYZ-9","destination":"APRS","path":["WIDE1-1"],"lat":52.1,"lon":4.3,"comment":"on the road"}`, 144.8e6, "station.heard", "aprs/PA3XYZ-9", "PA3XYZ-9", 144.8e6},
		{"ais", `{"mode":"AIS","mmsi":244123456,"shipname":"DIPHY STAR","lat":52.4,"lon":4.6}`, 162e6, "vessel.heard", "ais/mmsi/244123456", "DIPHY STAR", 162e6},
		{"pager", `{"mode":"POCSAG","address":1234567,"message":"TEST ALARM"}`, 466.075e6, "pager.message", "pager/466075/1234567", "POCSAG 1234567", 466.075e6},
		{"sensor", `{"mode":"ISM","model":"Acurite-Tower","id":1234,"temperature_C":21.5,"humidity":60}`, 433.92e6, "sensor.reading", "sensor/Acurite-Tower/1234", "Acurite-Tower #1234", 433.92e6},
	} {
		ev, _, ok := Decode(msg(t, c.in), c.dial)
		if !ok {
			t.Errorf("%s: not decoded", c.name)
			continue
		}
		if ev.Kind != c.kind || ev.Entity.Key != c.key || ev.Entity.Name != c.entity || ev.Entity.Source != "receiver" {
			t.Errorf("%s: got %s %s %q", c.name, ev.Kind, ev.Entity.Key, ev.Entity.Name)
		}
		if d := ev.FreqHz - c.freq; d > 1 || d < -1 {
			t.Errorf("%s: freq %.0f, want %.0f", c.name, ev.FreqHz, c.freq)
		}
	}
	for _, in := range []string{
		`{"mode":"FT8","msg":"RR73","dt":0.1}`,  // no call
		`{"mode":"ADSB-LIST","aircraft":[]}`,    // the Aircraft tool records these
		`{"mode":"FT8","msg":"CQ DX","dt":0.1}`, // CQ without a call
	} {
		if _, _, ok := Decode(msg(t, in), 14e6); ok {
			t.Errorf("decoded %s", in)
		}
	}
}

func TestWsjtGrid(t *testing.T) {
	if c, g := wsjtSender("CQ PA3XYZ JO22"); c != "PA3XYZ" || g != "JO22" {
		t.Errorf("got %s %s", c, g)
	}
	if c, g := wsjtSender("W9XYZ K1ABC RR73"); c != "K1ABC" || g != "" {
		t.Errorf("got %s %s", c, g)
	}
}

func TestDecodesRepeat(t *testing.T) {
	now := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	var got []events.Event
	d := &Decodes{Emit: func(e events.Event) { got = append(got, e) }, Now: func() time.Time { return now }}
	ft8 := msg(t, `{"mode":"FT8","msg":"CQ PA3XYZ JO22","db":-12,"dt":0.2,"freq":1234}`)
	d.Add(ft8, 14.074e6)
	d.Add(ft8, 14.074e6) // a second page decoding the same channel
	now = now.Add(61 * time.Second)
	d.Add(ft8, 14.074e6)
	if len(got) != 2 {
		t.Fatalf("emitted %d, want 2", len(got))
	}
	p1 := msg(t, `{"mode":"POCSAG","address":1,"message":"ONE"}`)
	p2 := msg(t, `{"mode":"POCSAG","address":1,"message":"TWO"}`)
	d.Add(p1, 466e6)
	d.Add(p2, 466e6) // different messages to one pager are both kept
	if len(got) != 4 {
		t.Fatalf("emitted %d, want 4", len(got))
	}
}
