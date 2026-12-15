// SPDX-License-Identifier: AGPL-3.0-or-later

package tags

import (
	"math"
	"math/rand"
	"sort"
	"testing"
)

// sim builds pulses: tags' bursts with timing jitter, and noise.
type sim struct {
	rng    *rand.Rand
	pulses []Pulse
	seq    uint64
}

func (s *sim) add(t, freq, width, snr float64) {
	s.seq++
	s.pulses = append(s.pulses, Pulse{Seq: s.seq, T: t, Freq: freq, Width: width, SNR: snr, Sig: snr - 80})
}

// burst adds a coded tag's four pulses from t, each timed within ±jitter ms.
func (s *sim) burst(t float64, gaps [3]float64, freq, snr, jitter float64) {
	at := t
	for i := 0; i < 4; i++ {
		if i > 0 {
			at += gaps[i-1] / 1000
		}
		j := (s.rng.Float64()*2 - 1) * jitter / 1000
		s.add(at+j, freq+(s.rng.Float64()*2-1)*60, 2.2+s.rng.Float64()*0.4, snr+(s.rng.Float64()*2-1)*1.5)
	}
}

func (s *sim) noise(from, to, perSecond, lo, hi float64) {
	for t := from; t < to; t += s.rng.ExpFloat64() / perSecond {
		s.add(t, lo+s.rng.Float64()*(hi-lo), 1+s.rng.Float64()*2.5, 6+s.rng.Float64()*4)
	}
}

func (s *sim) run(f *Finder) []Hit {
	sort.Slice(s.pulses, func(i, j int) bool { return s.pulses[i].T < s.pulses[j].T })
	var out []Hit
	for _, p := range s.pulses {
		out = append(out, f.Push(p)...)
	}
	return out
}

func count(hs []Hit) map[string]int {
	m := map[string]int{}
	for _, h := range hs {
		m[h.Key]++
	}
	return m
}

func TestRegisteredTags(t *testing.T) {
	s := &sim{rng: rand.New(rand.NewSource(1))}
	gaps := [3]float64{22.04, 19.65, 24.44}
	a := &Coded{Key: "motus:10695", Nominal: 150.1e6, Offset: 0.35, Gaps: gaps, BI: 19.9942, Registered: true}
	b := &Coded{Key: "motus:16357", Nominal: 150.1e6, Offset: -0.27, Gaps: gaps, BI: 12.3077, Registered: true} // the same code, another interval
	t0 := 1.8e9
	sentA, sentB := 0, 0
	for k := 0; k < 30; k++ {
		if k == 7 || k == 8 || k == 20 { // missed bursts
			continue
		}
		s.burst(t0+5+float64(k)*a.BI, gaps, 150.10035e6, 14, 0.4)
		sentA++
	}
	for k := 0; k < 40; k++ {
		s.burst(t0+11.3+float64(k)*b.BI, gaps, 150.09973e6, 9, 0.4)
		sentB++
	}
	s.noise(t0, t0+620, 1, 150.09e6, 150.11e6)
	hits := s.run(NewFinder(Defaults, &Known{Coded: []*Coded{a, b}}))
	c := count(hits)
	if c[a.Key] < sentA-2 || c[a.Key] > sentA || c[b.Key] < sentB-2 || c[b.Key] > sentB || len(c) != 2 {
		t.Errorf("hits %v, sent %d and %d", c, sentA, sentB)
	}
	for _, h := range hits {
		if math.Abs(h.Gaps[0]-gaps[0]) > 1.5 || len(h.Pulses) != 4 {
			t.Errorf("hit %+v", h)
		}
	}
}

