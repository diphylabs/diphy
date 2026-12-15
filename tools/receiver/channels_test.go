// SPDX-License-Identifier: AGPL-3.0-or-later

package receiver

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"diphy/internal/core/events"
)

func TestChannelsSaveAndDecodes(t *testing.T) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	var got []events.Event
	c := &Channels{Emit: func(e events.Event) { got = append(got, e) }, Now: func() time.Time { return now }}

	ch, err := c.Save(Channel{FreqHz: 433.92e6, LoHz: 433.92e6 - 50e3, HiHz: 433.92e6 + 50e3, Mode: "nfm", Decoder: "ism", Decodes: true})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Key != "receiver/channel/433920000" || ch.Name != "433.9200 MHz ISM" || len(got) != 1 || got[0].Kind != "channel.saved" {
		t.Fatalf("saved %+v, events %+v", ch, got)
	}
	var attrs map[string]any
	_ = json.Unmarshal([]byte(got[0].Entity.Attrs), &attrs)
	if got[0].Entity.Kind != "channel" || attrs["bandwidth_hz"] != 100e3 || attrs["mode"] != "ISM" || attrs["receiver_dec"] != "ism" || attrs["service"] == "" {
		t.Errorf("entity %+v", got[0].Entity)
	}

	sensor := msg(t, `{"mode":"ISM","model":"Acurite-Tower","id":1234,"temperature_C":21.5}`)
	c.Decoded(sensor, 433.93e6) // inside the passband
	c.Decoded(sensor, 433.93e6) // a repeat within the minute
	c.Decoded(sensor, 434.5e6)  // outside it
	if len(got) != 2 || got[1].Kind != "channel.decoded" || got[1].Entity.Key != ch.Key || !strings.Contains(got[1].Summary, "Acurite-Tower") {
		t.Fatalf("decodes: %+v", got[1:])
	}
	c.Decoded(msg(t, `{"mode":"FOO","a":1}`), 433.92e6) // a decoder Decode does not know
	if len(got) != 3 || got[2].Summary != "FOO: a 1" {
		t.Fatalf("generic decode: %+v", got[2:])
	}
	c.Decoded(msg(t, `{"mode":"SSTV","width":320,"height":256,"line":4,"pixels":"AAAA"}`), 433.92e6) // a picture's line
	if len(got) != 3 {
		t.Fatal("picture line logged")
	}

	// Text decoders: a line at a time, and what is left when the page goes.
	var tx Text
	c.Text(&tx, "CQ CQ DE ", 433.92e6)
	c.Text(&tx, "ON4XYZ\nPSE K", 433.92e6)
	c.EndText(&tx)
	if len(got) != 5 || got[3].Summary != "Text: CQ CQ DE ON4XYZ" || got[4].Summary != "Text: PSE K" {
		t.Fatalf("text: %+v", got[3:])
	}

	// Decodes off: nothing more is logged; the change itself is.
	ch.Decodes = false
	if _, err := c.Save(ch); err != nil {
		t.Fatal(err)
	}
	c.Decoded(msg(t, `{"mode":"FOO","a":2}`), 433.92e6)
	if len(got) != 6 || got[5].Kind != "channel.changed" {
		t.Fatalf("after turning decodes off: %+v", got[5:])
	}

	if _, err := c.Save(Channel{FreqHz: 100e6, LoHz: 100e6, HiHz: 100e6, Mode: "wfm"}); err == nil {
		t.Error("empty passband saved")
	}
}

func TestChannelsRefreshKeepsLocalSaves(t *testing.T) {
	now := time.Now()
	remote := []events.Entity{{Kind: "channel", Key: ChannelKey(145.5e6), Name: "Calling", FreqHz: 145.5e6,
		Attrs: `{"lo_hz":145.4938e6,"hi_hz":145.5062e6,"receiver_mode":"nfm","log_decodes":true}`}}
	c := &Channels{Now: func() time.Time { return now }, Fetch: func(context.Context) ([]events.Entity, error) { return remote, nil }}
	if _, err := c.Save(Channel{FreqHz: 446.00625e6, LoHz: 446e6, HiHz: 446.0125e6, Mode: "nfm"}); err != nil {
		t.Fatal(err)
	}
	_ = c.Refresh(context.Background()) // Labs does not have the new one yet
	if l := c.List(); len(l) != 2 || l[0].Name != "Calling" || !l[0].Decodes {
		t.Fatalf("list %+v", l)
	}
	now = now.Add(2 * time.Minute)
	_ = c.Refresh(context.Background())
	if l := c.List(); len(l) != 1 {
		t.Fatalf("list after Labs caught up: %+v", l)
	}
}

