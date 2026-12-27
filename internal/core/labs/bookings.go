// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/internal/core/antenna"
	"diphy/internal/core/booking"
	"diphy/internal/core/broker"
	"diphy/internal/core/config"
	"diphy/internal/core/events"
	"diphy/internal/core/text"
)

// Bookings: a radio lent to a tool at a time, with that tool's settings for it. Labs
// keeps them, lends the radio a minute before each one and notes how each went. The
// tool works with a lent radio as with its own, so any tool that uses radios can have
// one; the Receiver also gets what to tune, record and decode, and says itself how it
// goes. What comes of a booking is on the record (the Logbook), as anything heard.

const (
	bookingEvery = 2 * time.Second
	// bookingGrace: after a booking's end, how long the Receiver has to say how it went.
	bookingGrace = 90 * time.Second
	// bookingKept: how long a booking that is over stays listed, with how it went.
	bookingKept = 14 * 24 * time.Hour
	// runsKept: how long the runs of a repeating one are kept.
	runsKept = 90 * 24 * time.Hour
	// timelineDays: the longest stretch a timeline shows, with every slot in it.
	timelineDays = 32
	slotsMax     = timelineDays * 24 * 60 / booking.MinEvery
	// passDecode: a satellite's pictures come when the pass is over and decoded.
	passDecode = time.Hour
)

