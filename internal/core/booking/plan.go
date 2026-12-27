// SPDX-License-Identifier: AGPL-3.0-or-later

package booking

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"time"

	"diphy/internal/core/antenna"
	"diphy/internal/core/sdr"
)

// Radio is a radio a booking could have.
type Radio struct {
	Name          string
	Label         string // what people call it
	Kind          string // rtlsdr | hackrf | diphysim …
	Online        bool
	Antenna       string // antenna.Type id, or ""
	AntennaRanges string
	Tool          string // the tool it is assigned to ("": nobody)
	ToolName      string
}

func (r Radio) called() string { return cmp.Or(r.Label, r.Name) }

// Option is a radio with how it suits a booking.
type Option struct {
	Radio string      `json:"radio"`
	Label string      `json:"label"`
	Fit   antenna.Fit `json:"fit"`             // its antenna, for the frequency
	Why   string      `json:"why,omitempty"`   // why it cannot be booked ("" when it can)
	Busy  string      `json:"busy,omitempty"`  // what else has it at that time: one of the two goes first
	Notes []string    `json:"notes,omitempty"` // what to know before booking it

	rank int
}

// Overlap is another booking on at the same time, on another radio or on the same one.
type Overlap struct {
	ID    uint   `json:"id"`
	Name  string `json:"name"`
	Tool  string `json:"tool"`
	Radio string `json:"radio"`
	Slot         // when it is on, the first time they meet

	// On the same radio (Shared): whether the one planned goes first, the time in which both are
	// on then, and whether this one, giving way, would never have the radio.
	Shared bool `json:"shared,omitempty"`
	First  bool `json:"first,omitempty"`
	Both   Slot `json:"both,omitzero"`
	Never  bool `json:"never,omitempty"`
}

// Plan is what booking would do: which radio, and what else is on then.
type Plan struct {
	Radio    string    `json:"radio"`             // the radio it gets ("": none, see Problem)
	Problem  string    `json:"problem,omitempty"` // why it cannot be booked
	Slot     Slot      `json:"slot"`              // the first time
	Last     *Slot     `json:"last,omitempty"`    // the last time of a repeat that stops,
	Times    int       `json:"times,omitempty"`   // and how many there are
	Options  []Option  `json:"options"`           // every radio, the best first
	Overlaps []Overlap `json:"overlaps"`          // to agree to before it is booked
	Never    bool      `json:"never,omitempty"`   // it gives way all the time: it would never have the radio
}

// reachAll says why a radio cannot receive these bands, from end to end.
func reachAll(r Radio, fit antenna.Fit, bands []antenna.Range) (why, note string) {
	for _, b := range bands {
		for _, hz := range []float64{b.Lo, b.Hi} {
			w, n := reach(r, fit, hz)
			if w != "" {
				return w, ""
			}
			note = cmp.Or(note, n)
		}
	}
	return "", note
}

// fitOf says how a radio's antenna suits the bands: as well as it suits the worst
// of them. It suits one that it covers at least half of.
func fitOf(r Radio, bands []antenna.Range) antenna.Fit {
	rs := antenna.RangesOf(r.Antenna, r.AntennaRanges)
	if len(rs) == 0 || len(bands) == 0 {
		return antenna.Unknown
	}
	for _, b := range bands {
		if b.Hi <= b.Lo {
			if !slices.ContainsFunc(rs, func(a antenna.Range) bool { return a.Lo <= b.Lo && b.Lo <= a.Hi }) {
				return antenna.Poor
			}
			continue
		}
		covered := 0.0
		for _, a := range rs {
			covered += max(0, min(a.Hi, b.Hi)-max(a.Lo, b.Lo))
		}
		if covered < (b.Hi-b.Lo)/2 {
			return antenna.Poor
		}
	}
	return antenna.Good
}

// bandText writes the bands for people: "137.1 MHz", "88 to 108 MHz".
func bandText(bands []antenna.Range) string {
	if len(bands) == 0 {
		return "this"
	}
	if b := bands[0]; b.Hi > b.Lo {
		return mhz(b.Lo) + " to " + mhz(b.Hi)
	}
	return mhz(bands[0].Lo)
}

// reach says why a kind of radio cannot receive hz ("" when it can), and what to
// know when it may.
func reach(r Radio, fit antenna.Fit, hz float64) (why, note string) {
	lo, hi := 0.0, 6e9
	switch r.Kind {
	case "rtlsdr":
		lo, hi = 24e6, 1766e6
		// An RTL-SDR Blog V4 receives HF, and does not say it is one: an antenna
		// for that frequency on it is the operator's word that it does.
		if hz < lo && hz >= 500e3 && fit == antenna.Good {
			return "", "receives below 24 MHz only if it is an RTL-SDR Blog V4"
		}
		if hz < lo && hz >= 500e3 {
			return "an RTL-SDR reaches below 24 MHz only as a Blog V4: tag it with its HF antenna in the radios menu (R)", ""
		}
	case "hackrf":
		lo = 1e6
	case "diphysim":
		lo, hi = 500e3, 2500e6
	}
	if hz < lo || hz > hi {
		return fmt.Sprintf("it does not reach %s", mhz(hz)), ""
	}
	return "", ""
}

