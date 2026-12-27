// SPDX-License-Identifier: AGPL-3.0-or-later

package orbit

import "time"

const (
	sightEl  = 10.0 // degrees: lower than this, houses, trees and haze are in the way
	sightSun = -6.0 // degrees: the sky is dark enough once the Sun is this low (the end of civil twilight)
)

// Sight is when and where a satellite can be seen with the naked eye during a pass.
type Sight struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	FromAz float64   `json:"from_az"`
	ToAz   float64   `json:"to_az"`
	MaxEl  float64   `json:"max_el"`
	MaxAz  float64   `json:"max_az"` // where it is then
	Fades  bool      `json:"fades"`  // it goes into the Earth's shadow, still high in the sky
}

// Visible says when, during a pass, the satellite stands in sunlight over a place where
// the sky is dark, at least 10° up: the longest such stretch, or nil when there is none.
// Whether it is bright enough to see is another matter (catalog.Satellite.Bright).
func (s *Satellite) Visible(st Station, p Pass) *Sight {
	const step = 10 * time.Second
	var best, cur *Sight
	end := func() {
		if cur != nil && cur.To.Sub(cur.From) >= time.Minute && (best == nil || cur.To.Sub(cur.From) > best.To.Sub(best.From)) {
			best = cur
		}
		cur = nil
	}
	for _, l := range s.Track(st, p.AOS, p.LOS, step) {
		if l.El < sightEl || !l.Sunlit || SunElevation(st, l.T) > sightSun {
			if cur != nil {
				cur.Fades = l.El >= sightEl && !l.Sunlit
			}
			end()
			continue
		}
		if cur == nil {
			cur = &Sight{From: l.T, FromAz: l.Az}
		}
		cur.To, cur.ToAz = l.T, l.Az
		if l.El > cur.MaxEl {
			cur.MaxEl, cur.MaxAz = l.El, l.Az
		}
	}
	end()
	return best
}

// Nights are the stretches between from and to in which the Sun is below the horizon at
// st, to five minutes.
func Nights(st Station, from, to time.Time) [][2]time.Time {
	const step = 5 * time.Minute
	out := [][2]time.Time{}
	dark := false
	for t := from; t.Before(to); t = t.Add(step) {
		if down := SunElevation(st, t) < -0.8; down && !dark {
			out, dark = append(out, [2]time.Time{t, to}), true
		} else if !down && dark {
			out[len(out)-1][1], dark = t, false
		}
	}
	return out
}
