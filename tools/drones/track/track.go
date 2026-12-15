// SPDX-License-Identifier: AGPL-3.0-or-later

// Package track turns the Remote ID messages the radios hear into drones and
// flights: it merges a drone's messages (who it is, where it is, where its pilot
// is) into one live picture, opens a flight when a drone is first heard and
// closes it after a silence, stores its track, and reports flights and
// emergencies as Labs events.
//
// Over Bluetooth LE each advertisement carries one message, so a drone's Basic
// ID, Location, System and Operator ID arrive separately, tied together by the
// advertiser's address. A drone is known by its address until its Basic ID
// comes, then by its ID; a drone that changes address is recognised by its ID.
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
	"diphy/tools/drones/decoder"
	"diphy/tools/drones/model"
	"diphy/tools/drones/odid"
)

const (
	LiveFor     = 2 * time.Minute  // shown while heard within this
	FlightGap   = 5 * time.Minute  // silent this long: the flight is over
	StoreEvery  = 2 * time.Second  // at most one stored position per this while it moves ...
	StoreStill  = 30 * time.Second // ... and per this while it hovers or stands (or when its status changes)
	idWait      = 30 * time.Second // a flight opens once the drone's ID is known, or after this
	minMessages = 3                // a flight needs this many messages: a single decode is not a drone
	saveEvery   = 30 * time.Second
	flushEvery  = 5 * time.Second
	movingMS    = 0.5 // m/s
)

// Receiver is where a radio's antenna is, for ranges and the map.
type Receiver struct {
	Radio string   `json:"radio"`
	Lat   *float64 `json:"lat"`
	Lon   *float64 `json:"lon"`
}

// Live is a drone as currently heard.
type Live struct {
	Key          string    `json:"key"`
	UASID        string    `json:"uas_id,omitempty"`
	IDType       string    `json:"id_type,omitempty"` // what the ID is: Serial number, Registration ...
	UAType       string    `json:"ua_type,omitempty"` // Multirotor or helicopter, Aeroplane ...
	Registration string    `json:"registration,omitempty"`
	OperatorID   string    `json:"operator_id,omitempty"`
	Description  string    `json:"description,omitempty"`
	ClassEU      string    `json:"class_eu,omitempty"`
	Address      string    `json:"address"`
	Status       string    `json:"status,omitempty"` // Airborne, On the ground, Emergency ...
	Emergency    bool      `json:"emergency,omitempty"`
	Lat          *float64  `json:"lat"`
	Lon          *float64  `json:"lon"`
	AltGeo       *float64  `json:"alt_geo"`
	AltBaro      *float64  `json:"alt_baro"`
	Height       *float64  `json:"height"`
	HeightRef    string    `json:"height_ref,omitempty"` // takeoff | ground
	Speed        *float64  `json:"speed"`
	Course       *float64  `json:"course"`
	VSpeed       *float64  `json:"vspeed"`
	HAccuracy    float64   `json:"h_accuracy,omitempty"` // m
	PosAt        time.Time `json:"pos_at"`
	PilotLat     *float64  `json:"pilot_lat"`
	PilotLon     *float64  `json:"pilot_lon"`
	PilotType    string    `json:"pilot_type,omitempty"` // takeoff point | live | fixed
	PilotKm      *float64  `json:"pilot_km"`             // drone to pilot
	RangeKm      *float64  `json:"range_km"`             // receiver to drone
	PilotRangeKm *float64  `json:"pilot_range_km"`       // receiver to pilot
	RSSI         float64   `json:"rssi"`                 // dBFS, the last advertisement
	SNR          float64   `json:"snr"`
	Messages     int64     `json:"messages"` // this flight
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `json:"last_seen"`
	Radios       []string  `json:"radios"`
	FlightID     uint      `json:"flight_id,omitempty"`
}

// Stats sums up the live picture.
type Stats struct {
	Drones       int     `json:"drones"`
	Airborne     int     `json:"airborne"`
	WithPilot    int     `json:"with_pilot"`
	MsgRate      float64 `json:"msg_rate"` // Remote ID messages per minute, all radios
	MaxRangeKm   float64 `json:"max_range_km"`
	FlightsToday int64   `json:"flights_today"`
}

