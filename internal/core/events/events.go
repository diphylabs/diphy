// SPDX-License-Identifier: AGPL-3.0-or-later

// Package events is the Labs-wide record of what happened on the air: entities
// (things worth naming: a signal, an aircraft, a station ...) and a time-ordered
// stream of events about them, written by every tool. The events table is a
// TimescaleDB hypertable when the extension is available, plain PostgreSQL otherwise.
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/internal/core/db"
)

// Entity is something tools report about, identified by a unique key such as
// "observatory/signal/42" or "adsb/icao/4CA2D1".
type Entity struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Kind      string    `gorm:"size:32;index;not null" json:"kind"`
	Key       string    `gorm:"size:128;uniqueIndex;not null" json:"key"`
	Name      string    `gorm:"size:128" json:"name"`
	Source    string    `gorm:"size:32;index" json:"source"` // tool that created it
	FreqHz    float64   `gorm:"index" json:"freq_hz"`
	Attrs     string    `gorm:"type:jsonb;not null;default:'{}'" json:"attrs"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `gorm:"index" json:"last_seen"`
}

// TagFavorite is the tag someone puts on entities in the Logbook besides their
// own words.
const TagFavorite = "favorite"

// EntityTag is one tag on an entity. Tags belong to the people using Labs, so
// tools never write them and the entity upsert leaves them alone.
type EntityTag struct {
	EntityID  uint      `gorm:"primaryKey" json:"entity_id"`
	Tag       string    `gorm:"primaryKey;size:32" json:"tag"`
	CreatedAt time.Time `json:"created_at"`
}

// EntityNotes is what the people running the station write about an entity:
// what they identified it as (Label, shown instead of the tool's name) and a
// note. Like tags, tools never write it. (Its table keeps the name, and on older
// installations the unused columns, of the review it once was.)
type EntityNotes struct {
	EntityID  uint      `gorm:"primaryKey" json:"-"`
	Label     string    `json:"label"`
	Note      string    `json:"note"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (EntityNotes) TableName() string { return "entity_reviews" }

// EntityHistory is one change someone made to an entity's review or tags.
type EntityHistory struct {
	ID       uint64    `gorm:"primaryKey" json:"id"`
	EntityID uint      `json:"-"`
	Time     time.Time `json:"time"`
	Who      string    `json:"who"`
	What     string    `json:"what"`
}

func (EntityHistory) TableName() string { return "entity_history" }

// LogbookView is a set of Logbook filters saved under a name for the whole team.
type LogbookView struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Name      string    `json:"name"`
	Query     string    `json:"query"` // the Logbook's address-bar query
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// Watch, a task in the Planner, is a set of Logbook filters someone wants to hear about: when an entry
// they let through comes on the air (Appears), changes what it is (Changes) or
// has not been heard for QuietMin minutes (Quiet). Its alerts are events of the
// Planner (source "watch").
type Watch struct {
	ID      uint   `gorm:"primaryKey" json:"id"`
	Name    string `json:"name"`
	Query   string `json:"query"` // the Logbook's filters, as its address-bar query
	Appears bool   `json:"appears"`
	Changes bool   `json:"changes"`
	// Identified: alert once when an entry gets identified (by someone in the
	// Logbook, or by the tool that heard it), not each time it changes.
	Identified bool `json:"identified"`
	Quiet      bool `json:"quiet"`
	QuietMin   int  `json:"quiet_min"` // off the air after this long unheard
	// Record: the Observatory records the IQ of the signals it lets through as they
	// come on the air (and of the signals in a band it watches), at most
	// RecordPerHour recordings an hour for the whole watch.
	Record        bool      `gorm:"not null;default:false" json:"record"`
	RecordPerHour int       `gorm:"not null;default:6" json:"record_per_hour"`
	RecordBand    bool      `gorm:"not null;default:false" json:"record_band"` // of a band, all of it at once and not each signal in it
	RemindSec     int       `gorm:"not null;default:0" json:"remind_sec"`      // while an entry stays on the air, a reminder this often (0: none)
	Paused        bool      `json:"paused"`
	Booking       uint      `gorm:"column:booking_id;not null;default:0" json:"booking,omitempty"` // it looks only while this booking is on (0: always)
	CreatedBy     string    `json:"created_by"`
	CreatedAt     time.Time `json:"created_at"`
	CheckedAt     time.Time `json:"checked_at"` // last looked at the record
}

