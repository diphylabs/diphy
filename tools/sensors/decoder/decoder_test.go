// SPDX-License-Identifier: AGPL-3.0-or-later

package decoder

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	f, err := os.Open("testdata/rtl433.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var got []Reading
	var kinds []Line
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		r, k := Parse(sc.Bytes())
		kinds = append(kinds, k)
		if k == Data {
			got = append(got, r)
		}
	}
	if want := []Line{Data, Data, Data, Stats, Other, Unknown}; !slices.Equal(kinds, want) {
		t.Fatalf("kinds = %v, want %v", kinds, want)
	}
	n := got[0]
	if n.Key() != "sensor/Nexus-TH/60" || n.Name() != "Nexus-TH #60" || n.Channel != "1" || n.Mod != "ASK" {
		t.Errorf("nexus = %+v", n)
	}
	if n.FreqHz != 433934000 || n.SNR == nil || *n.SNR != 27.512 || n.Time.Unix() != 1792659630 {
		t.Errorf("nexus meta = %v %v %v", n.FreqHz, n.SNR, n.Time)
	}
	if !slices.Equal(n.Fields(), []string{"battery_ok", "humidity", "temperature_C"}) {
		t.Errorf("nexus fields = %v", n.Fields())
	}
	tp := got[1]
	if tp.Key() != "sensor/Toyota/0a1b2c3d" || tp.FreqHz != 433930000 || tp.Values["type"] != "TPMS" || tp.Values["mic"] != nil {
		t.Errorf("tpms = %+v", tp)
	}
	if a := got[2]; a.Key() != "sensor/Acurite-Tower/4012345" || a.Channel != "A" {
		t.Errorf("acurite key = %q channel %q", a.Key(), a.Channel)
	}
}

func TestCommand(t *testing.T) {
	c := Config{Name: "hackrf", Kind: "hackrf", Args: "driver=remote,remote=tcp://10.0.0.2:55132,remote:driver=hackrf",
		Gain: "LNA=32, VGA=20", SampleRate: 2000000, Freqs: []float64{433.92e6, 868.3e6}, Hop: 300, DeviceSettings: "biastee=true"}
	args, err := c.Command()
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Join(args, " ")
	for _, want := range []string{"-d driver=remote,remote=tcp://10.0.0.2:55132,remote:driver=hackrf,remote:prot=tcp", "-g LNA=32,VGA=20",
		"-t biastee=true", "-s 2000000", "-f 433920000 -f 868300000", "-H 300", "-F json", "-M stats:1:15", "-C si"} {
		if !strings.Contains(s, want) {
			t.Errorf("command %q lacks %q", s, want)
		}
	}
	c.Gain = "auto"
	c.Freqs = c.Freqs[:1]
	args, _ = c.Command()
	if s := strings.Join(args, " "); strings.Contains(s, "-g ") || strings.Contains(s, "-H ") {
		t.Errorf("auto gain, one frequency: %q", s)
	}
	for _, bad := range []Config{{SampleRate: 100, Freqs: c.Freqs}, {SampleRate: 250000}, {SampleRate: 250000, Freqs: c.Freqs, Gain: "loud"},
		{SampleRate: 250000, Freqs: []float64{1, 2}, Hop: 1}} {
		if _, err := bad.Command(); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

func TestParseFreqs(t *testing.T) {
	fs, err := ParseFreqs(" 433.92M, 868.3M ,915000000")
	if err != nil || !slices.Equal(fs, []float64{433.92e6, 868.3e6, 915e6}) {
		t.Fatalf("got %v %v", fs, err)
	}
	if FormatFreqs(fs) != "433.92M,868.3M,915M" {
		t.Errorf("format = %q", FormatFreqs(fs))
	}
	for _, bad := range []string{"", "fast", "1M", "433.92X"} {
		if _, err := ParseFreqs(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if r, err := ParseHz("1024k"); err != nil || r != 1024000 {
		t.Errorf("1024k = %v %v", r, err)
	}
}