// MigrateBookings makes the bookings' tables.
func MigrateBookings(db *gorm.DB) error {
	if err := db.AutoMigrate(&booking.Booking{}, &booking.Run{}); err != nil {
		return fmt.Errorf("migrate bookings: %w", err)
	}
	// What was still on the air during a run: tools mention it, and no event is kept of that.
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS booking_heard (
		run_id    bigint NOT NULL REFERENCES booking_runs(id) ON DELETE CASCADE,
		entity_id bigint NOT NULL REFERENCES entities(id) ON DELETE CASCADE,
		PRIMARY KEY (run_id, entity_id))`).Error; err != nil {
		return fmt.Errorf("migrate bookings: %w", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_booking_heard_entity ON booking_heard (entity_id)").Error; err != nil {
		return fmt.Errorf("migrate bookings: %w", err)
	}
	return nil
}

// NoteHeard notes what the tools mention as still on the air (events.Heard) on their runs
// at that time. Something known for a while has no event of its own in a short run.
func (s *Server) NoteHeard(still []events.Event) {
	type mention struct {
		Source string    `json:"source"`
		Time   time.Time `json:"time"`
		Entity uint      `json:"entity"`
	}
	ms := make([]mention, len(still))
	for i, ev := range still {
		ms[i] = mention{ev.Source, ev.Time, *ev.EntityID}
	}
	if err := s.DB.Exec(`INSERT INTO booking_heard (run_id, entity_id)
		SELECT DISTINCT r.id, e.id FROM json_to_recordset(CAST(? AS json)) AS m(source text, time timestamptz, entity bigint)
		JOIN bookings b ON b.tool = m.source JOIN booking_runs r ON r.booking_id = b.id AND m.time >= r.start AND m.time <= r."end"
		JOIN entities e ON e.id = m.entity
		WHERE b.tool <> ? ON CONFLICT DO NOTHING`, events.JSON(ms), booking.Receiver).Error; err != nil {
		slog.Error("bookings: note what is still heard", "err", err)
	}
}

// RunBookings lends the booked radios when their time comes, until ctx is done.
func (s *Server) RunBookings(ctx context.Context) {
	tk := time.NewTicker(bookingEvery)
	defer tk.Stop()
	failing := false
	for {
		err := s.bookingPass(time.Now())
		if err != nil && !failing && ctx.Err() == nil {
			slog.Error("bookings", "err", err) // the loans stand as they are until it works again
		}
		failing = err != nil
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// bookingPass lends the radios of the bookings on at now (or within a minute), notes
// how the tools do with them, and closes the runs whose time has passed.
func (s *Server) bookingPass(now time.Time) error {
	s.bookMu.Lock()
	defer s.bookMu.Unlock()
	var bs []booking.Booking
	if err := s.DB.Order("id").Find(&bs).Error; err != nil {
		return err
	}
	if len(bs) == 0 { // their runs went with them
		s.Broker.Lend(nil)
		return nil
	}
	devs := map[string]broker.Device{}
	for _, d := range s.Broker.Devices() {
		devs[d.Name] = d
	}
	turns, runs := map[string][]booking.Turn{}, map[string][]booking.Run{} // by radio
	for _, b := range bs {
		slot, ok := b.Next(now)
		if !ok {
			if last, _, _ := b.Last(); now.Sub(last.End) > bookingKept {
				if err := s.dropBooking(b.ID); err != nil {
					return err
				}
			}
			continue
		}
		if b.Paused || now.Before(slot.Start.Add(-booking.Lead)) {
			continue
		}
		var run booking.Run
		if err := s.DB.Where("booking_id = ? AND start = ?", b.ID, slot.Start).Limit(1).Find(&run).Error; err != nil {
			return err
		}
		if run.ID == 0 {
			run = booking.Run{BookingID: b.ID, Start: slot.Start, End: slot.End, Radio: b.Radio, State: booking.Waiting}
			if err := s.DB.Create(&run).Error; err != nil {
				return err
			}
		}
		if slices.Contains(booking.Ended, run.State) { // one that ended early gives the radio back early
			continue
		}
		turns[b.Radio] = append(turns[b.Radio], booking.Turn{Booking: b, Slot: slot})
		runs[b.Radio] = append(runs[b.Radio], run)
	}
	loans := map[string]broker.Loan{}
	for radio, ts := range turns {
		has := booking.Holder(ts, now)
		b := ts[has].Booking
		loans[radio] = broker.Loan{Tool: b.Tool, Until: ts[has].Slot.End, Job: booking.JobOf(b, runs[radio][has]), Settings: loanSettings(b, devs)}
		for i, t := range ts {
			run := runs[radio][i]
			if both, met := booking.Both(t.Slot, ts[has].Slot); i != has && met {
				if err := s.noteGave(run, b, both, now); err != nil {
					return err
				}
				continue
			}
			if err := s.noteBack(&run, now); err != nil {
				return err
			}
			if t.Booking.Tool != booking.Receiver {
				if err := s.noteTool(run, t.Booking.Tool, devs[radio]); err != nil {
					return err
				}
			}
		}
	}
	s.Broker.Lend(loans)
	if err := s.closeRuns(now); err != nil {
		return err
	}
	return s.handOver(now)
}

// loanSettings are the settings a lent radio works with: the booking's, and where the
// antenna is, which another radio of that tool may know.
func loanSettings(b booking.Booking, devs map[string]broker.Device) map[string]string {
	out := map[string]string{}
	maps.Copy(out, b.Settings)
	place := func(d broker.Device) string { return settingsOf(d, b.Tool)["location"] }
	if out["location"] == "" && place(devs[b.Radio]) == "" {
		for _, d := range devs {
			if l := place(d); l != "" {
				out["location"] = l
				break
			}
		}
	}
	return out
}

const givesWay = "gives way to "

// noteGave notes on a run that to, which goes first, has its radio while both are on.
func (s *Server) noteGave(run booking.Run, to booking.Booking, both booking.Slot, now time.Time) error {
	if both.Start.Before(now) {
		both.Start = now.UTC().Truncate(time.Second)
	}
	gave, n := slices.Clone(run.Gave), len(run.Gave)-1
	switch {
	case n < 0 || !gave[n].End.After(now):
		gave = append(gave, booking.Gave{Booking: to.ID, Name: to.Name, Slot: both})
	case gave[n].Booking == to.ID:
		gave[n].End = both.End
	default: // the one that had it gave way itself
		gave[n].End = both.Start
		gave = append(gave, booking.Gave{Booking: to.ID, Name: to.Name, Slot: both})
	}
	note := givesWay + "“" + to.Name + "”"
	same := func(a, b booking.Gave) bool { return a.Booking == b.Booking && a.End.Equal(b.End) }
	if run.State == booking.Waiting && run.Note == note && slices.EqualFunc(gave, run.Gave, same) {
		return nil
	}
	return s.DB.Model(&booking.Run{}).Where("id = ? AND state NOT IN ?", run.ID, booking.Ended).Select("gave", "state", "note").
		Updates(booking.Run{Gave: gave, State: booking.Waiting, Note: note}).Error
}

// noteBack notes on a run that gave way that the radio is its own again.
func (s *Server) noteBack(run *booking.Run, now time.Time) error {
	n := len(run.Gave) - 1
	if n < 0 {
		return nil
	}
	early, waits := run.Gave[n].End.After(now), run.State == booking.Waiting && strings.HasPrefix(run.Note, givesWay)
	if !early && !waits {
		return nil
	}
	if early { // the other ended before its time
		run.Gave = slices.Clone(run.Gave)
		run.Gave[n].End = now.UTC().Truncate(time.Second)
	}
	if waits {
		run.Note = ""
	}
	return s.DB.Model(&booking.Run{}).Where("id = ? AND state NOT IN ?", run.ID, booking.Ended).Select("gave", "note").Updates(booking.Run{Gave: run.Gave, Note: run.Note}).Error
}

// closeGiven ends the runs whose time passed while another had their radio: that is no
// failure. One that had the radio before is done.
func (s *Server) closeGiven(now time.Time) error {
	var rs []booking.Run
	if err := s.DB.Where(`state = ? AND "end" <= ? AND `+hasGiven, booking.Waiting, now).Find(&rs).Error; err != nil {
		return err
	}
	for _, r := range rs {
		last := r.Gave[len(r.Gave)-1]
		if last.End.Before(r.End) {
			continue
		}
		state := booking.Yielded
		if r.Began != nil {
			state = booking.Done
		}
		if err := s.DB.Model(&booking.Run{}).Where("id = ?", r.ID).Updates(map[string]any{"state": state, "note": "gave way to “" + last.Name + "”"}).Error; err != nil {
			return err
		}
	}
	return nil
}

// hasGiven is true, in SQL, for the runs that gave way.
const hasGiven = "coalesce(gave, '') NOT IN ('', 'null', '[]')"

// noteTool notes on a run how its tool does with the radio, as the tool reports it.
// (The Receiver reports on its runs itself.)
func (s *Server) noteTool(run booking.Run, tool string, d broker.Device) error {
	state, note := booking.Waiting, ""
	switch {
	case !d.Online:
		note = "the radio is offline"
	case d.Loan == nil || d.Loan.Job.Run != run.ID: // lent in a moment, or still with the one before
	case d.Lease != nil && d.Lease.Holder != tool:
		note = "the tool that has the radio lets go of it"
	case d.Status == nil:
		note = "the tool has not taken the radio yet"
	case d.Status.State == "recording":
		state = booking.Recording
	case d.Status.Working():
		state = booking.Listening
	default:
		note = text.Truncate(d.Status.Error, 255)
	}
	if state == run.State && note == run.Note {
		return nil
	}
	set := map[string]any{"state": state, "note": note}
	if state != booking.Waiting && run.Began == nil {
		set["began"] = time.Now()
	}
	return s.DB.Model(&booking.Run{}).Where("id = ? AND state NOT IN ?", run.ID, booking.Ended).Updates(set).Error
}

// closeRuns ends the runs whose time has passed, and forgets the old ones.
func (s *Server) closeRuns(now time.Time) error {
	working := []string{booking.Listening, booking.Recording}
	// A tool works until the radio goes back; the Receiver has a moment to finish its files.
	if err := s.DB.Exec(`UPDATE booking_runs r SET state = ?, note = '', updated_at = now() FROM bookings b
		WHERE b.id = r.booking_id AND b.tool <> ? AND r."end" <= ? AND r.state IN ?`, booking.Done, booking.Receiver, now, working).Error; err != nil {
		return err
	}
	if err := s.closeGiven(now); err != nil {
		return err
	}
	late := s.DB.Model(&booking.Run{}).Where(`"end" < ?`, now.Add(-bookingGrace))
	if err := late.Session(&gorm.Session{}).Where("state = ?", booking.Waiting).
		Updates(map[string]any{"state": gorm.Expr("CASE WHEN began IS NULL THEN ? WHEN "+hasGiven+" THEN ? ELSE ? END", booking.Missed, booking.Done, booking.Failed),
			"note": gorm.Expr("CASE WHEN note = '' THEN 'the radio did not come in time' ELSE note END")}).Error; err != nil {
		return err
	}
	if err := late.Session(&gorm.Session{}).Where("state IN ?", working).
		Updates(map[string]any{"state": booking.Failed, "note": "the Receiver stopped before it ended"}).Error; err != nil {
		return err
	}
	if now.Sub(s.runsSwept) < time.Hour {
		return nil
	}
	s.runsSwept = now
	return s.DB.Where(`"end" < ?`, now.Add(-runsKept)).Delete(&booking.Run{}).Error
}

// handOver gives the radios of bookings that are over to the tool they go to next,
// when that is not the one they came from.
func (s *Server) handOver(now time.Time) error {
	var done []struct {
		ID    uint
		Radio string
		Next  string
	}
	if err := s.DB.Raw(`SELECT r.id, r.radio, b."then" AS next FROM booking_runs r JOIN bookings b ON b.id = r.booking_id
		WHERE b."then" <> '' AND NOT r.handed AND r.state <> ? AND (r."end" <= ? OR r.state IN ?) ORDER BY r."end"`, booking.Skipped, now, booking.Ended).Scan(&done).Error; err != nil {
		return err
	}
	for _, x := range done {
		tool := x.Next
		if tool == booking.Free {
			tool = ""
		}
		if _, err := s.Broker.Assign(x.Radio, tool); err != nil {
			slog.Warn("bookings: hand over", "radio", x.Radio, "to", tool, "err", err)
		} else {
			slog.Info("radio handed over after its booking", "radio", x.Radio, "to", tool)
		}
		if err := s.DB.Model(&booking.Run{}).Where("id = ?", x.ID).Update("handed", true).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) dropBooking(id uint) error {
	return s.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("booking_id = ?", id).Delete(&booking.Run{}).Error; err != nil {
			return err
		}
		if err := tx.Where("booking_id = ?", id).Delete(&events.Watch{}).Error; err != nil {
			return err
		}
		return tx.Delete(&booking.Booking{}, id).Error
	})
}

// bookable lists the radios a booking could have: those on radio hosts.
func (s *Server) bookable() []booking.Radio {
	names := map[string]string{}
	for _, t := range s.Tools() {
		names[t.ID] = t.Name
	}
	var out []booking.Radio
	for _, d := range s.Broker.Devices() {
		if d.HostID != nil {
			out = append(out, booking.Radio{Name: d.Name, Label: d.Label, Kind: d.Driver, Online: d.Online,
				Antenna: d.Antenna, AntennaRanges: d.AntennaRanges, Tool: d.AssignedTo, ToolName: names[d.AssignedTo]})
		}
	}
	return out
}

// BookingView is a booking as it is listed: with its time now or next, and how it
// is going or how it last went.
type BookingView struct {
	booking.Booking
	Next  *booking.Slot `json:"next"`            // nil: it is over
	Last  *booking.Run  `json:"last"`            // the run going on, else the latest one
	Watch uint          `json:"watch,omitempty"` // the watch that alerts on what it hears
	// Record: the Observatory records the whole of its bands, at once, while it is on.
	Record bool `json:"record,omitempty"`
}

// BookedSlot is one time a booking is on, for a timeline; with how it went or is
// going when it has begun.
type BookedSlot struct {
	Booking uint `json:"booking"`
	booking.Slot
	Radio string         `json:"radio"`
	Run   *booking.Run   `json:"run,omitempty"`
	Gives []booking.Gave `json:"gives,omitempty"` // when others that go first have the radio
}

// bookings lists the bookings; with ?from and ?to (RFC 3339), also every time they are
// on between the two.
func (s *Server) bookings(w http.ResponseWriter, r *http.Request) {
	var bs []booking.Booking
	if err := s.DB.Order("id").Find(&bs).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	var last []booking.Run
	if err := s.DB.Raw("SELECT DISTINCT ON (booking_id) * FROM booking_runs WHERE state <> ? ORDER BY booking_id, start DESC", booking.Skipped).Scan(&last).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	var ws []events.Watch
	if err := s.DB.Where("booking_id <> 0").Find(&ws).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	if err := s.countHeard(last); err != nil {
		writeErr(w, 500, err)
		return
	}
	now := time.Now()
	out := make([]BookingView, len(bs))
	for i, b := range bs {
		out[i] = BookingView{Booking: b}
		if slot, ok := b.Next(now); ok {
			out[i].Next = &slot
		}
		for k := range last {
			if last[k].BookingID == b.ID {
				out[i].Last = &last[k]
			}
		}
		for _, x := range ws {
			if x.Booking != b.ID {
				continue
			}
			if out[i].Record = x.Record; x.Alerts() {
				out[i].Watch = x.ID
			}
		}
	}
	answer := map[string]any{"bookings": out}
	if q := r.URL.Query(); q.Get("from") != "" {
		from, err1 := time.Parse(time.RFC3339, q.Get("from"))
		to, err2 := time.Parse(time.RFC3339, q.Get("to"))
		if err1 != nil || err2 != nil || !from.Before(to) || to.Sub(from) > timelineDays*24*time.Hour {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("from and to: two times at most %d days apart", timelineDays))
			return
		}
		slots, err := s.slots(bs, from, to, now)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		answer["slots"] = slots
	}
	writeJSON(w, 200, answer)
}

// slots are the times the bookings are on between from and to: those that have begun as
// they were, the others as they are planned.
func (s *Server) slots(bs []booking.Booking, from, to, now time.Time) ([]BookedSlot, error) {
	var runs []booking.Run
	// From a day before: one stopped by hand ended before its time, and is not planned again.
	if err := s.DB.Where("start > ? AND start < ?", from.Add(-booking.MaxMinutes*time.Minute), to).Order("start, id").Find(&runs).Error; err != nil {
		return nil, err
	}
	type key struct {
		id uint
		at int64
	}
	begun, out := map[key]bool{}, []BookedSlot{}
	for _, x := range runs {
		begun[key{x.BookingID, x.Start.Unix()}] = true
	}
	runs = slices.DeleteFunc(runs, func(x booking.Run) bool { return !x.End.After(from) })
	if err := s.countHeard(runs); err != nil {
		return nil, err
	}
	for i, x := range runs {
		out = append(out, BookedSlot{Booking: x.BookingID, Slot: booking.Slot{Start: x.Start, End: x.End}, Radio: x.Radio, Run: &runs[i]})
	}
	if from.Before(now) {
		from = now
	}
	for _, b := range bs {
		if b.Paused {
			continue
		}
		for _, x := range b.Slots(from, to, slotsMax) {
			if !begun[key{b.ID, x.Start.Unix()}] {
				out = append(out, BookedSlot{Booking: b.ID, Slot: x, Radio: b.Radio})
			}
		}
	}
	giveWays(out, bs, now)
	return out, nil
}

// giveWays fills in when each slot gives way to others: as it was for what is over, as it
// will be for what is to come.
func giveWays(slots []BookedSlot, bs []booking.Booking, now time.Time) {
	byID := map[uint]booking.Booking{}
	for _, b := range bs {
		byID[b.ID] = b
	}
	lanes := map[string][]*BookedSlot{}
	for i := range slots {
		x := &slots[i]
		ended := x.Run != nil && slices.Contains(booking.Ended, x.Run.State)
		if x.Run != nil {
			for _, g := range x.Run.Gave {
				if ended || !g.End.After(now) {
					x.Gives = append(x.Gives, g)
				}
			}
		}
		if !ended {
			lanes[x.Radio] = append(lanes[x.Radio], x)
		}
	}
	for _, lane := range lanes {
		slices.SortStableFunc(lane, func(a, b *BookedSlot) int { return a.Start.Compare(b.Start) })
		var on []*BookedSlot
		for _, x := range lane {
			on = slices.DeleteFunc(on, func(y *BookedSlot) bool { return !y.End.After(x.Start) })
			for _, y := range on {
				both, met := booking.Both(x.Slot, y.Slot)
				if !met || !both.End.After(now) || x.Booking == y.Booking {
					continue
				}
				first, gives := byID[y.Booking], x
				if byID[x.Booking].Before(first) {
					first, gives = byID[x.Booking], y
				}
				gives.Gives = append(gives.Gives, booking.Gave{Booking: first.ID, Name: first.Name, Slot: both})
			}
			on = append(on, x)
		}
	}
}

// heard keeps the counts of runs that are over, by run: the pages ask for them every few
// seconds, and each count reads all the station heard in that time.
type heard struct {
	mu   sync.Mutex
	runs map[uint]heardCount
}

type heardCount struct {
	ID              uint
	Heard, Pictures int
}

func (h *heard) forget() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runs = nil
}

func (n heardCount) fill(r *booking.Run) { r.Decodes, r.Pictures = n.Heard, n.Pictures }

// countHeard fills in what tools other than the Receiver heard in their runs, from the
// record: entries of the Logbook (as decodes), with an event in that time or still on the
// air then (NoteHeard), and passes that gave pictures. It is what the tool heard in that
// time, on any of its radios.
func (s *Server) countHeard(runs []booking.Run) error {
	s.heard.mu.Lock() // while it counts too, so that an entry removed meanwhile is forgotten after
	defer s.heard.mu.Unlock()
	at := map[uint]int{} // run → its place in runs
	var ids []uint
	var since time.Time
	for i, x := range runs {
		if x.Began == nil {
			continue
		}
		if n, ok := s.heard.runs[x.ID]; ok {
			n.fill(&runs[i])
			continue
		}
		at[x.ID] = i
		ids = append(ids, x.ID)
		if since.IsZero() || x.Start.Before(since) {
			since = x.Start
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var rows []heardCount
	if err := s.DB.Raw(`SELECT r.id, count(DISTINCT x.entity_id) AS heard, count(*) FILTER (WHERE x.kind = 'satellite.pictures') AS pictures
		FROM booking_runs r JOIN bookings b ON b.id = r.booking_id
		JOIN LATERAL (
			SELECT e.entity_id, e.kind FROM events e WHERE e.source = b.tool AND e.time >= ? AND e.time >= r.start
				AND e.time <= r."end" + make_interval(secs => CASE WHEN b.tool = 'satellites' THEN ? ELSE 0 END)
			UNION ALL SELECT h.entity_id, '' FROM booking_heard h WHERE h.run_id = r.id) x ON true
		WHERE r.id IN ? AND b.tool <> ? GROUP BY r.id`, since, passDecode.Seconds(), ids, booking.Receiver).Scan(&rows).Error; err != nil {
		return err
	}
	counts := map[uint]heardCount{}
	for _, n := range rows {
		counts[n.ID] = n
		n.fill(&runs[at[n.ID]])
	}
	// Those that nothing more can come of are counted once.
	if s.heard.runs == nil {
		s.heard.runs = map[uint]heardCount{}
	}
	for id, i := range at {
		if time.Since(runs[i].End) > passDecode+fileLate {
			s.heard.runs[id] = heardCount{ID: id, Heard: counts[id].Heard, Pictures: counts[id].Pictures}
		}
	}
	return nil
}

// bookingReq is a new booking, with the ids of the bookings on at the same time
// that whoever makes it has seen and agreed to.
type bookingReq struct {
	booking.Booking
	Accept []uint `json:"accept"`
	Alert  bool   `json:"alert"`  // a watch tells what is heard while it is on
	Record bool   `json:"record"` // the Observatory records the whole of its bands, at once
}

func (s *Server) readBooking(w http.ResponseWriter, r *http.Request) (bookingReq, error) {
	var req bookingReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		return req, err
	}
	req.ID, req.Paused, req.CreatedBy, req.CreatedAt = 0, false, UserOf(r), time.Now()
	if err := req.Check(time.Now()); err != nil {
		return req, err
	}
	if req.Record && req.Tool != "observatory" {
		return req, errors.New("only the Observatory records a whole band")
	}
	req.Whole = req.Record
	return req, s.forTool(&req.Booking)
}

// forTool checks a booking's tool and its settings for it, and finds out where it
// will listen.
func (s *Server) forTool(b *booking.Booking) error {
	byID := map[string]Tool{}
	for _, t := range s.Tools() {
		if !t.Radioless && t.Status != Planned {
			byID[t.ID] = t
		}
	}
	t, ok := byID[b.Tool]
	if !ok {
		return fmt.Errorf("there is no tool %q that uses a radio", b.Tool)
	}
	if t.Status != Available && len(t.RadioSettings) == 0 && t.ID != booking.Receiver {
		return fmt.Errorf("%s is not running", t.Name)
	}
	if _, ok := byID[b.Then]; !ok && b.Then != "" && b.Then != booking.Free {
		return fmt.Errorf("there is no tool %q for the radio to go to afterwards", b.Then)
	}
	fields := map[string]Field{}
	for _, f := range t.RadioSettings {
		fields[f.Key] = f
	}
	set := map[string]string{}
	for k, v := range b.Settings {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		f, ok := fields[k]
		switch {
		case !ok:
			return fmt.Errorf("%s has no setting %q", t.Name, k)
		case len(v) > 1000:
			return fmt.Errorf("%s is too long", f.Label)
		case f.Type == "choice" && !slices.ContainsFunc(f.Options, func(o Option) bool { return o.Value == v }):
			return fmt.Errorf("%s: %q is not one of the choices", f.Label, v)
		}
		set[k] = v
	}
	b.Settings = set
	if b.Tool == booking.Receiver {
		b.LoHz, b.HiHz = b.FreqHz, b.FreqHz
		return nil
	}
	if err := listensOn(b, t, fields); err != nil {
		return err
	}
	if b.Name == "" {
		b.Name = t.Name
	}
	return nil
}

// listensOn finds the bands a booking's radio listens on: its ranges or frequencies,
// else what the request says (a satellite's downlink), else the tool's own band.
func listensOn(b *booking.Booking, t Tool, fields map[string]Field) error {
	lo, hi := b.LoHz, b.HiHz
	b.LoHz, b.HiHz, b.Bands = 0, 0, nil
	if f, ok := fields["ranges"]; ok {
		if b.Settings["ranges"] == "" {
			return fmt.Errorf("say which band %s listens on, e.g. 88M-108M", t.Name)
		}
		var err error
		if b.Bands, err = antenna.ParseSweep(b.Settings["ranges"]); err != nil {
			return fmt.Errorf("%s: %w", f.Label, err)
		}
	} else if f, ok := fields["frequencies"]; ok {
		at := b.Settings["frequencies"]
		if at == "" {
			at = f.Defaults["*"]
		}
		for _, x := range list(at) {
			hz, err := config.ParseFreq(x)
			if err != nil {
				return fmt.Errorf("%s: %w", f.Label, err)
			}
			b.Bands = append(b.Bands, antenna.Range{Lo: hz, Hi: hz})
		}
	} else if lo >= 10e3 && hi >= lo && hi <= 10e9 {
		b.Bands = []antenna.Range{{Lo: lo, Hi: hi}}
	} else if t.Covers != "" {
		b.Bands, _ = antenna.Parse(t.Covers)
	}
	for i, x := range b.Bands {
		if i == 0 || x.Lo < b.LoHz {
			b.LoHz = x.Lo
		}
		b.HiHz = max(b.HiHz, x.Hi)
	}
	return nil
}

// booked is every booking, with the slots of each that were stopped or skipped as Off,
// so their radios can be booked then. b, when it is one of them, gets its own, and its
// place in the order.
func (s *Server) booked(b *booking.Booking) ([]booking.Booking, error) {
	var bs []booking.Booking
	if err := s.DB.Order("id").Find(&bs).Error; err != nil {
		return nil, err
	}
	var runs []booking.Run
	if err := s.DB.Where("state IN ? AND start > ?", booking.Ended, time.Now().Add(-booking.MaxMinutes*time.Minute)).Find(&runs).Error; err != nil {
		return nil, err
	}
	for i := range bs {
		for _, r := range runs {
			if r.BookingID == bs[i].ID {
				bs[i].Off = append(bs[i].Off, r.Start)
			}
		}
		if bs[i].ID == b.ID {
			b.Off, b.Place = bs[i].Off, bs[i].Place
		}
	}
	return slices.DeleteFunc(bs, func(x booking.Booking) bool { return x.Paused }), nil
}

// setPlace gives a booking its place in the order, before or after those it shares its
// radio with, as it asks for. A new one is last until then.
func setPlace(tx *gorm.DB, b *booking.Booking, isNew bool, overlaps []booking.Overlap) error {
	var bs []booking.Booking
	if err := tx.Select("id", "place").Order("place, id").Find(&bs).Error; err != nil {
		return err
	}
	var order, shared []uint
	was := map[uint]int{}
	for _, x := range bs {
		was[x.ID] = x.Place
		if !isNew || x.ID != b.ID {
			order = append(order, x.ID)
		}
	}
	if isNew {
		order = append(order, b.ID)
	}
	for _, o := range overlaps {
		if o.Shared {
			shared = append(shared, o.ID)
		}
	}
	for i, id := range booking.Reorder(order, b.ID, b.First, shared) {
		if id == b.ID {
			b.Place = i + 1
		}
		if was[id] == i+1 {
			continue
		}
		if err := tx.Model(&booking.Booking{}).Where("id = ?", id).Update("place", i+1).Error; err != nil {
			return err
		}
	}
	b.First = nil
	return nil
}

// sharing answers a booking that is on again: with 204, or with those it shares its radio
// with, and which of the two goes first.
func sharing(w http.ResponseWriter, overlaps []booking.Overlap) {
	if len(overlaps) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, 200, map[string]any{"overlaps": overlaps})
}

// bookingByID is the booking with this id, or the HTTP code that says why not.
func (s *Server) bookingByID(id uint) (b booking.Booking, code int, err error) {
	err = s.DB.First(&b, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return b, http.StatusNotFound, errors.New("that task was deleted")
	}
	return b, 500, err
}

// planBooking says what a booking would do, without making it: the radio it would
// have, the others, and what else is on at that time. ?change is the booking it would
// take the place of.
func (s *Server) planBooking(w http.ResponseWriter, r *http.Request) {
	req, err := s.readBooking(w, r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id, _ := strconv.ParseUint(r.URL.Query().Get("change"), 10, 32)
	req.ID = uint(id)
	others, err := s.booked(&req.Booking)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, booking.Make(req.Booking, s.bookable(), others, time.Now()))
}

// agree plans a booking and says whether it can be made: with a radio, and with
// everything on at the same time agreed to. If not it answers 409, with the plan.
// was is the booking it takes the place of, if any: what that one overlapped was agreed to,
// unless it was on another radio then and is on the same one now.
func (s *Server) agree(w http.ResponseWriter, req bookingReq, was *booking.Booking) (booking.Plan, bool) {
	others, err := s.booked(&req.Booking)
	if err != nil {
		writeErr(w, 500, err)
		return booking.Plan{}, false
	}
	plan := booking.Make(req.Booking, s.bookable(), others, time.Now())
	if plan.Radio == "" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": plan.Problem, "plan": plan})
		return plan, false
	}
	if was != nil {
		for _, o := range others {
			if _, _, met := booking.Meet(*was, o, time.Now()); met && (o.Radio == was.Radio || o.Radio != plan.Radio) {
				req.Accept = append(req.Accept, o.ID)
			}
		}
	}
	for _, o := range plan.Overlaps {
		if !slices.Contains(req.Accept, o.ID) {
			where := "on another radio"
			if o.Shared {
				where = "on the same radio: say which of the two goes first"
			}
			writeJSON(w, http.StatusConflict, map[string]any{"error": fmt.Sprintf("“%s” is on at the same time, %s", o.Name, where), "plan": plan})
			return plan, false
		}
	}
	return plan, true
}

// addBooking makes a booking. When others are on at the same time it is made only
// once each of them is in "accept"; until then the answer is 409 with the plan.
func (s *Server) addBooking(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tasks are made in Labs"))
		return
	}
	req, err := s.readBooking(w, r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.bookMu.Lock() // two people booking at once: the second sees the first's
	defer s.bookMu.Unlock()
	plan, ok := s.agree(w, req, nil)
	if !ok {
		return
	}
	b := req.Booking
	b.Radio = plan.Radio
	if err := s.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&b).Error; err != nil {
			return err
		}
		return setPlace(tx, &b, true, plan.Overlaps)
	}); err != nil {
		writeErr(w, 500, err)
		return
	}
	watch, err := s.watchFor(b, req.Alert, req.Record)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	slog.Info("booked", "booking", b.ID, "tool", b.Tool, "radio", b.Radio, "start", plan.Slot.Start, "minutes", b.Minutes, "repeat", b.Repeat)
	writeJSON(w, 200, BookingView{Booking: b, Next: &plan.Slot, Watch: watch, Record: req.Record})
}

// changeBooking puts a booking in place of another (the whole of it, as addBooking takes
// it). While it is on, only its name, its length, until when it repeats, what comes after, its alerts, whether its bands are recorded and whether it goes first change.
func (s *Server) changeBooking(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tasks are changed in Labs"))
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req, err := s.readBooking(w, r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.bookMu.Lock()
	defer s.bookMu.Unlock()
	old, code, err := s.bookingByID(uint(id))
	if err != nil {
		writeErr(w, code, err)
		return
	}
	now := time.Now()
	slot, _ := old.Next(now)
	var run booking.Run
	if err := s.DB.Where("booking_id = ? AND start = ? AND state NOT IN ?", id, slot.Start, booking.Ended).Limit(1).Find(&run).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	if run.ID != 0 {
		if req.Radio == "" {
			req.Radio = old.Radio
		}
		if !sameWork(old, req.Booking) {
			writeErr(w, http.StatusConflict, errors.New("it is on now: only its length, until when it repeats and what comes after can change. Stop it first to change the rest"))
			return
		}
	}
	req.ID, req.Paused, req.CreatedBy, req.CreatedAt = old.ID, old.Paused, old.CreatedBy, old.CreatedAt
	plan, ok := s.agree(w, req, &old)
	if !ok {
		return
	}
	b := req.Booking
	b.Radio = plan.Radio
	b.Place = old.Place
	if err := s.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&b).Error; err != nil {
			return err
		}
		return setPlace(tx, &b, false, plan.Overlaps)
	}); err != nil {
		writeErr(w, 500, err)
		return
	}
	if run.ID != 0 {
		end := run.Start.Add(time.Duration(b.Minutes) * time.Minute)
		if err := s.DB.Model(&run).Update("end", end).Error; err != nil {
			writeErr(w, 500, err)
			return
		}
	}
	watch, err := s.watchFor(b, req.Alert, req.Record)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, BookingView{Booking: b, Next: &plan.Slot, Watch: watch, Record: req.Record})
}

// sameWork says whether two bookings have the same radio do the same from the same time.
// How long they repeat may differ: that does not touch the one that is on.
func sameWork(a, b booking.Booking) bool {
	return a.Tool == b.Tool && maps.Equal(a.Settings, b.Settings) && a.Start.Equal(b.Start) && a.Radio == b.Radio && a.Repeat == b.Repeat && a.Zone == b.Zone &&
		a.FreqHz == b.FreqHz && a.Mode == b.Mode && a.Decoder == b.Decoder && a.LowHz == b.LowHz && a.HighHz == b.HighHz && a.PickHz == b.PickHz && a.Trigger == b.Trigger
}

// skipBooking leaves out one time of a booking: {"start": its start}. One going on
// stops, and what it made is kept. With "undo", a time left out is on again.
func (s *Server) skipBooking(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tasks are changed in Labs"))
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req struct {
		Start time.Time `json:"start"`
		Undo  bool      `json:"undo"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	shares, code, err := s.skip(uint(id), req.Start, req.Undo)
	if err == nil {
		err = s.bookingPass(time.Now())
	}
	if err != nil {
		writeErr(w, code, err)
		return
	}
	sharing(w, shares)
}