// Alerts says whether the watch alerts on anything (one may only record).
func (w Watch) Alerts() bool {
	return w.Appears || w.Identified || w.Changes || w.Quiet || w.RemindSec != 0
}

// BandKey is the Logbook key of a band the Observatory follows (kind "band"): one per range.
func BandKey(lo, hi float64) string {
	return fmt.Sprintf("observatory/band/%.0f-%.0f", math.Round(lo), math.Round(hi))
}

// BandAttrs are a band entry's attributes: its range.
func BandAttrs(lo, hi float64) string {
	return fmt.Sprintf(`{"lo_hz":%.0f,"hi_hz":%.0f,"bandwidth_hz":%.0f}`, math.Round(lo), math.Round(hi), math.Round(hi)-math.Round(lo))
}

// BandEntity is the Logbook entry of a band the Observatory follows.
func BandEntity(name string, lo, hi float64, at time.Time) *Entity {
	return &Entity{Kind: "band", Key: BandKey(lo, hi), Name: name, Source: "observatory", FreqHz: (lo + hi) / 2,
		Attrs: BandAttrs(lo, hi), FirstSeen: at, LastSeen: at}
}

// BandLogged puts a band in the Logbook, or renames the one there.
func BandLogged(name string, lo, hi float64, at time.Time) Event {
	lo, hi = math.Round(lo), math.Round(hi)
	e := BandEntity(name, lo, hi, at)
	return Event{Time: at, Kind: "band.logged", Source: e.Source, FreqHz: e.FreqHz, Summary: "Band logged: " + name,
		Data: JSON(map[string]any{"lo_hz": lo, "hi_hz": hi}), Entity: e}
}

// WatchEntity is what a watch knows about one entry it let through: whether it
// is on the air, and what it was at the last look (to tell when it changes).
type WatchEntity struct {
	WatchID  uint   `gorm:"primaryKey"`
	EntityID uint   `gorm:"primaryKey"`
	OnAir    bool   `gorm:"column:on_air"`
	Snap     string `gorm:"type:jsonb"`
}

// Event is one thing that happened at a moment.
type Event struct {
	ID       uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	Time     time.Time `gorm:"primaryKey" json:"time"`
	EntityID *uint     `gorm:"index" json:"entity_id"`
	Kind     string    `gorm:"size:48;index" json:"kind"`   // e.g. signal.new, signal.identified
	Source   string    `gorm:"size:32;index" json:"source"` // tool that wrote it
	FreqHz   float64   `json:"freq_hz"`
	LevelDb  float64   `json:"level_db"`
	Summary  string    `gorm:"size:255" json:"summary"`
	Data     string    `gorm:"type:jsonb;not null;default:'{}'" json:"data"`

	Entity *Entity `gorm:"-" json:"entity,omitempty"` // upserted by the writer, then referenced
}

// Heard is the kind of a mention that only says its entity is still on the air: the
// writer moves the entity's last_seen (and takes its name and attrs) but records no
// event. Tools send one every HeardEvery while something stays in range, so the
// Logbook and the Planner's "goes quiet" see it as heard.
const (
	Heard      = "heard"
	HeardEvery = 30 * time.Second
)

// Status describes the storage behind the event log.
type Status struct {
	Timescale     bool   `json:"timescale"`
	Version       string `json:"timescale_version,omitempty"`
	Hypertable    bool   `json:"hypertable"`
	RetentionDays int    `json:"retention_days"`
}

