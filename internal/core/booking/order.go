// SPDX-License-Identifier: AGPL-3.0-or-later

package booking

import (
	"slices"
	"time"
)

// Bookings are in one order. When two on one radio are on at the same time, the one that
// comes first in it has the radio, and the other gives way: it goes on with the radio
// before and after. A new one comes last, unless someone says that it goes first.

// Gave is a time in which a booking gives its radio up to another.
type Gave struct {
	Booking uint   `json:"booking"`
	Name    string `json:"name"`
	Slot
}

// Before says whether b comes before o in the order.
func (b Booking) Before(o Booking) bool {
	if b.Place != o.Place {
		return b.Place < o.Place
	}
	return b.ID < o.ID
}

// goesFirst is Before for a booking being planned: as it asks for (First), else where it
// is in the order, and a new one last.
func (b Booking) goesFirst(o Booking) bool {
	if b.First != nil {
		return *b.First
	}
	return b.ID != 0 && b.Before(o)
}

// Both is the time in which a and b are both on (ok is false when there is none).
func Both(a, b Slot) (both Slot, ok bool) {
	both = Slot{later(a.Start, b.Start), a.End}
	if b.End.Before(a.End) {
		both.End = b.End
	}
	return both, both.Start.Before(both.End)
}

// Reorder moves id in the bookings' order (their ids, the first one first): just before all
// of those it shares its radio with when it goes first, just after them when it gives way. It
// stays where it is when that is so already, or when first is nil.
func Reorder(order []uint, id uint, first *bool, shared []uint) []uint {
	at := slices.Index(order, id)
	if first == nil || at < 0 {
		return order
	}
	lo, hi := len(order), -1
	for i, x := range order {
		if x != id && slices.Contains(shared, x) {
			lo, hi = min(lo, i), max(hi, i)
		}
	}
	to := at
	if *first {
		to = min(at, lo)
	} else {
		to = max(at, hi)
	}
	return slices.Insert(slices.Delete(slices.Clone(order), at, at+1), to, id)
}

// Turn is a booking whose time it is, or is in a moment (Lead).
type Turn struct {
	Booking Booking
	Slot    Slot
}

// Holder is which of the turns on one radio has it at now (-1: there are none). Of those
// that are on it is the first in the order, until one that comes before it starts, a Lead
// early. One that starts as it ends does not meet it, and waits for the end.
func Holder(ts []Turn, now time.Time) int {
	has := -1
	best := func(of func(Turn) bool) {
		for i, t := range ts {
			if of(t) && (has < 0 || t.Booking.Before(ts[has].Booking)) {
				has = i
			}
		}
	}
	best(func(t Turn) bool { return !t.Slot.Start.After(now) })
	if has < 0 {
		best(func(Turn) bool { return true })
		return has
	}
	on := ts[has].Slot
	best(func(t Turn) bool { _, met := Both(t.Slot, on); return met })
	return has
}

// Shared lists the bookings on b's radio that are on at the same time, with which of the two
// goes first and whether the other one would then never have the radio.
func Shared(b Booking, others []Booking, now time.Time) []Overlap {
	out := []Overlap{}
	for _, o := range others {
		if o.Radio != b.Radio || o.ID == b.ID && b.ID != 0 {
			continue
		}
		if mine, at, ok := Meet(b, o, now); ok {
			out = append(out, overlapOf(b, o, mine, at, others, now))
		}
	}
	return out
}

func overlapOf(b, o Booking, mine, at Slot, others []Booking, now time.Time) Overlap {
	x := Overlap{ID: o.ID, Name: o.Name, Tool: o.Tool, Radio: o.Radio, Slot: at}
	if o.Radio != b.Radio {
		return x
	}
	x.Shared, x.First = true, b.goesFirst(o)
	x.Both, _ = Both(mine, at)
	if x.First {
		above := []Booking{b}
		for _, y := range others {
			if y.Radio == o.Radio && y.ID != o.ID && y.ID != b.ID && y.Before(o) {
				above = append(above, y)
			}
		}
		x.Never = starved(o, above, now)
	}
	return x
}

// starvedLook is how many of a booking's times are looked at to say that it never has its radio.
const starvedLook = 60

// starved says whether those that go first over b leave it nothing of its next times.
func starved(b Booking, above []Booking, now time.Time) bool {
	if len(above) == 0 {
		return false
	}
	s, ok := b.nextOn(now)
	if !ok {
		return false
	}
	for i := 0; ok && i < starvedLook; i++ {
		if longestLeft(s, above) > Lead {
			return false
		}
		s, ok = b.nextOn(s.End)
	}
	return true
}

// longestLeft is the longest time on end that the others leave of a slot.
func longestLeft(s Slot, above []Booking) time.Duration {
	var taken []Slot
	for _, a := range above {
		for x, ok := a.nextOn(s.Start); ok && x.Start.Before(s.End); x, ok = a.nextOn(x.End) {
			taken = append(taken, x)
		}
	}
	slices.SortFunc(taken, func(x, y Slot) int { return x.Start.Compare(y.Start) })
	left, from := time.Duration(0), s.Start
	for _, x := range taken {
		left = max(left, x.Start.Sub(from))
		from = later(from, x.End)
	}
	return max(left, s.End.Sub(from))
}
