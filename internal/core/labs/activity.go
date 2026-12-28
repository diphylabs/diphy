// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"diphy/internal/core/booking"
	"diphy/internal/core/events"
)

const (
	activityMax   = 200       // at most this many are asked for at once
	activityFiles = 60        // of one time, the files listed; Total counts them all
	recordedMax   = 2000      // the recordings of watches looked through, the latest first
	recordedGap   = time.Hour // a watch's recordings further apart than this are two times
	fileLate      = 2 * time.Minute
	runsPage      = 200 // the runs looked through at a time for those that made something
)

// Activity is one time a task did something, with the files it captured: a run of a
// booking, or a stretch in which a watch that records had the Observatory record.
type Activity struct {
	Booking uint         `json:"booking,omitempty"`
	Watch   uint         `json:"watch,omitempty"` // one that looks all the time
	Name    string       `json:"name"`
	Tool    string       `json:"tool"`
	Start   time.Time    `json:"start"`
	End     time.Time    `json:"end"`
	Radio   string       `json:"radio,omitempty"`
	Run     *booking.Run `json:"run,omitempty"`
	Files   []Captured   `json:"files"` // in the order they were made
	Total   int          `json:"total"`

	urls map[string]bool // those of Files
}

// Captured is a file a tool kept, or a satellite pass, whose files the Satellites tool lists.
type Captured struct {
	Kind    string    `json:"kind"` // recording, picture, iq or pass
	Time    time.Time `json:"time"` // when it began
	URL     string    `json:"url,omitempty"`
	File    string    `json:"file,omitempty"`
	Pass    uint64    `json:"pass,omitempty"`
	Name    string    `json:"name,omitempty"`       // of an IQ recording: what the signal was taken for,
	Mod     string    `json:"modulation,omitempty"` // and its modulation, which say how to listen to it
	FreqHz  float64   `json:"freq_hz,omitempty"`
	Seconds float64   `json:"seconds,omitempty"`
	Bytes   int64     `json:"bytes,omitempty"`

	made string // recording, picture or iq: what it is to look for, which a pass does not say
}

// capturedKinds are the events that say a file was kept.
var capturedKinds = map[string]string{"channel.recording": "recording", "channel.picture": "picture", "signal.recording": "iq",
	"satellite.pictures": "pass", "satellite.recording": "pass"}

// madeKinds are what those files are, as ?made= asks for them.
var madeKinds = map[string]string{"channel.recording": "recording", "channel.picture": "picture", "signal.recording": "iq",
	"satellite.pictures": "picture", "satellite.recording": "recording"}

// madeCounts are the Receiver's counts of what it made in a run.
var madeCounts = map[string]string{"recording": "recordings > 0", "picture": "pictures > 0", "data": "decodes > 0"}

// activityFilter leaves out what is not looked for. Empty, it leaves out nothing.
type activityFilter struct {
	task  string   // in the task's name, in any case
	tools []string // of any of these
	made  []string // it made any of these: recording, picture, iq or data (what was decoded or heard)
}

func (f activityFilter) wants(name, tool string) bool {
	return strings.Contains(strings.ToLower(name), strings.ToLower(f.task)) && (len(f.tools) == 0 || slices.Contains(f.tools, tool))
}

// could says whether a tool other than the Receiver makes anything of what is looked for.
func (f activityFilter) could(tool string) bool {
	if len(f.made) == 0 {
		return true
	}
	kinds := []string{"data"}
	switch tool {
	case "satellites":
		kinds = []string{"recording", "picture"}
	case "observatory":
		kinds = []string{"iq", "data"}
	}
	return slices.ContainsFunc(kinds, func(k string) bool { return slices.Contains(f.made, k) })
}

// has says whether a run made any of what is looked for. The Receiver counts what it made.
func (f activityFilter) has(a Activity) bool {
	return len(f.made) == 0 || slices.ContainsFunc(f.made, func(k string) bool {
		switch {
		case k == "data":
			return a.Run.Decodes > 0 && a.Tool != "satellites"
		case a.Tool == booking.Receiver:
			return k == "recording" && a.Run.Recordings > 0 || k == "picture" && a.Run.Pictures > 0
		}
		return slices.ContainsFunc(a.Files, func(c Captured) bool { return c.made == k })
	})
}

