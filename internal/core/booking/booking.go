// SPDX-License-Identifier: AGPL-3.0-or-later

// Package booking is what it takes to book a radio for a tool at a time: what a
// booking is, when it takes place, which others it overlaps, and which radio suits
// it. Labs keeps the bookings and lends the radio (internal/core/labs). The tool
// works with it as with any radio it is given, with the booking's settings; the
// Receiver also gets what to tune, record and decode (tools/receiver).
package booking

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"diphy/internal/core/antenna"
)

// Lead is how long before a booking starts its radio is lent: the tool that has it
// lets go, and the one it is booked for starts on it. A booking right after
// another on the same radio starts when that one ends, a few seconds late.
const Lead = time.Minute

// Receiver is the tool that records and decodes one frequency (a Job).
const Receiver = "receiver"

// Free, as what a radio does after a booking, leaves it to no tool.
const Free = "free"

// The longest one booking lasts: a recording is one file, other tools can have a
// radio for a day.
const (
	MaxMinutes    = 24 * 60
	MaxRecordMins = 4 * 60
)

// How often a booking repeats: one of these, or every so many minutes or hours ("90m",
// "6h"), from its first start on.
const (
	Once   = ""
	Daily  = "daily"
	Weekly = "weekly"
)

// The shortest and the longest time from one start to the next, in minutes, of a booking
// that repeats every so many minutes or hours.
const (
	MinEvery = 5
	MaxEvery = 7 * 24 * 60
)

// What starts a booking's recording.
const (
	AtTime   = "time"   // the whole time is recorded
	OnSignal = "signal" // recorded while there is a signal in that time
)

// Booking is a radio booked for a tool at a time.
type Booking struct {
	ID   uint   `gorm:"primaryKey" json:"id"`
	Name string `gorm:"size:64;not null" json:"name"`
	Tool string `gorm:"size:32;not null" json:"tool"` // the tool that has the radio then
	// Settings are the tool's radio settings for it, as in its RadioSettings; those
	// left out are the radio's own when it is that tool's radio, else the defaults.
	Settings map[string]string `gorm:"serializer:json;type:text" json:"settings"`
	LoHz     float64           `json:"lo_hz"` // where it listens, as far as that is known (0: not)
	HiHz     float64           `json:"hi_hz"`
	// Then is the tool the radio goes to afterwards, for good: "" is back to the one
	// it had, Free is no tool.
	Then string `gorm:"size:32" json:"then"`

	// What the Receiver does with it.
	FreqHz    float64    `json:"freq_hz"`                              // the dial
	Mode      string     `gorm:"size:24" json:"mode"`                  // nfm, usb …
	Decoder   string     `gorm:"size:24" json:"decoder,omitempty"`     // fax, navtex …
	LowHz     int        `json:"low_hz"`                               // the passband from the dial; both 0: the mode's own
	HighHz    int        `json:"high_hz"`                              //
	PickHz    int        `json:"pick_hz"`                              // where in the passband a text decoder listens (0: its default)
	Start     time.Time  `gorm:"not null" json:"start"`                // the first (or only) time
	Minutes   int        `gorm:"not null" json:"minutes"`              //
	Repeat    string     `gorm:"size:8" json:"repeat"`                 // "", daily, weekly, 90m, 6h …
	Until     *time.Time `json:"until,omitempty"`                      // none of a repeat's times starts from then on; nil: it goes on
	Zone      string     `gorm:"size:64" json:"zone"`                  // the clock a repeat follows: UTC, Europe/Brussels …
	Trigger   string     `gorm:"size:8;not null" json:"trigger"`       // time | signal
	Radio     string     `gorm:"size:64;not null" json:"radio"`        // the radio it has
	Place     int        `gorm:"not null;default:0" json:"place"`      // in the order of the bookings, the first one lowest (order.go)
	Paused    bool       `gorm:"not null;default:false" json:"paused"` // it takes no radio until it is resumed
	CreatedBy string     `gorm:"size:64" json:"created_by"`            //
	CreatedAt time.Time  `json:"created_at"`                           //

	Bands []antenna.Range `gorm:"-" json:"-"`               // the bands it listens on, to match an antenna to
	Whole bool            `gorm:"-" json:"-"`               // each of Bands is recorded whole, at once: the radio must be wide enough
	First *bool           `gorm:"-" json:"first,omitempty"` // asked for: whether it goes first over those it shares its radio with (nil: as it is)
	Off   []time.Time     `gorm:"-" json:"-"`               // starts of the slots that are over early or skipped: the radio is free then
}

