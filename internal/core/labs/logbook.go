// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"diphy/internal/core/auth"
	"diphy/internal/core/events"
)

// What the Logbook filters and sorts on, as SQL over an entity row. The
// application is the service its band plan gives it (aircraft are aeronautical);
// the modulation is its family (am, wfm, nfm, ssb, cw, fsk, ofdm, pulse, other),
// from the Observatory's estimate or the mode the Receiver decoded it in; the bandwidth
// is what the Observatory measured.
const (
	appSQL = `coalesce(nullif(nullif(attrs->>'service', ''), 'unknown'), CASE WHEN kind = 'aircraft' THEN 'aero' END)`
	modSQL = `(SELECT CASE
		WHEN kind = 'aircraft' THEN 'pulse'
		WHEN m IS NULL THEN NULL
		WHEN m ~ '^WFM|WIDE *FM' THEN 'wfm'
		WHEN m ~ '^NFM' THEN 'nfm'
		WHEN m ~ '^AM' THEN 'am'
		WHEN m ~ 'SSB|^USB|^LSB' THEN 'ssb'
		WHEN m ~ '\mCW\M|MORSE' THEN 'cw'
		WHEN m ~ 'OFDM|LTE|DVB|DAB|CDMA|FDMA|WIDEBAND DIGITAL' THEN 'ofdm'
		WHEN m ~ 'PULSE|PPM|OOK|RADAR|DME' THEN 'pulse'
		WHEN m ~ 'FSK|MSK|PSK|SITOR|LORA|APRS|AIS|POCSAG|FLEX|FT8|FT4|WSPR|JT|JS8|Q65|ISM|WMBUS' THEN 'fsk'
		ELSE 'other' END
		FROM (SELECT upper(coalesce(nullif(attrs->>'modulation', ''), nullif(attrs->>'mode', ''))) AS m) mm)`
	bwSQL    = `nullif(CASE WHEN jsonb_typeof(attrs->'bandwidth_hz') = 'number' THEN (attrs->>'bandwidth_hz')::float8 END, 0)`
	heardSQL = `(SELECT count(*) FROM events ev WHERE ev.entity_id = entities.id AND ` + heardOnly + `)`
	// heardOnly leaves out the Planner's alerts and the Observatory's signal.logged,
	// signal.named and band.logged (someone picking or naming a signal, or saving a band):
	// they are on an entry's timeline but not times it was heard.
	heardOnly = `source IS DISTINCT FROM '` + watchSource + `' AND coalesce(kind, '') NOT IN ('signal.logged', 'signal.named', 'band.logged')`
	// What someone identified it as, and their note.
	labelSQL = `(SELECT nullif(r.label, '') FROM entity_reviews r WHERE r.entity_id = entities.id)`
	noteSQL  = `(SELECT nullif(r.note, '') FROM entity_reviews r WHERE r.entity_id = entities.id)`
	nameSQL  = `lower(coalesce(` + labelSQL + `, nullif(name, ''), key))`
)

// sorts: the Logbook's sort keys, each with its default direction.
var sorts = map[string][2]string{
	"last": {"last_seen", "DESC"}, "first": {"first_seen", "DESC"}, "freq": {"freq_hz", "ASC"}, "name": {nameSQL, "ASC"},
	"heard": {heardSQL, "DESC"}, "bw": {bwSQL, "ASC"}, "app": {appSQL, "ASC"}, "mod": {modSQL, "ASC"}, "source": {"source", "ASC"},
}

