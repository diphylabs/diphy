// SPDX-License-Identifier: AGPL-3.0-or-later

// Package track turns what the decoders hear into vessels and passages: it merges
// the messages of every radio into one live picture, opens a passage when a
// station is first heard and closes it after a silence, stores positions along
// the way, and reports passages and distress beacons as Labs events.
package track

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/internal/core/events"
	"diphy/internal/core/geo"
	"diphy/internal/core/text"
	"diphy/tools/vessels/decoder"
	"diphy/tools/vessels/flag"
	"diphy/tools/vessels/model"
)

const (
	LiveFor       = 15 * time.Minute // shown while heard within this: moored ships report every 3 min, static data every 6
	PassageGap    = time.Hour        // silent this long: the passage is over
	StoreMoving   = 30 * time.Second // at most one stored position per this while moving (unless it turns)
	StoreIdle     = 10 * time.Minute // and per this while still
	saveEvery     = 30 * time.Second // open passages and vessel totals are written this often
	minMessages   = 2                // a passage needs this many messages (or a position): single decodes can be noise
	announceAfter = 2 * time.Minute  // vessel.seen once the name is known, or after this
	flushEvery    = 5 * time.Second
	turnDegrees   = 15.0
	movingKn      = 0.5
	freqHz        = 162e6 // AIS channels A and B are 161.975 and 162.025 MHz
)

// Receiver is where a radio's antenna is, for ranges and the map.
type Receiver struct {
	Radio string   `json:"radio"`
	Lat   *float64 `json:"lat"`
	Lon   *float64 `json:"lon"`
}

// Live is a station as currently heard.
type Live struct {
	MMSI        uint32    `json:"mmsi"`
	Class       string    `json:"class"` // A | B | base | aton | sar | sart | mob | epirb
	Name        string    `json:"name,omitempty"`
	Callsign    string    `json:"callsign,omitempty"`
	IMO         uint32    `json:"imo,omitempty"`
	ShipType    int       `json:"ship_type,omitempty"` // AIS code; the aid type for an aid to navigation
	TypeName    string    `json:"type_name,omitempty"`
	Group       string    `json:"group"` // what the map colours it by (ShipType), or aton
	Length      int       `json:"length,omitempty"`
	Beam        int       `json:"beam,omitempty"`
	Draught     float64   `json:"draught,omitempty"`
	Destination string    `json:"destination,omitempty"`
	ETA         string    `json:"eta,omitempty"` // MM-DD HH:MM UTC
	Status      *int      `json:"status"`
	StatusText  string    `json:"status_text,omitempty"`
	SOG         *float64  `json:"sog"`
	COG         *float64  `json:"cog"`
	Heading     *int      `json:"heading"`
	Turn        *float64  `json:"turn"`
	Lat         *float64  `json:"lat"`
	Lon         *float64  `json:"lon"`
	PosAt       time.Time `json:"pos_at"`
	RangeKm     *float64  `json:"range_km"`
	Signal      float64   `json:"signal"`   // dB, the last message
	Messages    int64     `json:"messages"` // this passage
	FirstSeen   time.Time `json:"first_seen"`
	LastSeen    time.Time `json:"last_seen"`
	Radios      []string  `json:"radios"`
	PassageID   uint      `json:"passage_id,omitempty"`
	Country     string    `json:"country,omitempty"`
	CountryCode string    `json:"country_code,omitempty"`
	Distress    bool      `json:"distress,omitempty"` // an AIS-SART, man overboard device or EPIRB
	Port        string    `json:"port,omitempty"`     // the destination's name, when it is given as a UN/LOCODE
	Notable     *Notable  `json:"notable,omitempty"`  // why it is worth a look
}

// Stats sums up the live picture.
type Stats struct {
	Ships         int     `json:"ships"`    // vessels (not base stations or aids to navigation)
	Stations      int     `json:"stations"` // everything heard
	WithPosition  int     `json:"with_position"`
	Moving        int     `json:"moving"`
	MsgRate       float64 `json:"msg_rate"`     // messages per minute, all radios
	MaxRangeKm    float64 `json:"max_range_km"` // farthest position heard now
	PassagesToday int64   `json:"passages_today"`
}

// View is what the map shows.
type View struct {
	Now       time.Time  `json:"now"`
	Receivers []Receiver `json:"receivers"`
	Vessels   []Live     `json:"vessels"`
	Stats     Stats      `json:"stats"`
}

