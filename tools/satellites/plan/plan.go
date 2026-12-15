// SPDX-License-Identifier: AGPL-3.0-or-later

// Package plan decides which passes the Satellites tool records, and on which
// radio. Every pass of a satellite a radio may receive is listed with what will
// happen to it and why, so the page can show the whole plan:
//
//   - a pass is recorded by one radio only, the first that is free for all of it;
//   - when passes overlap on a radio, the higher one wins (it is longer and stronger);
//   - a pass lower than the radio's minimum elevation is listed but not recorded;
//   - someone may choose to skip a pass, or to record one the plan would not
//     (a low one, or one that lost an overlap): a choice wins over the rules.
package plan

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/orbit"
)

// What happens to a pass.
const (
	Record    = "record"    // it will be recorded (Radio)
	Recording = "recording" // it is being recorded now
	Skipped   = "skipped"   // someone chose to skip it
	Low       = "low"       // below the radio's minimum elevation
	Overlap   = "overlap"   // another pass on the same radio wins
)

// Listed is how high (degrees) a pass must rise to be listed at all, even below a radio's minimum.
const Listed = 3.0

// Radio is a radio that records passes.
type Radio struct {
	Name    string
	Kind    string // rtlsdr | hackrf | diphysim …
	Station orbit.Station
	Sats    []catalog.Satellite // the satellites it may record
	MinEl   float64             // degrees
	MaxRate float64             // the highest sample rate it takes (Hz)
}

// Item is one pass of one downlink, and what happens to it.
type Item struct {
	Key      string           `json:"key"` // norad/downlink/AOS (unix)
	Norad    int              `json:"norad"`
	Name     string           `json:"name"`
	Group    string           `json:"group"`
	Downlink catalog.Downlink `json:"downlink"`
	orbit.Pass
	State  string `json:"state"`
	Radio  string `json:"radio,omitempty"`  // the radio that records it (record, recording)
	Why    string `json:"why,omitempty"`    // in words, when it is not recorded
	Chosen string `json:"chosen,omitempty"` // skip | record, when someone chose
}

// Choices are what people chose, by Key; Active are the passes being recorded,
// by Key, with their radio.
type Choices map[string]string

// KeyOf identifies a pass of a downlink: the AOS to the minute (choices made from
// the page must still match after the elements are updated).
func KeyOf(norad int, downlink string, aos time.Time) string {
	return fmt.Sprintf("%d/%s/%d", norad, downlink, aos.Truncate(time.Minute).Unix())
}

// FreqRange is the range a kind of radio tunes (Hz).
func FreqRange(kind string) (lo, hi float64) {
	switch kind {
	case "rtlsdr":
		return 24e6, 1766e6
	case "hackrf":
		return 1e6, 6000e6
	case "diphysim":
		return 0.5e6, 2500e6
	}
	return 1e6, 6000e6
}

// MaxRate is the highest sample rate a kind of radio delivers without losing samples.
func MaxRate(kind string) float64 {
	switch kind {
	case "rtlsdr":
		return 2.56e6
	case "hackrf":
		return 20e6
	}
	return 10e6
}

// CanHear says why a radio cannot receive a downlink ("" when it can).
func CanHear(r Radio, d catalog.Downlink) string {
	lo, hi := FreqRange(r.Kind)
	if d.Freq < lo || d.Freq > hi {
		return fmt.Sprintf("%s does not reach %s", kindName(r.Kind), catalog.FormatFreq(d.Freq))
	}
	if need := RadioRate(r.Kind, d.Rate); need > r.MaxRate {
		return fmt.Sprintf("%s needs %.3g MS/s, more than %s takes", d.Name, need/1e6, kindName(r.Kind))
	}
	return ""
}

func kindName(k string) string {
	switch k {
	case "rtlsdr":
		return "an RTL-SDR"
	case "hackrf":
		return "a HackRF"
	case "diphysim":
		return "the simulated radio"
	}
	return "this radio"
}

// RadioRate is the sample rate to run a radio at for a downlink recorded at rate:
// at least twice it, so the radio can be tuned beside the downlink with its DC
// spike outside the recorded band, at a rate the radio offers. The recorder
// divides it by a whole number, which leaves the channel at rate or a little more.
func RadioRate(kind string, rate float64) float64 {
	switch kind {
	case "rtlsdr":
		for _, r := range []float64{1.024e6, 1.536e6, 2.048e6, 2.4e6} {
			if r >= 2.2*rate {
				return r
			}
		}
		return 2.2 * rate // more than it takes: CanHear says so
	case "hackrf":
		return math.Max(2e6, math.Ceil(2*rate/1e6)*1e6) // 2 MS/s is its lowest
	}
	return math.Max(240e3, math.Ceil(2.5*rate/48e3)*48e3)
}

type cand struct {
	item  Item
	radio Radio
	prio  float64
}