// list splits a comma-separated parameter, dropping empty items.
func list(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// match filters expr by values: a value includes (any of them), "!value"
// excludes, and "none" stands for having no value.
func match(tx *gorm.DB, expr string, values []string) *gorm.DB {
	var in, out []string
	inNone, outNone := false, false
	for _, v := range values {
		neg := strings.HasPrefix(v, "!")
		if v = strings.TrimPrefix(v, "!"); v == "" {
			continue
		}
		switch {
		case v == "none" && neg:
			outNone = true
		case v == "none":
			inNone = true
		case neg:
			out = append(out, v)
		default:
			in = append(in, v)
		}
	}
	switch {
	case inNone && len(in) > 0:
		tx = tx.Where("("+expr+" IN ? OR "+expr+" IS NULL)", in)
	case inNone:
		tx = tx.Where(expr + " IS NULL")
	case len(in) > 0:
		tx = tx.Where(expr+" IN ?", in)
	}
	if len(out) > 0 {
		tx = tx.Where("("+expr+" IS NULL OR "+expr+" NOT IN ?)", out)
	}
	if outNone {
		tx = tx.Where(expr + " IS NOT NULL")
	}
	return tx
}

// filterEntities applies the Logbook's filters: entity (these entries, by id), kind, source, app (application)
// and mod (modulation), each comma-separated, where "!value" leaves a value out
// and "none" means having none; ident (yes: someone identified it, no: nobody
// has yet) and note (yes: it has a note, no: it has none); q (name,
// key, or what someone identified it as or noted); lo/hi (Hz); bw_lo/bw_hi
// (bandwidth, Hz); min_heard (at least this many events); since (heard since) and
// first_since (first heard since); tag (has any of these tags) and hide (has none
// of these, unless asked for in tag); watched (yes: a watch names it, no: none
// does). skip leaves one filter out, for the counts of its own choices.
func filterEntities(tx *gorm.DB, q url.Values, r *http.Request, skip string) *gorm.DB {
	if ids := list(q.Get("entity")); len(ids) > 0 {
		var in []uint64
		for _, v := range ids {
			if id, err := strconv.ParseUint(v, 10, 64); err == nil {
				in = append(in, id)
			}
		}
		tx = tx.Where("entities.id IN ?", append(in, 0))
	}
	if k := list(q.Get("kind")); len(k) > 0 && skip != "kind" {
		tx = match(tx, "kind", k)
	}
	if skip != "freq" {
		if lo, err := strconv.ParseFloat(q.Get("lo"), 64); err == nil && lo > 0 {
			tx = tx.Where("freq_hz >= ?", lo)
		}
		if hi, err := strconv.ParseFloat(q.Get("hi"), 64); err == nil && hi > 0 {
			tx = tx.Where("freq_hz <= ?", hi)
		}
	}
	if skip != "bw" {
		if lo, err := strconv.ParseFloat(q.Get("bw_lo"), 64); err == nil && lo > 0 {
			tx = tx.Where(bwSQL+" >= ?", lo)
		}
		if hi, err := strconv.ParseFloat(q.Get("bw_hi"), 64); err == nil && hi > 0 {
			tx = tx.Where(bwSQL+" <= ?", hi)
		}
	}
	if src := list(q.Get("source")); len(src) > 0 && skip != "source" {
		tx = match(tx, "source", src)
	}
	for k, expr := range map[string]string{"ident": labelSQL, "note": noteSQL} {
		if skip == k {
			continue
		}
		switch q.Get(k) {
		case "yes":
			tx = tx.Where(expr + " IS NOT NULL")
		case "no":
			tx = tx.Where(expr + " IS NULL")
		}
	}
	if n, err := strconv.Atoi(q.Get("min_heard")); err == nil && n > 1 {
		tx = tx.Where(heardSQL+" >= ?", n)
	}
	if app := list(q.Get("app")); len(app) > 0 && skip != "app" {
		tx = match(tx, appSQL, app)
	}
	if mod := list(q.Get("mod")); len(mod) > 0 && skip != "mod" {
		tx = match(tx, modSQL, mod)
	}
	if t := q.Get("q"); t != "" {
		like := "%" + t + "%"
		tx = tx.Where("(name ILIKE ? OR key ILIKE ? OR entities.id IN (SELECT entity_id FROM entity_reviews WHERE label ILIKE ? OR note ILIKE ?))",
			like, like, like, like)
	}
	if since := qTime(r, "since"); !since.IsZero() {
		tx = tx.Where("last_seen >= ?", since)
	}
	if since := qTime(r, "first_since"); !since.IsZero() {
		tx = tx.Where("first_seen >= ?", since)
	}
	if skip != "tag" {
		var want, hide []string
		for _, t := range list(q.Get("tag")) {
			if strings.HasPrefix(t, "!") {
				hide = append(hide, t[1:])
			} else {
				want = append(want, t)
			}
		}
		if len(want) > 0 {
			tx = tx.Where("entities.id IN (SELECT entity_id FROM entity_tags WHERE tag IN ?)", want)
		}
		for _, t := range list(q.Get("hide")) {
			if !contains(want, t) {
				hide = append(hide, t)
			}
		}
		if len(hide) > 0 {
			tx = tx.Where("entities.id NOT IN (SELECT entity_id FROM entity_tags WHERE tag IN ?)", hide)
		}
	}
	if v := q.Get("watched"); (v == "yes" || v == "no") && skip != "watched" {
		ids := watchedIDs(tx.Session(&gorm.Session{NewDB: true}))
		if v == "yes" {
			tx = tx.Where("entities.id IN ?", append(ids, 0))
		} else if len(ids) > 0 {
			tx = tx.Where("entities.id NOT IN ?", ids)
		}
	}
	return tx
}

// signalEntity starts the entity key of a signal the Observatory reported: observatory/signal/<id>.
// (A named constant also keeps secret scanners from reading `Key, "observatory/…"` as a key.)
const signalEntity = "observatory/signal/"

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// sortEntities orders by sort (last | first | freq | name | heard | bw | app | mod
// | source) and dir (asc | desc, else the sort's own).
func sortEntities(tx *gorm.DB, q url.Values) *gorm.DB {
	by, ok := sorts[q.Get("sort")]
	if !ok {
		by = sorts["last"]
	}
	dir := by[1]
	switch strings.ToUpper(q.Get("dir")) { // only these two words reach the query
	case "ASC":
		dir = "ASC"
	case "DESC":
		dir = "DESC"
	}
	return tx.Order(by[0] + " " + dir + " NULLS LAST").Order("id DESC")
}

// entities lists what tools have reported, for the home page and the Logbook,
// with the filters of filterEntities and the order of sortEntities; limit and
// offset. Each entity's tags and notes come along; counts=1 adds how many
// events each one has ("heard").
func (s *Server) entities(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tx := filterEntities(s.DB.Model(&events.Entity{}), q, r, "")
	var total int64
	tx.Count(&total)
	var rows []events.Entity
	err := sortEntities(tx, q).Limit(min(qInt(r, "limit", 100), 1000)).Offset(qInt(r, "offset", 0)).Find(&rows).Error
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	ids := make([]uint, len(rows))
	for i, e := range rows {
		ids[i] = e.ID
	}
	out := map[string]any{"total": total, "entities": rows, "tags": s.tagsOf(ids), "notes": s.notesOf(ids), "watches": watchesOf(s.DB, ids)}
	if q.Get("counts") == "1" {
		out["heard"] = s.heardCounts(rows)
	}
	writeJSON(w, 200, out)
}

type facet struct {
	Value string `json:"value"` // "" for entities without one
	N     int64  `json:"n"`
}

// facets counts the choices of the Logbook's filters: for each of application,
// modulation, tool, kind, identification, note, watch and tag, how many
// entities match the other filters with each value; for frequency and
// bandwidth, a histogram on a log scale. all_tags lists every tag in use.
func (s *Server) facets(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	count := func(skip, expr string) []facet {
		out := []facet{}
		filterEntities(s.DB.Model(&events.Entity{}), q, r, skip).
			Select("coalesce(" + expr + ", '') AS value, count(*) AS n").Group("value").Order("n DESC").Scan(&out)
		return out
	}
	tags := []facet{}
	filterEntities(s.DB.Table("entities").Joins("JOIN entity_tags t ON t.entity_id = entities.id"), q, r, "tag").
		Select("t.tag AS value, count(*) AS n").Group("t.tag").Order("n DESC").Scan(&tags)
	all := []facet{}
	s.DB.Raw("SELECT tag AS value, count(*) AS n FROM entity_tags GROUP BY tag ORDER BY n DESC, tag").Scan(&all)
	writeJSON(w, 200, map[string]any{"app": count("app", appSQL), "mod": count("mod", modSQL),
		"source": count("source", "source"), "kind": count("kind", "kind"),
		"ident":   count("ident", "CASE WHEN "+labelSQL+" IS NULL THEN 'no' ELSE 'yes' END"),
		"note":    count("note", "CASE WHEN "+noteSQL+" IS NULL THEN 'no' ELSE 'yes' END"),
		"watched": count("watched", "CASE WHEN entities.id IN ("+idList(watchedIDs(s.DB))+") THEN 'yes' ELSE 'no' END"), "tag": tags, "all_tags": all,
		"freq": histogram(s.DB, q, r, "freq", "freq_hz", 300e3, 3e9, 64), "bw": histogram(s.DB, q, r, "bw", bwSQL, 100, 30e6, 40)})
}

// tagsOf returns each entity's tags (id → tags, in alphabetical order).
func (s *Server) tagsOf(ids []uint) map[uint][]string {
	out := map[uint][]string{}
	if len(ids) == 0 {
		return out
	}
	var rows []events.EntityTag
	s.DB.Where("entity_id IN ?", ids).Order("tag").Find(&rows)
	for _, t := range rows {
		out[t.EntityID] = append(out[t.EntityID], t.Tag)
	}
	return out
}

// cleanTag makes a tag as typed into one: lower case, single spaces, no commas
// (they separate tags in filters), at most 32 characters.
func cleanTag(t string) (string, bool) {
	t = strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(t, ",", " ")), " "))
	return t, t != "" && utf8.RuneCountInString(t) <= 32
}

