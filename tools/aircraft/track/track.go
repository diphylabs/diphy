// SPDX-License-Identifier: AGPL-3.0-or-later

// Package track turns what the decoders hear into aircraft and flights: it merges
// the snapshots of every radio into one live picture, opens a flight when an
// aircraft is first heard and closes it after a silence, stores positions along
// the way, and reports flights and emergencies as Labs events.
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
	"diphy/tools/aircraft/acdb"
	"diphy/tools/aircraft/decoder"
	"diphy/tools/aircraft/model"
)

const (
	LiveFor     = 60 * time.Second // shown on the map while heard within this
	FlightGap   = 10 * time.Minute // silent this long: the flight is over
	StoreEvery  = 10 * time.Second // at most one stored position per aircraft per this (unless it turns or climbs)
	saveEvery   = 30 * time.Second // open flights and aircraft totals are written this often
	minMessages = 3                // a flight needs this many messages (or a position): single decodes can be noise
	rateWindow  = 10 * time.Second // message rate smoothing
	flushEvery  = 5 * time.Second
	turnDegrees = 20.0
	climbFt     = 1000
)

// Receiver is where a radio's antenna is, for ranges and the map.
type Receiver struct {
	Radio string   `json:"radio"`
	Lat   *float64 `json:"lat"`
	Lon   *float64 `json:"lon"`
}

// Live is an aircraft as currently heard.
type Live struct {
	Hex          string    `json:"hex"`
	Callsign     string    `json:"callsign,omitempty"`
	Registration string    `json:"registration,omitempty"`
	TypeCode     string    `json:"type_code,omitempty"`
	TypeDesc     string    `json:"type_desc,omitempty"`
	WTC          string    `json:"wtc,omitempty"`
	TypeName     string    `json:"type_name,omitempty"`
	Country      string    `json:"country,omitempty"`
	Operator     string    `json:"operator,omitempty"`
	Category     string    `json:"category,omitempty"`
	Squawk       string    `json:"squawk,omitempty"`
	Emergency    string    `json:"emergency,omitempty"`
	Source       string    `json:"source,omitempty"` // adsb_icao, mode_s, tisb_icao, ...
	AltFt        *int      `json:"alt_ft"`
	Ground       bool      `json:"ground,omitempty"`
	GS           *float64  `json:"gs"`
	Track        *float64  `json:"track"`
	VRate        *int      `json:"vrate"` // ft/min
	Lat          *float64  `json:"lat"`
	Lon          *float64  `json:"lon"`
	PosAt        time.Time `json:"pos_at"`
	RangeKm      *float64  `json:"range_km"`
	RSSI         float64   `json:"rssi"`
	Messages     int64     `json:"messages"` // this flight
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `json:"last_seen"`
	Radios       []string  `json:"radios"`
	FlightID     uint      `json:"flight_id,omitempty"`
}

// Stats sums up the live picture.
type Stats struct {
	Aircraft     int     `json:"aircraft"`
	WithPosition int     `json:"with_position"`
	MsgRate      float64 `json:"msg_rate"`     // messages per second, all radios
	MaxRangeKm   float64 `json:"max_range_km"` // farthest position heard now
	FlightsToday int64   `json:"flights_today"`
}

// View is what the map shows.
type View struct {
	Now       time.Time  `json:"now"`
	Receivers []Receiver `json:"receivers"`
	Aircraft  []Live     `json:"aircraft"`
	Stats     Stats      `json:"stats"`
}

type entry struct {
	Live
	flight      *model.Flight
	radioMsgs   map[string]int64     // dump1090's per-aircraft counter, per radio (to count deltas)
	radioSeen   map[string]time.Time // when each radio last heard it
	stored      time.Time            // last stored position
	storedTrack float64
	storedAlt   int
	savedAt     time.Time
	savedMsgs   int64     // messages already added to the aircraft row
	announced   bool      // aircraft.seen emitted
	heardAt     time.Time // last told Labs it is still on the air (events.Heard)
	emergency   bool      // aircraft.emergency emitted
}

type radioState struct {
	rcv      Receiver
	messages int64
	at       float64
	rate     float64
}

