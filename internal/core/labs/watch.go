// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/internal/core/booking"
	"diphy/internal/core/events"
)

// The Planner: sets of Logbook filters that raise an alert when an entry they
// let through comes on the air, changes what it is, or goes quiet. Labs looks at
// the record every watchEvery; alerts are events of source "watch" (watch.appeared,
// watch.identified, watch.changed, watch.still, watch.quiet) on the entry's timeline, so the Logbook and the home
// page show them too. They do not count as the entry being heard.
const (
	watchSource = "watch"
	watchEvery  = 15 * time.Second
	// watchLag: events reach the record a little after they happen (tools send them
	// in batches), so each look goes back this far before the last one.
	watchLag = time.Minute
	// watchMax: the most entries one look takes in, the latest heard first.
	watchMax = 2000
	// The quiet time a watch may have, in minutes: from 2 minutes to a week.
	quietMin, quietMax, quietDefault = 2, 7 * 24 * 60, 15
	// The IQ recordings a watch may ask for in an hour.
	recordMin, recordMax, recordDefault = 1, 60, 6
	// recordEntries: the most Observatory entries one watch records.
	recordEntries = 5000
	// How often a watch may remind of what stays on the air, in seconds: from 30 s to a day.
	remindMin, remindMax = 30, 24 * 60 * 60
)

// watchSnap is what a watch compares to tell that an entry changed.
type watchSnap struct {
	Name    string  `json:"name,omitempty"`
	Label   string  `json:"label,omitempty"` // what someone identified it as
	Freq    float64 `json:"freq,omitempty"`
	BW      float64 `json:"bw,omitempty"`
	Service string  `json:"service,omitempty"`
	Mod     string  `json:"mod,omitempty"`
	// Ident is what it is identified as: by someone (label), else by the tool that
	// heard it (the "identity" attribute, as the Observatory sends it).
	Ident string `json:"ident,omitempty"`
	// LastSig: for a band, the last band.signal event (a signal coming on the air in
	// it) the watch has taken in.
	LastSig uint64 `json:"last_sig,omitempty"`
}

// bandSignalsMax: the most signals coming on the air in one band that one look alerts on.
const bandSignalsMax = 20

func snapOf(e events.Entity, label string) watchSnap {
	var a map[string]any
	_ = json.Unmarshal([]byte(e.Attrs), &a)
	str := func(k string) string { s, _ := a[k].(string); return strings.TrimSpace(s) }
	s := watchSnap{Name: e.Name, Label: label, Freq: e.FreqHz, Service: str("service"), Mod: str("modulation")}
	if s.Mod == "" {
		s.Mod = str("mode")
	}
	if s.Service == "unknown" {
		s.Service = ""
	}
	s.BW, _ = a["bandwidth_hz"].(float64)
	s.Ident = label
	if s.Ident == "" {
		s.Ident = str("identity")
	}
	return s
}

// changes lists what differs from a to b in words. A frequency moves when it
// shifts by more than 1 kHz or half the signal's width, so a measurement wobbling
// within its own channel is not a change.
func (a watchSnap) changes(b watchSnap) []string {
	var out []string
	text := func(what, x, y string) {
		if x != y {
			switch {
			case x == "":
				out = append(out, what+" "+y)
			case y == "":
				out = append(out, what+" no longer "+x)
			default:
				out = append(out, what+" "+x+" → "+y)
			}
		}
	}
	text("identified as", a.Label, b.Label)
	text("named", a.Name, b.Name)
	if a.Freq > 0 && b.Freq > 0 && math.Abs(a.Freq-b.Freq) > max(1e3, max(a.BW, b.BW)/2) {
		out = append(out, "moved "+fmtHz(a.Freq)+" → "+fmtHz(b.Freq))
	}
	text("application", a.Service, b.Service)
	text("modulation", a.Mod, b.Mod)
	return out
}

// fmtHz writes a frequency the way the pages do: 145.575 MHz, 612 kHz, 1.2 GHz.
func fmtHz(hz float64) string {
	unit, div := "Hz", 1.0
	switch {
	case hz >= 1e9:
		unit, div = "GHz", 1e9
	case hz >= 1e6:
		unit, div = "MHz", 1e6
	case hz >= 1e3:
		unit, div = "kHz", 1e3
	}
	return strconv.FormatFloat(math.Round(hz/div*1e4)/1e4, 'f', -1, 64) + " " + unit
}