// Run states: how one occurrence of a booking is going, or went.
const (
	Waiting   = "waiting"   // for the radio, or the tool
	Listening = "listening" // the tool works on it
	Recording = "recording"
	Done      = "done"
	Failed    = "failed"
	Missed    = "missed"  // its time passed without the radio
	Skipped   = "skipped" // left out by someone, this once
	Yielded   = "yielded" // it never had the radio: another that goes first did
)

// Ended are the states of a run that has ended, or will not be.
var Ended = []string{Done, Failed, Missed, Skipped, Yielded}

// Run is one occurrence of a booking.
type Run struct {
	ID         uint       `gorm:"primaryKey" json:"id"`
	BookingID  uint       `gorm:"not null;uniqueIndex:run_once,priority:1" json:"booking_id"`
	Start      time.Time  `gorm:"not null;uniqueIndex:run_once,priority:2" json:"start"`
	End        time.Time  `gorm:"not null" json:"end"`
	Radio      string     `gorm:"size:64" json:"radio"`
	State      string     `gorm:"size:16;not null" json:"state"`
	Note       string     `gorm:"size:255" json:"note,omitempty"`
	Recordings int        `json:"recordings"`
	Pictures   int        `json:"pictures"`
	Decodes    int        `json:"decodes"`
	File       string     `gorm:"size:255" json:"file,omitempty"`                  // the last recording or picture kept, as a link
	Began      *time.Time `json:"began"`                                           // when the tool had the radio working
	Handed     bool       `gorm:"not null;default:false" json:"-"`                 // the radio went to Booking.Then
	Gave       []Gave     `gorm:"serializer:json;type:text" json:"gave,omitempty"` // when others had the radio meanwhile
	UpdatedAt  time.Time  `json:"updated_at"`
}

// TableName keeps the table's name apart from other tools' runs.
func (Run) TableName() string { return "booking_runs" }

