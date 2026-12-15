// SPDX-License-Identifier: AGPL-3.0-or-later

package owrx

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestSettings(t *testing.T) {
	lat, lon := 52.31, 4.77
	r := Radio{Name: "hackrf-dd2f5d4f", Kind: "hackrf",
		Args:     "driver=remote,remote=tcp://host.docker.internal:55132,remote:driver=hackrf,serial=0000000000000000a06063c8dd2f5d4f",
		Settings: map[string]string{"freq": "145.5M", "mode": "nfm", "rate": "1.024M"}}
	raw, err := Settings([]Radio{r}, Global{Lat: &lat, Lon: &lon})
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Version int                       `json:"version"`
		Audio   string                    `json:"audio_compression"`
		Magic   string                    `json:"magic_key"`
		Chat    bool                      `json:"allow_chat"`
		Gps     map[string]float64        `json:"receiver_gps"`
		Sdrs    map[string]map[string]any `json:"sdrs"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if s.Version != 8 || s.Audio != "none" || s.Magic != "" || s.Chat || s.Gps["lat"] != 52.31 {
		t.Errorf("global: %+v", s)
	}
	sdr := s.Sdrs["hackrf_dd2f5d4f"]
	if sdr["type"] != "soapy_remote" || sdr["remote"] != "tcp://host.docker.internal:55132" || sdr["remote_driver"] != "hackrf" ||
		sdr["device"] != "serial=0000000000000000a06063c8dd2f5d4f,remote:prot=tcp" || sdr["rf_gain"] != "LNA=32,VGA=20" || sdr["always-on"] != true {
		t.Errorf("sdr: %+v", sdr)
	}
	// Every preset's start frequency lies inside its span, above 0 Hz.
	for id, p := range sdr["profiles"].(map[string]any) {
		pm := p.(map[string]any)
		c, rate, start := pm["center_freq"].(float64), pm["samp_rate"].(float64), pm["start_freq"].(float64)
		if math.Abs(start-c) > rate/2 || c-rate/2 < 0 {
			t.Errorf("profile %s: start %.0f outside %.0f ± %.0f", id, start, c, rate/2)
		}
	}
	if i, j := strings.Index(string(raw), `"start"`), strings.Index(string(raw), `"fm"`); i < 0 || j < i {
		t.Error("the start profile must come first: OpenWebRX+ starts on the first")
	}
	if st := sdr["profiles"].(map[string]any)["start"].(map[string]any); st["start_freq"].(float64) != 145.5e6 || st["start_mod"] != "nfm" {
		t.Errorf("start profile: %+v", st)
	}
	for _, bad := range []map[string]string{{"rate": "fast"}, {"mode": "dmr"}, {"gain": "loud"}, {"freq": "1k"}} {
		if _, err := Settings([]Radio{{Name: "x", Args: r.Args, Settings: bad}}, Global{}); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if _, err := Settings([]Radio{{Name: "x", Args: "driver=rtlsdr"}}, Global{}); err == nil || !strings.Contains(err.Error(), "radio host") {
		t.Errorf("local radio: %v", err)
	}
}

func TestHomeName(t *testing.T) {
	for _, c := range []struct {
		hz   float64
		mode string
		want string
	}{{98e6, "wfm", "Home: 98 MHz, wide FM"}, {145.5e6, "nfm", "Home: 145.5 MHz, FM"}, {7.074e6, "usb", "Home: 7.074 MHz, USB"}} {
		if got := homeName(c.hz, c.mode); got != c.want {
			t.Errorf("homeName(%v, %q) = %q, want %q", c.hz, c.mode, got, c.want)
		}
	}
}
