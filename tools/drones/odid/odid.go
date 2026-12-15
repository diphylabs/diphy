// SPDX-License-Identifier: AGPL-3.0-or-later

// Package odid decodes drone Remote ID messages (ASTM F3411, and ASD-STAN
// prEN 4709-002 in Europe): the 25-byte messages a drone broadcasts about
// itself, its position and its pilot. The layouts, scalings and invalid values
// follow opendroneid-core-c (Apache-2.0), the reference implementation.
package odid

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Message types.
const (
	TypeBasicID    = 0
	TypeLocation   = 1
	TypeAuth       = 2
	TypeSelfID     = 3
	TypeSystem     = 4
	TypeOperatorID = 5
	TypePack       = 0xF
)

// Size is the size of one message.
const Size = 25

// BasicID says who the drone is.
type BasicID struct {
	IDType int    `json:"id_type"` // 1 serial number, 2 CAA registration, 3 UTM UUID, 4 session ID
	UAType int    `json:"ua_type"` // 2 helicopter or multirotor, 1 aeroplane ...
	ID     string `json:"id"`
}

// Location says where it is and how it moves. Nil fields were sent as unknown.
type Location struct {
	Status     int      `json:"status"`      // 0 undeclared, 1 ground, 2 airborne, 3 emergency, 4 Remote ID failure
	Direction  *float64 `json:"direction"`   // degrees true, the direction it moves
	Speed      *float64 `json:"speed"`       // m/s over ground
	VSpeed     *float64 `json:"vspeed"`      // m/s, up positive
	Lat        *float64 `json:"lat"`         // degrees
	Lon        *float64 `json:"lon"`         // degrees
	AltBaro    *float64 `json:"alt_baro"`    // m, pressure altitude
	AltGeo     *float64 `json:"alt_geo"`     // m, above the WGS 84 ellipsoid
	Height     *float64 `json:"height"`      // m, above the takeoff point or the ground
	HeightType int      `json:"height_type"` // 0 above takeoff, 1 above ground
	HAccuracy  int      `json:"h_accuracy"`  // the codes (see HorizontalAccuracy)
	VAccuracy  int      `json:"v_accuracy"`
	Timestamp  *float64 `json:"timestamp"` // seconds after the full hour (UTC)
}

// SelfID is the pilot's own description of the flight.
type SelfID struct {
	DescType int    `json:"desc_type"` // 0 text, 1 emergency, 2 extended status
	Desc     string `json:"desc"`
}

// System is about the operator and the flight's area and class.
type System struct {
	OperatorLocationType int       `json:"operator_location_type"` // 0 takeoff point, 1 live GNSS, 2 fixed
	ClassificationType   int       `json:"classification_type"`    // 0 undeclared, 1 European
	OperatorLat          *float64  `json:"operator_lat"`
	OperatorLon          *float64  `json:"operator_lon"`
	AreaCount            int       `json:"area_count"`
	AreaRadius           int       `json:"area_radius"` // m
	AreaCeiling          *float64  `json:"area_ceiling"`
	AreaFloor            *float64  `json:"area_floor"`
	CategoryEU           int       `json:"category_eu"` // 1 open, 2 specific, 3 certified
	ClassEU              int       `json:"class_eu"`    // 1..7: class C0..C6
	OperatorAltGeo       *float64  `json:"operator_alt_geo"`
	Timestamp            time.Time `json:"timestamp"`
}

// OperatorID is the operator's registration.
type OperatorID struct {
	Type int    `json:"type"`
	ID   string `json:"id"`
}

// Auth is a page of authentication data; only its type is kept.
type Auth struct {
	Page int `json:"page"`
	Type int `json:"type"`
}

// epoch2019 is where System timestamps count from.
var epoch2019 = time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)