// Tracker holds the live picture and writes flights and positions.
type Tracker struct {
	db   *gorm.DB
	acdb *acdb.DB
	// Emit sends a Labs event (nil: none).
	Emit func(events.Event)
	now  func() time.Time

	mu      sync.Mutex
	live    map[string]*entry
	radios  map[string]*radioState
	pending []pendingPos
}

type pendingPos struct {
	e *entry
	p model.Position
}

func New(db *gorm.DB, ac *acdb.DB) *Tracker {
	return &Tracker{db: db, acdb: ac, now: time.Now, live: map[string]*entry{}, radios: map[string]*radioState{}}
}

// Load resumes the flights that were open when the tool stopped (a restart or an
// update), so they continue instead of splitting; older ones are closed.
func (t *Tracker) Load() error {
	if t.db == nil {
		return nil
	}
	var open []model.Flight
	if err := t.db.Where("open").Find(&open).Error; err != nil {
		return err
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range open {
		f := &open[i]
		if now.Sub(f.End) > FlightGap {
			t.db.Model(f).Update("open", false)
			continue
		}
		e := &entry{Live: Live{Hex: f.Hex, Callsign: f.Callsign, Squawk: f.Squawk, FirstSeen: f.Start, LastSeen: f.End,
			Messages: f.Messages, FlightID: f.ID}, flight: f, radioMsgs: map[string]int64{}, radioSeen: map[string]time.Time{},
			savedMsgs: f.Messages, savedAt: now, announced: true, emergency: f.Emergency != ""}
		t.identify(e)
		t.setOperator(e)
		t.live[f.Hex] = e
	}
	return nil
}

// Ingest merges a radio's snapshot into the live picture.
func (t *Tracker) Ingest(cfg decoder.Config, snap decoder.Snapshot) {
	at := time.Unix(0, int64(snap.Now*1e9))
	t.mu.Lock()
	defer t.mu.Unlock()
	rs := t.radios[cfg.Name]
	if rs == nil {
		rs = &radioState{}
		t.radios[cfg.Name] = rs
	}
	rs.rcv = Receiver{Radio: cfg.Name, Lat: cfg.Lat, Lon: cfg.Lon}
	if rs.at > 0 && snap.Now > rs.at && snap.Messages >= rs.messages {
		inst := float64(snap.Messages-rs.messages) / (snap.Now - rs.at)
		a := math.Min(1, (snap.Now-rs.at)/rateWindow.Seconds())
		rs.rate += a * (inst - rs.rate)
	}
	rs.messages, rs.at = snap.Messages, snap.Now

	for i := range snap.Aircraft {
		a := &snap.Aircraft[i]
		if a.Hex == "" || a.Seen > LiveFor.Seconds() {
			continue
		}
		t.merge(cfg, at, a)
	}
}

func (t *Tracker) merge(cfg decoder.Config, at time.Time, a *decoder.Aircraft) {
	hex := strings.ToUpper(a.Hex)
	seen := at.Add(-time.Duration(a.Seen * float64(time.Second)))
	e := t.live[hex]
	if e == nil {
		e = &entry{Live: Live{Hex: hex, FirstSeen: seen}, radioMsgs: map[string]int64{}, radioSeen: map[string]time.Time{}}
		t.identify(e)
		t.live[hex] = e
	}
	// Messages: dump1090 counts per aircraft since it started; add what is new.
	prev, had := e.radioMsgs[cfg.Name]
	switch {
	case !had || a.Messages < prev: // first report, or dump1090 restarted
		e.Messages += a.Messages
	default:
		e.Messages += a.Messages - prev
	}
	e.radioMsgs[cfg.Name] = a.Messages
	e.radioSeen[cfg.Name] = seen

	fresher := !seen.Before(e.LastSeen)
	if fresher {
		e.LastSeen = seen
		e.RSSI = a.RSSI
		if a.Type != "" {
			e.Source = a.Type
		}
	}
	if cs := strings.TrimSpace(a.Flight); cs != "" && cs != e.Callsign && (fresher || e.Callsign == "") {
		e.Callsign = cs
		t.setOperator(e)
	}
	if a.Squawk != "" && (fresher || e.Squawk == "") {
		e.Squawk = a.Squawk
	}
	if a.Category != "" {
		e.Category = a.Category
	}
	if fresher {
		e.Emergency = ""
		if a.Emergency != "" && a.Emergency != "none" {
			e.Emergency = a.Emergency
		}
		if a.AltBaro.Ft != nil || a.AltBaro.Ground {
			e.AltFt, e.Ground = a.AltBaro.Ft, a.AltBaro.Ground
		}
		if a.GS != nil {
			e.GS = a.GS
		}
		if a.Track != nil {
			e.Track = a.Track
		}
		if a.BaroRate != nil {
			e.VRate = a.BaroRate
		} else if a.GeomRate != nil {
			e.VRate = a.GeomRate
		}
	}
	if a.Lat != nil && a.Lon != nil && a.SeenPos != nil {
		posAt := at.Add(-time.Duration(*a.SeenPos * float64(time.Second)))
		if posAt.After(e.PosAt) {
			e.Lat, e.Lon, e.PosAt = a.Lat, a.Lon, posAt
			e.RangeKm = nil
			if cfg.Lat != nil && cfg.Lon != nil {
				r := Haversine(*cfg.Lat, *cfg.Lon, *a.Lat, *a.Lon)
				e.RangeKm = &r
			}
			t.maybeStore(e, a)
		}
	}
	if e.flight != nil {
		t.updateFlight(e, cfg.Name)
	}
}

// identify fills in what the aircraft database knows about the address.
func (t *Tracker) identify(e *entry) {
	in, _ := t.acdb.Lookup(e.Hex)
	e.Registration, e.TypeCode, e.TypeDesc, e.WTC = in.Registration, in.TypeCode, in.TypeDesc, in.WTC
	e.TypeName, e.Country = in.TypeName, in.Country
}

// setOperator names the airline behind the callsign, if it is an airline's.
func (t *Tracker) setOperator(e *entry) {
	op, _ := t.acdb.Operator(e.Callsign)
	e.Operator = op.Name
}

// maybeStore queues a position when the last stored one is old enough, or the
// aircraft turned or climbed since.
func (t *Tracker) maybeStore(e *entry, a *decoder.Aircraft) {
	alt := 0
	if e.AltFt != nil {
		alt = *e.AltFt
	}
	trk := -1.0
	if e.Track != nil {
		trk = *e.Track
	}
	due := e.PosAt.Sub(e.stored) >= StoreEvery
	if !due && !e.stored.IsZero() && trk >= 0 {
		d := math.Abs(trk - e.storedTrack)
		due = math.Min(d, 360-d) >= turnDegrees || absInt(alt-e.storedAlt) >= climbFt
	}
	if !due {
		return
	}
	e.stored, e.storedTrack, e.storedAlt = e.PosAt, trk, alt
	p := model.Position{Time: e.PosAt, Hex: e.Hex, Lat: *e.Lat, Lon: *e.Lon, AltFt: e.AltFt, GS: e.GS, Track: e.Track, RSSI: a.RSSI}
	t.pending = append(t.pending, pendingPos{e: e, p: p})
}

func (t *Tracker) updateFlight(e *entry, radio string) {
	f := e.flight
	f.End = e.LastSeen
	f.Messages = e.Messages
	if e.Callsign != "" {
		f.Callsign, f.Operator = e.Callsign, e.Operator
	}
	if e.Squawk != "" {
		f.Squawk = e.Squawk
	}
	if e.AltFt != nil {
		if f.MinAltFt == nil || *e.AltFt < *f.MinAltFt {
			v := *e.AltFt
			f.MinAltFt = &v
		}
		if f.MaxAltFt == nil || *e.AltFt > *f.MaxAltFt {
			v := *e.AltFt
			f.MaxAltFt = &v
		}
	}
	if e.RangeKm != nil && *e.RangeKm > f.MaxRangeKm {
		f.MaxRangeKm = *e.RangeKm
	}
	if f.MaxRSSI == 0 || e.RSSI > f.MaxRSSI {
		f.MaxRSSI = e.RSSI
	}
	if !strings.Contains(","+f.Radios+",", ","+radio+",") {
		if f.Radios != "" {
			f.Radios += ","
		}
		f.Radios += radio
	}
}

// emergencyOf names an emergency: the transponder's emergency status, or one of
// the emergency squawks.
func emergencyOf(e *entry) string {
	if e.Emergency != "" {
		return e.Emergency
	}
	switch e.Squawk {
	case "7500":
		return "hijack (7500)"
	case "7600":
		return "radio failure (7600)"
	case "7700":
		return "emergency (7700)"
	}
	return ""
}

// Run writes flights and positions until ctx ends, then once more.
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

// Flush opens flights for new aircraft, writes positions and totals, and closes
// flights that went silent. The final flush (shutdown) leaves flights open, for
// Load to resume.
func (t *Tracker) Flush(final bool) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.db == nil {
		return
	}
	for hex, e := range t.live {
		silent := now.Sub(e.LastSeen)
		if e.flight == nil {
			if silent > LiveFor || final {
				delete(t.live, hex) // heard too little to count
				continue
			}
			if e.Messages < minMessages && e.Lat == nil {
				continue
			}
			t.openFlight(e)
		}
		if silent > FlightGap {
			t.closeFlight(e)
			delete(t.live, hex)
			continue
		}
		if now.Sub(e.savedAt) >= saveEvery || final {
			t.saveFlight(e)
		}
		if !e.announced && (e.Callsign != "" || now.Sub(e.FirstSeen) > 30*time.Second) {
			e.announced, e.heardAt = true, e.LastSeen
			t.emit(e, "aircraft.seen", "Heard "+describe(e))
		} else if e.announced && e.LastSeen.Sub(e.heardAt) >= events.HeardEvery {
			e.heardAt = e.LastSeen
			t.emit(e, events.Heard, "")
		}
		if em := emergencyOf(e); em != "" && !e.emergency {
			e.emergency = true
			e.flight.Emergency = truncate(em, 16)
			t.emit(e, "aircraft.emergency", fmt.Sprintf("%s: %s", nameOf(e), em))
		}
	}
	if len(t.pending) > 0 {
		rows := make([]model.Position, 0, len(t.pending))
		for _, pp := range t.pending {
			if pp.e.flight == nil || pp.e.flight.ID == 0 {
				continue // dropped before its flight opened
			}
			pp.p.FlightID = pp.e.flight.ID
			pp.e.flight.Positions++
			rows = append(rows, pp.p)
		}
		t.pending = t.pending[:0]
		if len(rows) > 0 {
			if err := t.db.CreateInBatches(&rows, 500).Error; err != nil {
				slog.Error("store aircraft positions", "err", err)
			}
		}
	}
}