// setTags adds and removes tags on one or more entities, and notes each change in
// their history under whoever is signed in: {"ids": [1, 2], "add": ["favorite"],
// "remove": ["unknown"]}. It answers with their tags.
func (s *Server) setTags(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tags are changed from the Logbook"))
		return
	}
	var req struct {
		IDs    []uint   `json:"ids"`
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 1000 {
		writeErr(w, http.StatusBadRequest, errors.New("ids: 1 to 1000 entities"))
		return
	}
	clean := func(in []string) ([]string, error) {
		var out []string
		for _, t := range in {
			c, ok := cleanTag(t)
			if !ok {
				return nil, errors.New("a tag is 1 to 32 characters: " + strconv.Quote(t))
			}
			out = append(out, c)
		}
		return out, nil
	}
	add, err := clean(req.Add)
	if err == nil {
		req.Remove, err = clean(req.Remove)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	who := UserOf(r)
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		var log []events.EntityHistory
		if len(req.Remove) > 0 {
			var gone []events.EntityTag
			if err := tx.Raw("DELETE FROM entity_tags WHERE entity_id IN ? AND tag IN ? RETURNING entity_id, tag", req.IDs, req.Remove).Scan(&gone).Error; err != nil {
				return err
			}
			for _, g := range gone {
				log = append(log, events.EntityHistory{EntityID: g.EntityID, Who: who, What: "Untagged " + tagName(g.Tag)})
			}
		}
		for _, t := range add {
			var got []uint
			err := tx.Raw("INSERT INTO entity_tags (entity_id, tag) SELECT id, ? FROM entities WHERE id IN ? ON CONFLICT DO NOTHING RETURNING entity_id", t, req.IDs).Scan(&got).Error
			if err != nil {
				return err
			}
			for _, id := range got {
				log = append(log, events.EntityHistory{EntityID: id, Who: who, What: "Tagged " + tagName(t)})
			}
		}
		return writeHistory(tx, log)
	})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"tags": s.tagsOf(req.IDs)})
}