type entry struct {
	Live
	passage   *model.Passage
	radioSeen map[string]time.Time // when each radio last heard it
	stored    time.Time            // last stored position
	storedCOG float64
	savedAt   time.Time
	savedMsgs int64     // messages already added to the vessel row
	announced bool      // vessel.seen emitted
	heardAt   time.Time // last told Labs it is still on the air (events.Heard)
	distress  bool      // vessel.distress emitted
	earlier   int       // passages before this one
	draught   float64   // reported in this passage (Draught may be from the one before)
}

// Tracker holds the live picture and writes passages and positions.
type Tracker struct {
	db *gorm.DB
	// Emit sends a Labs event (nil: none).
	Emit func(events.Event)
	// Receivers lists the radios decoding now, with their antenna locations.
	Receivers func() []Receiver
	now       func() time.Time

	mu      sync.Mutex
	live    map[uint32]*entry
	heard   map[string][]time.Time // per radio, message times of the last minute (the rate)
	pending []pendingPos
	record  record
}

type pendingPos struct {
	e *entry
	p model.Position
}

func New(db *gorm.DB) *Tracker {
	return &Tracker{db: db, now: time.Now, live: map[uint32]*entry{}, heard: map[string][]time.Time{}}
}

// Load resumes the passages that were open when the tool stopped (a restart or an
// update), so they continue instead of splitting; older ones are closed.
func (t *Tracker) Load() error {
	if t.db == nil {
		return nil
	}
	var open []model.Passage
	if err := t.db.Where("open").Find(&open).Error; err != nil {
		return err
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range open {
		p := &open[i]
		if now.Sub(p.End) > PassageGap {
			t.db.Model(p).Update("open", false)
			continue
		}
		var v model.Vessel
		known := t.db.First(&v, "mmsi = ?", p.MMSI).Error == nil
		e := newEntry(p.MMSI, p.Start, known, v)
		e.LastSeen, e.Messages, e.PassageID = p.End, p.Messages, p.ID
		e.passage, e.savedMsgs, e.savedAt, e.announced = p, p.Messages, now, true
		e.earlier = max(0, v.Passages-1) // this passage is counted already
		t.live[p.MMSI] = e
	}
	return nil
}

func newEntry(mmsi uint32, at time.Time, known bool, v model.Vessel) *entry {
	st := flag.Of(mmsi)
	e := &entry{Live: Live{MMSI: mmsi, FirstSeen: at, Country: st.Country, CountryCode: st.Code, Group: "other"},
		radioSeen: map[string]time.Time{}, storedCOG: -1}
	switch st.Kind {
	case "base", "aton":
		e.Class = st.Kind
	case "sar_aircraft":
		e.Class = "sar"
	case "sart", "mob", "epirb":
		e.Class, e.Distress = st.Kind, true
	}
	if known { // what it said about itself before: static data comes only every few minutes
		e.Name, e.Callsign, e.IMO, e.Destination = v.Name, v.Callsign, v.IMO, v.Destination
		e.Length, e.Beam, e.Draught = v.Length, v.Beam, v.Draught
		e.earlier = v.Passages
		if e.Class == "" {
			e.Class = v.Class
		}
		e.setType(v.ShipType, "")
	}
	return e
}

func (e *entry) setType(code int, aidText string) {
	if code <= 0 {
		return
	}
	e.ShipType = code
	if e.Class == "aton" {
		e.TypeName, e.Group = aidText, "aton"
		return
	}
	e.TypeName, e.Group = ShipType(code)
}

// Ingest merges a decoded message into the live picture.
func (t *Tracker) Ingest(cfg decoder.Config, m decoder.Message) {
	now := t.now()
	at := time.Unix(0, int64(m.RxTime*1e9))
	if m.RxTime <= 0 || at.After(now.Add(time.Minute)) {
		at = now
	}
	t.mu.Lock()
	_, known := t.live[m.MMSI]
	t.mu.Unlock()
	var v model.Vessel
	found := false
	if !known && t.db != nil { // read before taking the lock: the map keeps polling meanwhile
		found = t.db.First(&v, "mmsi = ?", m.MMSI).Error == nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	hs := append(t.heard[cfg.Name], at)
	for len(hs) > 0 && at.Sub(hs[0]) > time.Minute {
		hs = hs[1:]
	}
	t.heard[cfg.Name] = hs
	e := t.live[m.MMSI]
	if e == nil {
		e = newEntry(m.MMSI, at, found, v)
		t.live[m.MMSI] = e
	}
	t.merge(e, cfg, at, &m)
}

func (t *Tracker) merge(e *entry, cfg decoder.Config, at time.Time, m *decoder.Message) {
	e.Messages++
	e.radioSeen[cfg.Name] = at
	fresher := !at.Before(e.LastSeen)
	if fresher {
		e.LastSeen = at
		if m.SignalPower != nil {
			e.Signal = math.Round(*m.SignalPower*10) / 10
		}
	}
	if c := classOf(m.Type); c != "" && !e.Distress {
		e.Class = c
	}

	// What it says about itself.
	if name := clean(m.ShipName + m.Name); name != "" {
		e.Name = name
	}
	if cs := clean(m.Callsign); cs != "" {
		e.Callsign = cs
	}
	if m.IMO != nil && *m.IMO > 0 && *m.IMO < 10000000 {
		e.IMO = *m.IMO
	}
	if m.Type == 21 && m.AidType != nil {
		e.setType(*m.AidType, m.AidTypeTxt)
	} else if m.ShipType != nil {
		e.setType(*m.ShipType, "")
	}
	if m.ToBow != nil && m.ToStern != nil && *m.ToBow+*m.ToStern > 0 {
		e.Length = *m.ToBow + *m.ToStern
	}
	if m.ToPort != nil && m.ToStarboard != nil && *m.ToPort+*m.ToStarboard > 0 {
		e.Beam = *m.ToPort + *m.ToStarboard
	}
	if m.Draught != nil && *m.Draught > 0 {
		e.Draught, e.draught = *m.Draught, *m.Draught
	}
	if m.Type == 5 {
		e.Destination, e.ETA = clean(m.Destination), m.ETA()
	}

	// Where it is and how it moves.
	if fresher {
		if m.Status != nil && m.Type <= 3 {
			e.Status, e.StatusText = m.Status, m.StatusText
		}
		if v := m.SOG(); v != nil {
			e.SOG = v
		}
		if v := m.COG(); v != nil {
			e.COG = v
		}
		if v := m.TrueHeading(); v != nil {
			e.Heading = v
		}
		if m.Turn != nil && math.Abs(*m.Turn) < 127 {
			e.Turn = m.Turn
		}
	}
	if lat, lon, ok := m.Position(); ok && at.After(e.PosAt) {
		e.Lat, e.Lon, e.PosAt = &lat, &lon, at
		e.RangeKm = nil
		if cfg.Lat != nil && cfg.Lon != nil {
			r := geo.Haversine(*cfg.Lat, *cfg.Lon, lat, lon)
			e.RangeKm = &r
		}
		t.maybeStore(e)
	}
	if e.passage != nil {
		t.updatePassage(e, cfg.Name)
	}
}

// clean trims AIS text: padding '@' and spaces.
func clean(s string) string {
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "@"))
}