func (t *Tracker) openFlight(e *entry) {
	f := &model.Flight{Hex: e.Hex, Start: e.FirstSeen, End: e.LastSeen, Open: true}
	e.flight = f
	for r := range e.radioSeen {
		t.updateFlight(e, r)
	}
	if err := t.db.Create(f).Error; err != nil {
		slog.Error("store flight", "hex", e.Hex, "err", err)
		return
	}
	e.FlightID = f.ID
	t.saveAircraft(e, 1)
	e.savedAt = t.now()
}

func (t *Tracker) saveFlight(e *entry) {
	e.savedAt = t.now()
	if e.flight.ID == 0 {
		return
	}
	if err := t.db.Save(e.flight).Error; err != nil {
		slog.Error("update flight", "hex", e.Hex, "err", err)
	}
	t.saveAircraft(e, 0)
}

func (t *Tracker) closeFlight(e *entry) {
	f := e.flight
	f.Open = false
	t.saveFlight(e)
	if e.announced {
		mins := f.End.Sub(f.Start).Round(time.Minute)
		sum := fmt.Sprintf("%s out of range after %s", nameOf(e), fmtDuration(mins))
		if f.MaxRangeKm > 0 {
			sum += fmt.Sprintf(", up to %.0f km away", f.MaxRangeKm)
		}
		t.emit(e, "aircraft.gone", sum)
	}
}

