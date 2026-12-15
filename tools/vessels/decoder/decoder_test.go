// SPDX-License-Identifier: AGPL-3.0-or-later

package decoder

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"
)

// testdata/aiscatcher.jsonl is AIS-catcher's output for the simulated radio's ships.
func TestParse(t *testing.T) {
	f, err := os.Open("testdata/aiscatcher.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var msgs []Message
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		m, ok := Parse(sc.Bytes())
		if !ok {
			t.Fatalf("not parsed: %s", sc.Text())
		}
		msgs = append(msgs, m)
	}
	if len(msgs) != 7 {
		t.Fatalf("got %d messages", len(msgs))
	}
	pos := msgs[0]
	if pos.Type != 1 || pos.MMSI != 200100003 || pos.Channel != "A" || pos.SignalPower == nil || pos.RxTime == 0 {
		t.Fatalf("position report: %+v", pos)
	}
	if lat, lon, ok := pos.Position(); !ok || lat < 52 || lat > 53 || lon < 4 || lon > 6 {
		t.Fatalf("position %v %v %v", lat, lon, ok)
	}
	if pos.SOG() == nil || *pos.SOG() != 18 || pos.COG() == nil || pos.TrueHeading() == nil || pos.StatusText == "" {
		t.Fatalf("motion: %+v", pos)
	}
	st := msgs[1]
	if st.Type != 5 || st.ShipName != "LABS EXPLORER" || st.Callsign != "DPHY2" || st.Destination != "ROTTERDAM" ||
		st.ShipType == nil || *st.ShipType != 80 || *st.ToBow+*st.ToStern != 180 || st.ETA() == "" || !strings.HasSuffix(st.ETA(), "18:00") {
		t.Fatalf("static report: %+v eta %q", st, st.ETA())
	}
	if b := msgs[2]; b.Type != 18 || b.TrueHeading() != nil || b.SOG() == nil {
		t.Fatalf("class B: %+v", b)
	}
	if a := msgs[3]; a.Type != 24 || a.PartNo == nil || *a.PartNo != 0 || a.ShipName != "SEAGULL" {
		t.Fatalf("24A: %+v", a)
	}
	if b := msgs[4]; b.Type != 24 || *b.PartNo != 1 || b.Callsign != "DPHY6" || b.ShipType == nil || *b.ShipType != 37 {
		t.Fatalf("24B: %+v", b)
	}
	if a := msgs[5]; a.Type != 21 || a.Name != "DIPHY BUOY N" || a.AidTypeTxt == "" {
		t.Fatalf("AtoN: %+v", a)
	}
	if b := msgs[6]; b.Type != 4 || b.MMSI != 2000001 || b.ETA() != "" {
		t.Fatalf("base station: %+v", b)
	}
	for _, bad := range []string{"", "AIS-catcher v0.70", `{"class":"AIS"}`, `{"type":1`} {
		if _, ok := Parse([]byte(bad)); ok {
			t.Fatalf("parsed %q", bad)
		}
	}
}

func TestUnavailable(t *testing.T) {
	m, _ := Parse([]byte(`{"type":1,"mmsi":1,"lat":91,"lon":181,"speed":102.3,"course":360,"heading":511}`))
	if _, _, ok := m.Position(); ok || m.SOG() != nil || m.COG() != nil || m.TrueHeading() != nil {
		t.Fatalf("unavailable values read as known: %+v", m)
	}
}

func TestCommand(t *testing.T) {
	base := Config{Name: "r", Kind: "rtlsdr", Args: "driver=remote,remote=host:55132,remote:driver=rtlsdr,serial=1", SampleRate: 1536000}
	args, err := base.Command()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-d", "SOAPYSDR", "-s", "1536000", "-gu", "DEVICE", "driver=remote,remote=host:55132,remote:driver=rtlsdr,serial=1,remote:prot=tcp",
		"AGC", "on", "-o", "5", "-M", "DT", "-v", "10"}
	if !slices.Equal(args, want) {
		t.Fatalf("got  %q\nwant %q", args, want)
	}

	c := base
	c.Gain, c.PPM, c.DeviceSettings = "38.6", -3, "biastee=true"
	args, _ = c.Command()
	s := strings.Join(args, " ")
	for _, part := range []string{"-p -3", "AGC off GAIN TUNER=38.6", "SETTING biastee=true"} {
		if !strings.Contains(s, part) {
			t.Fatalf("%q missing in %q", part, s)
		}
	}
	c = base
	c.Kind, c.Gain = "hackrf", "LNA=32, VGA=40"
	if args, _ = c.Command(); !strings.Contains(strings.Join(args, " "), "GAIN LNA=32,VGA=40") {
		t.Fatalf("stages: %q", args)
	}

	for _, bad := range []Config{
		{Kind: "rtlsdr", SampleRate: 2400000},
		{Kind: "rtlsdr", SampleRate: 1536000, Gain: "loud"},
		{Kind: "hackrf", SampleRate: 6144000, Gain: "30"},
		{Kind: "rtlsdr", SampleRate: 1536000, Gain: "TUNER=x"},
		{Kind: "rtlsdr", SampleRate: 1536000, DeviceSettings: "biastee"},
	} {
		if _, err := bad.Command(); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