// Decode reads one message: a *BasicID, *Location, *SelfID, *System,
// *OperatorID or *Auth; a message pack gives a []any of them.
func Decode(b []byte) (any, error) {
	if len(b) < Size {
		return nil, fmt.Errorf("a Remote ID message is %d bytes, not %d", Size, len(b))
	}
	switch b[0] >> 4 {
	case TypeBasicID:
		return &BasicID{IDType: int(b[1] >> 4), UAType: int(b[1] & 0x0F), ID: text(b[2:22])}, nil
	case TypeLocation:
		l := &Location{Status: int(b[1] >> 4), HeightType: int(b[1]>>2) & 1, HAccuracy: int(b[19] & 0x0F), VAccuracy: int(b[19] >> 4)}
		dir := float64(b[2])
		if b[1]&0x02 != 0 {
			dir += 180
		}
		if dir < 360 {
			l.Direction = &dir
		}
		if b[3] != 255 {
			sp := float64(b[3]) * 0.25
			if b[1]&0x01 != 0 {
				sp = float64(b[3])*0.75 + 255*0.25
			}
			l.Speed = &sp
		}
		if vs := float64(int8(b[4])) * 0.5; vs != 63 {
			l.VSpeed = &vs
		}
		l.Lat, l.Lon = latLon(b[5:9]), latLon(b[9:13])
		if l.Lat == nil || l.Lon == nil || *l.Lat < -90 || *l.Lat > 90 || *l.Lon < -180 || *l.Lon > 180 {
			l.Lat, l.Lon = nil, nil
		}
		l.AltBaro, l.AltGeo, l.Height = altitude(b[13:15]), altitude(b[15:17]), altitude(b[17:19])
		if ts := binary.LittleEndian.Uint16(b[21:23]); ts != 0xFFFF && ts <= 36000 {
			s := float64(ts) / 10
			l.Timestamp = &s
		}
		return l, nil
	case TypeAuth:
		return &Auth{Page: int(b[1] & 0x0F), Type: int(b[1] >> 4)}, nil
	case TypeSelfID:
		return &SelfID{DescType: int(b[1]), Desc: text(b[2:25])}, nil
	case TypeSystem:
		s := &System{OperatorLocationType: int(b[1] & 0x03), ClassificationType: int(b[1]>>2) & 0x07,
			OperatorLat: latLon(b[2:6]), OperatorLon: latLon(b[6:10]),
			AreaCount: int(binary.LittleEndian.Uint16(b[10:12])), AreaRadius: int(b[12]) * 10,
			AreaCeiling: altitude(b[13:15]), AreaFloor: altitude(b[15:17]),
			CategoryEU: int(b[17] >> 4), ClassEU: int(b[17] & 0x0F), OperatorAltGeo: altitude(b[18:20])}
		if s.OperatorLat == nil || s.OperatorLon == nil {
			s.OperatorLat, s.OperatorLon = nil, nil
		}
		if ts := binary.LittleEndian.Uint32(b[20:24]); ts != 0 {
			s.Timestamp = epoch2019.Add(time.Duration(ts) * time.Second)
		}
		return s, nil
	case TypeOperatorID:
		return &OperatorID{Type: int(b[1]), ID: text(b[2:22])}, nil
	case TypePack:
		size, n := int(b[1]), int(b[2])
		if size != Size || n > 9 || len(b) < 3+n*Size {
			return nil, errors.New("a message pack that does not hold 25-byte messages")
		}
		out := make([]any, 0, n)
		for i := 0; i < n; i++ {
			m, err := Decode(b[3+i*Size : 3+(i+1)*Size])
			if _, nested := m.([]any); err == nil && !nested { // packs do not nest
				out = append(out, m)
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("message type %d", b[0]>>4)
}

func latLon(b []byte) *float64 {
	v := int32(binary.LittleEndian.Uint32(b))
	if v == 0 {
		return nil
	}
	f := float64(v) / 1e7
	return &f
}

// altitude decodes an altitude (0.5 m steps from -1000 m); -1000 m means unknown.
func altitude(b []byte) *float64 {
	v := binary.LittleEndian.Uint16(b)
	if v == 0 {
		return nil
	}
	f := float64(v)*0.5 - 1000
	return &f
}

// text reads a NUL-padded ASCII field, keeping printable characters only.
func text(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		if c == 0 {
			break
		}
		if c >= 0x20 && c < 0x7F {
			sb.WriteByte(c)
		}
	}
	return strings.TrimSpace(sb.String())
}

// ---------------------------------------------------------------- names

// IDTypeName names a Basic ID's type.
func IDTypeName(t int) string {
	switch t {
	case 1:
		return "Serial number"
	case 2:
		return "Registration"
	case 3:
		return "UTM ID"
	case 4:
		return "Session ID"
	}
	return ""
}

var uaTypes = []string{"", "Aeroplane", "Multirotor or helicopter", "Gyroplane", "VTOL (hybrid lift)", "Ornithopter", "Glider", "Kite",
	"Free balloon", "Captive balloon", "Airship", "Parachute", "Rocket", "Tethered aircraft", "Ground obstacle", "Other"}

// UATypeName names the kind of aircraft.
func UATypeName(t int) string {
	if t > 0 && t < len(uaTypes) {
		return uaTypes[t]
	}
	return ""
}

// StatusName names a Location's status.
func StatusName(s int) string {
	switch s {
	case 1:
		return "On the ground"
	case 2:
		return "Airborne"
	case 3:
		return "Emergency"
	case 4:
		return "Remote ID failure"
	}
	return ""
}

// ClassEUName names the European category and class ("Open, C1").
func ClassEUName(category, class int) string {
	cat := map[int]string{1: "Open", 2: "Specific", 3: "Certified"}[category]
	cl := ""
	if class >= 1 && class <= 7 {
		cl = fmt.Sprintf("C%d", class-1)
	}
	switch {
	case cat != "" && cl != "":
		return cat + ", " + cl
	case cat != "":
		return cat
	}
	return cl
}

// HorizontalAccuracy is the horizontal accuracy code in metres (0: unknown).
func HorizontalAccuracy(code int) float64 {
	return [...]float64{0, 18520, 7408, 3704, 1852, 926, 555.6, 185.2, 92.6, 30, 10, 3, 1, 0, 0, 0}[code&0x0F]
}

// VerticalAccuracy is the vertical accuracy code in metres (0: unknown).
func VerticalAccuracy(code int) float64 {
	return [...]float64{0, 150, 45, 25, 10, 3, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0}[code&0x0F]
}

// OperatorLocationName says what the pilot's position is.
func OperatorLocationName(t int) string {
	switch t {
	case 0:
		return "takeoff point"
	case 1:
		return "live"
	case 2:
		return "fixed"
	}
	return ""
}