// View is what the map shows.
type View struct {
	Now       time.Time  `json:"now"`
	Receivers []Receiver `json:"receivers"`
	Drones    []Live     `json:"drones"`
	Stats     Stats      `json:"stats"`
}

type entry struct {
	Live
	idRank    int // how good the ID that names it is (lower is better; 0: none yet)
	flight    *model.Flight
	radioSeen map[string]time.Time
	stored    time.Time
	storedSt  string
	savedAt   time.Time
	heardAt   time.Time // last told Labs it is still on the air (events.Heard)
	savedMsgs int64
	emergency bool // drone.emergency emitted this flight
}

// Tracker holds the live picture and writes flights and positions.
type Tracker struct {
	db *gorm.DB
	// Emit sends a Labs event (nil: none).
	Emit func(events.Event)
	// Receivers lists the radios decoding now, with their antenna locations.
	Receivers func() []Receiver
	now       func() time.Time

	mu      sync.Mutex
	byAddr  map[string]*entry // Bluetooth address → drone
	byKey   map[string]*entry
	heard   map[string][]time.Time // per radio, message times of the last minute
	pending []pendingPos
}

type pendingPos struct {
	e *entry
	p model.Position
}

func New(db *gorm.DB) *Tracker {
	return &Tracker{db: db, now: time.Now, byAddr: map[string]*entry{}, byKey: map[string]*entry{}, heard: map[string][]time.Time{}}
}

// Load resumes the flights that were open when the tool stopped, so they
// continue instead of splitting; older ones are closed.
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
		var d model.Drone
		if t.db.First(&d, "key = ?", f.DroneKey).Error != nil {
			continue
		}
		e := &entry{Live: Live{Key: d.Key, UASID: d.UASID, IDType: odid.IDTypeName(d.IDType), UAType: odid.UATypeName(d.UAType),
			Registration: d.Registration, OperatorID: d.OperatorID, Description: d.Description, ClassEU: d.ClassEU, Address: d.Address,
			FirstSeen: f.Start, LastSeen: f.End, Messages: f.Messages, FlightID: f.ID}, idRank: rank(d.IDType), radioSeen: map[string]time.Time{},
			flight: f, savedMsgs: f.Messages, savedAt: now}
		t.byKey[e.Key] = e
		if e.Address != "" {
			t.byAddr[e.Address] = e
		}
	}
	return nil
}

// rank orders the kinds of ID: a serial number names a drone best.
func rank(idType int) int {
	switch idType {
	case 1:
		return 1
	case 2:
		return 2
	case 3:
		return 3
	case 4:
		return 4
	}
	return 9
}

func keyOf(b *odid.BasicID) string {
	return map[int]string{1: "serial:", 2: "reg:", 3: "utm:", 4: "session:"}[b.IDType] + strings.ToUpper(b.ID)
}