// capturedOf is the file an event says was kept, and the watch it was recorded for, if one had it.
func capturedOf(ev events.Event) (Captured, uint) {
	var d struct {
		URL     string    `json:"url"`
		File    string    `json:"file"`
		Pass    uint64    `json:"pass"`
		Started time.Time `json:"started"`
		Seconds float64   `json:"seconds"`
		Bytes   int64     `json:"bytes"`
		Name    string    `json:"name"`
		Mod     string    `json:"modulation"`
		For     uint      `json:"recorded_for"`
	}
	_ = json.Unmarshal([]byte(ev.Data), &d)
	c := Captured{Kind: capturedKinds[ev.Kind], Time: ev.Time, URL: d.URL, File: d.File, Pass: d.Pass,
		FreqHz: ev.FreqHz, Seconds: d.Seconds, Bytes: d.Bytes, Name: d.Name, Mod: d.Mod, made: madeKinds[ev.Kind]}
	if !d.Started.IsZero() {
		c.Time = d.Started
	}
	return c, d.For
}

// add puts a file on what was done. One recording can be on two Logbook entries, a
// signal's and its band's: it is listed once.
func (a *Activity) add(c Captured) {
	if c.URL != "" {
		if a.urls[c.URL] {
			return
		}
		if a.urls == nil {
			a.urls = map[string]bool{}
		}
		a.urls[c.URL] = true
	}
	a.Files = append(a.Files, c)
}

// activity lists what the tasks did, the latest first, with what they captured:
// ?booking= or ?watch= for one task, ?limit= for how many (30). ?task= is in the task's name,
// ?tool= and ?made= (recording, picture, iq, data) leave those of any of the values.
func (s *Server) activity(w http.ResponseWriter, r *http.Request) {
	limit := min(qInt(r, "limit", 30), activityMax)
	bookingID, watchID := uint(qInt(r, "booking", 0)), uint(qInt(r, "watch", 0))
	q := r.URL.Query()
	f := activityFilter{task: strings.TrimSpace(q.Get("task")), tools: list(q.Get("tool")), made: list(q.Get("made"))}
	out := []Activity{}
	if watchID == 0 {
		runs, err := s.ranBookings(bookingID, f, limit+1)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		out = append(out, runs...)
	}
	if bookingID == 0 {
		recorded, err := s.recordedByWatches(watchID, f)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		out = append(out, recorded...)
	}
	slices.SortStableFunc(out, func(a, b Activity) int { return b.Start.Compare(a.Start) })
	more := len(out) > limit
	out = out[:min(len(out), limit)]
	for i := range out {
		a := &out[i]
		slices.SortStableFunc(a.Files, func(x, y Captured) int { return x.Time.Compare(y.Time) })
		a.Total = len(a.Files)
		a.Files = a.Files[max(0, len(a.Files)-activityFiles):]
	}
	writeJSON(w, 200, map[string]any{"activity": out, "more": more})
}

// ranBookings are the latest runs that began or should have, of one booking or of all (0).
func (s *Server) ranBookings(id uint, f activityFilter, limit int) ([]Activity, error) {
	var bs []booking.Booking
	if err := s.DB.Find(&bs).Error; err != nil {
		return nil, err
	}
	names := map[uint]booking.Booking{}
	var received, others []uint // the Receiver's bookings, and those of the other tools
	for _, b := range bs {
		if id != 0 && b.ID != id || !f.wants(b.Name, b.Tool) {
			continue
		}
		names[b.ID] = b
		if b.Tool == booking.Receiver {
			received = append(received, b.ID)
		} else if f.could(b.Tool) {
			others = append(others, b.ID)
		}
	}
	if len(received)+len(others) == 0 {
		return nil, nil
	}
	counted := "true"
	page := limit
	if len(f.made) > 0 {
		var any []string
		for _, k := range f.made {
			if c := madeCounts[k]; c != "" {
				any = append(any, c)
			}
		}
		counted = cmp.Or(strings.Join(any, " OR "), "false")
		page = runsPage
	}
	// What the other tools made is not on the run, so theirs are looked through until there are enough.
	var out []Activity
	var last booking.Run
	for {
		tx := s.DB.Where("state <> ? AND start <= now()", booking.Skipped).
			Where("((booking_id IN ? AND ("+counted+")) OR booking_id IN ?)", received, others)
		if last.ID != 0 {
			tx = tx.Where("(start, id) < (?, ?)", last.Start, last.ID)
		}
		var runs []booking.Run
		if err := tx.Order("start DESC, id DESC").Limit(page).Find(&runs).Error; err != nil {
			return nil, err
		}
		if len(runs) == 0 {
			return out, nil
		}
		did, err := s.whatRan(runs, names)
		if err != nil {
			return nil, err
		}
		for _, a := range did {
			if f.has(a) {
				out = append(out, a)
			}
		}
		if len(out) >= limit || len(runs) < page {
			return out[:min(len(out), limit)], nil
		}
		last = runs[len(runs)-1]
	}
}