// skip leaves out a time of a booking, or puts it back: then it says what it shares its
// radio with, as that may have been booked for something else since.
func (s *Server) skip(id uint, start time.Time, undo bool) (shares []booking.Overlap, code int, err error) {
	s.bookMu.Lock()
	defer s.bookMu.Unlock()
	b, code, err := s.bookingByID(id)
	if err != nil {
		return nil, code, err
	}
	slot, ok := b.Next(start)
	if !ok || !slot.Start.Equal(start) || !slot.End.After(time.Now()) {
		return nil, http.StatusBadRequest, errors.New("the task is not on at that time")
	}
	at := s.DB.Where("booking_id = ? AND start = ?", id, slot.Start)
	if undo {
		once := b
		once.Start, once.Repeat = slot.Start, booking.Once
		others, err := s.booked(&booking.Booking{})
		if err != nil {
			return nil, 500, err
		}
		return booking.Shared(once, others, time.Now()), 500, at.Where("state = ?", booking.Skipped).Delete(&booking.Run{}).Error
	}
	run := booking.Run{BookingID: id, Start: slot.Start, End: slot.End, Radio: b.Radio, State: booking.Skipped}
	if err := s.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&run).Error; err != nil {
		return nil, 500, err
	}
	// One that has begun is done with; its time ended when it was stopped.
	return nil, 500, s.DB.Model(&booking.Run{}).Where("booking_id = ? AND start = ? AND state NOT IN ?", id, slot.Start, booking.Ended).
		Updates(map[string]any{"state": gorm.Expr("CASE WHEN began IS NULL THEN ? ELSE ? END", booking.Skipped, booking.Done), "note": "stopped by hand",
			"end": gorm.Expr("greatest(start, now())")}).Error
}

