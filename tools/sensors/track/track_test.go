// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import (
	"testing"
	"time"

	"diphy/tools/sensors/decoder"
)

func f(v float64) *float64 { return &v }

func nexus(at time.Time, temp float64) decoder.Reading {
	return decoder.Reading{Model: "Nexus-TH", ID: "60", Channel: "1", Time: at, FreqHz: 433.934e6, SNR: f(20), Mod: "ASK",
		Values: map[string]any{"battery_ok": 1.0, "temperature_C": temp, "humidity": 72.0}}
}

func TestIngestBurstsAndInterval(t *testing.T) {
	now := time.Unix(1792659600, 0)
	tr := New(nil)
	tr.now = func() time.Time { return now }
	rtl := decoder.Config{Name: "rtl", Freqs: []float64{433.92e6}}
	hackrf := decoder.Config{Name: "hackrf", Freqs: []float64{433.92e6}}

	t0 := now.Add(-2 * time.Minute)
	tr.Ingest(rtl, nexus(t0, 12))
	tr.Ingest(rtl, nexus(t0.Add(100*time.Millisecond), 12)) // the same burst
	r := nexus(t0.Add(200*time.Millisecond), 12)
	r.SNR = f(25.04)
	tr.Ingest(hackrf, r) // the same burst, heard better by another radio
	v := tr.View()
	if len(v.Sensors) != 1 || v.Sensors[0].Messages != 1 || v.Sensors[0].Counted || v.Stats.Sensors != 0 {
		t.Fatalf("after one burst: %+v %+v", v.Sensors, v.Stats)
	}
	if *v.Sensors[0].SNR != 25 {
		t.Errorf("snr = %v, want the burst's best", *v.Sensors[0].SNR)
	}
	tr.Ingest(rtl, nexus(t0.Add(45*time.Second), 12.5))
	tr.Ingest(rtl, nexus(t0.Add(90*time.Second), 13))
	v = tr.View()
	s := v.Sensors[0]
	if s.Messages != 3 || !s.Counted || s.Interval != 45 || s.Category != "weather" || s.Channel != "1" || s.Values["temperature_C"] != 13.0 {
		t.Errorf("sensor: %+v", s)
	}
	if len(s.Radios) != 2 || v.Stats.Sensors != 1 || v.Stats.ByCategory["weather"] != 1 || v.Stats.MsgRate != 1 {
		t.Errorf("radios %v stats %+v", s.Radios, v.Stats)
	}
	// Readings: the first, then one a minute (the burst and the 45 s one are not stored).
	if p := tr.Pending(s.Key); len(p) != 2 {
		t.Errorf("pending readings = %d, want 2", len(p))
	}
	now = now.Add(LiveFor + time.Minute)
	if v := tr.View(); len(v.Sensors) != 0 {
		t.Errorf("stale sensor shown: %+v", v.Sensors)
	}
}

func TestStateChangeStored(t *testing.T) {
	now := time.Unix(1792659600, 0)
	tr := New(nil)
	tr.now = func() time.Time { return now }
	c := decoder.Config{Name: "rtl"}
	door := func(at time.Time, open float64) decoder.Reading {
		return decoder.Reading{Model: "Door-Contact", ID: "7", Time: at, Values: map[string]any{"contact_open": open}}
	}
	tr.Ingest(c, door(now.Add(-30*time.Second), 0))
	tr.Ingest(c, door(now.Add(-20*time.Second), 1))
	tr.Ingest(c, door(now.Add(-10*time.Second), 1))
	if p := tr.Pending("sensor/Door-Contact/7"); len(p) != 2 {
		t.Errorf("pending = %d, want 2 (closed, then opened)", len(p))
	}
	if l, _ := tr.LiveOf("sensor/Door-Contact/7"); l.Category != "security" {
		t.Errorf("category = %q", l.Category)
	}
}

func TestCategory(t *testing.T) {
	for _, c := range []struct {
		model string
		v     map[string]any
		want  string
	}{
		{"Toyota", map[string]any{"type": "TPMS", "pressure_kPa": 230.0, "temperature_C": 21.0}, "tyre"},
		{"Acurite-Tower", map[string]any{"temperature_C": 1.0, "humidity": 50.0}, "weather"},
		{"Fineoffset-WH24", map[string]any{"wind_avg_m_s": 3.0, "rain_mm": 12.0}, "weather"},
		{"Efergy-e2CT", map[string]any{"current_A": 2.1}, "energy"},
		{"Generic-Remote", map[string]any{"cmd": 3.0, "tristate": "ZZ01"}, "security"},
		{"Something", map[string]any{"data": "ffee"}, "other"},
	} {
		if got := Category(c.model, c.v); got != c.want {
			t.Errorf("%s: %q, want %q", c.model, got, c.want)
		}
	}
}

func TestFormat(t *testing.T) {
	for _, c := range []struct {
		k    string
		v    any
		want string
	}{
		{"temperature_C", 12.0, "temperature 12 °C"}, {"temperature_C", -3.46, "temperature -3.5 °C"}, {"humidity", 72.0, "humidity 72 %"},
		{"battery_ok", 0.0, "battery low"}, {"battery_ok", 1.0, "battery ok"}, {"wind_max_m_s", 5.2, "gust 5.2 m/s"},
		{"pressure_kPa", 230.25, "pressure 230.2 kPa"}, {"button", "A", "button A"}, {"wind_avg_m_s", 3.0, "wind 3 m/s"},
		{"contact_open", 1.0, "open"}, {"tamper", 0.0, "no tamper"},
	} {
		if got := Format(c.k, c.v); got != c.want {
			t.Errorf("Format(%s, %v) = %q, want %q", c.k, c.v, got, c.want)
		}
	}
	if s := summary(map[string]any{"humidity": 72.0, "temperature_C": 12.0, "battery_ok": 1.0}); s != "temperature 12 °C · humidity 72 % · battery ok" {
		t.Errorf("summary = %q", s)
	}
}

func TestMainValue(t *testing.T) {
	for _, c := range []struct {
		cat, want string
		v         map[string]any
	}{
		{"weather", "temperature_C", map[string]any{"humidity": 72.0, "temperature_C": 12.0}},
		{"weather", "", map[string]any{"rain_mm": 412.6}}, // a running total: its chart says nothing
		{"energy", "power_W", map[string]any{"current_A": 2.0, "power_W": 540.0}},
		{"security", "", map[string]any{"contact_open": 1.0}},
	} {
		if got := MainValue(c.cat, c.v); got != c.want {
			t.Errorf("MainValue(%s, %v) = %q, want %q", c.cat, c.v, got, c.want)
		}
	}
}

func TestFallen(t *testing.T) {
	for _, c := range []struct {
		totals []float64
		want   float64
	}{
		{nil, 0}, {[]float64{412.6}, 0}, {[]float64{412.6, 412.6, 413.1, 415}, 2.4},
		{[]float64{99.5, 100, 0.3, 0.8}, 1.3},            // the gauge started again
		{[]float64{412.6, 12.6, 412.8, 900, 413.1}, 0.5}, // garbled on the way, low and high
		{[]float64{412.6, 412.4, 412.4, 412.9}, 0.5},     // a step back is no rain
	} {
		if got := Fallen(c.totals); got != c.want {
			t.Errorf("Fallen(%v) = %v, want %v", c.totals, got, c.want)
		}
	}
}