// identifiedWhat says what an entry was identified as (unless it is already
// called that), and where.
func identifiedWhat(ident, label string, e events.Entity) string {
	what := "identified as " + ident
	if entityName(e, label) == ident {
		what = "identified"
	}
	if e.FreqHz > 0 {
		what += " on " + fmtHz(e.FreqHz)
	}
	return what
}

// entityName is how alerts name an entry: what someone identified it as, else the tool's name.
func entityName(e events.Entity, label string) string {
	switch {
	case label != "":
		return label
	case e.Name != "":
		return e.Name
	}
	return e.Key
}

// watchQuery is a watch's filters, without what only arranges the Logbook's list.
func watchQuery(q string) string {
	v, _ := url.ParseQuery(strings.TrimPrefix(q, "?"))
	for _, k := range []string{"sort", "dir", "id", "limit", "offset", "counts"} {
		v.Del(k)
	}
	return v.Encode()
}

// watchesBands says whether a watch takes in bands (saved from the Observatory): when
// it names them, asks for their kind (as the band's own Logbook view does), or watches
// a frequency range, which then alerts on the bands in it too. Other watches leave
// them out: a band is heard whenever a signal in it is, not as one more entry.
func watchesBands(q url.Values) bool {
	return q.Get("entity") != "" || slices.Contains(list(q.Get("kind")), "band") || q.Get("lo") != "" || q.Get("hi") != ""
}

// RunWatch looks at the record for every watch until ctx is done.
func (s *Server) RunWatch(ctx context.Context) {
	tk := time.NewTicker(watchEvery)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			s.watchPass()
		}
	}
}

// watchPass takes one look at the record for every watch that is not paused.
func (s *Server) watchPass() {
	// What reached the record since the last pass, however long ago it was heard.
	late := s.Events.TakeArrived()
	var ws []events.Watch
	if err := s.DB.Where("NOT paused").Order("id").Find(&ws).Error; err != nil {
		slog.Error("planner", "err", err)
		return
	}
	booked, err := s.bookingsWatched(ws)
	if err != nil {
		slog.Error("planner", "err", err)
		return
	}
	now := time.Now()
	for i := range ws {
		start := watchGoing
		if ws[i].Booking != 0 {
			slot, ok := watchWindow(booked[ws[i].Booking], now)
			if !ok {
				continue
			}
			if ws[i].CheckedAt.Before(slot.Start) { // it is on again: what is on the air now is news
				s.DB.Exec("DELETE FROM watch_entities WHERE watch_id = ?", ws[i].ID)
				start = watchAnnounce
			}
		}
		if err := s.checkWatch(&ws[i], start, late); err != nil {
			slog.Error("planner", "watch", ws[i].ID, "err", err)
		}
	}
}

// bookingsWatched reads the bookings that have a watch, by id.
func (s *Server) bookingsWatched(ws []events.Watch) (map[uint]booking.Booking, error) {
	var ids []uint
	for _, w := range ws {
		if w.Booking != 0 {
			ids = append(ids, w.Booking)
		}
	}
	out := map[uint]booking.Booking{}
	if len(ids) == 0 {
		return out, nil
	}
	var bs []booking.Booking
	err := s.DB.Where("id IN ?", ids).Find(&bs).Error
	for _, b := range bs {
		out[b.ID] = b
	}
	return out, err
}

// watchWindow is the slot a booking's watch looks in at now, if any: from its start until
// what was heard in it is on the record. Pictures of a satellite come later.
func watchWindow(b booking.Booking, now time.Time) (booking.Slot, bool) {
	if b.ID == 0 {
		return booking.Slot{}, false
	}
	after := 2 * watchLag
	if b.Tool == "satellites" {
		after = passDecode
	}
	slot, ok := b.Next(now.Add(-after))
	return slot, ok && !now.Before(slot.Start)
}

// watchStart says whether a look starts a watch afresh, and how.
type watchStart int

const (
	watchGoing    watchStart = iota // a look like any other
	watchSilent                     // afresh: what is on the air now is taken in without alerts
	watchAnnounce                   // afresh, and what is on the air now is alerted on, once
)

