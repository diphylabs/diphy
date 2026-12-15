// SPDX-License-Identifier: AGPL-3.0-or-later

package odid

import (
	"encoding/hex"
	"math"
	"testing"
	"time"
)

func msg(t *testing.T, h string) []byte {
	b, err := hex.DecodeString(h)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func near(p *float64, want float64) bool { return p != nil && math.Abs(*p-want) < 1e-6 }

func TestLocation(t *testing.T) {
	// Airborne, 90°, 10 m/s, climbing 1 m/s, 52.31 / 4.77, 120 m baro, 125 m geo,
	// 60 m above takeoff, 3 m horizontal and 10 m vertical accuracy, 123.4 s after the hour.
	m, err := Decode(msg(t, "12205a280260df2d1f20d8d702c008ca0848084b00d2040000"))
	l, ok := m.(*Location)
	if err != nil || !ok {
		t.Fatalf("%T %v", m, err)
	}
	if l.Status != 2 || !near(l.Direction, 90) || !near(l.Speed, 10) || !near(l.VSpeed, 1) || !near(l.Lat, 52.31) || !near(l.Lon, 4.77) ||
		!near(l.AltBaro, 120) || !near(l.AltGeo, 125) || !near(l.Height, 60) || !near(l.Timestamp, 123.4) || HorizontalAccuracy(l.HAccuracy) != 3 || VerticalAccuracy(l.VAccuracy) != 10 {
		t.Errorf("%+v", l)
	}
	// Westward (EW bit) and fast (speed multiplier): 270°, 255 × 0.25 + 10 × 0.75 = 71.25 m/s; unknowns stay nil.
	b := msg(t, "12205a280260df2d1f20d8d702c008ca0848084b00d2040000")
	b[1] |= 0x03
	b[3] = 10
	b[4] = 126 // 63 m/s: unknown
	for i := 13; i < 19; i++ {
		b[i] = 0
	}
	m, _ = Decode(b)
	l = m.(*Location)
	if !near(l.Direction, 270) || !near(l.Speed, 71.25) || l.VSpeed != nil || l.AltBaro != nil || l.Height != nil {
		t.Errorf("west and fast: %+v", l)
	}
}

func TestBasicSystemOperatorPack(t *testing.T) {
	basic := make([]byte, 25)
	basic[0], basic[1] = 0x02, 0x12 // Basic ID, serial number, multirotor
	copy(basic[2:], "1596F3BC00000000ABCD")
	sys := make([]byte, 25)
	sys[0], sys[1] = 0x42, 0x04|0x01 // System, EU classification, live operator position
	for i, v := range []int32{523100000, 47700000} {
		for k := 0; k < 4; k++ {
			sys[2+4*i+k] = byte(v >> (8 * k))
		}
	}
	sys[17] = 0x12 // open, C1
	ts := uint32(time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC).Sub(epoch2019) / time.Second)
	for k := 0; k < 4; k++ {
		sys[20+k] = byte(ts >> (8 * k))
	}
	op := make([]byte, 25)
	op[0] = 0x52
	copy(op[2:], "FIN87astrdge12k8\x00\x00\x00\x00")
	pack := append([]byte{0xF2, 25, 3}, append(append(append([]byte{}, basic...), sys...), op...)...)
	m, err := Decode(pack)
	ms, ok := m.([]any)
	if err != nil || !ok || len(ms) != 3 {
		t.Fatalf("pack: %v %v", m, err)
	}
	if b := ms[0].(*BasicID); b.ID != "1596F3BC00000000ABCD" || IDTypeName(b.IDType) != "Serial number" || UATypeName(b.UAType) != "Multirotor or helicopter" {
		t.Errorf("basic %+v", b)
	}
	s := ms[1].(*System)
	if !near(s.OperatorLat, 52.31) || !near(s.OperatorLon, 4.77) || ClassEUName(s.CategoryEU, s.ClassEU) != "Open, C1" ||
		OperatorLocationName(s.OperatorLocationType) != "live" || !s.Timestamp.Equal(time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("system %+v", s)
	}
	if o := ms[2].(*OperatorID); o.ID != "FIN87astrdge12k8" {
		t.Errorf("operator %+v", o)
	}
	if _, err := Decode([]byte{1, 2}); err == nil {
		t.Error("short message accepted")
	}
}