// saveAircraft upserts the aircraft row with the messages since the last save.
func (t *Tracker) saveAircraft(e *entry, newFlights int) {
	a := model.Aircraft{Hex: e.Hex, Registration: e.Registration, TypeCode: e.TypeCode, TypeDesc: e.TypeDesc, WTC: e.WTC,
		TypeName: e.TypeName, Country: e.Country, Callsign: e.Callsign, Category: e.Category, FirstSeen: e.FirstSeen, LastSeen: e.LastSeen, Flights: newFlights,
		Messages: e.Messages - e.savedMsgs}
	if f := e.flight; f != nil {
		if f.MaxAltFt != nil {
			a.MaxAltFt = *f.MaxAltFt
		}
		a.MaxRangeKm = f.MaxRangeKm
	}
	err := t.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "hex"}},
		DoUpdates: clause.Assignments(map[string]any{
			"registration": gorm.Expr("coalesce(nullif(excluded.registration, ''), aircraft.registration)"),
			"type_code":    gorm.Expr("coalesce(nullif(excluded.type_code, ''), aircraft.type_code)"),
			"type_desc":    gorm.Expr("coalesce(nullif(excluded.type_desc, ''), aircraft.type_desc)"),
			"wtc":          gorm.Expr("coalesce(nullif(excluded.wtc, ''), aircraft.wtc)"),
			"type_name":    gorm.Expr("coalesce(nullif(excluded.type_name, ''), aircraft.type_name)"),
			"country":      gorm.Expr("coalesce(nullif(excluded.country, ''), aircraft.country)"),
			"callsign":     gorm.Expr("coalesce(nullif(excluded.callsign, ''), aircraft.callsign)"),
			"category":     gorm.Expr("coalesce(nullif(excluded.category, ''), aircraft.category)"),
			"last_seen":    gorm.Expr("greatest(aircraft.last_seen, excluded.last_seen)"),
			"flights":      gorm.Expr("aircraft.flights + excluded.flights"),
			"messages":     gorm.Expr("aircraft.messages + excluded.messages"),
			"max_alt_ft":   gorm.Expr("greatest(aircraft.max_alt_ft, excluded.max_alt_ft)"),
			"max_range_km": gorm.Expr("greatest(aircraft.max_range_km, excluded.max_range_km)"),
		}),
	}).Create(&a).Error
	if err != nil {
		slog.Error("store aircraft", "hex", e.Hex, "err", err)
		return
	}
	e.savedMsgs = e.Messages
}

