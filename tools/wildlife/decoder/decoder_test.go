// SPDX-License-Identifier: AGPL-3.0-or-later

package decoder

import "testing"

func TestParseLine(t *testing.T) {
	v, err := ParseLine([]byte(`{"type":"pulse","ts":1792659630.50184,"band":0,"freq":150101219.9,"width_ms":2.48,"snr":15.2,"sig":-61.3,"noise":-76.5}`))
	p, ok := v.(*Pulse)
	if err != nil || !ok || p.Freq != 150101219.9 || p.WidthMs != 2.48 || p.Time().UnixMicro() != 1792659630501840 {
		t.Fatalf("%+v %v", v, err)
	}
	v, err = ParseLine([]byte(`{"type":"status","t":"2026-10-23T10:00:00.000Z","centre":150082000,"rate":250000,"bands":[{"lo":150040000,"hi":150180000,"pulses":12,"busy":[150060000],"noise_db":-78.2}]}`))
	s, ok := v.(*Status)
	if err != nil || !ok || len(s.Bands) != 1 || s.Bands[0].Busy[0] != 150060000 {
		t.Fatalf("%+v %v", v, err)
	}
}

func TestParseBands(t *testing.T) {
	bs, err := ParseBands("150.05M-150.2M, 150.123M")
	if err != nil || len(bs) != 2 || bs[0].Lo != 150.05e6 || bs[1].Hi-bs[1].Lo != 2*beaconHalf {
		t.Fatalf("%+v %v", bs, err)
	}
	if _, err := ParseBands("150.2M-x"); err == nil {
		t.Error("a bad range accepted")
	}
}
