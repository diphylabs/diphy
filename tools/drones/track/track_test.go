// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"testing"
	"time"

	"diphy/tools/drones/decoder"
)

func basicID(id string) []byte {
	b := make([]byte, 25)
	b[0], b[1] = 0x02, 0x12 // Basic ID, serial number, multirotor
	copy(b[2:22], id)
	return b
}

func location(lat, lon, height float64, status int) []byte {
	b := make([]byte, 25)
	b[0], b[1] = 0x12, byte(status<<4)
	b[2], b[3] = 45, 20 // 45°, 5 m/s
	binary.LittleEndian.PutUint32(b[5:], uint32(int32(math.Round(lat*1e7))))
	binary.LittleEndian.PutUint32(b[9:], uint32(int32(math.Round(lon*1e7))))
	binary.LittleEndian.PutUint16(b[17:], uint16(math.Round((height+1000)/0.5)))
	return b
}

func system(lat, lon float64) []byte {
	b := make([]byte, 25)
	b[0], b[1] = 0x42, 0x01 // System, live pilot position
	binary.LittleEndian.PutUint32(b[2:], uint32(int32(math.Round(lat*1e7))))
	binary.LittleEndian.PutUint32(b[6:], uint32(int32(math.Round(lon*1e7))))
	return b
}

func adv(at time.Time, addr string, msg []byte) decoder.Adv {
	a := decoder.Adv{T: at, AdvA: addr, Ch: 37, RSSI: -40}
	a.RID = append(a.RID, struct {
		Counter int    `json:"counter"`
		Msg     string `json:"msg"`
	}{0, hex.EncodeToString(msg)})
	return a
}

func TestDroneByIDAndAddress(t *testing.T) {
	t0 := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	tr := New(nil)
	tr.now = func() time.Time { return t0.Add(10 * time.Second) }
	lat, lon := 52.31, 4.77
	cfg := decoder.Config{Name: "hackrf-0", Lat: &lat, Lon: &lon}

	// Its position first, by address only; then its ID; then its pilot.
	tr.Ingest(cfg, adv(t0, "C0:00:00:00:00:01", location(52.32, 4.77, 80, 2)))
	if v := tr.View(); len(v.Drones) != 1 || v.Drones[0].Key != "ble:C0:00:00:00:00:01" {
		t.Fatalf("before the ID: %+v", v.Drones)
	}
	tr.Ingest(cfg, adv(t0.Add(time.Second), "C0:00:00:00:00:01", basicID("1596Q0SIM0001")))
	tr.Ingest(cfg, adv(t0.Add(2*time.Second), "C0:00:00:00:00:01", system(52.31, 4.78)))
	v := tr.View()
	if len(v.Drones) != 1 {
		t.Fatalf("%d drones", len(v.Drones))
	}
	d := v.Drones[0]
	if d.Key != "serial:1596Q0SIM0001" || d.UAType != "Multirotor or helicopter" || d.Status != "Airborne" || d.Height == nil || *d.Height != 80 {
		t.Errorf("drone %+v", d)
	}
	if d.RangeKm == nil || math.Abs(*d.RangeKm-1.11) > 0.02 || d.PilotKm == nil || d.PilotRangeKm == nil || math.Abs(*d.PilotRangeKm-0.68) > 0.02 {
		t.Errorf("ranges: drone %v, pilot from drone %v, pilot from receiver %v", d.RangeKm, d.PilotKm, d.PilotRangeKm)
	}

	// A new Bluetooth address with the same ID is the same drone.
	tr.Ingest(cfg, adv(t0.Add(3*time.Second), "D0:00:00:00:00:02", basicID("1596Q0SIM0001")))
	tr.Ingest(cfg, adv(t0.Add(4*time.Second), "D0:00:00:00:00:02", location(52.33, 4.77, 90, 3)))
	v = tr.View()
	if len(v.Drones) != 1 || v.Drones[0].Address != "D0:00:00:00:00:02" || !v.Drones[0].Emergency || *v.Drones[0].Height != 90 {
		t.Errorf("after the address changed: %+v", v.Drones)
	}
	if v.Drones[0].Messages != 5 || v.Stats.Airborne != 1 || v.Stats.WithPilot != 1 {
		t.Errorf("messages %d, stats %+v", v.Drones[0].Messages, v.Stats)
	}
}
