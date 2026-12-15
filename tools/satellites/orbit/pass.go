// SPDX-License-Identifier: AGPL-3.0-or-later

package orbit

import (
	"math"
	"time"
)

// Pass is one time a satellite crosses the sky.
type Pass struct {
	AOS      time.Time `json:"aos"` // rises (acquisition of signal)
	TCA      time.Time `json:"tca"` // highest (closest approach)
	LOS      time.Time `json:"los"` // sets (loss of signal)
	MaxEl    float64   `json:"max_el"`
	AOSAz    float64   `json:"aos_az"`
	TCAAz    float64   `json:"tca_az"`
	LOSAz    float64   `json:"los_az"`
	Sunlit   bool      `json:"sunlit"`   // the satellite is in sunlight at its highest
	Daylight bool      `json:"daylight"` // the Sun is up at the station then: the visible channels show the ground
}

// Duration is how long it is above the horizon.
func (p Pass) Duration() time.Duration { return p.LOS.Sub(p.AOS) }

// elevation at t, or -90 when the orbit fails there.
func (s *Satellite) elevation(st Station, t time.Time) float64 {
	l, err := s.Look(st, t)
	if err != nil {
		return -90
	}
	return l.El
}

// crossing finds when the elevation crosses 0 between a (below) and b (above), or the reverse, to a second.
func (s *Satellite) crossing(st Station, a, b time.Time) time.Time {
	ea := s.elevation(st, a)
	for b.Sub(a) > time.Second {
		m := a.Add(b.Sub(a) / 2)
		em := s.elevation(st, m)
		if (em >= 0) == (ea >= 0) {
			a, ea = m, em
		} else {
			b = m
		}
	}
	return b
}

// highest finds the moment of greatest elevation between a and b (golden section, to a second).
func (s *Satellite) highest(st Station, a, b time.Time) (time.Time, float64) {
	const g = 0.6180339887498949
	x0, x1 := float64(a.UnixNano()), float64(b.UnixNano())
	at := func(x float64) float64 { return s.elevation(st, time.Unix(0, int64(x))) }
	c, d := x1-g*(x1-x0), x0+g*(x1-x0)
	fc, fd := at(c), at(d)
	for x1-x0 > 1e9 {
		if fc > fd {
			x1, d, fd = d, c, fc
			c = x1 - g*(x1-x0)
			fc = at(c)
		} else {
			x0, c, fc = c, d, fd
			d = x0 + g*(x1-x0)
			fd = at(d)
		}
	}
	t := time.Unix(0, int64((x0+x1)/2)).UTC()
	return t, s.elevation(st, t)
}

// Passes lists the passes over st that rise before to, from the one in progress
// at from (if any), whose highest point is at least minEl degrees. A satellite
// that stays over one place has none.
func (s *Satellite) Passes(st Station, from, to time.Time, minEl float64) []Pass {
	if s.Geostationary() {
		return nil
	}
	// Steps short enough not to miss a low pass: a tenth of the time a satellite
	// at this height takes to cross the sky, between 10 and 60 seconds.
	step := time.Duration(math.Max(10, math.Min(60, s.PeriodMinutes()*60/60))) * time.Second
	var out []Pass
	t := from
	prev := s.elevation(st, t)
	if prev >= 0 { // in progress: find where it rose
		back := t
		for i := 0; i < 2000 && s.elevation(st, back) >= 0; i++ {
			back = back.Add(-step)
		}
		t = back
		prev = s.elevation(st, t)
	}
	for t.Before(to) {
		next := t.Add(step)
		e := s.elevation(st, next)
		if prev < 0 && e >= 0 {
			aos := s.crossing(st, t, next)
			// follow it to where it sets
			a, ea := next, e
			for ea >= 0 && a.Sub(aos) < 24*time.Hour {
				a = a.Add(step)
				ea = s.elevation(st, a)
			}
			los := s.crossing(st, a.Add(-step), a)
			tca, maxEl := s.highest(st, aos, los)
			if maxEl >= minEl && los.Sub(aos) >= 10*time.Second {
				p := Pass{AOS: aos, TCA: tca, LOS: los, MaxEl: maxEl}
				if l, err := s.Look(st, aos); err == nil {
					p.AOSAz = l.Az
				}
				if l, err := s.Look(st, tca); err == nil {
					p.TCAAz, p.Sunlit = l.Az, l.Sunlit
				}
				if l, err := s.Look(st, los); err == nil {
					p.LOSAz = l.Az
				}
				p.Daylight = SunElevation(st, tca) > 0
				out = append(out, p)
			}
			t, prev = a, ea
			continue
		}
		t, prev = next, e
	}
	return out
}

// Track is where the satellite is, every step from a to b (both included).
func (s *Satellite) Track(st Station, a, b time.Time, step time.Duration) []Look {
	var out []Look
	for t := a; !t.After(b); t = t.Add(step) {
		if l, err := s.Look(st, t); err == nil {
			out = append(out, l)
		}
	}
	if last := len(out); last == 0 || out[last-1].T.Before(b) {
		if l, err := s.Look(st, b); err == nil {
			out = append(out, l)
		}
	}
	return out
}

// GroundTrack is the point under the satellite every step from a to b.
func (s *Satellite) GroundTrack(a, b time.Time, step time.Duration) [][2]float64 {
	var out [][2]float64
	for t := a; !t.After(b); t = t.Add(step) {
		r, v, err := s.At(t)
		if err != nil {
			continue
		}
		re, _ := temeToECEF(r, v, t)
		lat, lon, _ := geodetic(re)
		out = append(out, [2]float64{math.Round(lat*1000) / 1000, math.Round(lon*1000) / 1000})
	}
	return out
}

// Compass names a direction: N, NE, E …
func Compass(az float64) string {
	names := []string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}
	return names[int(math.Mod(az+22.5+360, 360)/45)%8]
}