// onAirNowMax: the most entries on the air a watch alerts on one by one when it starts;
// one more alert counts the rest.
const onAirNowMax = 20

// checkWatch takes one look at the record for w. Entries heard since the last look
// that were off the air come on (appeared), those on the air that changed are
// compared (changed), and those unheard for its quiet time go off (quiet). start
// says whether the watch starts afresh (watchStart). late is the earliest time of
// what reached the record since the last look: the look goes back that far too,
// within the quiet time.
func (s *Server) checkWatch(w *events.Watch, start watchStart, late time.Time) error {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	prime := start != watchGoing
	now := time.Now()
	window := time.Duration(w.QuietMin) * time.Minute
	from := w.CheckedAt.Add(-watchLag) // what this look covers
	if l := late.Add(-watchLag); !late.IsZero() && l.Before(from) {
		from = l
	}
	since := from
	if prime || since.Before(now.Add(-window)) {
		since = now.Add(-window)
	}
	q, _ := url.ParseQuery(w.Query)
	r := &http.Request{URL: &url.URL{RawQuery: w.Query}}
	var heard []events.Entity
	tx := filterEntities(s.DB.Model(&events.Entity{}), q, r, "").Where("last_seen > ?", since)
	if !watchesBands(q) {
		tx = tx.Where("kind IS DISTINCT FROM 'band'")
	}
	err := tx.
		Order("last_seen DESC").Limit(watchMax).Find(&heard).Error
	if err != nil {
		return err
	}
	ids := make([]uint, len(heard))
	for i, e := range heard {
		ids[i] = e.ID
	}
	known := map[uint]events.WatchEntity{}
	if len(ids) > 0 {
		var rows []events.WatchEntity
		if err := s.DB.Where("watch_id = ? AND entity_id IN ?", w.ID, ids).Find(&rows).Error; err != nil {
			return err
		}
		for _, x := range rows {
			known[x.EntityID] = x
		}
	}
	notes := s.notesOf(ids)
	var alerts []events.Event
	var told []uint // the entries alerted on: their next reminder counts from now
	alert := func(kind string, e events.Entity, label, what string, data map[string]any) {
		data["watch"], data["watch_name"] = w.ID, w.Name
		id := e.ID
		told = append(told, id)
		sum := "“" + w.Name + "”: " + entityName(e, label) + " " + what
		for utf8.RuneCountInString(sum) > 255 {
			_, n := utf8.DecodeLastRuneInString(sum)
			sum = sum[:len(sum)-n]
		}
		alerts = append(alerts, events.Event{Time: now, EntityID: &id, Kind: kind, Source: watchSource, FreqHz: e.FreqHz,
			Summary: sum, Data: events.JSON(data)})
	}
	var keep []events.WatchEntity
	for i, e := range heard {
		label := notes[e.ID].Label
		if w.Booking != 0 && e.Kind == "satellite" {
			// A booked pass: that the satellite rose is no news, what came of it is.
			var was watchSnap
			_ = json.Unmarshal([]byte(cmp.Or(known[e.ID].Snap, "{}")), &was)
			var evs []events.Event
			if err := s.DB.Where("entity_id = ? AND kind IN ? AND id > ? AND time > ?", e.ID,
				[]string{"satellite.pictures", "satellite.recording", "satellite.nosignal"}, was.LastSig, since).
				Order("id").Limit(bandSignalsMax).Find(&evs).Error; err != nil {
				return err
			}
			snap := snapOf(e, label)
			snap.LastSig = was.LastSig
			for _, ev := range evs {
				snap.LastSig = max(snap.LastSig, ev.ID)
				if !prime {
					alert("watch.appeared", e, label, strings.TrimPrefix(ev.Summary, e.Name+": "), map[string]any{"pass": true})
				}
			}
			keep = append(keep, events.WatchEntity{WatchID: w.ID, EntityID: e.ID, OnAir: true, Snap: events.JSON(snap)})
			continue
		}
		// Starting, a watch tells what it hears on the air now (the latest heard first), so
		// what stays on the air, a broadcast or a beacon, is not left unsaid.
		if start == watchAnnounce && w.Appears {
			switch {
			case i < onAirNowMax && e.Kind == "band":
				what, on := "has a signal on the air now", s.bandOnAir(e.ID, since)
				if on != "" {
					what = "has on the air now: " + on
				} else if w.Booking != 0 {
					break // only just put in the Logbook, for the booking
				}
				alert("watch.appeared", e, label, what, map[string]any{"now": true})
			case i < onAirNowMax:
				what := "is on the air now"
				if e.FreqHz > 0 {
					what += " on " + fmtHz(e.FreqHz)
				}
				alert("watch.appeared", e, label, what, map[string]any{"now": true})
			case i == onAirNowMax:
				sum := fmt.Sprintf("“%s”: and %d more on the air now", w.Name, len(heard)-onAirNowMax)
				alerts = append(alerts, events.Event{Time: now, Kind: "watch.appeared", Source: watchSource, Summary: sum,
					Data: events.JSON(map[string]any{"watch": w.ID, "watch_name": w.Name, "now": true, "more": len(heard) - onAirNowMax})})
			}
		}
		snap := snapOf(e, label)
		st, ok := known[e.ID]
		// What it was stays until it really changes, so a slow drift still adds up to a move.
		var was watchSnap
		if ok {
			_ = json.Unmarshal([]byte(st.Snap), &was)
		}
		// Identified: it has an identity now and had none at the last look (or was not known).
		identified := snap.Ident != "" && was.Ident == ""
		if e.Kind == "band" {
			// A band (saved from the Observatory) is on the air while any signal in it is. It
			// alerts on each signal that comes on the air in it, even while it is busy.
			var sigs []events.Event
			if err := s.DB.Where("entity_id = ? AND kind = 'band.signal' AND id > ? AND time > ?", e.ID, was.LastSig, since).
				Order("id").Limit(bandSignalsMax).Find(&sigs).Error; err != nil {
				return err
			}
			snap.LastSig = was.LastSig
			for _, ev := range sigs {
				snap.LastSig = max(snap.LastSig, ev.ID)
				if w.Appears && !prime {
					var d struct {
						What string `json:"what"`
					}
					_ = json.Unmarshal([]byte(ev.Data), &d)
					if d.What == "" {
						d.What = ev.Summary
					}
					alert("watch.appeared", e, label, d.What, map[string]any{"freq_hz": ev.FreqHz})
				}
			}
			keep = append(keep, events.WatchEntity{WatchID: w.ID, EntityID: e.ID, OnAir: true, Snap: events.JSON(snap)})
			continue
		}
		if !ok || !st.OnAir {
			if w.Appears && !prime {
				what := "is back on the air"
				if !ok && e.FirstSeen.After(from) {
					what = "was heard for the first time"
				}
				if e.FreqHz > 0 {
					what += " on " + fmtHz(e.FreqHz)
				}
				alert("watch.appeared", e, label, what, map[string]any{})
			} else if w.Identified && identified && !prime {
				alert("watch.identified", e, label, identifiedWhat(snap.Ident, label, e), map[string]any{"identity": snap.Ident})
			}
		} else {
			ch := was.changes(snap)
			if len(ch) == 0 && !identified {
				continue
			}
			switch {
			case prime:
			case w.Identified && identified:
				alert("watch.identified", e, label, identifiedWhat(snap.Ident, label, e), map[string]any{"identity": snap.Ident})
			case w.Changes && len(ch) > 0:
				alert("watch.changed", e, label, "changed: "+strings.Join(ch, ", "), map[string]any{"changes": ch})
			}
		}
		keep = append(keep, events.WatchEntity{WatchID: w.ID, EntityID: e.ID, OnAir: true, Snap: events.JSON(snap)})
	}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		if len(keep) > 0 {
			err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "watch_id"}, {Name: "entity_id"}},
				DoUpdates: clause.AssignmentColumns([]string{"on_air", "snap"}),
			}).CreateInBatches(&keep, 500).Error
			if err != nil {
				return err
			}
		}
		// Gone quiet: on the air at the last look, unheard for the quiet time since.
		var gone []events.Entity
		err := tx.Raw(`UPDATE watch_entities we SET on_air = false FROM entities e
			WHERE we.entity_id = e.id AND we.watch_id = ? AND we.on_air AND e.last_seen <= ?
			RETURNING e.id, e.kind, e.key, e.name, e.freq_hz, e.attrs, e.first_seen, e.last_seen`, w.ID, now.Add(-window)).Scan(&gone).Error
		if err != nil {
			return err
		}
		if w.Quiet && !prime && len(gone) > 0 {
			ids := make([]uint, len(gone))
			for i, e := range gone {
				ids[i] = e.ID
			}
			notes := s.notesOf(ids)
			for _, e := range gone {
				alert("watch.quiet", e, notes[e.ID].Label, "went quiet: not heard for "+quietFor(now.Sub(e.LastSeen)),
					map[string]any{"last_seen": e.LastSeen})
			}
		}
		if len(told) > 0 {
			if err := tx.Exec("UPDATE watch_entities SET told_at = ? WHERE watch_id = ? AND entity_id IN ?", now, w.ID, told).Error; err != nil {
				return err
			}
		}
		// Still on the air: heard again since the watch last told of it, and that was its
		// reminder time ago (give or take a second of the look's own timing).
		if w.RemindSec > 0 && !prime {
			var still []events.Entity
			err := tx.Raw(`UPDATE watch_entities we SET told_at = ? FROM entities e
				WHERE we.entity_id = e.id AND we.watch_id = ? AND we.on_air AND we.told_at <= ? AND e.last_seen > we.told_at
				RETURNING e.id, e.kind, e.key, e.name, e.freq_hz, e.attrs, e.first_seen, e.last_seen`,
				now, w.ID, now.Add(time.Second-time.Duration(w.RemindSec)*time.Second)).Scan(&still).Error
			if err != nil {
				return err
			}
			slices.SortFunc(still, func(a, b events.Entity) int { return b.LastSeen.Compare(a.LastSeen) })
			ids := make([]uint, len(still))
			for i, e := range still {
				ids[i] = e.ID
			}
			notes := s.notesOf(ids)
			for i, e := range still {
				switch {
				case i < onAirNowMax && e.Kind == "band":
					what := "still has a signal on the air"
					if on := s.bandOnAir(e.ID, now.Add(-time.Duration(w.RemindSec)*time.Second)); on != "" {
						what = "still has on the air: " + on
					}
					alert("watch.still", e, notes[e.ID].Label, what, map[string]any{})
				case i < onAirNowMax:
					what := "is still on the air"
					if e.FreqHz > 0 {
						what += " on " + fmtHz(e.FreqHz)
					}
					alert("watch.still", e, notes[e.ID].Label, what, map[string]any{})
				case i == onAirNowMax:
					alerts = append(alerts, events.Event{Time: now, Kind: "watch.still", Source: watchSource,
						Summary: fmt.Sprintf("“%s”: and %d more still on the air", w.Name, len(still)-onAirNowMax),
						Data:    events.JSON(map[string]any{"watch": w.ID, "watch_name": w.Name, "more": len(still) - onAirNowMax})})
				}
			}
		}
		w.CheckedAt = now
		return tx.Model(w).Update("checked_at", now).Error
	})
	if err != nil {
		return err
	}
	for _, a := range alerts {
		s.Events.Emit(a)
	}
	return nil
}