// As it runs: Run refreshes from Labs before anything is saved.
func TestChannelsSaveAfterRefresh(t *testing.T) {
	c := &Channels{Fetch: func(context.Context) ([]events.Entity, error) { return nil, nil }}
	_ = c.Refresh(context.Background())
	for _, f := range []float64{90.4e6, 98.6e6} {
		if _, err := c.Save(Channel{FreqHz: f, LoHz: f - 75e3, HiHz: f + 75e3, Mode: "wfm"}); err != nil {
			t.Fatal(err)
		}
	}
	if l := c.List(); len(l) != 2 {
		t.Fatalf("list %+v", l)
	}
}

func TestChannelsRecording(t *testing.T) {
	var got []events.Event
	c := &Channels{Emit: func(e events.Event) { got = append(got, e) }, Dir: t.TempDir(), MaxBytes: 30000}
	ch, _ := c.Save(Channel{FreqHz: 145.5e6, LoHz: 145.4938e6, HiHz: 145.5062e6, Mode: "nfm", Recordings: true})
	wav := func(seconds int) []byte {
		var b bytes.Buffer
		data := 12000 * 2 * seconds
		b.WriteString("RIFF")
		_ = binary.Write(&b, binary.LittleEndian, uint32(36+data))
		b.WriteString("WAVEfmt ")
		for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(12000), uint32(24000), uint16(2), uint16(16)} {
			_ = binary.Write(&b, binary.LittleEndian, v)
		}
		b.WriteString("data")
		_ = binary.Write(&b, binary.LittleEndian, uint32(data))
		b.Write(make([]byte, data))
		return b.Bytes()
	}
	start := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	name, err := c.Recording(ch.Key, 145.5e6, start, bytes.NewReader(wav(1)), "/tools/receiver")
	if err != nil {
		t.Fatal(err)
	}
	if !RecordingName.MatchString(name) || len(got) != 2 || got[1].Kind != "channel.recording" ||
		!strings.Contains(got[1].Data, `"/tools/receiver/api/recordings/`+name+`"`) || !strings.Contains(got[1].Summary, "1 s") {
		t.Fatalf("recording %q: %+v", name, got[1:])
	}
	if _, err := c.Recording(ch.Key, 145.5e6, start, strings.NewReader("not a wav file at all"), ""); err == nil {
		t.Error("a non-WAV upload kept")
	}
	if _, err := c.Recording("receiver/channel/1", 1, start, bytes.NewReader(wav(1)), ""); err == nil {
		t.Error("a recording kept for no channel")
	}
	// Beyond MaxBytes the oldest goes.
	name2, err := c.Recording(ch.Key, 145.5e6, start.Add(time.Minute), bytes.NewReader(wav(1)), "")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(c.Dir)
	if len(files) != 1 || files[0].Name() != name2 {
		t.Fatalf("kept %v", files)
	}
}

// A channel removed in the Logbook leaves at the next refresh, even one changed here a moment ago.
func TestChannelsRefreshDropsRemoved(t *testing.T) {
	now := time.Now()
	remote := []events.Entity{{ID: 7, Kind: "channel", Key: ChannelKey(145.5e6), Name: "Calling", FreqHz: 145.5e6,
		Attrs: `{"lo_hz":145.4938e6,"hi_hz":145.5062e6,"receiver_mode":"nfm"}`}}
	c := &Channels{Now: func() time.Time { return now }, Fetch: func(context.Context) ([]events.Entity, error) { return remote, nil }}
	_ = c.Refresh(context.Background())
	if _, err := c.Save(Channel{Name: "Calling channel", FreqHz: 145.5e6, LoHz: 145.4938e6, HiHz: 145.5062e6, Mode: "nfm"}); err != nil {
		t.Fatal(err)
	}
	remote = nil // removed in the Logbook
	_ = c.Refresh(context.Background())
	if l := c.List(); len(l) != 0 {
		t.Fatalf("removed channel kept: %+v", l)
	}
}