func (e *entry) moving() bool { return e.SOG != nil && *e.SOG >= movingKn }

// maybeStore queues a position when the last stored one is old enough, or the
// vessel turned since. Base stations and aids to navigation do not move: their
// first position is enough.
func (t *Tracker) maybeStore(e *entry) {
	due := e.stored.IsZero()
	if !due && e.Class != "base" && e.Class != "aton" {
		every := StoreIdle
		if e.moving() {
			every = StoreMoving
		}
		due = e.PosAt.Sub(e.stored) >= every
		if !due && e.moving() && e.COG != nil && e.storedCOG >= 0 {
			d := math.Abs(*e.COG - e.storedCOG)
			due = math.Min(d, 360-d) >= turnDegrees
		}
	}
	if !due {
		return
	}
	e.stored, e.storedCOG = e.PosAt, -1
	if e.COG != nil {
		e.storedCOG = *e.COG
	}
	p := model.Position{Time: e.PosAt, MMSI: e.MMSI, Lat: *e.Lat, Lon: *e.Lon, SOG: e.SOG, COG: e.COG, Heading: e.Heading,
		Status: e.Status, Signal: e.Signal}
	t.pending = append(t.pending, pendingPos{e: e, p: p})
}

func (t *Tracker) updatePassage(e *entry, radio string) {
	p := e.passage
	p.End = e.LastSeen
	p.Messages = e.Messages
	if e.Name != "" {
		p.Name = text.Truncate(e.Name, 32)
	}
	if e.Destination != "" {
		p.Destination = text.Truncate(e.Destination, 32)
	}
	if e.draught > 0 {
		p.Draught = e.draught
	}
	if e.SOG != nil && *e.SOG > p.MaxSpeedKn {
		p.MaxSpeedKn = *e.SOG
	}
	if e.RangeKm != nil && *e.RangeKm > p.MaxRangeKm {
		p.MaxRangeKm = *e.RangeKm
	}
	if p.MaxSignal == 0 || e.Signal > p.MaxSignal {
		p.MaxSignal = e.Signal
	}
	if !strings.Contains(","+p.Radios+",", ","+radio+",") {
		if p.Radios != "" {
			p.Radios += ","
		}
		p.Radios += radio
	}
}

