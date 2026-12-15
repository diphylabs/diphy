// SPDX-License-Identifier: AGPL-3.0-or-later

package decoder

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	lat, lon := 52.31, 4.77
	c := Config{Name: "hackrf-dd2f5d4f", Args: "driver=remote,remote=tcp://host.docker.internal:55132,remote:driver=hackrf,serial=dd2f5d4f",
		Gain: "LNA=40,VGA=30,AMP=0", DeviceSettings: "bias_tx=false", Lat: &lat, Lon: &lon}
	args, err := c.Command("/tmp/x")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	for _, want := range []string{
		"--device-type soapy",
		"--device driver=remote,remote=tcp://host.docker.internal:55132,remote:driver=hackrf,serial=dd2f5d4f,remote:prot=tcp",
		"--write-json /tmp/x", "--lat 52.31000 --lon 4.77000",
		"--gain-element LNA:40 --gain-element VGA:30 --gain-element AMP:0", "--device-setting bias_tx=false",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("command lacks %q:\n%s", want, got)
		}
	}
	for gain, want := range map[string]string{"max": "", "auto": "--enable-agc", "42.1": "--gain 42.1"} {
		c := Config{Args: "driver=rtlsdr", Gain: gain, Adaptive: true}
		args, err := c.Command("d")
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Join(args, " ")
		if want != "" && !strings.Contains(got, want) || !strings.Contains(got, "--adaptive-range") || strings.Contains(got, "remote:prot") {
			t.Errorf("gain %q: %s", gain, got)
		}
	}
	args, _ = (Config{Args: "driver=rtlsdr", BeastPort: 41005}).Command("d")
	if got := strings.Join(args, " "); !strings.Contains(got, "--net --net-bind-address 127.0.0.1 --net-bo-port 41005") ||
		!strings.Contains(got, "--net-sbs-port 0") || !strings.Contains(got, "--net-bi-port 0") {
		t.Errorf("beast output: %s", got)
	}
	if args, _ = (Config{Args: "driver=rtlsdr"}).Command("d"); strings.Contains(strings.Join(args, " "), "--net") {
		t.Errorf("no beast port, yet networking: %v", args)
	}
	for _, bad := range []string{"loud", "LNA=x", "=3"} {
		if _, err := (Config{Gain: bad}).Command("d"); err == nil {
			t.Errorf("gain %q accepted", bad)
		}
	}
}

func TestParseLocation(t *testing.T) {
	if la, lo, err := ParseLocation(" 52.3105, 4.7683 "); err != nil || *la != 52.3105 || *lo != 4.7683 {
		t.Fatalf("got %v %v %v", la, lo, err)
	}
	if la, _, err := ParseLocation(""); la != nil || err != nil {
		t.Fatal("empty location should be none")
	}
	for _, bad := range []string{"52.3", "95,4", "a,b"} {
		if _, _, err := ParseLocation(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSnapshotJSON(t *testing.T) {
	raw := `{"now":1760650000.1,"messages":1234,"aircraft":[
		{"hex":"f0d101","flight":"DPH101  ","alt_baro":4475,"gs":210.3,"track":91.2,"lat":52.47,"lon":4.77,"seen_pos":0.4,"messages":88,"seen":0.1,"rssi":-12.5},
		{"hex":"4ca2d1","alt_baro":"ground","messages":3,"seen":12,"rssi":-30}]}`
	var s Snapshot
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	a, g := s.Aircraft[0], s.Aircraft[1]
	if *a.AltBaro.Ft != 4475 || a.AltBaro.Ground || *a.Lat != 52.47 || a.Messages != 88 {
		t.Errorf("airborne: %+v", a)
	}
	if !g.AltBaro.Ground || g.AltBaro.Ft != nil || g.Lat != nil {
		t.Errorf("ground: %+v", g)
	}
}
