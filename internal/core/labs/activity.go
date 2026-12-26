// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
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
}

// Captured is a file a tool kept, or a satellite pass, whose files the Satellites tool lists.
type Captured struct {
	Kind     string    `json:"kind"` // recording, picture, iq or pass
	Time     time.Time `json:"time"` // when it began
	URL      string    `json:"url,omitempty"`
	File     string    `json:"file,omitempty"`
	Pass     uint64    `json:"pass,omitempty"`
	Summary  string    `json:"summary"`
	Name     string    `json:"name,omitempty"`       // of an IQ recording: what the signal was taken for,
	Mod      string    `json:"modulation,omitempty"` // and its modulation, which say how to listen to it
	FreqHz   float64   `json:"freq_hz,omitempty"`
	Seconds  float64   `json:"seconds,omitempty"`
	Bytes    int64     `json:"bytes,omitempty"`
	EntityID *uint     `json:"entity_id,omitempty"` // its Logbook entry
}

// capturedKinds are the events that say a file was kept.
var capturedKinds = map[string]string{"channel.recording": "recording", "channel.picture": "picture", "signal.recording": "iq",
	"satellite.pictures": "pass", "satellite.recording": "pass"}

func capturedOf(ev events.Event) Captured {
	var d struct {
		URL     string    `json:"url"`
		File    string    `json:"file"`
		Pass    uint64    `json:"pass"`
		Started time.Time `json:"started"`
		Seconds float64   `json:"seconds"`
		Bytes   int64     `json:"bytes"`
		Name    string    `json:"name"`
		Mod     string    `json:"modulation"`
	}
	_ = json.Unmarshal([]byte(ev.Data), &d)
	c := Captured{Kind: capturedKinds[ev.Kind], Time: ev.Time, URL: d.URL, File: d.File, Pass: d.Pass, Summary: ev.Summary,
		FreqHz: ev.FreqHz, Seconds: d.Seconds, Bytes: d.Bytes, Name: d.Name, Mod: d.Mod, EntityID: ev.EntityID}
	if !d.Started.IsZero() {
		c.Time = d.Started
	}
	return c
}

// add puts a file on what was done. One recording can be on two Logbook entries, a
// signal's and its band's: it is listed once.
func (a *Activity) add(c Captured) {
	if c.URL != "" && slices.ContainsFunc(a.Files, func(x Captured) bool { return x.URL == c.URL }) {
		return
	}
	a.Files = append(a.Files, c)
}

// activity lists what the tasks did, the latest first, with what they captured:
// ?booking= or ?watch= for one task, ?limit= for how many (30).
func (s *Server) activity(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := qInt(r, "limit", 30)
	if limit < 1 || limit > activityMax {
		limit = activityMax
	}
	id := func(k string) uint { v, _ := strconv.ParseUint(q.Get(k), 10, 0); return uint(v) }
	bookingID, watchID := id("booking"), id("watch")
	out := []Activity{}
	if watchID == 0 {
		runs, err := s.ranBookings(bookingID, limit+1)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		out = append(out, runs...)
	}
	if bookingID == 0 {
		recorded, err := s.recordedByWatches(watchID)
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
func (s *Server) ranBookings(id uint, limit int) ([]Activity, error) {
	tx := s.DB.Where("state <> ? AND start <= now()", booking.Skipped)
	if id != 0 {
		tx = tx.Where("booking_id = ?", id)
	}
	var runs []booking.Run
	if err := tx.Order("start DESC, id DESC").Limit(limit).Find(&runs).Error; err != nil || len(runs) == 0 {
		return nil, err
	}
	if err := s.countHeard(runs); err != nil {
		return nil, err
	}
	var bs []booking.Booking
	if err := s.DB.Find(&bs).Error; err != nil {
		return nil, err
	}
	names := map[uint]booking.Booking{}
	for _, b := range bs {
		names[b.ID] = b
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
		out[at[x.Run]].add(capturedOf(x.Event))
	}
	return out, nil
}

// recordedByWatches are the recordings the Observatory made for the watches that look
// all the time, for one of them or all (0), those close together as one.
func (s *Server) recordedByWatches(id uint) ([]Activity, error) {
	var ws []events.Watch
	if err := s.DB.Where("booking_id = 0").Find(&ws).Error; err != nil || len(ws) == 0 {
		return nil, err
	}
	names := map[string]events.Watch{}
	for _, w := range ws {
		if id == 0 || w.ID == id {
			names[strconv.FormatUint(uint64(w.ID), 10)] = w
		}
	}
	tx := s.DB.Where("source = 'observatory' AND kind = 'signal.recording' AND data->>'recorded_for' IS NOT NULL")
	if id != 0 {
		tx = tx.Where("data->>'recorded_for' = ?", strconv.FormatUint(uint64(id), 10))
	}
	var evs []events.Event
	if err := tx.Order("time DESC").Limit(recordedMax).Find(&evs).Error; err != nil {
		return nil, err
	}
	slices.SortStableFunc(evs, func(a, b events.Event) int { return cmp.Compare(a.Time.UnixNano(), b.Time.UnixNano()) })
	var out []Activity
	last := map[uint]int{} // watch → its latest place in out
	for _, ev := range evs {
		var d struct {
			For json.Number `json:"recorded_for"`
		}
		_ = json.Unmarshal([]byte(ev.Data), &d)
		w, ok := names[d.For.String()]
		if !ok {
			continue // it was deleted
		}
		i, ok := last[w.ID]
		if !ok || ev.Time.Sub(out[i].End) > recordedGap {
			i = len(out)
			last[w.ID] = i
			out = append(out, Activity{Watch: w.ID, Name: w.Name, Tool: "observatory", Start: ev.Time, Files: []Captured{}})
		}
		out[i].End = ev.Time
		out[i].add(capturedOf(ev))
	}
	return out, nil
}