// ---------------------------------------------------------------- the entries watched

// watchRef names a watch, for the entries it watches.
type watchRef struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

// watchedBy lists, by entry id, the watches made on entries (a band saved from the
// Observatory, an aircraft from the Logbook). Watches on filters name no entry.
func watchedBy(db *gorm.DB) map[uint][]watchRef {
	var ws []events.Watch
	db.Select("id, name, query").Order("lower(name), id").Find(&ws)
	out := map[uint][]watchRef{}
	for _, w := range ws {
		q, _ := url.ParseQuery(w.Query)
		for _, v := range list(q.Get("entity")) {
			if id, err := strconv.ParseUint(v, 10, 0); err == nil {
				out[uint(id)] = append(out[uint(id)], watchRef{w.ID, w.Name})
			}
		}
	}
	return out
}

// watchedIDs lists the entries a watch names.
func watchedIDs(db *gorm.DB) []uint {
	by := watchedBy(db)
	ids := make([]uint, 0, len(by))
	for id := range by {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// watchesOf gives the watches that name each of these entries.
func watchesOf(db *gorm.DB, ids []uint) map[uint][]watchRef {
	by, out := watchedBy(db), map[uint][]watchRef{}
	for _, id := range ids {
		if w, ok := by[id]; ok {
			out[id] = w
		}
	}
	return out
}

// idList writes ids for an SQL IN list; 0 (no entry) when there are none.
func idList(ids []uint) string {
	if len(ids) == 0 {
		return "0"
	}
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.FormatUint(uint64(id), 10)
	}
	return strings.Join(s, ",")
}

// ---------------------------------------------------------------- the API

// watchView is a watch as the Planner lists it: with how many of its entries
// are on the air now, and its alerts of the last day.
type watchView struct {
	events.Watch
	Hearing   *Hearing   `json:"hearing,omitempty"` // what can hear it; nil when that is not known
	OnAir     int64      `json:"on_air"`
	Alerts24h int64      `json:"alerts_24h"`
	LastAlert *time.Time `json:"last_alert,omitempty"`
}

// watches lists every watch, by name; with ?hearing=1, also with what can hear each.
func (s *Server) watches(w http.ResponseWriter, r *http.Request) {
	var ws []events.Watch
	if err := s.DB.Order("lower(name), id").Find(&ws).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	var air []struct {
		WatchID uint
		N       int64
	}
	s.DB.Raw("SELECT watch_id, count(*) AS n FROM watch_entities WHERE on_air GROUP BY watch_id").Scan(&air)
	var al []struct {
		Watch string
		N     int64
		Last  time.Time
	}
	s.DB.Raw(`SELECT data->>'watch' AS watch, count(*) FILTER (WHERE time >= now() - interval '1 day') AS n, max(time) AS last
		FROM events WHERE source = ? AND time >= now() - interval '30 days' GROUP BY 1`, watchSource).Scan(&al)
	var hear map[uint]*Hearing
	if r.URL.Query().Get("hearing") == "1" {
		var err error
		if hear, err = s.hearings(ws); err != nil {
			writeErr(w, 500, err)
			return
		}
	}
	out := make([]watchView, len(ws))
	for i, x := range ws {
		out[i].Watch, out[i].Hearing = x, hear[x.ID]
		for _, a := range air {
			if a.WatchID == x.ID {
				out[i].OnAir = a.N
			}
		}
		for _, a := range al {
			if a.Watch == strconv.FormatUint(uint64(x.ID), 10) {
				out[i].Alerts24h, out[i].LastAlert = a.N, &a.Last
			}
		}
	}
	writeJSON(w, 200, map[string]any{"watches": out})
}

// watchReq is a new watch, or the changes to one (fields left out stay as they are).
type watchReq struct {
	Name     *string `json:"name"`
	Query    *string `json:"query"`
	Appears  *bool   `json:"appears"`
	Changes  *bool   `json:"changes"`
	Ident    *bool   `json:"identified"`
	Quiet    *bool   `json:"quiet"`
	QuietMin *int    `json:"quiet_min"`
	Paused   *bool   `json:"paused"`
	Record   *bool   `json:"record"`
	PerHour  *int    `json:"record_per_hour"`
	Whole    *bool   `json:"record_band"`
	Remind   *int    `json:"remind_sec"`
}

// apply puts the request on w and says whether what it lets through or when it
// calls an entry quiet changed (then the watch starts afresh).
func (req watchReq) apply(w *events.Watch) (restart bool, err error) {
	if req.Name != nil {
		w.Name = strings.Join(strings.Fields(*req.Name), " ")
	}
	if req.Query != nil {
		q := watchQuery(*req.Query)
		restart = restart || q != w.Query
		w.Query = q
	}
	if req.Appears != nil {
		w.Appears = *req.Appears
	}
	if req.Changes != nil {
		w.Changes = *req.Changes
	}
	if req.Ident != nil {
		w.Identified = *req.Ident
	}
	if req.Quiet != nil {
		w.Quiet = *req.Quiet
	}
	if req.QuietMin != nil {
		restart = restart || *req.QuietMin != w.QuietMin
		w.QuietMin = *req.QuietMin
	}
	if req.Paused != nil {
		restart = restart || (w.Paused && !*req.Paused) // what happened while paused is not news
		w.Paused = *req.Paused
	}
	if req.Record != nil {
		w.Record = *req.Record
	}
	if req.PerHour != nil {
		w.RecordPerHour = *req.PerHour
	}
	if req.Whole != nil {
		w.RecordBand = *req.Whole
	}
	if req.Remind != nil {
		w.RemindSec = *req.Remind
	}
	switch {
	case w.Name == "" || utf8.RuneCountInString(w.Name) > 64:
		return false, errors.New("a task needs a name of at most 64 characters")
	case len(w.Query) > 2000:
		return false, errors.New("these filters are too long for a task")
	case !w.Alerts() && !w.Record:
		return false, errors.New("say what to do: alert when it appears, is identified, changes, stays on the air or goes quiet, or record its IQ")
	case w.RemindSec != 0 && (w.RemindSec < remindMin || w.RemindSec > remindMax):
		return false, fmt.Errorf("a reminder comes every %d seconds to %d hours", remindMin, remindMax/3600)
	case w.QuietMin < quietMin || w.QuietMin > quietMax:
		return false, fmt.Errorf("the quiet time is %d minutes to %d days", quietMin, quietMax/(24*60))
	case w.Record && (w.RecordPerHour < recordMin || w.RecordPerHour > recordMax):
		return false, fmt.Errorf("a task records %d to %d times an hour", recordMin, recordMax)
	}
	return restart, nil
}

// addWatch creates a watch: {"name", "query", "appears", "identified", "changes", "quiet", "quiet_min"}.
// It starts with what is on the air now: when it alerts on what appears, it tells
// what that is, once, and then what happens next.
func (s *Server) addWatch(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tasks are made in Labs"))
		return
	}
	var req watchReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	now := time.Now()
	wt := events.Watch{QuietMin: quietDefault, RecordPerHour: recordDefault, CreatedBy: UserOf(r), CreatedAt: now, CheckedAt: now}
	if _, err := req.apply(&wt); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.DB.Create(&wt).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	if err := s.checkWatch(&wt, watchAnnounce, time.Time{}); err != nil {
		slog.Error("planner: start", "watch", wt.ID, "err", err)
	}
	writeJSON(w, 200, wt)
}