// Run writes passages and positions until ctx ends, then once more.
func (t *Tracker) Run(ctx context.Context) {
	tk := time.NewTicker(flushEvery)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Flush(true)
			return
		case <-tk.C:
			t.Flush(false)
		}
	}
}

// Flush opens passages for new stations, writes positions and totals, and closes
// passages that went silent. The final flush (shutdown) leaves passages open, for
// Load to resume.
func (t *Tracker) Flush(final bool) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.db == nil {
		return
	}
	for mmsi, e := range t.live {
		silent := now.Sub(e.LastSeen)
		if e.passage == nil {
			if silent > LiveFor || final {
				delete(t.live, mmsi) // heard too little to count
				continue
			}
			if e.Messages < minMessages && e.Lat == nil {
				continue
			}
			t.openPassage(e)
		}
		if silent > PassageGap {
			t.closePassage(e)
			delete(t.live, mmsi)
			continue
		}
		if now.Sub(e.savedAt) >= saveEvery || final {
			t.savePassage(e)
		}
		if !e.announced && (e.Name != "" || now.Sub(e.FirstSeen) > announceAfter) {
			e.announced, e.heardAt = true, e.LastSeen
			t.emit(e, "vessel.seen", "Heard "+describe(e))
		} else if e.announced && e.LastSeen.Sub(e.heardAt) >= events.HeardEvery {
			e.heardAt = e.LastSeen
			t.emit(e, events.Heard, "")
		}
		if e.Distress && !e.distress {
			e.distress = true
			t.emit(e, "vessel.distress", fmt.Sprintf("%s transmitting%s", nameOf(e), where(e)))
		}
	}
	if len(t.pending) > 0 {
		rows := make([]model.Position, 0, len(t.pending))
		for _, pp := range t.pending {
			if pp.e.passage == nil || pp.e.passage.ID == 0 {
				continue // dropped before its passage opened
			}
			pp.p.PassageID = pp.e.passage.ID
			pp.e.passage.Positions++
			rows = append(rows, pp.p)
		}
		t.pending = t.pending[:0]
		if len(rows) > 0 {
			if err := t.db.CreateInBatches(&rows, 500).Error; err != nil {
				slog.Error("store vessel positions", "err", err)
			}
		}
	}
}

func (t *Tracker) openPassage(e *entry) {
	p := &model.Passage{MMSI: e.MMSI, Start: e.FirstSeen, End: e.LastSeen, Open: true}
	e.passage = p
	for r := range e.radioSeen {
		t.updatePassage(e, r)
	}
	if err := t.db.Create(p).Error; err != nil {
		slog.Error("store passage", "mmsi", e.MMSI, "err", err)
		return
	}
	e.PassageID = p.ID
	t.saveVessel(e, 1)
	e.savedAt = t.now()
}

func (t *Tracker) savePassage(e *entry) {
	e.savedAt = t.now()
	if e.passage.ID == 0 {
		return
	}
	if err := t.db.Save(e.passage).Error; err != nil {
		slog.Error("update passage", "mmsi", e.MMSI, "err", err)
	}
	t.saveVessel(e, 0)
}

func (t *Tracker) closePassage(e *entry) {
	p := e.passage
	p.Open = false
	t.savePassage(e)
	if e.announced {
		sum := fmt.Sprintf("%s out of range after %s", nameOf(e), text.Duration(p.End.Sub(p.Start).Round(time.Minute)))
		if p.MaxRangeKm > 0 {
			sum += fmt.Sprintf(", up to %.0f km away", p.MaxRangeKm)
		}
		t.emit(e, "vessel.gone", sum)
	}
}