// Ingest merges a Remote ID advertisement into the live picture.
func (t *Tracker) Ingest(cfg decoder.Config, a decoder.Adv) {
	now := t.now()
	at := a.T
	if at.IsZero() || at.After(now.Add(time.Minute)) || now.Sub(at) > time.Minute {
		at = now
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var msgs []any
	for _, b := range a.Messages() {
		m, err := odid.Decode(b)
		if err != nil {
			continue
		}
		if pack, ok := m.([]any); ok {
			msgs = append(msgs, pack...)
		} else {
			msgs = append(msgs, m)
		}
	}
	if len(msgs) == 0 {
		return
	}
	hs := append(t.heard[cfg.Name], at)
	for len(hs) > 0 && at.Sub(hs[0]) > time.Minute {
		hs = hs[1:]
	}
	t.heard[cfg.Name] = hs

	e := t.byAddr[a.AdvA]
	for _, m := range msgs { // a known ID on a new address is the same drone
		if b, ok := m.(*odid.BasicID); ok && b.ID != "" {
			if known := t.byKey[keyOf(b)]; known != nil && known != e {
				if e != nil && e.flight == nil {
					t.forget(e)
				}
				e = known
			}
		}
	}
	if e == nil {
		e = &entry{Live: Live{Key: "ble:" + a.AdvA, FirstSeen: at}, radioSeen: map[string]time.Time{}}
		t.byKey[e.Key] = e
	}
	if e.Address != a.AdvA {
		if e.Address != "" && t.byAddr[e.Address] == e {
			delete(t.byAddr, e.Address)
		}
		e.Address = a.AdvA
		t.byAddr[a.AdvA] = e
	}
	e.Messages++
	e.radioSeen[cfg.Name] = at
	if !at.Before(e.LastSeen) {
		e.LastSeen, e.RSSI, e.SNR = at, a.RSSI, a.SNR
	}
	for _, m := range msgs {
		t.merge(e, cfg, at, m)
	}
	if e.flight != nil {
		t.updateFlight(e, cfg.Name)
	}
}

func (t *Tracker) forget(e *entry) {
	if t.byKey[e.Key] == e {
		delete(t.byKey, e.Key)
	}
	if t.byAddr[e.Address] == e {
		delete(t.byAddr, e.Address)
	}
}

func (t *Tracker) merge(e *entry, cfg decoder.Config, at time.Time, m any) {
	switch x := m.(type) {
	case *odid.BasicID:
		if x.ID == "" {
			return
		}
		if x.UAType > 0 {
			e.UAType = odid.UATypeName(x.UAType)
		}
		r := rank(x.IDType)
		switch {
		case e.idRank == 0 || (r < e.idRank && e.flight == nil): // the best ID names it, until its flight is open
			if e.UASID != "" && e.idRank == 2 {
				e.Registration = e.UASID
			}
			if t.byKey[e.Key] == e {
				delete(t.byKey, e.Key)
			}
			e.Key, e.UASID, e.IDType, e.idRank = keyOf(x), x.ID, odid.IDTypeName(x.IDType), r
			t.byKey[e.Key] = e
		case x.IDType == 2 && x.ID != e.UASID:
			e.Registration = x.ID
		}
	case *odid.Location:
		e.Status = odid.StatusName(x.Status)
		if x.Status == 3 {
			e.Emergency = true
		}
		e.Speed, e.Course, e.VSpeed, e.AltGeo, e.AltBaro, e.Height = x.Speed, x.Direction, x.VSpeed, x.AltGeo, x.AltBaro, x.Height
		e.HeightRef = map[int]string{0: "takeoff", 1: "ground"}[x.HeightType]
		e.HAccuracy = odid.HorizontalAccuracy(x.HAccuracy)
		if x.Lat != nil && x.Lon != nil && at.After(e.PosAt) {
			e.Lat, e.Lon, e.PosAt = x.Lat, x.Lon, at
			e.ranges(cfg)
			t.maybeStore(e)
		}
	case *odid.System:
		if x.OperatorLat != nil {
			e.PilotLat, e.PilotLon = x.OperatorLat, x.OperatorLon
			e.PilotType = odid.OperatorLocationName(x.OperatorLocationType)
			e.ranges(cfg)
		}
		if x.ClassificationType == 1 {
			e.ClassEU = odid.ClassEUName(x.CategoryEU, x.ClassEU)
		}
	case *odid.OperatorID:
		if x.ID != "" {
			e.OperatorID = x.ID
		}
	case *odid.SelfID:
		if x.Desc != "" {
			e.Description = x.Desc
		}
		if x.DescType == 1 {
			e.Emergency = true
		}
	}
}

// ranges works out the distances between the receiver, the drone and its pilot.
func (e *entry) ranges(cfg decoder.Config) {
	e.RangeKm, e.PilotKm, e.PilotRangeKm = nil, nil, nil
	if e.Lat != nil && cfg.Lat != nil {
		r := Haversine(*cfg.Lat, *cfg.Lon, *e.Lat, *e.Lon)
		e.RangeKm = &r
	}
	if e.Lat != nil && e.PilotLat != nil {
		r := Haversine(*e.PilotLat, *e.PilotLon, *e.Lat, *e.Lon)
		e.PilotKm = &r
	}
	if e.PilotLat != nil && cfg.Lat != nil {
		r := Haversine(*cfg.Lat, *cfg.Lon, *e.PilotLat, *e.PilotLon)
		e.PilotRangeKm = &r
	}
}

// maybeStore queues a position when the last stored one is old enough, or the
// drone's status changed since (it took off, landed, declared an emergency).
func (t *Tracker) maybeStore(e *entry) {
	every := StoreStill
	if e.Speed != nil && *e.Speed >= movingMS {
		every = StoreEvery
	}
	if !e.stored.IsZero() && e.Status == e.storedSt && e.PosAt.Sub(e.stored) < every {
		return
	}
	e.stored, e.storedSt = e.PosAt, e.Status
	status := 0
	for i := 0; i <= 4; i++ {
		if odid.StatusName(i) == e.Status {
			status = i
		}
	}
	p := model.Position{Time: e.PosAt, DroneKey: e.Key, Lat: *e.Lat, Lon: *e.Lon, AltGeo: e.AltGeo, Height: e.Height, Speed: e.Speed,
		Course: e.Course, VSpeed: e.VSpeed, Status: status, PilotLat: e.PilotLat, PilotLon: e.PilotLon, RSSI: e.RSSI}
	t.pending = append(t.pending, pendingPos{e: e, p: p})
}

func (t *Tracker) updateFlight(e *entry, radio string) {
	f := e.flight
	f.End, f.Messages = e.LastSeen, e.Messages
	if e.UASID != "" {
		f.UASID = truncate(e.UASID, 32)
	}
	if e.OperatorID != "" {
		f.OperatorID = truncate(e.OperatorID, 32)
	}
	if e.Description != "" {
		f.Description = truncate(e.Description, 32)
	}
	if e.Height != nil && *e.Height > f.MaxHeight {
		f.MaxHeight = *e.Height
	}
	if e.AltGeo != nil && *e.AltGeo > f.MaxAltitude {
		f.MaxAltitude = *e.AltGeo
	}
	if e.Speed != nil && *e.Speed > f.MaxSpeed {
		f.MaxSpeed = *e.Speed
	}
	if e.RangeKm != nil && *e.RangeKm > f.MaxRangeKm {
		f.MaxRangeKm = *e.RangeKm
	}
	if e.PilotKm != nil && *e.PilotKm > f.MaxPilotKm {
		f.MaxPilotKm = *e.PilotKm
	}
	if f.PilotLat == nil && e.PilotLat != nil {
		lat, lon := *e.PilotLat, *e.PilotLon
		f.PilotLat, f.PilotLon = &lat, &lon
	}
	f.Emergency = f.Emergency || e.Emergency
	if radio != "" && !strings.Contains(","+f.Radios+",", ","+radio+",") {
		if f.Radios != "" {
			f.Radios += ","
		}
		f.Radios += radio
	}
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

// Flush opens flights for new drones, writes positions and totals, and closes
// flights that went silent. The final flush (shutdown) leaves flights open, for
// Load to resume.
func (t *Tracker) Flush(final bool) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.db == nil {
		return
	}
	for _, e := range t.byKey {
		silent := now.Sub(e.LastSeen)
		if e.flight == nil {
			if silent > LiveFor || final {
				t.forget(e) // heard too little to count
				continue
			}
			if e.Messages < minMessages || (e.UASID == "" && now.Sub(e.FirstSeen) < idWait) {
				continue
			}
			t.openFlight(e)
		}
		if silent > FlightGap {
			t.closeFlight(e)
			t.forget(e)
			continue
		}
		if now.Sub(e.savedAt) >= saveEvery || final {
			t.saveFlight(e)
		}
		if e.LastSeen.Sub(e.heardAt) >= events.HeardEvery {
			e.heardAt = e.LastSeen
			t.emit(e, events.Heard, "")
		}
		if e.Emergency && !e.emergency {
			e.emergency = true
			t.emit(e, "drone.emergency", fmt.Sprintf("%s reports an emergency%s", nameOf(e), where(e)))
		}
	}
	if len(t.pending) > 0 {
		rows := make([]model.Position, 0, len(t.pending))
		keep := t.pending[:0]
		for _, pp := range t.pending {
			if pp.e.flight == nil || pp.e.flight.ID == 0 {
				if now.Sub(pp.p.Time) < LiveFor && t.byKey[pp.e.Key] == pp.e {
					keep = append(keep, pp) // its flight opens once its ID is known
				}
				continue
			}
			pp.p.FlightID, pp.p.DroneKey = pp.e.flight.ID, pp.e.Key
			pp.e.flight.Positions++
			rows = append(rows, pp.p)
		}
		t.pending = keep
		if len(rows) > 0 {
			if err := t.db.CreateInBatches(&rows, 500).Error; err != nil {
				slog.Error("store drone positions", "err", err)
			}
		}
	}
}

func (t *Tracker) openFlight(e *entry) {
	f := &model.Flight{DroneKey: e.Key, Start: e.FirstSeen, End: e.LastSeen, Open: true}
	e.flight = f
	for r := range e.radioSeen {
		t.updateFlight(e, r)
	}
	if err := t.db.Create(f).Error; err != nil {
		slog.Error("store flight", "drone", e.Key, "err", err)
		return
	}
	e.FlightID = f.ID
	t.saveDrone(e, 1)
	e.savedAt, e.heardAt = t.now(), e.LastSeen
	t.emit(e, "drone.seen", "Heard "+describe(e))
}

func (t *Tracker) saveFlight(e *entry) {
	e.savedAt = t.now()
	if e.flight.ID == 0 {
		return
	}
	if err := t.db.Save(e.flight).Error; err != nil {
		slog.Error("update flight", "drone", e.Key, "err", err)
	}
	t.saveDrone(e, 0)
}

func (t *Tracker) closeFlight(e *entry) {
	f := e.flight
	f.Open = false
	t.saveFlight(e)
	sum := fmt.Sprintf("%s gone after %s", nameOf(e), fmtDuration(f.End.Sub(f.Start).Round(time.Minute)))
	var parts []string
	if f.MaxHeight > 0 {
		parts = append(parts, fmt.Sprintf("up to %.0f m high", f.MaxHeight))
	}
	if f.MaxPilotKm > 0 {
		parts = append(parts, fmt.Sprintf("%.1f km from its pilot", f.MaxPilotKm))
	}
	if len(parts) > 0 {
		sum += ": " + strings.Join(parts, ", ")
	}
	t.emit(e, "drone.gone", sum)
}

// saveDrone upserts the drone row with the messages since the last save.
func (t *Tracker) saveDrone(e *entry, newFlights int) {
	d := model.Drone{Key: e.Key, UASID: truncate(e.UASID, 32), Registration: truncate(e.Registration, 32), OperatorID: truncate(e.OperatorID, 32),
		Description: truncate(e.Description, 32), ClassEU: truncate(e.ClassEU, 16), Address: e.Address, FirstSeen: e.FirstSeen, LastSeen: e.LastSeen,
		Flights: newFlights, Messages: e.Messages - e.savedMsgs}
	for i := 1; i <= 4; i++ {
		if odid.IDTypeName(i) == e.IDType {
			d.IDType = i
		}
	}
	for i := 1; i < 16; i++ {
		if odid.UATypeName(i) == e.UAType {
			d.UAType = i
		}
	}
	if f := e.flight; f != nil {
		d.MaxHeight, d.MaxRangeKm = f.MaxHeight, f.MaxRangeKm
	}
	keep := func(col string) clause.Expr {
		return gorm.Expr(fmt.Sprintf("coalesce(nullif(excluded.%[1]s, ''), drones.%[1]s)", col))
	}
	keepN := func(col string) clause.Expr {
		return gorm.Expr(fmt.Sprintf("CASE WHEN excluded.%[1]s > 0 THEN excluded.%[1]s ELSE drones.%[1]s END", col))
	}
	err := t.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"uas_id": keep("uas_id"), "registration": keep("registration"), "operator_id": keep("operator_id"),
			"description": keep("description"), "class_eu": keep("class_eu"), "address": keep("address"),
			"id_type": keepN("id_type"), "ua_type": keepN("ua_type"),
			"last_seen":    gorm.Expr("greatest(drones.last_seen, excluded.last_seen)"),
			"flights":      gorm.Expr("drones.flights + excluded.flights"),
			"messages":     gorm.Expr("drones.messages + excluded.messages"),
			"max_height":   gorm.Expr("greatest(drones.max_height, excluded.max_height)"),
			"max_range_km": gorm.Expr("greatest(drones.max_range_km, excluded.max_range_km)"),
		}),
	}).Create(&d).Error
	if err != nil {
		slog.Error("store drone", "drone", e.Key, "err", err)
		return
	}
	e.savedMsgs = e.Messages
}