// watchFor makes, changes or removes the watch that alerts on what a booking hears, and
// has its bands recorded whole. It looks only while the booking is on (watchPass,
// recordRules), and goes with it. An Observatory booking puts its bands in the Logbook
// first: the Observatory follows the signals of the bands that are there, and their
// recordings go there. It returns the watch when it alerts.
func (s *Server) watchFor(b booking.Booking, alert, record bool) (uint, error) {
	if !alert && !record {
		return 0, s.DB.Where("booking_id = ?", b.ID).Delete(&events.Watch{}).Error
	}
	q := url.Values{"source": {b.Tool}}
	switch b.Tool {
	case "observatory":
		ids, err := s.logBands(b)
		if err != nil {
			return 0, err
		}
		q = url.Values{"entity": {idList(ids)}}
	case "satellites":
		q.Set("kind", "satellite")
	case booking.Receiver:
		q.Set("lo", strconv.FormatFloat(b.FreqHz-5e3, 'f', 0, 64))
		q.Set("hi", strconv.FormatFloat(b.FreqHz+5e3, 'f', 0, 64))
	}
	var w events.Watch
	if err := s.DB.Where("booking_id = ?", b.ID).Limit(1).Find(&w).Error; err != nil {
		return 0, err
	}
	if w.ID == 0 {
		w = events.Watch{Appears: true, QuietMin: quietDefault, RecordPerHour: recordDefault, CreatedBy: b.CreatedBy, CreatedAt: time.Now(), Booking: b.ID}
	}
	if query := watchQuery(q.Encode()); w.Query != query { // it starts afresh
		w.Query, w.CheckedAt = query, time.Unix(0, 0)
	}
	w.Name, w.Paused = b.Name, b.Paused
	w.Record, w.RecordBand = record, record
	if !alert {
		w.Appears, w.Identified, w.Changes, w.Quiet, w.RemindSec = false, false, false, false, 0
	} else if !w.Alerts() {
		w.Appears = true
	}
	if err := s.DB.Save(&w).Error; err != nil || !alert {
		return 0, err
	}
	return w.ID, nil
}