// heardCounts returns how many events each entity has in the record (id → count).
func (s *Server) heardCounts(rows []events.Entity) map[uint]int64 {
	out := map[uint]int64{}
	if len(rows) == 0 {
		return out
	}
	ids := make([]uint, len(rows))
	for i, e := range rows {
		ids[i] = e.ID
	}
	var counts []struct {
		EntityID uint
		N        int64
	}
	s.DB.Raw("SELECT entity_id, count(*) AS n FROM events WHERE entity_id IN ? AND "+heardOnly+" GROUP BY entity_id", ids).Scan(&counts)
	for _, c := range counts {
		out[c.EntityID] = c.N
	}
	return out
}

// A time zone name as the browser reports it (Europe/Amsterdam, UTC, Etc/GMT+2).
var tzName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+\-/]{0,63}$`)

// entity serves one entity for the Logbook: the entity, how many events it has,
// and when it is heard (event counts by weekday 0 = Monday … 6 and hour, in the
// viewer's time zone, tz).
// deleteEntity removes an entry from the record, saying who did. Its tags,
// notes and history go with it; its events stay on the timeline, no longer tied to it. A
// tool that hears it again adds it back as a new entry (the Logbook says so, and stops the
// Observatory logging a signal before removing it).
func (s *Server) deleteEntity(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("entries are removed from the Logbook"))
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var e events.Entity
	if err := s.DB.First(&e, id).Error; err != nil {
		code := 500
		if errors.Is(err, gorm.ErrRecordNotFound) {
			code = http.StatusNotFound
		}
		writeErr(w, code, err)
		return
	}
	if err := s.removeEntity(e, UserOf(r)); err != nil {
		writeErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeEntity takes an entry out of the Logbook and out of the watches that name it (a
// watch left naming nothing goes too), and says so on the timeline. by: who, if known.
func (s *Server) removeEntity(e events.Entity, by string) error {
	if err := s.DB.Delete(&events.Entity{}, e.ID).Error; err != nil {
		return err
	}
	s.heard.forget() // its events are of no entry now
	for _, ref := range watchedBy(s.DB)[e.ID] {
		var wt events.Watch
		if s.DB.First(&wt, ref.ID).Error != nil {
			continue
		}
		q, _ := url.ParseQuery(wt.Query)
		left := slices.DeleteFunc(list(q.Get("entity")), func(v string) bool { return v == strconv.FormatUint(uint64(e.ID), 10) })
		if len(left) == 0 {
			s.DB.Delete(&events.Watch{}, wt.ID)
			continue
		}
		q.Set("entity", strings.Join(left, ","))
		s.DB.Model(&wt).Update("query", q.Encode())
	}
	what, kind := "Entry", "entry.removed"
	switch e.Kind {
	case "channel", "band":
		what, kind = strings.ToUpper(e.Kind[:1])+e.Kind[1:], e.Kind+".removed"
	}
	summary := what + " removed from the Logbook: " + entityName(e, "")
	if e.FreqHz > 0 {
		summary += fmt.Sprintf(" · %.4f MHz", e.FreqHz/1e6)
	}
	if by != "" {
		summary += " (" + by + ")"
	}
	s.Events.Emit(events.Event{Time: time.Now(), Kind: kind, Source: "logbook", FreqHz: e.FreqHz, Summary: summary}) // under 255: names are at most 128 characters, who 64
	return nil
}

func (s *Server) entity(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var e events.Entity
	if err := s.DB.First(&e, id).Error; err != nil {
		code := 500
		if errors.Is(err, gorm.ErrRecordNotFound) {
			code = http.StatusNotFound
		}
		writeErr(w, code, err)
		return
	}
	tz := r.URL.Query().Get("tz")
	if !tzName.MatchString(tz) {
		tz = "UTC"
	}
	hours := [7][24]int64{}
	var cells []struct {
		Dow, Hour int
		N         int64
	}
	q := `SELECT (extract(isodow FROM time AT TIME ZONE ?)::int - 1) AS dow, extract(hour FROM time AT TIME ZONE ?)::int AS hour, count(*) AS n
		FROM events WHERE entity_id = ? AND ` + heardOnly + ` GROUP BY 1, 2`
	if err := s.DB.Raw(q, tz, tz, id).Scan(&cells).Error; err != nil { // an unknown zone: count in UTC
		tz = "UTC"
		cells = nil
		s.DB.Raw(q, tz, tz, id).Scan(&cells)
	}
	var heard int64
	for _, c := range cells {
		if c.Dow >= 0 && c.Dow < 7 && c.Hour >= 0 && c.Hour < 24 {
			hours[c.Dow][c.Hour] = c.N
		}
		heard += c.N
	}
	tags := s.tagsOf([]uint{e.ID})[e.ID]
	if tags == nil {
		tags = []string{}
	}
	var notes *events.EntityNotes // null until someone writes about it
	if n, ok := s.notesOf([]uint{e.ID})[e.ID]; ok {
		notes = &n
	}
	history := []events.EntityHistory{}
	s.DB.Where("entity_id = ?", e.ID).Order("time DESC, id DESC").Limit(100).Find(&history)
	watches := watchesOf(s.DB, []uint{e.ID})[e.ID]
	if watches == nil {
		watches = []watchRef{}
	}
	writeJSON(w, 200, map[string]any{"entity": e, "heard": heard, "hours": hours, "tz": tz, "tags": tags,
		"notes": notes, "history": history, "watches": watches})
}

// ---------------------------------------------------------------- notes

// notesOf returns the notes of those entities that have them (id → notes).
func (s *Server) notesOf(ids []uint) map[uint]events.EntityNotes {
	out := map[uint]events.EntityNotes{}
	if len(ids) == 0 {
		return out
	}
	var rows []events.EntityNotes
	s.DB.Where("entity_id IN ?", ids).Find(&rows)
	for _, r := range rows {
		out[r.EntityID] = r
	}
	return out
}

func tagName(t string) string {
	switch t {
	case events.TagFavorite:
		return "Favorite"
	}
	return "“" + t + "”"
}

func writeHistory(tx *gorm.DB, log []events.EntityHistory) error {
	if len(log) == 0 {
		return nil
	}
	now := time.Now()
	for i := range log {
		log[i].Time = now
		if r := []rune(log[i].What); len(r) > 255 {
			log[i].What = string(r[:254]) + "…"
		}
	}
	return tx.CreateInBatches(&log, 500).Error
}

// setNotes changes what one or more entities are identified as and their note,
// and notes each change in their history under whoever is signed in: {"ids": [1, 2],
// "label": "Schiphol Tower", "note": "..."}; fields left out stay as they are, and with
// "fill": true a label only goes where there is none yet. It answers with their notes.
func (s *Server) setNotes(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("notes are written from the Logbook"))
		return
	}
	var req struct {
		IDs   []uint  `json:"ids"`
		Label *string `json:"label"`
		Note  *string `json:"note"`
		Fill  bool    `json:"fill"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	bad := func(msg string) { writeErr(w, http.StatusBadRequest, errors.New(msg)) }
	if len(req.IDs) == 0 || len(req.IDs) > 1000 {
		bad("ids: 1 to 1000 entities")
		return
	}
	if req.Label != nil {
		if *req.Label = strings.Join(strings.Fields(*req.Label), " "); utf8.RuneCountInString(*req.Label) > 128 {
			bad("what it is identified as: at most 128 characters")
			return
		}
	}
	if req.Note != nil {
		if *req.Note = strings.TrimSpace(*req.Note); utf8.RuneCountInString(*req.Note) > 4000 {
			bad("a note: at most 4000 characters")
			return
		}
	}
	who := UserOf(r)
	// upsert sets one field on every entity that does not have that value yet, and
	// returns the ones it changed (inserted: they had no notes before).
	upsert := func(tx *gorm.DB, set string, args ...any) ([]struct {
		EntityID uint
		Inserted bool
	}, error) {
		var out []struct {
			EntityID uint
			Inserted bool
		}
		cond := "entity_reviews." + set + " IS DISTINCT FROM excluded." + set
		if set == "label" && req.Fill { // never overwrite what someone else identified
			cond += " AND entity_reviews.label = ''"
		}
		q := fmt.Sprintf(`INSERT INTO entity_reviews (entity_id, %[1]s, updated_by, updated_at)
			SELECT id, ?, ?, now() FROM entities WHERE id IN ?
			ON CONFLICT (entity_id) DO UPDATE SET %[1]s = excluded.%[1]s, updated_by = excluded.updated_by, updated_at = now() WHERE %[2]s
			RETURNING entity_id, (xmax = 0) AS inserted`, set, cond)
		err := tx.Raw(q, append(args, who, req.IDs)...).Scan(&out).Error
		return out, err
	}
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var log []events.EntityHistory
		if req.Label != nil {
			changed, err := upsert(tx, "label", *req.Label)
			if err != nil {
				return err
			}
			what := "Identified as “" + *req.Label + "”"
			if *req.Label == "" {
				what = "Identification cleared"
			}
			for _, c := range changed {
				if !(c.Inserted && *req.Label == "") {
					log = append(log, events.EntityHistory{EntityID: c.EntityID, Who: who, What: what})
				}
			}
		}
		if req.Note != nil {
			changed, err := upsert(tx, "note", *req.Note)
			if err != nil {
				return err
			}
			what := "Note: " + *req.Note
			if *req.Note == "" {
				what = "Note cleared"
			}
			for _, c := range changed {
				if !(c.Inserted && *req.Note == "") {
					log = append(log, events.EntityHistory{EntityID: c.EntityID, Who: who, What: what})
				}
			}
		}
		return writeHistory(tx, log)
	})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"notes": s.notesOf(req.IDs)})
}