// whatRan are runs, the latest first, with what they captured. names are their bookings.
func (s *Server) whatRan(runs []booking.Run, names map[uint]booking.Booking) ([]Activity, error) {
	if err := s.countHeard(runs); err != nil {
		return nil, err
	}
	var ids []uint
	at := map[uint]int{} // run → its place in out
	out := make([]Activity, 0, len(runs))
	for i, x := range runs {
		b, ok := names[x.BookingID]
		if !ok {
			continue
		}
		at[x.ID] = len(out)
		ids = append(ids, x.ID)
		out = append(out, Activity{Booking: b.ID, Name: b.Name, Tool: b.Tool, Start: x.Start, End: x.End, Radio: x.Radio, Run: &runs[i], Files: []Captured{}})
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// The Receiver says which run a file is of (before it did, only the booking's name). Of the
	// other tools it is what they kept in that time: a satellite's on that radio, once it is
	// decoded, and the Observatory's in the band it was given.
	kinds := make([]string, 0, len(capturedKinds))
	for k := range capturedKinds {
		kinds = append(kinds, k)
	}
	var rows []struct {
		events.Event
		Run uint
	}
	if err := s.DB.Raw(`SELECT r.id AS run, e.* FROM booking_runs r JOIN bookings b ON b.id = r.booking_id
		JOIN events e ON e.source = b.tool AND e.time >= r.start - interval '1 minute' AND e.time <= r."end" + make_interval(secs => CASE WHEN b.tool = 'satellites' THEN ?::float ELSE ?::float END)
		WHERE r.id IN ? AND e.time >= ? AND e.kind IN ? AND CASE b.tool
			WHEN ? THEN e.data->>'run' = r.id::text OR (e.data->>'run' IS NULL AND e.data->>'booking' = b.name)
			WHEN 'satellites' THEN e.data->>'radio' = r.radio
			WHEN 'observatory' THEN b.hi_hz <= 0 OR e.freq_hz BETWEEN b.lo_hz AND b.hi_hz
			ELSE true END
		ORDER BY e.time`, passDecode.Seconds(), fileLate.Seconds(), ids, runs[len(runs)-1].Start.Add(-time.Minute), kinds, booking.Receiver).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, x := range rows {
		c, _ := capturedOf(x.Event)
		out[at[x.Run]].add(c)
	}
	return out, nil
}

// recordedByWatches are the recordings the Observatory made for the watches that look
// all the time, for one of them or all (0), those close together as one.
func (s *Server) recordedByWatches(id uint, f activityFilter) ([]Activity, error) {
	if len(f.made) > 0 && !slices.Contains(f.made, "iq") {
		return nil, nil
	}
	var ws []events.Watch
	if err := s.DB.Where("booking_id = 0").Find(&ws).Error; err != nil || len(ws) == 0 {
		return nil, err
	}
	names := map[uint]events.Watch{}
	var ids []string
	for _, w := range ws {
		if (id == 0 || w.ID == id) && f.wants(w.Name, "observatory") {
			names[w.ID] = w
			ids = append(ids, strconv.FormatUint(uint64(w.ID), 10))
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var evs []events.Event
	if err := s.DB.Where("kind = 'signal.recording' AND data->>'recorded_for' IN ?", ids).Order("time DESC").Limit(recordedMax).Find(&evs).Error; err != nil {
		return nil, err
	}
	slices.SortStableFunc(evs, func(a, b events.Event) int { return a.Time.Compare(b.Time) })
	var out []Activity
	last := map[uint]int{} // watch → its latest place in out
	for _, ev := range evs {
		c, watch := capturedOf(ev)
		w := names[watch]
		i, ok := last[w.ID]
		if !ok || ev.Time.Sub(out[i].End) > recordedGap {
			i = len(out)
			last[w.ID] = i
			out = append(out, Activity{Watch: w.ID, Name: w.Name, Tool: ev.Source, Start: ev.Time, Files: []Captured{}})
		}
		out[i].End = ev.Time
		out[i].add(c)
	}
	return out, nil
}