// Job is one occurrence as Labs hands it to the tool with the radio. The Receiver
// works from it; other tools from the radio's settings.
type Job struct {
	Run     uint      `json:"run"`
	Name    string    `json:"name"`
	FreqHz  float64   `json:"freq_hz,omitempty"`
	Mode    string    `json:"mode,omitempty"`
	Decoder string    `json:"decoder,omitempty"`
	LowHz   int       `json:"low_hz"`
	HighHz  int       `json:"high_hz"`
	PickHz  int       `json:"pick_hz"`
	Trigger string    `json:"trigger"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
}

// Report is what the Receiver tells Labs about a run. The counts are what was
// added since the last report that arrived.
type Report struct {
	State      string `json:"state"`
	Note       string `json:"note"`
	Recordings int    `json:"recordings"`
	Pictures   int    `json:"pictures"`
	Decodes    int    `json:"decodes"`
	File       string `json:"file,omitempty"`
}

// JobOf is the job of one run of b.
func JobOf(b Booking, r Run) Job {
	return Job{Run: r.ID, Name: b.Name, FreqHz: b.FreqHz, Mode: b.Mode, Decoder: b.Decoder, LowHz: b.LowHz, HighHz: b.HighHz,
		PickHz: b.PickHz, Trigger: b.Trigger, Start: r.Start, End: r.End}
}

var modeName = regexp.MustCompile(`^[a-z0-9_-]{1,24}$`)

// Check tidies a booking and says what is wrong with it. The tool and its settings
// are for Labs to check, which knows the tools.
func (b *Booking) Check(now time.Time) error {
	b.Name = strings.Join(strings.Fields(b.Name), " ")
	b.Mode, b.Decoder = strings.ToLower(strings.TrimSpace(b.Mode)), strings.ToLower(strings.TrimSpace(b.Decoder))
	b.Start = b.Start.UTC().Truncate(time.Second)
	if b.Tool == "" {
		b.Tool = Receiver
	}
	if b.Zone == "" {
		b.Zone = "UTC"
	}
	if b.Trigger == "" {
		b.Trigger = AtTime
	}
	longest := MaxMinutes
	if b.Tool == Receiver {
		longest = MaxRecordMins
		if err := b.checkTuning(); err != nil {
			return err
		}
	} else {
		b.FreqHz, b.Mode, b.Decoder, b.LowHz, b.HighHz, b.PickHz, b.Trigger = 0, "", "", 0, 0, 0, AtTime
	}
	_, zoneErr := time.LoadLocation(b.Zone)
	repeatErr := cmp.Or(b.checkRepeat(), b.checkUntil(now))
	switch {
	case utf8.RuneCountInString(b.Name) > 64:
		return errors.New("a name: at most 64 characters")
	case b.Minutes < 1 || b.Minutes > longest:
		return fmt.Errorf("this lasts from 1 minute to %d hours", longest/60)
	case repeatErr != nil:
		return repeatErr
	case zoneErr != nil || b.Zone == "Local":
		return fmt.Errorf("unknown time zone %q", b.Zone)
	case b.Start.After(now.AddDate(1, 0, 0)):
		return errors.New("a task starts within a year")
	}
	if _, ok := b.Next(now); !ok {
		return errors.New("that time has passed")
	}
	return nil
}

// everyText is a repeat of so many minutes or hours.
var everyText = regexp.MustCompile(`^([0-9]{1,5})([mh])$`)

// every is the minutes from one start to the next of a booking that repeats every so many
// minutes or hours, and 0 for the others.
func (b *Booking) every() int {
	m := everyText.FindStringSubmatch(b.Repeat)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	if m[2] == "h" {
		n *= 60
	}
	return n
}

// checkRepeat checks how often a booking repeats, and writes whole hours as hours.
func (b *Booking) checkRepeat() error {
	if b.Repeat == Once || b.Repeat == Daily || b.Repeat == Weekly {
		return nil
	}
	n := b.every()
	switch {
	case !everyText.MatchString(b.Repeat):
		return errors.New("a task repeats daily, weekly, every so many minutes or hours (90m, 6h), or not at all")
	case n < MinEvery || n > MaxEvery:
		return fmt.Errorf("a task repeats every %d minutes to %d days", MinEvery, MaxEvery/60/24)
	case n <= b.Minutes:
		return errors.New("it must end before it starts again: make it shorter, or repeat it less often")
	}
	if b.Repeat = fmt.Sprintf("%dm", n); n%60 == 0 {
		b.Repeat = fmt.Sprintf("%dh", n/60)
	}
	return nil
}

// checkUntil checks when a booking stops repeating.
func (b *Booking) checkUntil(now time.Time) error {
	if b.Repeat == Once {
		b.Until = nil
	}
	if b.Until == nil {
		return nil
	}
	u := b.Until.UTC().Truncate(time.Second)
	b.Until = &u
	switch {
	case !u.After(b.Start):
		return errors.New("it repeats until a time after its first start")
	case u.After(now.AddDate(10, 0, 0)):
		return errors.New("it repeats until a time within 10 years, or until someone stops it")
	}
	return nil
}

// checkTuning checks what the Receiver tunes to, and names a booking without a name.
func (b *Booking) checkTuning() error {
	switch {
	case !(b.FreqHz >= 10e3 && b.FreqHz <= 6e9): // also not a number
		return errors.New("a frequency from 0.01 to 6000 MHz")
	case !modeName.MatchString(b.Mode) || b.Decoder != "" && !modeName.MatchString(b.Decoder):
		return errors.New("unknown mode or decoder")
	case (b.LowHz != 0 || b.HighHz != 0) && !(b.LowHz < b.HighHz && b.LowHz >= -150e3 && b.HighHz <= 150e3):
		return errors.New("the passband is empty or too wide")
	case math.Abs(float64(b.PickHz)) > 24e3:
		return errors.New("the decoder's signal is outside the passband")
	case b.Trigger != AtTime && b.Trigger != OnSignal:
		return errors.New("a task records the whole time, or while there is a signal")
	}
	if b.Name == "" {
		b.Name = fmt.Sprintf("%.4f MHz %s", b.FreqHz/1e6, strings.ToUpper(cmp.Or(b.Decoder, b.Mode)))
	}
	b.Bands = []antenna.Range{{Lo: b.FreqHz, Hi: b.FreqHz}}
	return nil
}

// Slot is one time a booking takes place.
type Slot struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// zones keeps the time zones in use: time.LoadLocation reads the zone's file each time.
var zones sync.Map

func zone(name string) *time.Location {
	if l, ok := zones.Load(name); ok {
		return l.(*time.Location)
	}
	l, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	zones.Store(name, l)
	return l
}

// step is about how long it is from one start to the next (0: it does not repeat). A day
// with a clock change is an hour shorter or longer.
func (b Booking) step() time.Duration {
	switch b.Repeat {
	case Daily:
		return 24 * time.Hour
	case Weekly:
		return 7 * 24 * time.Hour
	}
	return time.Duration(b.every()) * time.Minute
}

// nth is the booking's slot number n, from 0, whether or not it has stopped repeating by
// then. Daily and weekly keep the clock time of its zone, summer and winter; every so many
// minutes or hours is counted from the first start, whatever the clock does.
func (b Booking) nth(n int) Slot {
	start := b.Start.UTC()
	switch b.Repeat {
	case Daily:
		start = b.Start.In(zone(b.Zone)).AddDate(0, 0, n).UTC()
	case Weekly:
		start = b.Start.In(zone(b.Zone)).AddDate(0, 0, 7*n).UTC()
	default:
		start = start.Add(time.Duration(n) * b.step())
	}
	return Slot{start, start.Add(time.Duration(b.Minutes) * time.Minute)}
}

// Next is the booking's first slot that ends after t: the one going on then, or the next.
func (b Booking) Next(t time.Time) (Slot, bool) {
	s, step := b.nth(0), b.step()
	if step == 0 {
		return s, s.End.After(t)
	}
	if !s.End.After(t) {
		// From just before t, for the clock changes.
		n := max(0, int(t.Sub(s.End)/step)-1)
		for s = b.nth(n); !s.End.After(t); s = b.nth(n) {
			n++
		}
	}
	if b.Until != nil && !s.Start.Before(*b.Until) {
		return Slot{}, false
	}
	return s, true
}

// Last is the booking's last slot, and how many there are. ok is false for one that goes on
// until someone stops it.
func (b Booking) Last() (s Slot, times int, ok bool) {
	step := b.step()
	if step == 0 {
		return b.nth(0), 1, true
	}
	if b.Until == nil {
		return Slot{}, 0, false
	}
	n := max(0, int(b.Until.Sub(b.Start)/step)+1)
	for s = b.nth(n); n > 0 && !s.Start.Before(*b.Until); s = b.nth(n) {
		n--
	}
	return s, n + 1, true
}

// horizon is how far ahead two repeating bookings are compared: a year holds both
// clock changes and every weekday.
const horizon = 370 * 24 * time.Hour

// nextOn is Next, leaving out the slots that are Off.
func (b Booking) nextOn(t time.Time) (Slot, bool) {
	s, ok := b.Next(t)
	for ok && slices.ContainsFunc(b.Off, s.Start.Equal) {
		s, ok = b.Next(s.End)
	}
	return s, ok
}

// Slots lists the booking's slots that end after from and start before to, at most n.
func (b Booking) Slots(from, to time.Time, n int) []Slot {
	var out []Slot
	for s, ok := b.Next(from); ok && s.Start.Before(to) && len(out) < n; s, ok = b.Next(s.End) {
		out = append(out, s)
	}
	return out
}

// Meet returns the first slots, from t on, where a and b are on at the same time.
// One that ends as the other starts does not meet it, nor does one that is Off.
func Meet(a, b Booking, t time.Time) (sa, sb Slot, ok bool) {
	limit := t.Add(horizon)
	for _, x := range []Booking{a, b} { // one that starts later is compared from there
		if s, ok := x.nextOn(t); ok && s.Start.Add(horizon).After(limit) {
			limit = s.Start.Add(horizon)
		}
	}
	sa, okA := a.nextOn(t)
	sb, okB := b.nextOn(t)
	// Two that ignore the clock meet in the first round of both, or never.
	if x, y := a.every(), b.every(); x > 0 && y > 0 && okA && okB {
		from := later(sa.Start, sb.Start)
		for _, z := range []Booking{a, b} { // a round in which none is left out
			for _, off := range z.Off {
				from = later(from, off.Add(time.Duration(z.Minutes)*time.Minute))
			}
		}
		if end := from.Add(time.Duration(x/gcd(x, y)*y) * time.Minute); end.Before(limit) {
			limit = end
		}
	}
	for okA && okB && sa.Start.Before(limit) && sb.Start.Before(limit) {
		if sa.Start.Before(sb.End) && sb.Start.Before(sa.End) {
			return sa, sb, true
		}
		// The one that is over goes on to its first slot that the other can still meet.
		if !sa.End.After(sb.Start) {
			sa, okA = a.nextOn(sb.Start)
		} else {
			sb, okB = b.nextOn(sa.Start)
		}
	}
	return Slot{}, Slot{}, false
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