// FreqHz is where Remote ID is heard (Bluetooth LE advertising channel 37).
const FreqHz = 2402e6

func (t *Tracker) emit(e *entry, kind, summary string) {
	if t.Emit == nil {
		return
	}
	attrs := map[string]any{"service": "aeronautical", "mode": "Remote ID", "address": e.Address}
	for k, v := range map[string]string{"uas_id": e.UASID, "id_type": e.IDType, "ua_type": e.UAType, "type": e.UAType, "operator_id": e.OperatorID,
		"description": e.Description, "class_eu": e.ClassEU, "registration": e.Registration} {
		if v != "" {
			attrs[k] = v
		}
	}
	data := map[string]any{"key": e.Key, "messages": e.Messages}
	if f := e.flight; f != nil {
		data["flight_id"] = f.ID
		data["max_height"] = f.MaxHeight
	}
	if e.Lat != nil {
		data["lat"], data["lon"] = *e.Lat, *e.Lon
	}
	if e.Height != nil {
		data["height"] = *e.Height
	}
	if e.PilotLat != nil {
		data["pilot_lat"], data["pilot_lon"] = *e.PilotLat, *e.PilotLon
	}
	t.Emit(events.Event{
		Time: e.LastSeen, Kind: kind, Source: "drones", FreqHz: FreqHz, LevelDb: e.SNR,
		Summary: truncate(summary, 255), Data: events.JSON(data),
		Entity: &events.Entity{Kind: "drone", Key: "rid/" + e.Key, Name: truncate(nameOf(e), 128), Source: "drones",
			FreqHz: FreqHz, Attrs: events.JSON(attrs), FirstSeen: e.FirstSeen, LastSeen: e.LastSeen},
	})
}