// Migrate creates the tables and, when TimescaleDB is available, turns events into
// a hypertable with a retention policy. Without it everything still works and
// Purge does the retention.
func Migrate(gdb *gorm.DB, retentionDays int) (Status, error) {
	st := Status{RetentionDays: retentionDays}
	if err := gdb.AutoMigrate(&Entity{}); err != nil {
		return st, fmt.Errorf("migrate entities: %w", err)
	}
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS entity_tags (
			entity_id  bigint NOT NULL REFERENCES entities(id) ON DELETE CASCADE,
			tag        varchar(32) NOT NULL,
			created_at timestamptz NOT NULL DEFAULT now(),
			PRIMARY KEY (entity_id, tag))`,
		"CREATE INDEX IF NOT EXISTS idx_entity_tags_tag ON entity_tags (tag)",
		`CREATE TABLE IF NOT EXISTS entity_reviews (
			entity_id  bigint PRIMARY KEY REFERENCES entities(id) ON DELETE CASCADE,
			label      varchar(128) NOT NULL DEFAULT '',
			note       text NOT NULL DEFAULT '',
			updated_by varchar(64) NOT NULL DEFAULT '',
			updated_at timestamptz NOT NULL DEFAULT now())`,
		`CREATE TABLE IF NOT EXISTS entity_history (
			id        bigserial PRIMARY KEY,
			entity_id bigint NOT NULL REFERENCES entities(id) ON DELETE CASCADE,
			time      timestamptz NOT NULL DEFAULT now(),
			who       varchar(64) NOT NULL DEFAULT '',
			what      varchar(255) NOT NULL)`,
		"CREATE INDEX IF NOT EXISTS idx_entity_history_entity ON entity_history (entity_id, time DESC)",
		`CREATE TABLE IF NOT EXISTS logbook_views (
			id         bigserial PRIMARY KEY,
			name       varchar(64) NOT NULL UNIQUE,
			query      varchar(2000) NOT NULL,
			created_by varchar(64) NOT NULL DEFAULT '',
			created_at timestamptz NOT NULL DEFAULT now())`,
		`CREATE TABLE IF NOT EXISTS watches (
			id         bigserial PRIMARY KEY,
			name       varchar(64) NOT NULL,
			query      varchar(2000) NOT NULL DEFAULT '',
			appears    boolean NOT NULL DEFAULT false,
			identified boolean NOT NULL DEFAULT false,
			changes    boolean NOT NULL DEFAULT false,
			quiet      boolean NOT NULL DEFAULT false,
			quiet_min  integer NOT NULL DEFAULT 15,
			paused     boolean NOT NULL DEFAULT false,
			created_by varchar(64) NOT NULL DEFAULT '',
			created_at timestamptz NOT NULL DEFAULT now(),
			checked_at timestamptz NOT NULL DEFAULT now())`,
		// Watches made before "is identified" was a choice.
		`ALTER TABLE watches ADD COLUMN IF NOT EXISTS identified boolean NOT NULL DEFAULT false`,
		// Watches made before they could record IQ.
		`ALTER TABLE watches ADD COLUMN IF NOT EXISTS record boolean NOT NULL DEFAULT false`,
		`ALTER TABLE watches ADD COLUMN IF NOT EXISTS record_per_hour integer NOT NULL DEFAULT 6`,
		// Watches made before they could record a whole band.
		`ALTER TABLE watches ADD COLUMN IF NOT EXISTS record_band boolean NOT NULL DEFAULT false`,
		`CREATE TABLE IF NOT EXISTS watch_entities (
			watch_id  bigint NOT NULL REFERENCES watches(id) ON DELETE CASCADE,
			entity_id bigint NOT NULL REFERENCES entities(id) ON DELETE CASCADE,
			on_air    boolean NOT NULL DEFAULT false,
			snap      jsonb NOT NULL DEFAULT '{}',
			PRIMARY KEY (watch_id, entity_id))`,
		// Watches made before they could remind of what stays on the air. told_at: when the
		// watch last alerted on the entry (or took it in), which the next reminder counts from.
		`ALTER TABLE watches ADD COLUMN IF NOT EXISTS remind_sec integer NOT NULL DEFAULT 0`,
		`ALTER TABLE watch_entities ADD COLUMN IF NOT EXISTS told_at timestamptz NOT NULL DEFAULT now()`,
		// Watches made before bookings: 0 is a watch that always looks.
		`ALTER TABLE watches ADD COLUMN IF NOT EXISTS booking_id bigint NOT NULL DEFAULT 0`,
	} {
		if err := gdb.Exec(q).Error; err != nil {
			return st, fmt.Errorf("create the Logbook's tables: %w", err)
		}
	}
	// Hypertables need the time column in every unique index, hence (id, time).
	err := gdb.Exec(`CREATE TABLE IF NOT EXISTS events (
		id        bigserial,
		time      timestamptz NOT NULL,
		entity_id bigint REFERENCES entities(id) ON DELETE SET NULL,
		kind      varchar(48),
		source    varchar(32),
		freq_hz   double precision,
		level_db  double precision,
		summary   varchar(255),
		data      jsonb NOT NULL DEFAULT '{}',
		PRIMARY KEY (id, time))`).Error
	if err != nil {
		return st, fmt.Errorf("create events: %w", err)
	}
	for _, ix := range []string{
		"CREATE INDEX IF NOT EXISTS idx_events_time ON events (time DESC)",
		"CREATE INDEX IF NOT EXISTS idx_events_entity ON events (entity_id, time DESC)",
		"CREATE INDEX IF NOT EXISTS idx_events_kind ON events (kind, time DESC)",
	} {
		if err := gdb.Exec(ix).Error; err != nil {
			return st, fmt.Errorf("index events: %w", err)
		}
	}

	if err := renameListen(gdb); err != nil {
		return st, err
	}

	var available int64
	gdb.Raw("SELECT count(*) FROM pg_available_extensions WHERE name = 'timescaledb'").Scan(&available)
	if available == 0 {
		slog.Info("timescaledb not available: events stay a plain table")
		return st, nil
	}
	if err := gdb.Exec("CREATE EXTENSION IF NOT EXISTS timescaledb").Error; err != nil {
		// Typically: the extension is installed but not in shared_preload_libraries.
		slog.Warn("timescaledb not enabled: events stay a plain table", "err", err)
		return st, nil
	}
	st.Timescale = true
	gdb.Raw("SELECT extversion FROM pg_extension WHERE extname = 'timescaledb'").Scan(&st.Version)
	if err := gdb.Exec("SELECT create_hypertable('events', 'time', if_not_exists => TRUE, migrate_data => TRUE)").Error; err != nil {
		slog.Warn("events hypertable", "err", err)
		return st, nil
	}
	st.Hypertable = true
	db.Keep(gdb, "events", retentionDays)
	slog.Info("events on timescaledb", "version", st.Version, "retention_days", retentionDays)
	return st, nil
}

// renameListen moves what the Listen tool left in the record over to its new
// name, the Receiver: the radios assigned to it, its entities (source, channel
// keys, heard_by and the receiver_mode/receiver_dec attributes), its events and
// recording links, and the saved views and watches that filter on it. It runs
// once: labs_migrations remembers it was done.
func renameListen(gdb *gorm.DB) error {
	const name = "listen-to-receiver"
	if err := gdb.Exec(`CREATE TABLE IF NOT EXISTS labs_migrations (
		name varchar(64) PRIMARY KEY,
		done timestamptz NOT NULL DEFAULT now())`).Error; err != nil {
		return fmt.Errorf("create labs_migrations: %w", err)
	}
	var done bool
	if err := gdb.Raw("SELECT EXISTS (SELECT 1 FROM labs_migrations WHERE name = ?)", name).Scan(&done).Error; err != nil || done {
		return err
	}
	slog.Info("renaming Listen to Receiver in the record")
	return gdb.Transaction(func(tx *gorm.DB) error { // all or nothing, so a failed start retries it whole
		if err := renameListenIn(tx); err != nil {
			return err
		}
		return tx.Exec("INSERT INTO labs_migrations (name) VALUES (?)", name).Error
	})
}

func renameListenIn(tx *gorm.DB) error {
	for _, q := range []string{
		`UPDATE devices SET assigned_to = 'receiver' WHERE assigned_to = 'listen'`,
		`UPDATE entities SET source = 'receiver' WHERE source = 'listen'`,
		`UPDATE entities e SET key = 'receiver/' || substr(e.key, 8) WHERE e.key LIKE 'listen/%'
			AND NOT EXISTS (SELECT 1 FROM entities n WHERE n.key = 'receiver/' || substr(e.key, 8))`,
		`UPDATE entities SET attrs = (attrs::jsonb - 'listen_mode' - 'listen_dec' - 'heard_by') || jsonb_strip_nulls(jsonb_build_object(
				'receiver_mode', attrs::jsonb -> 'listen_mode', 'receiver_dec', attrs::jsonb -> 'listen_dec',
				'heard_by', CASE WHEN attrs::jsonb ->> 'heard_by' = 'listen' THEN to_jsonb('receiver'::text) ELSE attrs::jsonb -> 'heard_by' END))
			WHERE jsonb_exists_any(attrs::jsonb, array['listen_mode', 'listen_dec']) OR attrs::jsonb ->> 'heard_by' = 'listen'`,
		`UPDATE events SET data = jsonb_set(data, '{url}', to_jsonb(replace(data ->> 'url', '/tools/listen/', '/tools/receiver/')))
			WHERE source = 'listen' AND data ->> 'url' LIKE '/tools/listen/%'`,
		`UPDATE events SET source = 'receiver' WHERE source = 'listen'`,
		`UPDATE logbook_views SET query = regexp_replace(query, '(source=[^&]*?)\mlisten\M', '\1receiver', 'g') WHERE query ~ 'source=[^&]*\mlisten\M'`,
		`UPDATE watches SET query = regexp_replace(query, '(source=[^&]*?)\mlisten\M', '\1receiver', 'g') WHERE query ~ 'source=[^&]*\mlisten\M'`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			return fmt.Errorf("rename Listen to Receiver: %w", err)
		}
	}
	return nil
}

// Log batches events (and the entities they mention) into the database.
type Log struct {
	db     *gorm.DB
	status Status

	mu      sync.Mutex
	flushMu sync.Mutex // one flush at a time: one asked for waits for the one under way
	pending []Event
	dropped int
	// arrived: the earliest time of what was written since TakeArrived last asked.
	arrived time.Time
	onHeard func([]Event)
}

const maxPending = 20000

// TakeArrived returns the earliest time of the events written since it was last
// called (zero when none were). A tool that could not reach Labs sends what it
// heard later, with the times it heard it: a reader of the record that looks only
// at what is recent would miss it.
func (l *Log) TakeArrived() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.arrived
	l.arrived = time.Time{}
	return t
}

func (l *Log) arrive(batch []Event) {
	var first time.Time
	for _, ev := range batch {
		t := ev.Time
		if ev.Entity != nil && !ev.Entity.LastSeen.IsZero() && ev.Entity.LastSeen.Before(t) {
			t = ev.Entity.LastSeen
		}
		if first.IsZero() || t.Before(first) {
			first = t
		}
	}
	l.mu.Lock()
	if l.arrived.IsZero() || first.Before(l.arrived) {
		l.arrived = first
	}
	l.mu.Unlock()
}

// OnHeard has f told of the mentions that something is still on the air (Heard), with the
// ids of their entities: they are not kept as events.
func (l *Log) OnHeard(f func([]Event)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.onHeard = f
}

func NewLog(db *gorm.DB, st Status) *Log { return &Log{db: db, status: st} }

// Status reports the storage behind the log.
func (l *Log) Status() Status { return l.status }

// Emit queues an event. It never blocks; a backlog beyond maxPending is dropped.
func (l *Log) Emit(ev Event) {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.pending) >= maxPending {
		l.dropped++
		return
	}
	l.pending = append(l.pending, ev)
}

// Run writes queued events every couple of seconds until ctx is done, and
// purges old events where TimescaleDB does not.
func (l *Log) Run(ctx context.Context) {
	tk := time.NewTicker(2 * time.Second)
	defer tk.Stop()
	lastPurge := time.Time{}
	for {
		select {
		case <-ctx.Done():
			l.Flush()
			return
		case <-tk.C:
			l.Flush()
			if !l.status.Hypertable && l.status.RetentionDays > 0 && time.Since(lastPurge) > time.Hour {
				lastPurge = time.Now()
				cut := time.Now().AddDate(0, 0, -l.status.RetentionDays)
				if r := l.db.Exec("DELETE FROM events WHERE time < ?", cut); r.Error != nil {
					slog.Error("purge events", "err", r.Error)
				}
			}
		}
	}
}

// Flush writes everything queued so far.
func (l *Log) Flush() {
	l.flushMu.Lock()
	defer l.flushMu.Unlock()
	l.mu.Lock()
	batch, dropped := l.pending, l.dropped
	l.pending, l.dropped = nil, 0
	l.mu.Unlock()
	if dropped > 0 {
		slog.Warn("events dropped (database too slow)", "count", dropped)
	}
	if len(batch) == 0 {
		return
	}
	// Upsert each mentioned entity once (the latest mention wins, its attrs
	// merged over the earlier ones', as the upsert merges them over the stored
	// ones), then reference it.
	latest := map[string]*Entity{}
	var order []string
	for i := range batch {
		e := batch[i].Entity
		if e == nil {
			continue
		}
		c := *e
		if c.LastSeen.IsZero() {
			c.LastSeen = batch[i].Time
		}
		if c.FirstSeen.IsZero() {
			c.FirstSeen = c.LastSeen
		}
		if c.Attrs == "" {
			c.Attrs = "{}"
		}
		if prev := latest[e.Key]; prev == nil {
			order = append(order, e.Key)
		} else {
			c.Attrs = mergeAttrs(prev.Attrs, c.Attrs)
			if prev.FirstSeen.Before(c.FirstSeen) {
				c.FirstSeen = prev.FirstSeen
			}
			if prev.LastSeen.After(c.LastSeen) {
				c.LastSeen = prev.LastSeen
			}
		}
		latest[e.Key] = &c
	}
	ids := map[string]uint{}
	if len(order) > 0 {
		rows := make([]Entity, 0, len(order))
		for _, k := range order {
			rows = append(rows, *latest[k])
		}
		err := l.db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "key"}},
			DoUpdates: clause.Assignments(map[string]any{
				"name":      gorm.Expr("excluded.name"),
				"freq_hz":   gorm.Expr("excluded.freq_hz"),
				"attrs":     gorm.Expr("entities.attrs || excluded.attrs"),
				"last_seen": gorm.Expr("greatest(entities.last_seen, excluded.last_seen)"),
			}),
		}).Create(&rows).Error
		if err != nil {
			slog.Error("upsert entities", "err", err)
			return
		}
		for _, r := range rows {
			ids[r.Key] = r.ID
		}
	}
	for i := range batch {
		if e := batch[i].Entity; e != nil {
			if id := ids[e.Key]; id != 0 {
				batch[i].EntityID = &id
			}
		}
		if batch[i].Data == "" {
			batch[i].Data = "{}"
		}
	}
	l.arrive(batch) // the entities are written: what they were heard at is on the record
	rows := batch[:0]
	var still []Event
	for _, ev := range batch {
		if ev.Kind != Heard {
			rows = append(rows, ev)
		} else if ev.EntityID != nil {
			still = append(still, ev)
		}
	}
	l.mu.Lock()
	onHeard := l.onHeard
	l.mu.Unlock()
	if onHeard != nil && len(still) > 0 {
		onHeard(still)
	}
	if len(rows) == 0 {
		return
	}
	if err := l.db.CreateInBatches(&rows, 500).Error; err != nil {
		slog.Error("insert events", "err", err)
	}
}

// mergeAttrs returns the JSON object b merged over a (b's keys win), or b when
// either is not an object.
func mergeAttrs(a, b string) string {
	var ma, mb map[string]json.RawMessage
	if json.Unmarshal([]byte(a), &ma) != nil || json.Unmarshal([]byte(b), &mb) != nil || ma == nil {
		return b
	}
	for k, v := range mb {
		ma[k] = v
	}
	return JSON(ma)
}

// JSON marshals v for an Attrs or Data field ("{}" on failure).
func JSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// Query selects events for the timeline.
type Query struct {
	Since, Until time.Time
	Kinds        []string
	Skip         []string // kinds left out
	Source       string
	EntityID     uint
	Watch        uint     // the alerts of one watch
	Task         string   // the alerts of the watches with this in their name, in any case
	Tools        []string // about what any of these tools heard
	Lo, Hi       float64
	Limit        int
}

// Find returns events newest first, with their entities.
func Find(gdb *gorm.DB, q Query) ([]Event, error) {
	tx := gdb.Model(&Event{}).Order("time DESC")
	if !q.Since.IsZero() {
		tx = tx.Where("time >= ?", q.Since)
	}
	if !q.Until.IsZero() {
		tx = tx.Where("time < ?", q.Until)
	}
	if len(q.Kinds) > 0 {
		tx = tx.Where("kind IN ?", q.Kinds)
	}
	if len(q.Skip) > 0 {
		tx = tx.Where("kind NOT IN ?", q.Skip)
	}
	if q.Source != "" {
		tx = tx.Where("source = ?", q.Source)
	}
	if q.EntityID != 0 {
		tx = tx.Where("entity_id = ?", q.EntityID)
	}
	if q.Watch != 0 {
		tx = tx.Where("data->>'watch' = ?", strconv.FormatUint(uint64(q.Watch), 10))
	}
	if q.Task != "" {
		tx = tx.Where("strpos(lower(data->>'watch_name'), ?) > 0", strings.ToLower(q.Task))
	}
	if len(q.Tools) > 0 {
		tx = tx.Where("entity_id IN (SELECT id FROM entities WHERE source IN ?)", q.Tools)
	}
	if q.Hi > 0 {
		tx = tx.Where("freq_hz BETWEEN ? AND ?", q.Lo, q.Hi)
	}
	if q.Limit <= 0 || q.Limit > 1000 {
		q.Limit = 200
	}
	var out []Event
	if err := tx.Limit(q.Limit).Find(&out).Error; err != nil {
		return nil, err
	}
	var ids []uint
	for _, e := range out {
		if e.EntityID != nil {
			ids = append(ids, *e.EntityID)
		}
	}
	if len(ids) > 0 {
		var ents []Entity
		gdb.Where("id IN ?", ids).Find(&ents)
		byID := map[uint]*Entity{}
		for i := range ents {
			byID[ents[i].ID] = &ents[i]
		}
		for i := range out {
			if out[i].EntityID != nil {
				out[i].Entity = byID[*out[i].EntityID]
			}
		}
	}
	return out, nil
}

// Count summarises events by kind since a moment.
func Count(gdb *gorm.DB, since time.Time) (map[string]int64, error) {
	var rows []struct {
		Kind string
		N    int64
	}
	if err := gdb.Raw("SELECT kind, count(*) AS n FROM events WHERE time >= ? GROUP BY kind", since).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, r := range rows {
		out[r.Kind] = r.N
	}
	return out, nil
}