func (t *Tracker) emit(e *entry, kind, summary string) {
	if t.Emit == nil {
		return
	}
	attrs := map[string]any{"callsign": e.Callsign, "category": e.Category}
	for k, v := range map[string]string{"registration": e.Registration, "type_code": e.TypeCode, "type_desc": e.TypeDesc, "wtc": e.WTC,
		"type_name": e.TypeName, "country": e.Country, "operator": e.Operator} {
		if v != "" {
			attrs[k] = v
		}
	}
	data := map[string]any{"hex": e.Hex, "callsign": e.Callsign, "squawk": e.Squawk, "messages": e.Messages}
	if e.flight != nil {
		data["flight_id"] = e.flight.ID
		data["max_range_km"] = math.Round(e.flight.MaxRangeKm*10) / 10
	}
	if e.AltFt != nil {
		data["alt_ft"] = *e.AltFt
	}
	if e.Lat != nil {
		data["lat"], data["lon"] = *e.Lat, *e.Lon
	}
	t.Emit(events.Event{
		Time: e.LastSeen, Kind: kind, Source: "aircraft", FreqHz: 1090e6, LevelDb: e.RSSI,
		Summary: truncate(summary, 255), Data: events.JSON(data),
		Entity: &events.Entity{Kind: "aircraft", Key: "adsb/icao/" + e.Hex, Name: truncate(nameOf(e), 128), Source: "aircraft",
			FreqHz: 1090e6, Attrs: events.JSON(attrs), FirstSeen: e.FirstSeen, LastSeen: e.LastSeen},
	})
}