// ---------------------------------------------------------------- export

// entitiesCSV exports the entities the Logbook's filters let through, in its
// order, as a spreadsheet (at most 50,000).
func (s *Server) entitiesCSV(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var rows []struct {
		ID                          uint
		Kind, Key, Name, Source     string
		FreqHz                      float64
		BwHz                        *float64
		App, Mod, Label, Note, Tags string
		Heard                       int64
		FirstSeen, LastSeen         time.Time
	}
	sub := reviewSQL
	err := sortEntities(filterEntities(s.DB.Model(&events.Entity{}), q, r, ""), q).Limit(50000).
		Select("id, kind, key, name, source, freq_hz, first_seen, last_seen, " + bwSQL + " AS bw_hz, coalesce(" + appSQL + ", '') AS app, " +
			"coalesce(" + modSQL + ", '') AS mod, " + sub("label") + " AS label, " + sub("note") + " AS note, " + heardSQL + " AS heard, " +
			"coalesce((SELECT string_agg(t.tag, '; ' ORDER BY t.tag) FROM entity_tags t WHERE t.entity_id = entities.id), '') AS tags").
		Scan(&rows).Error
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="logbook-%s.csv"`, time.Now().Format("2006-01-02-1504")))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "name", "identified_as", "kind", "frequency_hz", "bandwidth_hz", "application", "modulation",
		"tags", "times_heard", "first_heard", "last_heard", "recorded_by", "note", "key"})
	num := func(f float64) string { return strconv.FormatFloat(f, 'f', 0, 64) }
	for _, e := range rows {
		bw := ""
		if e.BwHz != nil {
			bw = num(*e.BwHz)
		}
		_ = cw.Write([]string{strconv.FormatUint(uint64(e.ID), 10), cell(e.Name), cell(e.Label), e.Kind, num(e.FreqHz), bw, e.App, e.Mod,
			cell(e.Tags), strconv.FormatInt(e.Heard, 10), e.FirstSeen.UTC().Format(time.RFC3339),
			e.LastSeen.UTC().Format(time.RFC3339), e.Source, cell(e.Note), cell(e.Key)})
	}
	cw.Flush()
}

// reviewSQL is a column of the entry's notes (label, note), empty when there are none.
func reviewSQL(col string) string {
	return "coalesce((SELECT r." + col + " FROM entity_reviews r WHERE r.entity_id = entities.id), '')"
}

// entitiesSigMF exports the IQ recordings the Observatory kept of the entries the
// Logbook's filters let through, as one SigMF archive, with what the Logbook says
// of each signal: what someone identified it as, their note and its tags. The
// Observatory keeps the recordings and writes the archive. A band entry brings
// the recordings of the signals in it. ?count=1 only says how many recordings
// there are, and how big.
func (s *Server) entitiesSigMF(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var rows []struct{ Kind, Key, Attrs, Label, Note, Tags string }
	err := filterEntities(s.DB.Model(&events.Entity{}), q, r, "").Where("source = 'observatory' AND kind IN ('rf.signal', 'band')").Limit(50000).
		Select("kind, key, attrs, " + reviewSQL("label") + " AS label, " + reviewSQL("note") + " AS note, " +
			"coalesce((SELECT string_agg(t.tag, ';' ORDER BY t.tag) FROM entity_tags t WHERE t.entity_id = entities.id), '') AS tags").
		Scan(&rows).Error
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	type signal struct {
		ID    uint     `json:"id"`
		Label string   `json:"label,omitempty"`
		Note  string   `json:"note,omitempty"`
		Tags  []string `json:"tags,omitempty"`
	}
	sigs := make([]signal, 0, len(rows))
	bands := [][2]float64{}
	for _, e := range rows {
		if e.Kind == "band" {
			var a struct {
				Lo float64 `json:"lo_hz"`
				Hi float64 `json:"hi_hz"`
			}
			if json.Unmarshal([]byte(e.Attrs), &a) == nil && a.Hi > a.Lo {
				bands = append(bands, [2]float64{a.Lo, a.Hi})
			}
			continue
		}
		id, err := strconv.ParseUint(strings.TrimPrefix(e.Key, signalEntity), 10, 0)
		if err != nil || !strings.HasPrefix(e.Key, signalEntity) {
			continue
		}
		sg := signal{ID: uint(id), Label: e.Label, Note: e.Note}
		if e.Tags != "" {
			sg.Tags = strings.Split(e.Tags, ";")
		}
		sigs = append(sigs, sg)
	}
	count := q.Get("count") != ""
	if len(sigs) == 0 && len(bands) == 0 {
		if count {
			writeJSON(w, 200, map[string]any{"recordings": 0, "bytes": 0})
		} else {
			writeErr(w, 404, errors.New("none of these entries is a signal or band from the Observatory"))
		}
		return
	}
	base, ok := s.toolURL("observatory")
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, errors.New("the Observatory is not running, and it keeps the IQ recordings"))
		return
	}
	body, _ := json.Marshal(map[string]any{"name": "logbook-iq-" + time.Now().Format("2006-01-02-1504"), "count": count, "signals": sigs, "bands": bands})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, base+"/api/recordings/archive", bytes.NewReader(body))
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	auth.Authorize(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("the Observatory did not answer: %w", err))
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Content-Disposition"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// cell keeps a spreadsheet from reading text heard on the air (an APRS comment,
// a name) as a formula.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// hist counts entities in bins of equal width on a log scale from Lo to Hi (Hz);
// values outside fall in the first or last bin.
type hist struct {
	Lo   float64 `json:"lo"`
	Hi   float64 `json:"hi"`
	Bins []int64 `json:"bins"`
}

func histogram(db *gorm.DB, q url.Values, r *http.Request, skip, expr string, lo, hi float64, n int) hist {
	h := hist{Lo: lo, Hi: hi, Bins: make([]int64, n)}
	var rows []struct {
		B int
		N int64
	}
	filterEntities(db.Model(&events.Entity{}), q, r, skip).Where(expr + " > 0").
		Select(fmt.Sprintf("least(greatest(width_bucket(ln(%s), %f, %f, %d), 1), %d) AS b, count(*) AS n", expr, math.Log(lo), math.Log(hi), n, n)).
		Group("b").Scan(&rows)
	for _, x := range rows {
		if x.B >= 1 && x.B <= n {
			h.Bins[x.B-1] = x.N
		}
	}
	return h
}

// ---------------------------------------------------------------- views

// views lists the team's saved Logbook views, by name.
func (s *Server) views(w http.ResponseWriter, _ *http.Request) {
	out := []events.LogbookView{}
	s.DB.Order("lower(name)").Find(&out)
	writeJSON(w, 200, map[string]any{"views": out})
}

// saveView saves filters under a name (replacing a view of that name): {"name", "query"}.
func (s *Server) saveView(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("views are saved from the Logbook"))
		return
	}
	var req struct{ Name, Query string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Name = strings.Join(strings.Fields(req.Name), " ")
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 64 || len(req.Query) > 2000 {
		writeErr(w, http.StatusBadRequest, errors.New("a view needs a name of at most 64 characters"))
		return
	}
	v := events.LogbookView{Name: req.Name, Query: strings.TrimPrefix(req.Query, "?"), CreatedBy: UserOf(r), CreatedAt: time.Now()}
	err := s.DB.Raw(`INSERT INTO logbook_views (name, query, created_by, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET query = excluded.query, created_by = excluded.created_by, created_at = excluded.created_at RETURNING id`,
		v.Name, v.Query, v.CreatedBy, v.CreatedAt).Scan(&v.ID).Error
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, v)
}

func (s *Server) deleteView(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("views are deleted from the Logbook"))
		return
	}
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.DB.Exec("DELETE FROM logbook_views WHERE id = ?", id)
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------- suggestions

// suggest says what others already know about entities like this one: the
// entries on the same frequency (within its width, of the same kind) and those
// with the same tool's name. It counts their tags (near: on the frequency, same:
// same name) and what they were identified as, and lists the ones on the
// frequency, so a tag can be given to all of them at once.
func (s *Server) suggest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var e events.Entity
	if err := s.DB.First(&e, id).Error; err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var attrs struct {
		BandwidthHz float64 `json:"bandwidth_hz"`
	}
	_ = json.Unmarshal([]byte(e.Attrs), &attrs)
	half := max(12.5e3, attrs.BandwidthHz/2+12.5e3)
	near, same := []uint{}, []uint{}
	if e.FreqHz > 0 {
		s.DB.Raw("SELECT id FROM entities WHERE id <> ? AND kind = ? AND freq_hz BETWEEN ? AND ? ORDER BY abs(freq_hz - ?) LIMIT 500",
			e.ID, e.Kind, e.FreqHz-half, e.FreqHz+half, e.FreqHz).Scan(&near)
	}
	// Names the tools make up from a frequency say nothing about what it is.
	if e.Name != "" && !strings.HasPrefix(e.Name, "Unidentified") {
		s.DB.Raw("SELECT id FROM entities WHERE id <> ? AND kind = ? AND name = ? LIMIT 2000", e.ID, e.Kind, e.Name).Scan(&same)
	}
	type tagHint struct {
		Tag  string `json:"tag"`
		Near int64  `json:"near"`
		Same int64  `json:"same"`
	}
	tags := []tagHint{}
	if len(near)+len(same) > 0 {
		s.DB.Raw(`SELECT tag, count(*) FILTER (WHERE entity_id IN ?) AS near, count(*) FILTER (WHERE entity_id IN ?) AS same
			FROM entity_tags WHERE entity_id IN ? AND tag <> ? GROUP BY tag ORDER BY 2 DESC, 3 DESC, tag LIMIT 8`,
			append([]uint{0}, near...), append([]uint{0}, same...), append(append([]uint{0}, near...), same...), events.TagFavorite).Scan(&tags)
	}
	type labelHint struct {
		Label string `json:"label"`
		N     int64  `json:"n"`
	}
	labels := []labelHint{}
	if len(near) > 0 {
		s.DB.Raw("SELECT label, count(*) AS n FROM entity_reviews WHERE entity_id IN ? AND label <> '' GROUP BY label ORDER BY n DESC, label LIMIT 4", near).Scan(&labels)
	}
	writeJSON(w, 200, map[string]any{"near": near, "lo": e.FreqHz - half, "hi": e.FreqHz + half, "same": len(same), "name": e.Name,
		"tags": tags, "labels": labels})
}

// ---------------------------------------------------------------- managing tags

// renameTag renames a tag everywhere (merging it into the new name where an
// entity has both): {"from", "to"}. Favorite and Noise keep their names.
func (s *Server) renameTag(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tags are changed from the Logbook"))
		return
	}
	var req struct{ From, To string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	from, ok1 := cleanTag(req.From)
	to, ok2 := cleanTag(req.To)
	builtin := func(t string) bool { return t == events.TagFavorite }
	if !ok1 || !ok2 || from == to || builtin(from) || builtin(to) {
		writeErr(w, http.StatusBadRequest, errors.New("rename one of your own tags to a new name of 1 to 32 characters"))
		return
	}
	who := UserOf(r)
	var n int
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var moved, merged []uint
		if err := tx.Raw(`UPDATE entity_tags SET tag = ? WHERE tag = ? AND entity_id NOT IN (SELECT entity_id FROM entity_tags WHERE tag = ?) RETURNING entity_id`,
			to, from, to).Scan(&moved).Error; err != nil {
			return err
		}
		if err := tx.Raw("DELETE FROM entity_tags WHERE tag = ? RETURNING entity_id", from).Scan(&merged).Error; err != nil {
			return err
		}
		var log []events.EntityHistory
		for _, id := range append(moved, merged...) {
			log = append(log, events.EntityHistory{EntityID: id, Who: who, What: "Tag " + tagName(from) + " renamed to " + tagName(to)})
		}
		n = len(log)
		return writeHistory(tx, log)
	})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"tag": to, "entities": n})
}

// deleteTag takes a tag off every entity: {"tag"}.
func (s *Server) deleteTag(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("tags are changed from the Logbook"))
		return
	}
	var req struct{ Tag string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	tag, ok := cleanTag(req.Tag)
	if !ok || tag == events.TagFavorite {
		writeErr(w, http.StatusBadRequest, errors.New("delete one of your own tags"))
		return
	}
	who := UserOf(r)
	var n int
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var ids []uint
		if err := tx.Raw("DELETE FROM entity_tags WHERE tag = ? RETURNING entity_id", tag).Scan(&ids).Error; err != nil {
			return err
		}
		var log []events.EntityHistory
		for _, id := range ids {
			log = append(log, events.EntityHistory{EntityID: id, Who: who, What: "Untagged " + tagName(tag) + " (the tag was deleted)"})
		}
		n = len(log)
		return writeHistory(tx, log)
	})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"entities": n})
}