// Make lays out the plan from from to to.
func Make(radios []Radio, get func(norad int) *orbit.Satellite, choices Choices, active map[string]string, from, to time.Time) []Item {
	var cands []cand
	for _, r := range radios {
		listEl := math.Min(r.MinEl, Listed)
		for _, sat := range r.Sats {
			s := get(sat.Norad)
			if s == nil {
				continue
			}
			var dls []catalog.Downlink
			for _, d := range sat.Downlinks {
				if d.Enabled && CanHear(r, d) == "" {
					dls = append(dls, d)
				}
			}
			if len(dls) == 0 {
				continue
			}
			for _, p := range s.Passes(r.Station, from, to, listEl) {
				for k, d := range dls {
					it := Item{Key: KeyOf(sat.Norad, d.ID, p.AOS), Norad: sat.Norad, Name: sat.Name, Group: sat.Group, Downlink: d, Pass: p}
					it.Chosen = choices[it.Key]
					// Higher passes first; a downlink listed first wins over the next on the same pass.
					prio := p.MaxEl - float64(k)*0.01
					switch {
					case active[it.Key] == r.Name:
						prio += 10000
					case it.Chosen == "record":
						prio += 1000
					}
					cands = append(cands, cand{it, r, prio})
				}
			}
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].prio != cands[j].prio {
			return cands[i].prio > cands[j].prio
		}
		return cands[i].item.AOS.Before(cands[j].item.AOS)
	})
	const margin = 20 * time.Second // to stop one recording and start the next
	booked := map[string][]Item{}   // radio → what it records
	out := map[string]*Item{}       // by pass (norad/downlink, overlapping in time)
	samePass := func(a, b Item) bool {
		return a.Norad == b.Norad && a.Downlink.ID == b.Downlink.ID && a.AOS.Before(b.LOS) && b.AOS.Before(a.LOS)
	}
	find := func(it Item) *Item {
		for _, o := range out {
			if samePass(*o, it) {
				return o
			}
		}
		return nil
	}
	for _, c := range cands {
		it := c.item
		prev := find(it)
		if prev != nil && (prev.State == Record || prev.State == Recording || prev.State == Skipped) {
			continue // recorded (or skipped) already, from another radio
		}
		isActive := active[it.Key] == c.radio.Name
		switch {
		case isActive:
			it.State, it.Radio = Recording, c.radio.Name
		case it.Chosen == "skip":
			it.State, it.Why = Skipped, "skipped by choice"
		case it.MaxEl < c.radio.MinEl && it.Chosen != "record":
			it.State, it.Why = Low, fmt.Sprintf("only %.0f° up; %s records from %.0f°", it.MaxEl, c.radio.Name, c.radio.MinEl)
		default:
			var clash *Item
			for i, b := range booked[c.radio.Name] {
				if it.AOS.Before(b.LOS.Add(margin)) && b.AOS.Before(it.LOS.Add(margin)) {
					clash = &booked[c.radio.Name][i]
					break
				}
			}
			if clash != nil {
				it.State, it.Why = Overlap, fmt.Sprintf("overlaps %s %s, which is higher", clash.Name, clash.Downlink.Name)
				if clash.Norad == it.Norad {
					it.Why = fmt.Sprintf("%s records %s on this pass", c.radio.Name, clash.Downlink.Name)
				}
			} else {
				it.State, it.Radio = Record, c.radio.Name
			}
		}
		if it.State == Record || it.State == Recording {
			booked[c.radio.Name] = append(booked[c.radio.Name], it)
		}
		if prev != nil {
			// Not recorded from the radio seen first: keep the better outcome.
			if it.State == Record || it.State == Recording || (prev.State == Low && it.State == Overlap) {
				*prev = it
			}
			continue
		}
		cp := it
		out[it.Key+"@"+c.radio.Name] = &cp
	}
	items := make([]Item, 0, len(out))
	for _, it := range out {
		items = append(items, *it)
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].AOS.Equal(items[j].AOS) {
			return items[i].AOS.Before(items[j].AOS)
		}
		return items[i].Key < items[j].Key
	})
	return items
}

// Describe says how a pass crosses the sky: "rises in the SW, 64° up in the E, sets in the NE".
func Describe(p orbit.Pass) string {
	return fmt.Sprintf("rises in the %s, %.0f° up in the %s, sets in the %s",
		orbit.Compass(p.AOSAz), p.MaxEl, orbit.Compass(p.TCAAz), orbit.Compass(p.LOSAz))
}

// Unreachable lists, per satellite downlink a radio was meant to cover, why no radio can receive it.
func Unreachable(radios []Radio) map[string]string {
	out := map[string]string{}
	can := map[string]bool{}
	for _, r := range radios {
		for _, s := range r.Sats {
			for _, d := range s.Downlinks {
				k := fmt.Sprintf("%d/%s", s.Norad, d.ID)
				if !d.Enabled {
					continue
				}
				if why := CanHear(r, d); why == "" {
					can[k] = true
				} else if _, ok := out[k]; !ok {
					out[k] = why
				}
			}
		}
	}
	for k := range can {
		delete(out, k)
	}
	return out
}

// Split reads a key back.
func Split(key string) (norad int, downlink string, aos time.Time, ok bool) {
	p := strings.Split(key, "/")
	if len(p) != 3 {
		return 0, "", time.Time{}, false
	}
	var unix int64
	if _, err := fmt.Sscan(p[0], &norad); err != nil {
		return 0, "", time.Time{}, false
	}
	if _, err := fmt.Sscan(p[2], &unix); err != nil {
		return 0, "", time.Time{}, false
	}
	return norad, p[1], time.Unix(unix, 0).UTC(), true
}