// View returns the drones heard within LiveFor, nearest first.
func (t *Tracker) View() View {
	now := t.now()
	v := View{Now: now, Receivers: []Receiver{}, Drones: []Live{}}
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
	for _, e := range t.byKey {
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
		v.Drones = append(v.Drones, l)
		if l.Status == "Airborne" || l.Status == "Emergency" {
			v.Stats.Airborne++
		}
		if l.PilotLat != nil {
			v.Stats.WithPilot++
		}
		if l.RangeKm != nil && *l.RangeKm > v.Stats.MaxRangeKm {
			v.Stats.MaxRangeKm = *l.RangeKm
		}
	}
	t.mu.Unlock()
	v.Stats.Drones = len(v.Drones)
	sort.Slice(v.Drones, func(i, j int) bool {
		a, b := v.Drones[i], v.Drones[j]
		if (a.RangeKm == nil) != (b.RangeKm == nil) {
			return a.RangeKm != nil
		}
		if a.RangeKm != nil && *a.RangeKm != *b.RangeKm {
			return *a.RangeKm < *b.RangeKm
		}
		return a.Key < b.Key
	})
	if t.db != nil {
		y, m, d := now.Date()
		t.db.Model(&model.Flight{}).Where("start >= ?", time.Date(y, m, d, 0, 0, 0, 0, now.Location())).Count(&v.Stats.FlightsToday)
	}
	return v
}