// tooNarrow says why a radio cannot record each of these bands whole.
func tooNarrow(r Radio, bands []antenna.Range) string {
	most := sdr.BandMax(r.Kind)
	for _, b := range bands {
		if b.Hi-b.Lo > most {
			return fmt.Sprintf("it records at most %s at once, and the band is %s wide", mhz(most), mhz(b.Hi-b.Lo))
		}
	}
	return ""
}

func mhz(hz float64) string {
	if hz < 1e6 {
		return fmt.Sprintf("%.4g kHz", hz/1e3)
	}
	return fmt.Sprintf("%.6g MHz", hz/1e6)
}

// Make plans b on the radio it asks for (b.Radio), or on the best one for it: a free one
// when one suits it, else one that it shares with others booked then. The bookings on at the
// same time are listed, for someone to agree to; of those on its radio, with which goes first.
func Make(b Booking, radios []Radio, others []Booking, now time.Time) Plan {
	p := Plan{Options: []Option{}, Overlaps: []Overlap{}}
	p.Slot, _ = b.Next(now)
	if last, n, ok := b.Last(); ok && b.Repeat != Once {
		p.Last, p.Times = &last, n
	}
	busy := map[string]string{}
	type meeting struct {
		o        Booking
		mine, at Slot
	}
	var met []meeting
	for _, o := range others {
		if o.ID == b.ID && b.ID != 0 {
			continue
		}
		if mine, at, ok := Meet(b, o, now); ok {
			if busy[o.Radio] == "" {
				busy[o.Radio] = fmt.Sprintf("“%s” is on it then", o.Name)
			}
			met = append(met, meeting{o, mine, at})
		}
	}
	for _, r := range radios {
		p.Options = append(p.Options, option(b, r, busy[r.Name]))
	}
	sort.SliceStable(p.Options, func(i, j int) bool {
		x, y := p.Options[i], p.Options[j]
		if (x.Why == "") != (y.Why == "") {
			return x.Why == ""
		}
		return x.rank < y.rank
	})
	p.pick(b)
	b.Radio = p.Radio
	var above []Booking
	for _, m := range met {
		x := overlapOf(b, m.o, m.mine, m.at, others, now)
		p.Overlaps = append(p.Overlaps, x)
		if x.Shared && !x.First {
			above = append(above, m.o)
		}
	}
	p.Never = starved(b, above, now)
	return p
}

// pick sets the plan's radio, or the problem, from its options.
func (p *Plan) pick(b Booking) {
	if b.Radio != "" {
		p.Problem = "that radio is not here any more"
		for _, o := range p.Options {
			if o.Radio == b.Radio {
				if p.Problem = ""; o.Why != "" {
					p.Problem = o.Label + ": " + o.Why
				} else {
					p.Radio = o.Radio
				}
			}
		}
		return
	}
	switch {
	case len(p.Options) == 0:
		p.Problem = "there is no radio here: add a radio host in the radios menu (R)"
	case p.Options[0].Why != "":
		p.Problem = "no radio can do this: " + p.Options[0].Label + ": " + p.Options[0].Why
	case p.Options[0].rank >= notAlone:
		p.Problem = "no radio suits this by itself: pick one to use it anyway"
	default:
		p.Radio = p.Options[0].Radio
	}
}

// inTurns: a radio that others have at that time ranks after every free one that suits.
// notAlone: a radio ranked from here on is booked only when someone picks it.
const (
	inTurns  = 500
	notAlone = 1000
)

func option(b Booking, r Radio, busy string) Option {
	o := Option{Radio: r.Name, Label: r.called(), Fit: fitOf(r, b.Bands), Busy: busy}
	if busy != "" {
		o.rank = inTurns
	}
	why, note := reachAll(r, o.Fit, b.Bands)
	if why == "" && b.Whole {
		why = tooNarrow(r, b.Bands)
	}
	o.Why = why
	if note != "" {
		o.Notes = append(o.Notes, note)
	}
	switch o.Fit {
	case antenna.Unknown:
		o.rank += 10
		if len(b.Bands) > 0 && r.Antenna == "" {
			o.Notes = append(o.Notes, "its antenna is not known: tag it in the radios menu (R)")
		}
	case antenna.Poor:
		o.rank += notAlone
		t, _ := antenna.Find(r.Antenna)
		o.Notes = append(o.Notes, fmt.Sprintf("its antenna (%s) is not made for %s", t.Name, bandText(b.Bands)))
	}
	if !r.Online {
		o.rank += notAlone
		o.Notes = append(o.Notes, "it is offline now")
	}
	if r.Kind == "diphysim" { // simulated signals: only when there is nothing else
		o.rank += 100
		o.Notes = append(o.Notes, "it is a simulated radio")
	}
	switch r.Tool {
	case "": // it does nothing now: the first to use
	case b.Tool:
		o.rank++
		if b.Tool == Receiver {
			o.Notes = append(o.Notes, "nobody can listen on it in the Receiver then")
		} else {
			o.Notes = append(o.Notes, fmt.Sprintf("%s does only this with it then", cmp.Or(r.ToolName, r.Tool)))
		}
	case "satellites": // a pass missed does not come back
		o.rank += 3
		o.Notes = append(o.Notes, "Satellites misses the passes in that time")
	default:
		o.rank += 2
		o.Notes = append(o.Notes, fmt.Sprintf("%s is without it then", cmp.Or(r.ToolName, r.Tool)))
	}
	return o
}