func TestLearnsUnregisteredTag(t *testing.T) {
	s := &sim{rng: rand.New(rand.NewSource(2))}
	gaps := [3]float64{31.7, 44.2, 27.5}
	t0 := 1.8e9
	for k := 0; k < 12; k++ {
		if k == 4 {
			continue
		}
		s.burst(t0+3+float64(k)*9.7, gaps, 150.1012e6, 12, 0.4)
	}
	s.noise(t0, t0+120, 1, 150.09e6, 150.11e6)
	known := &Known{}
	hits := s.run(NewFinder(Defaults, known))
	if len(known.Coded) != 1 {
		t.Fatalf("learned %d tags", len(known.Coded))
	}
	tag := known.Coded[0]
	if math.Abs(tag.BI-9.7) > 0.005 || gapErr(tag.Gaps, gaps) > 0.5 || tag.Registered {
		t.Errorf("learned %+v", tag)
	}
	if n := count(hits)[tag.Key]; n < 10 || n > 11 {
		t.Errorf("%d hits of %d bursts", n, 11)
	}
	if !hits[0].New {
		t.Error("the first hit does not say it made a tag")
	}
	f := NewFinder(Defaults, &Known{})
	f.Nominal = 150.1e6
	s.run(f)
	if c := f.Known.Coded; len(c) != 1 || c[0].Nominal != 150.1e6 {
		t.Errorf("not learned on the Motus frequency: %+v", c)
	}
}

func TestNoiseMakesNoTags(t *testing.T) {
	s := &sim{rng: rand.New(rand.NewSource(3))}
	t0 := 1.8e9
	s.noise(t0, t0+3600, 3, 150.09e6, 150.11e6)                // three times the noise the detector leaves
	for t := t0; t < t0+3600; t += 0.2 + s.rng.Float64()*2.8 { // a data link's long, irregular bursts
		s.add(t, 150.07e6+(s.rng.Float64()*2-1)*200, 10+s.rng.Float64()*40, 12)
	}
	known := &Known{}
	if hits := s.run(NewFinder(Defaults, known)); len(hits) > 0 || len(known.Coded) > 0 {
		t.Errorf("noise made %d hits, %d tags", len(hits), len(known.Coded))
	}
}

func TestBeaconAndRateChange(t *testing.T) {
	s := &sim{rng: rand.New(rand.NewSource(4))}
	t0 := 1.8e9
	at := t0
	for k := 0; k < 40; k++ { // 40 a minute, then 80 (mortality mode)
		if k != 9 {
			s.add(at+(s.rng.Float64()*2-1)*0.01, 150.15e6+(s.rng.Float64()*2-1)*80, 18, 8)
		}
		if k < 20 {
			at += 1.5
		} else {
			at += 0.75
		}
	}
	// Irregular long pulses elsewhere (a data link): never a beacon.
	for t := t0; t < at; t += 0.3 + s.rng.Float64()*2 {
		s.add(t, 150.07e6, 30, 12)
	}
	// Pieces of a weak pulse: found short beside the whole one.
	for _, p := range append([]Pulse(nil), s.pulses...) {
		if p.Freq > 150.14e6 && p.Freq < 150.16e6 && p.T > t0+20 {
			s.add(p.T+0.004, p.Freq+30, 2.5, 5)
		}
	}
	known := &Known{Beacons: []*Beacon{{Key: "collar:7", Freq: 150.1502e6, PPM: 40, MortalityPPM: 80, Registered: true}}}
	all := s.run(NewFinder(Defaults, known))
	var hits []Hit
	parts := 0
	for _, h := range all {
		if h.Part {
			parts++
		} else {
			hits = append(hits, h)
		}
	}
	if parts < 25 {
		t.Errorf("%d pieces of pulses taken by the beacon", parts)
	}
	if len(known.Beacons) != 1 || count(hits)["collar:7"] < 30 || len(count(hits)) != 1 {
		t.Fatalf("hits %v, beacons %d", count(hits), len(known.Beacons))
	}
	first, last := hits[0], hits[len(hits)-1]
	if math.Abs(first.Rate-40) > 1 || math.Abs(last.Rate-80) > 2 {
		t.Errorf("rates %.1f then %.1f", first.Rate, last.Rate)
	}
}

func TestLearnsBeacon(t *testing.T) {
	s := &sim{rng: rand.New(rand.NewSource(5))}
	t0 := 1.8e9
	for k := 0; k < 12; k++ {
		s.add(t0+float64(k)*1.2, 150.0614e6, 25, 10)
	}
	known := &Known{}
	hits := s.run(NewFinder(Defaults, known))
	if len(known.Beacons) != 1 || known.Beacons[0].Key != "beacon/150.0614" || len(hits) != 5 || !hits[0].New {
		t.Errorf("beacons %+v, %d hits", known.Beacons, len(hits))
	}
}