// LiveOf returns one drone as currently heard.
func (t *Tracker) LiveOf(key string) (Live, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.byKey[key]
	if e == nil || t.now().Sub(e.LastSeen) > LiveFor {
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

// DropRadio forgets a radio's message rate (it was handed to another tool).
func (t *Tracker) DropRadio(name string) {
	t.mu.Lock()
	delete(t.heard, name)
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

// NameOf is how a drone is called: its ID, or its Bluetooth address.
func NameOf(l Live) string {
	if l.UASID != "" {
		return l.UASID
	}
	return "Drone " + l.Address
}

func nameOf(e *entry) string { return NameOf(e.Live) }

func describe(e *entry) string {
	s := nameOf(e)
	var extra []string
	if e.UAType != "" {
		extra = append(extra, e.UAType)
	}
	if e.Height != nil {
		extra = append(extra, fmt.Sprintf("%.0f m up", *e.Height))
	}
	if e.RangeKm != nil {
		extra = append(extra, fmt.Sprintf("%.1f km away", *e.RangeKm))
	}
	if e.PilotKm != nil {
		extra = append(extra, fmt.Sprintf("pilot %.1f km from it", *e.PilotKm))
	}
	if e.Description != "" {
		extra = append(extra, "“"+e.Description+"”")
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
	s := fmt.Sprintf(" at %.5f, %.5f", *e.Lat, *e.Lon)
	if e.Height != nil {
		s += fmt.Sprintf(", %.0f m up", *e.Height)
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