// logBands puts the bands of a booking in the Logbook, unless they are there, and
// returns their entries.
func (s *Server) logBands(b booking.Booking) ([]uint, error) {
	keys := make([]string, len(b.Bands))
	var have []events.Entity
	for i, x := range b.Bands {
		keys[i] = events.BandKey(x.Lo, x.Hi)
	}
	if err := s.DB.Where("key IN ?", keys).Find(&have).Error; err != nil {
		return nil, err
	}
	now := time.Now()
	for i, x := range b.Bands {
		if slices.ContainsFunc(have, func(e events.Entity) bool { return e.Key == keys[i] }) {
			continue
		}
		name := b.Name
		if len(b.Bands) > 1 {
			name = fmtHz(x.Lo) + " – " + fmtHz(x.Hi)
		}
		s.Events.Emit(events.BandLogged(name, x.Lo, x.Hi, now))
	}
	s.Events.Flush()
	var ids []uint
	if err := s.DB.Model(&events.Entity{}).Where("key IN ?", keys).Order("id").Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, errors.New("the bands did not reach the Logbook")
	}
	return ids, nil
}

// deleteBooking removes a booking. One going on stops: its radio goes back, and
// what was recorded so far is kept.
func (s *Server) deleteBooking(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tasks are deleted in Labs"))
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.removeBooking(uint(id)); err != nil {
		writeErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) removeBooking(id uint) error {
	s.bookMu.Lock()
	err := s.dropBooking(id)
	s.bookMu.Unlock()
	if err != nil {
		return err
	}
	return s.bookingPass(time.Now())
}

// pauseBooking pauses or resumes a booking: {"paused": true}.
func (s *Server) pauseBooking(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tasks are changed in Labs"))
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req struct {
		Paused *bool `json:"paused"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Paused == nil {
		writeErr(w, http.StatusBadRequest, errors.New("say whether it is paused"))
		return
	}
	if code, err := s.pause(uint(id), *req.Paused); err != nil {
		writeErr(w, code, err)
		return
	}
	var shares []booking.Overlap
	if !*req.Paused {
		if b, _, err := s.bookingByID(uint(id)); err == nil {
			if others, err := s.booked(&b); err == nil {
				shares = booking.Shared(b, others, time.Now())
			}
		}
	}
	sharing(w, shares)
}

// pause pauses or resumes a booking and the watch that alerts on it. Paused, it takes no
// radio: one that is on stops, and its radio is free for others. Resumed, it keeps its place
// in the order over those that were booked on its radio meanwhile.
func (s *Server) pause(id uint, paused bool) (code int, err error) {
	if code, err := s.setPaused(id, paused); err != nil {
		return code, err
	}
	return 500, s.bookingPass(time.Now())
}

func (s *Server) setPaused(id uint, paused bool) (code int, err error) {
	s.bookMu.Lock()
	defer s.bookMu.Unlock()
	b, code, err := s.bookingByID(id)
	if err != nil {
		return code, err
	}
	if b.Paused == paused {
		return 200, nil
	}
	return 500, s.DB.Transaction(func(tx *gorm.DB) error {
		if paused { // one that has not begun leaves no trace, so it can still be resumed in time
			going := func() *gorm.DB { return tx.Where("booking_id = ? AND state NOT IN ?", id, booking.Ended) }
			if err := going().Where("began IS NULL").Delete(&booking.Run{}).Error; err != nil {
				return err
			}
			if err := going().Model(&booking.Run{}).Updates(map[string]any{"state": booking.Done, "note": "stopped by hand",
				"end": gorm.Expr(`least("end", now())`)}).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&b).Update("paused", paused).Error; err != nil {
			return err
		}
		return tx.Model(&events.Watch{}).Where("booking_id = ?", id).Update("paused", paused).Error
	})
}

// reportRun takes the Receiver's word on how a run is going. Its counts are added.
func (s *Server) reportRun(w http.ResponseWriter, r *http.Request) {
	if UserOf(r) != "" {
		writeErr(w, http.StatusForbidden, errors.New("the Receiver says how a task goes"))
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var rep booking.Report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&rep); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	switch rep.State {
	case booking.Waiting, booking.Listening, booking.Recording, booking.Done, booking.Failed, booking.Missed:
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("unknown state %q", rep.State))
		return
	}
	// One that has ended stays as it did, stopped by hand say; its last files still count.
	keep := func(col, v string) any {
		return gorm.Expr("CASE WHEN state IN ? THEN "+col+" ELSE ? END", booking.Ended, v)
	}
	set := map[string]any{"state": keep("state", rep.State), "note": keep("note", text.Truncate(rep.Note, 255)), "recordings": gorm.Expr("recordings + ?", max(0, rep.Recordings)),
		"pictures": gorm.Expr("pictures + ?", max(0, rep.Pictures)), "decodes": gorm.Expr("decodes + ?", max(0, rep.Decodes))}
	if rep.State == booking.Failed { // it gave way for a while, and made something before: too little time was left after
		set["state"] = gorm.Expr("CASE WHEN state IN ? THEN state WHEN recordings + pictures + decodes > 0 AND "+hasGiven+" THEN ? ELSE ? END", booking.Ended, booking.Done, rep.State)
	}
	if rep.State == booking.Listening || rep.State == booking.Recording {
		set["began"] = gorm.Expr("COALESCE(began, now())")
	}
	if rep.File != "" && len(rep.File) <= 255 {
		set["file"] = rep.File
	}
	res := s.DB.Model(&booking.Run{}).Where("id = ?", id).Updates(set)
	switch {
	case res.Error != nil:
		writeErr(w, 500, res.Error)
	case res.RowsAffected == 0:
		writeErr(w, http.StatusNotFound, errors.New("that task was deleted"))
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// antennas lists the antennas a radio can be tagged with.
func antennas(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"antennas": antenna.Types})
}