// View returns the aircraft heard within LiveFor, nearest first.
func (t *Tracker) View() View {
	now := t.now()
	t.mu.Lock()
	v := View{Now: now, Receivers: []Receiver{}, Aircraft: []Live{}}
	names := make([]string, 0, len(t.radios))
	for n := range t.radios {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		rs := t.radios[n]
		if now.Sub(time.Unix(0, int64(rs.at*1e9))) > LiveFor {
			continue
		}
		v.Receivers = append(v.Receivers, rs.rcv)
		v.Stats.MsgRate += rs.rate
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
		if now.Sub(l.PosAt) > LiveFor {
			l.Lat, l.Lon, l.RangeKm = nil, nil, nil
		}
		v.Aircraft = append(v.Aircraft, l)
		if l.Lat != nil {
			v.Stats.WithPosition++
		}
		if l.RangeKm != nil && *l.RangeKm > v.Stats.MaxRangeKm {
			v.Stats.MaxRangeKm = *l.RangeKm
		}
	}
	t.mu.Unlock()
	v.Stats.Aircraft = len(v.Aircraft)
	v.Stats.MsgRate = math.Round(v.Stats.MsgRate*10) / 10
	sort.Slice(v.Aircraft, func(i, j int) bool {
		a, b := v.Aircraft[i], v.Aircraft[j]
		if (a.RangeKm == nil) != (b.RangeKm == nil) {
			return a.RangeKm != nil
		}
		if a.RangeKm != nil && *a.RangeKm != *b.RangeKm {
			return *a.RangeKm < *b.RangeKm
		}
		return a.Hex < b.Hex
	})
	if t.db != nil {
		y, m, d := now.Date()
		t.db.Model(&model.Flight{}).Where("start >= ?", time.Date(y, m, d, 0, 0, 0, 0, now.Location())).Count(&v.Stats.FlightsToday)
	}
	return v
}

// LiveOf returns one aircraft as currently heard.
func (t *Tracker) LiveOf(hex string) (Live, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.live[strings.ToUpper(hex)]
	if e == nil {
		return Live{}, false
	}
	return e.Live, true
}

// Pending returns the positions of a flight not written yet (the tail of a live track).
func (t *Tracker) Pending(flightID uint) []model.Position {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []model.Position
	for _, pp := range t.pending {
		if pp.e.flight != nil && pp.e.flight.ID == flightID {
			p := pp.p
			p.FlightID = flightID
			out = append(out, p)
		}
	}
	return out
}

// DropRadio forgets a radio's receiver (it was handed to another tool).
func (t *Tracker) DropRadio(name string) {
	t.mu.Lock()
	delete(t.radios, name)
	t.mu.Unlock()
}

// ---------------------------------------------------------------- helpers

// Haversine is the great-circle distance in km.
func Haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371.0
	rad := math.Pi / 180
	dLat, dLon := (lat2-lat1)*rad, (lon2-lon1)*rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(a)))
}

func nameOf(e *entry) string {
	switch {
	case e.Callsign != "":
		return e.Callsign
	case e.Registration != "":
		return e.Registration
	}
	return e.Hex
}

func describe(e *entry) string {
	s := nameOf(e)
	var extra []string
	if e.Callsign != "" && e.Registration != "" {
		extra = append(extra, e.Registration)
	}
	if e.TypeCode != "" {
		extra = append(extra, e.TypeCode)
	}
	if e.Ground {
		extra = append(extra, "on the ground")
	} else if e.AltFt != nil {
		extra = append(extra, fmt.Sprintf("%d ft", *e.AltFt))
	}
	if e.RangeKm != nil {
		extra = append(extra, fmt.Sprintf("%.0f km away", *e.RangeKm))
	}
	if len(extra) > 0 {
		s += " (" + strings.Join(extra, ", ") + ")"
	}
	return s
}

func fmtDuration(d time.Duration) string {
	if d < time.Minute {
		return "less than a minute"
	}
	h, m := int(d.Hours()), int(d.Minutes())%60
	if h == 0 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", h, m)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