// saveVessel upserts the vessel row with the messages since the last save.
func (t *Tracker) saveVessel(e *entry, newPassages int) {
	v := model.Vessel{MMSI: e.MMSI, Class: e.Class, Name: text.Truncate(e.Name, 32), Callsign: text.Truncate(e.Callsign, 8), IMO: e.IMO,
		ShipType: e.ShipType, Length: e.Length, Beam: e.Beam, Draught: e.Draught, Destination: text.Truncate(e.Destination, 32),
		FirstSeen: e.FirstSeen, LastSeen: e.LastSeen, Passages: newPassages, Messages: e.Messages - e.savedMsgs}
	if p := e.passage; p != nil {
		v.MaxRangeKm = p.MaxRangeKm
	}
	keep := func(col string) clause.Expr { // a new value when there is one, else the stored one
		return gorm.Expr(fmt.Sprintf("coalesce(nullif(excluded.%[1]s, ''), vessels.%[1]s)", col))
	}
	keepN := func(col string) clause.Expr {
		return gorm.Expr(fmt.Sprintf("CASE WHEN excluded.%[1]s > 0 THEN excluded.%[1]s ELSE vessels.%[1]s END", col))
	}
	err := t.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "mmsi"}},
		DoUpdates: clause.Assignments(map[string]any{
			"class": keep("class"), "name": keep("name"), "callsign": keep("callsign"), "destination": keep("destination"),
			"imo": keepN("imo"), "ship_type": keepN("ship_type"), "length": keepN("length"), "beam": keepN("beam"), "draught": keepN("draught"),
			"last_seen":    gorm.Expr("greatest(vessels.last_seen, excluded.last_seen)"),
			"passages":     gorm.Expr("vessels.passages + excluded.passages"),
			"messages":     gorm.Expr("vessels.messages + excluded.messages"),
			"max_range_km": gorm.Expr("greatest(vessels.max_range_km, excluded.max_range_km)"),
		}),
	}).Create(&v).Error
	if err != nil {
		slog.Error("store vessel", "mmsi", e.MMSI, "err", err)
		return
	}
	e.savedMsgs = e.Messages
}

func (t *Tracker) emit(e *entry, kind, summary string) {
	if t.Emit == nil {
		return
	}
	attrs := map[string]any{"service": "maritime", "mode": "AIS", "mmsi": fmt.Sprint(e.MMSI), "class": e.Class}
	for k, v := range map[string]string{"callsign": e.Callsign, "ship_type": e.TypeName, "country": e.Country, "destination": e.Destination} {
		if v != "" {
			attrs[k] = v
		}
	}
	if e.IMO > 0 {
		attrs["imo"] = fmt.Sprint(e.IMO)
	}
	if e.Length > 0 {
		attrs["length_m"] = e.Length
	}
	data := map[string]any{"mmsi": e.MMSI, "name": e.Name, "class": e.Class, "messages": e.Messages}
	if p := e.passage; p != nil {
		data["passage_id"] = p.ID
		data["max_range_km"] = math.Round(p.MaxRangeKm*10) / 10
	}
	if e.Lat != nil {
		data["lat"], data["lon"] = *e.Lat, *e.Lon
	}
	if e.SOG != nil {
		data["sog"] = *e.SOG
	}
	t.Emit(events.Event{
		Time: e.LastSeen, Kind: kind, Source: "vessels", FreqHz: freqHz, LevelDb: e.Signal,
		Summary: text.Truncate(summary, 255), Data: events.JSON(data),
		Entity: &events.Entity{Kind: "vessel", Key: fmt.Sprintf("ais/mmsi/%d", e.MMSI), Name: text.Truncate(nameOf(e), 128), Source: "vessels",
			FreqHz: freqHz, Attrs: events.JSON(attrs), FirstSeen: e.FirstSeen, LastSeen: e.LastSeen},
	})
}