// changeWatch changes a watch (the fields of addWatch, and "paused"). New filters,
// a new quiet time or a resume start it afresh.
func (s *Server) changeWatch(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tasks are changed in Labs"))
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var wt events.Watch
	if err := s.DB.First(&wt, id).Error; err != nil {
		code := 500
		if errors.Is(err, gorm.ErrRecordNotFound) {
			code = http.StatusNotFound
		}
		writeErr(w, code, err)
		return
	}
	var req watchReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	query, paused := wt.Query, wt.Paused
	restart, err := req.apply(&wt)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if wt.Booking != 0 { // it and its booking are one: what it watches follows the booking
		if wt.Query != query {
			writeErr(w, http.StatusConflict, errors.New("this task has set times: what it looks for is changed with them, on the timeline"))
			return
		}
		if wt.Paused != paused {
			if code, err := s.pause(wt.Booking, wt.Paused); err != nil {
				writeErr(w, code, err)
				return
			}
		}
		if err := s.DB.Model(&booking.Booking{}).Where("id = ?", wt.Booking).Update("name", wt.Name).Error; err != nil {
			writeErr(w, 500, err)
			return
		}
		restart = false // it starts afresh each time it is on
	}
	if err := s.DB.Save(&wt).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	if restart && !wt.Paused {
		s.DB.Exec("DELETE FROM watch_entities WHERE watch_id = ?", wt.ID)
		// New filters make a new watch, which tells what it hears now; a resume or a new
		// quiet time does not repeat what was already told.
		start := watchSilent
		if wt.Query != query {
			start = watchAnnounce
		}
		if err := s.checkWatch(&wt, start, time.Time{}); err != nil {
			slog.Error("planner: restart", "watch", wt.ID, "err", err)
		}
	}
	writeJSON(w, 200, wt)
}

