// SPDX-License-Identifier: AGPL-3.0-or-later

package orbit

import (
	"math"
	"time"
)

// WGS-84, for places on the ground.
const (
	wgsA       = 6378.137 // km
	wgsF       = 1 / 298.257223563
	wgsE2      = wgsF * (2 - wgsF)
	omegaEarth = 7.292115146706979e-5 // rad/s
	cKms       = 299792.458
	d2r        = math.Pi / 180
	r2d        = 180 / math.Pi
)

// Station is a place on the ground: degrees, and metres above the ellipsoid.
type Station struct {
	Lat, Lon, Height float64
}

// ecef is the station's position in km.
func (s Station) ecef() [3]float64 {
	la, lo := s.Lat*d2r, s.Lon*d2r
	n := wgsA / math.Sqrt(1-wgsE2*math.Sin(la)*math.Sin(la))
	h := s.Height / 1000
	return [3]float64{(n + h) * math.Cos(la) * math.Cos(lo), (n + h) * math.Cos(la) * math.Sin(lo), (n*(1-wgsE2) + h) * math.Sin(la)}
}

// gmst is the Greenwich mean sidereal angle at t (UTC is taken for UT1: under a second off).
func gmst(t time.Time) float64 { return gstime(julian(t)) }

// temeToECEF turns a TEME position and velocity into Earth-fixed ones (polar motion left out).
func temeToECEF(r, v [3]float64, t time.Time) (re, ve [3]float64) {
	th := gmst(t)
	c, s := math.Cos(th), math.Sin(th)
	re = [3]float64{c*r[0] + s*r[1], -s*r[0] + c*r[1], r[2]}
	vr := [3]float64{c*v[0] + s*v[1], -s*v[0] + c*v[1], v[2]}
	ve = [3]float64{vr[0] + omegaEarth*re[1], vr[1] - omegaEarth*re[0], vr[2]}
	return re, ve
}

// geodetic turns an Earth-fixed position (km) into latitude and longitude (degrees) and height (km).
func geodetic(r [3]float64) (lat, lon, h float64) {
	lon = math.Atan2(r[1], r[0])
	p := math.Hypot(r[0], r[1])
	la := math.Atan2(r[2], p*(1-wgsE2))
	for i := 0; i < 6; i++ {
		n := wgsA / math.Sqrt(1-wgsE2*math.Sin(la)*math.Sin(la))
		h = p/math.Cos(la) - n
		la = math.Atan2(r[2], p*(1-wgsE2*n/(n+h)))
	}
	n := wgsA / math.Sqrt(1-wgsE2*math.Sin(la)*math.Sin(la))
	if math.Abs(math.Cos(la)) > 1e-9 {
		h = p/math.Cos(la) - n
	} else {
		h = math.Abs(r[2]) - n*(1-wgsE2)
	}
	return la * r2d, lon * r2d, h
}

// Look is where a satellite is, seen from a station, and where it is over the Earth.
type Look struct {
	T         time.Time `json:"t"`
	Az        float64   `json:"az"` // degrees from north, clockwise
	El        float64   `json:"el"` // degrees above the horizon
	RangeKm   float64   `json:"range_km"`
	RangeRate float64   `json:"range_rate"` // km/s, positive moving away
	Lat       float64   `json:"lat"`        // the point under it
	Lon       float64   `json:"lon"`
	AltKm     float64   `json:"alt_km"`
	Sunlit    bool      `json:"sunlit"`
}

// Doppler is the shift (Hz) of a downlink on f Hz at this moment.
func (l Look) Doppler(f float64) float64 { return -f * l.RangeRate / cKms }

// FootprintKm is the radius on the ground of where the satellite is above the horizon.
func (l Look) FootprintKm() float64 {
	return wgsA * math.Acos(wgsA/(wgsA+math.Max(0, l.AltKm)))
}

// Look gives the satellite's position seen from st at t.
func (s *Satellite) Look(st Station, t time.Time) (Look, error) {
	r, v, err := s.At(t)
	if err != nil {
		return Look{T: t}, err
	}
	return look(st, t, r, v), nil
}

func look(st Station, t time.Time, r, v [3]float64) Look {
	re, ve := temeToECEF(r, v, t)
	o := st.ecef()
	d := [3]float64{re[0] - o[0], re[1] - o[1], re[2] - o[2]}
	la, lo := st.Lat*d2r, st.Lon*d2r
	sla, cla, slo, clo := math.Sin(la), math.Cos(la), math.Sin(lo), math.Cos(lo)
	// south, east, up
	south := sla*clo*d[0] + sla*slo*d[1] - cla*d[2]
	east := -slo*d[0] + clo*d[1]
	up := cla*clo*d[0] + cla*slo*d[1] + sla*d[2]
	rng := math.Sqrt(d[0]*d[0] + d[1]*d[1] + d[2]*d[2])
	el := math.Asin(up/rng) * r2d
	az := math.Atan2(east, -south) * r2d
	if az < 0 {
		az += 360
	}
	rr := (d[0]*ve[0] + d[1]*ve[1] + d[2]*ve[2]) / rng
	lat, lon, h := geodetic(re)
	return Look{T: t, Az: az, El: el, RangeKm: rng, RangeRate: rr, Lat: lat, Lon: lon, AltKm: h, Sunlit: sunlit(r, t)}
}

// ---------------------------------------------------------------- the Sun

// sunECI is the Sun's direction in an Earth-centred inertial frame (unit vector),
// to about 0.01°: the Astronomical Almanac's low-precision formula.
func sunECI(t time.Time) [3]float64 {
	n := julian(t) - 2451545.0
	L := math.Mod(280.460+0.9856474*n, 360)
	g := math.Mod(357.528+0.9856003*n, 360) * d2r
	lambda := (L + 1.915*math.Sin(g) + 0.020*math.Sin(2*g)) * d2r
	eps := (23.439 - 0.0000004*n) * d2r
	return [3]float64{math.Cos(lambda), math.Cos(eps) * math.Sin(lambda), math.Sin(eps) * math.Sin(lambda)}
}

// sunlit says whether a satellite at r (TEME, km) is in sunlight: outside the
// Earth's cylindrical shadow.
func sunlit(r [3]float64, t time.Time) bool {
	s := sunECI(t)
	dot := r[0]*s[0] + r[1]*s[1] + r[2]*s[2]
	if dot > 0 {
		return true
	}
	perp := math.Sqrt(math.Max(0, r[0]*r[0]+r[1]*r[1]+r[2]*r[2]-dot*dot))
	return perp > wgsA
}

// SunElevation is the Sun's height above the horizon at a station (degrees).
func SunElevation(st Station, t time.Time) float64 {
	s := sunECI(t)
	far := [3]float64{s[0] * 1.496e8, s[1] * 1.496e8, s[2] * 1.496e8}
	return look(st, t, far, [3]float64{}).El
}
