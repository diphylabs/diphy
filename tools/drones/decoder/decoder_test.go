// SPDX-License-Identifier: AGPL-3.0-or-later

package decoder

import (
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	ok := Config{Kind: "hackrf", Args: "driver=remote,remote=tcp://h:55132", SampleRate: 4e6, Channels: []int{37, 38, 39}, Dwell: 2, Gain: "LNA=32, VGA=30"}
	args, err := ok.Command()
	if want := "ble --args driver=remote,remote=tcp://h:55132,remote:prot=tcp --rate 4000000 --channels 37,38,39 --dwell 2 --gain LNA=32,VGA=30"; err != nil || strings.Join(args, " ") != want {
		t.Errorf("got %q, %v", strings.Join(args, " "), err)
	}
	for name, c := range map[string]Config{
		"an RTL-SDR":        {Kind: "rtlsdr", SampleRate: 2e6, Channels: []int{37}, Dwell: 2},
		"a fractional rate": {Kind: "hackrf", SampleRate: 2.5e6, Channels: []int{37}, Dwell: 2},
		"a data channel":    {Kind: "hackrf", SampleRate: 4e6, Channels: []int{12}, Dwell: 2},
		"no channel":        {Kind: "hackrf", SampleRate: 4e6, Dwell: 2},
	} {
		if _, err := c.Command(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := ParseChannels("37, 40"); err == nil {
		t.Error("channel 40 accepted")
	}
}

func TestParseLine(t *testing.T) {
	v, err := ParseLine([]byte(`{"pdu_type":2,"txadd":1,"adva":"C6:55:44:33:22:11","data":"1e16","rid":[{"counter":2,"msg":"12205a280260df2d1f20d8d702c008ca0848084b00d2040000"}],"type":"adv","t":"2026-10-22T13:47:04.157Z","ch":37,"rssi":-40.2,"snr":21.5,"pdu":"42"}`))
	a, ok := v.(*Adv)
	if err != nil || !ok || a.AdvA != "C6:55:44:33:22:11" || len(a.Messages()) != 1 || len(a.Messages()[0]) != 25 || a.SNR != 21.5 {
		t.Fatalf("%+v %v", v, err)
	}
}