// quietFor says how long something has been unheard, without a clock time (the
// alert is read in each viewer's own time zone, next to its own time).
func quietFor(d time.Duration) string {
	if m := int(d.Round(time.Minute) / time.Minute); m < 120 {
		return fmt.Sprintf("%d min", max(m, 1))
	}
	return fmt.Sprintf("%.0f h", d.Hours())
}

// deleteWatch removes a watch, with the booking it goes with if any; its alerts stay on the record.
func (s *Server) deleteWatch(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tasks are deleted in Labs"))
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var wt events.Watch
	if err := s.DB.Where("id = ?", id).Limit(1).Find(&wt).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	if wt.Booking != 0 {
		err = s.removeBooking(wt.Booking)
	} else {
		err = s.DB.Delete(&events.Watch{}, id).Error
	}
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------- recording

// RecordRule is a watch that records IQ, as the Observatory takes it: the
// Observatory signals it lets through and the ranges of the bands it watches. The
// Observatory records each one as it comes on the air, at most PerHour times an
// hour for the whole watch. With Whole, it records each band all at once, not the
// signals in it.
type RecordRule struct {
	Watch   uint         `json:"watch"`
	Name    string       `json:"name"`
	PerHour int          `json:"per_hour"`
	Whole   bool         `json:"whole,omitempty"`
	Signals []uint       `json:"signals"` // Observatory signal ids
	Bands   [][2]float64 `json:"bands"`   // lo, hi in Hz
}

// bookingsOn are the bookings of these watches that have their radio now, by id.
func (s *Server) bookingsOn(ws []events.Watch) (map[uint]bool, error) {
	var ids []uint
	for _, w := range ws {
		if w.Booking != 0 {
			ids = append(ids, w.Booking)
		}
	}
	out := map[uint]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	var on []uint
	err := s.DB.Model(&booking.Run{}).Where(`booking_id IN ? AND began IS NOT NULL AND state NOT IN ? AND "end" > now()`, ids, booking.Ended).
		Pluck("booking_id", &on).Error
	for _, id := range on {
		out[id] = true
	}
	return out, err
}

// recordRules lists the watches that record IQ, for the Observatory. A band counts
// only when the watch takes in bands (watchesBands), as for its alerts. The watch of a
// booking records while the booking has its radio.
func (s *Server) recordRules(w http.ResponseWriter, _ *http.Request) {
	rules := []RecordRule{}
	var ws []events.Watch
	if err := s.DB.Where("record AND NOT paused").Order("id").Find(&ws).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	on, err := s.bookingsOn(ws)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	for _, wt := range ws {
		if wt.Booking != 0 && !on[wt.Booking] {
			continue
		}
		q, _ := url.ParseQuery(wt.Query)
		r := &http.Request{URL: &url.URL{RawQuery: wt.Query}}
		var ents []events.Entity
		tx := filterEntities(s.DB.Model(&events.Entity{}), q, r, "").Where("source = 'observatory'")
		if !watchesBands(q) {
			tx = tx.Where("kind = 'rf.signal'")
		} else {
			tx = tx.Where("kind IN ('rf.signal', 'band')")
		}
		if err := tx.Select("id, kind, key, attrs").Order("last_seen DESC").Limit(recordEntries).Find(&ents).Error; err != nil {
			writeErr(w, 500, err)
			return
		}
		rule := RecordRule{Watch: wt.ID, Name: wt.Name, PerHour: wt.RecordPerHour, Whole: wt.RecordBand, Signals: []uint{}, Bands: [][2]float64{}}
		for _, e := range ents {
			if e.Kind == "band" {
				var a struct {
					Lo float64 `json:"lo_hz"`
					Hi float64 `json:"hi_hz"`
				}
				if json.Unmarshal([]byte(e.Attrs), &a) == nil && a.Hi > a.Lo {
					rule.Bands = append(rule.Bands, [2]float64{a.Lo, a.Hi})
				}
				continue
			}
			if id, err := strconv.ParseUint(strings.TrimPrefix(e.Key, signalEntity), 10, 0); err == nil && strings.HasPrefix(e.Key, signalEntity) {
				rule.Signals = append(rule.Signals, uint(id))
			}
		}
		rules = append(rules, rule)
	}
	writeJSON(w, 200, map[string]any{"rules": rules})
}