// View returns the stations heard within LiveFor, nearest first.
func (t *Tracker) View() View {
	now := t.now()
	t.readRecord(now)
	v := View{Now: now, Receivers: []Receiver{}, Vessels: []Live{}}
	if t.Receivers != nil {
		v.Receivers = append(v.Receivers, t.Receivers()...)
	}
	t.mu.Lock()
	for _, hs := range t.heard {
		for _, at := range hs {
			if now.Sub(at) <= time.Minute {
				v.Stats.MsgRate++
			}
		}
	}
	for _, e := range t.live {
		if now.Sub(e.LastSeen) > LiveFor {
			continue
		}
		l := e.Live
		l.Radios = make([]string, 0, len(e.radioSeen))
		for r, at := range e.radioSeen {
			if now.Sub(at) <= LiveFor {
				l.Radios = append(l.Radios, r)
			}
		}
		sort.Strings(l.Radios)
		l.Port, l.Notable = Port(l.Destination), notableOf(e, t.record, now, t.pilotAlongside(e))
		v.Vessels = append(v.Vessels, l)
		if l.Class != "base" && l.Class != "aton" {
			v.Stats.Ships++
			if e.moving() {
				v.Stats.Moving++
			}
		}
		if l.Lat != nil {
			v.Stats.WithPosition++
		}
		if l.RangeKm != nil && *l.RangeKm > v.Stats.MaxRangeKm {
			v.Stats.MaxRangeKm = *l.RangeKm
		}
	}
	t.mu.Unlock()
	v.Stats.Stations = len(v.Vessels)
	sort.Slice(v.Vessels, func(i, j int) bool {
		a, b := v.Vessels[i], v.Vessels[j]
		if (a.RangeKm == nil) != (b.RangeKm == nil) {
			return a.RangeKm != nil
		}
		if a.RangeKm != nil && *a.RangeKm != *b.RangeKm {
			return *a.RangeKm < *b.RangeKm
		}
		return a.MMSI < b.MMSI
	})
	if t.db != nil {
		y, m, d := now.Date()
		t.db.Model(&model.Passage{}).Where("start >= ?", time.Date(y, m, d, 0, 0, 0, 0, now.Location())).Count(&v.Stats.PassagesToday)
	}
	return v
}

// LiveOf returns one station as currently heard.
func (t *Tracker) LiveOf(mmsi uint32) (Live, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.live[mmsi]
	if e == nil || t.now().Sub(e.LastSeen) > LiveFor {
		return Live{}, false
	}
	l := e.Live
	l.Port, l.Notable = Port(l.Destination), notableOf(e, t.record, t.now(), t.pilotAlongside(e))
	return l, true
}

// Pending returns the positions of a passage not written yet (the tail of a live track).
func (t *Tracker) Pending(passageID uint) []model.Position {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []model.Position
	for _, pp := range t.pending {
		if pp.e.passage != nil && pp.e.passage.ID == passageID {
			p := pp.p
			p.PassageID = passageID
			out = append(out, p)
		}
	}
	return out
}

// DropRadio forgets a radio's message rate (it was handed to another tool).
func (t *Tracker) DropRadio(name string) {
	t.mu.Lock()
	delete(t.heard, name)
	t.mu.Unlock()
}

// ---------------------------------------------------------------- helpers

// NameOf is how a station is called: its name, or what it is and its MMSI.
func NameOf(l Live) string {
	if l.Name != "" {
		return l.Name
	}
	id := fmt.Sprintf("%09d", l.MMSI)
	switch l.Class {
	case "base":
		return "Base station " + id
	case "aton":
		return "Aid to navigation " + id
	case "sart":
		return "AIS-SART " + id
	case "mob":
		return "Man overboard " + id
	case "epirb":
		return "EPIRB " + id
	case "sar":
		return "SAR aircraft " + id
	}
	return "MMSI " + id
}

func nameOf(e *entry) string { return NameOf(e.Live) }

func describe(e *entry) string {
	s := nameOf(e)
	var extra []string
	if e.TypeName != "" {
		extra = append(extra, e.TypeName)
	} else if e.Class == "base" {
		extra = append(extra, "AIS base station")
	}
	if e.Length > 0 {
		extra = append(extra, fmt.Sprintf("%d m", e.Length))
	}
	if e.Country != "" && e.Class != "aton" && e.Class != "base" {
		extra = append(extra, e.Country)
	}
	if e.Destination != "" {
		extra = append(extra, "to "+e.Destination)
	}
	if e.RangeKm != nil {
		extra = append(extra, fmt.Sprintf("%.0f km away", *e.RangeKm))
	}
	if len(extra) > 0 {
		s += " (" + strings.Join(extra, ", ") + ")"
	}
	return s
}

func where(e *entry) string {
	if e.Lat == nil {
		return ""
	}
	s := fmt.Sprintf(" at %.4f, %.4f", *e.Lat, *e.Lon)
	if e.RangeKm != nil {
		s += fmt.Sprintf(", %.0f km away", *e.RangeKm)
	}
	return s
}
