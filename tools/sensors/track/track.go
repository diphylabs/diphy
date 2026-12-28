// SPDX-License-Identifier: AGPL-3.0-or-later

// Package track turns what the decoders hear into sensors: it merges the
// readings of every radio into one live picture (a device repeats each message
// a few times in one burst: that is one transmission), stores the sensors and
// their readings, and reports them as Labs events: sensor.seen when a device is
// first heard, sensor.reading now and then, sensor.battery when it says its
// battery is low, and sensor.gone after a long silence.
package track

import (
	"context"
	"encoding/json"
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
	"diphy/internal/core/text"
	"diphy/tools/sensors/decoder"
	"diphy/tools/sensors/model"
)

const (
	LiveFor      = 30 * time.Minute // shown while heard within this: most devices send every 30 s to 5 min, meters less often
	GoneAfter    = 2 * time.Hour    // silent this long: sensor.gone, and it leaves the live picture
	burst        = 3 * time.Second  // repeats of one message arrive within this: one transmission
	minMessages  = 2                // a device counts once heard this often: a single decode can be noise
	storeEvery   = time.Minute      // at most one stored reading per this, unless a state changes (a button, a door)
	readingEvery = 15 * time.Minute // a sensor.reading event per device at most this often
	saveEvery    = 30 * time.Second // sensor rows are written this often
	flushEvery   = 5 * time.Second
	maxGaps      = 8 // gaps kept to estimate how often a device sends
)

// Categories in the order the page lists them.
var Categories = []string{"weather", "tyre", "energy", "security", "other"}

// Live is a device as currently heard.
type Live struct {
	Key        string         `json:"key"`
	Model      string         `json:"model"`
	ID         string         `json:"id"`
	Channel    string         `json:"channel,omitempty"`
	Name       string         `json:"name"`
	Category   string         `json:"category"`
	FreqHz     float64        `json:"freq_hz"`
	Values     map[string]any `json:"values"`
	SNR        *float64       `json:"snr"`
	RSSI       *float64       `json:"rssi"`
	Messages   int64          `json:"messages"` // transmissions since it was first heard this time
	FirstSeen  time.Time      `json:"first_seen"`
	LastSeen   time.Time      `json:"last_seen"`
	Interval   float64        `json:"interval"` // seconds between transmissions, estimated (0: not yet known)
	Radios     []string       `json:"radios"`
	BatteryLow bool           `json:"battery_low,omitempty"`
	Counted    bool           `json:"counted"` // heard often enough to be stored (not a stray decode)
}

// Stats sums up the live picture.
type Stats struct {
	Sensors    int            `json:"sensors"`
	ByCategory map[string]int `json:"by_category"`
	MsgRate    float64        `json:"msg_rate"` // transmissions per minute, all radios
	NewToday   int64          `json:"new_today"`
	Known      int64          `json:"known"` // every device ever stored
}

// View is what the page shows.
type View struct {
	Now     time.Time `json:"now"`
	Radios  []string  `json:"radios"` // radios decoding now
	Sensors []Live    `json:"sensors"`
	Stats   Stats     `json:"stats"`
}

type entry struct {
	Live
	radioSeen   map[string]time.Time
	gaps        []float64
	saved       bool // the sensor row exists
	savedMsgs   int64
	savedAt     time.Time
	stored      time.Time // last stored reading
	storedState string    // the non-numeric values then
	readingAt   time.Time // last sensor.reading event
	heardAt     time.Time // last told Labs it is still on the air (events.Heard)
	announced   bool      // sensor.seen emitted
	battery     bool      // sensor.battery emitted
}

// Tracker holds the live picture and writes sensors and readings.
type Tracker struct {
	db *gorm.DB
	// Emit sends a Labs event (nil: none).
	Emit func(events.Event)
	// Radios lists the radios decoding now.
	Radios func() []string
	now    func() time.Time

	mu      sync.Mutex
	live    map[string]*entry
	heard   map[string][]time.Time // per radio, transmission times of the last minute (the rate)
	pending []pending
}

type pending struct {
	e *entry
	r model.Reading
}

func New(db *gorm.DB) *Tracker {
	return &Tracker{db: db, now: time.Now, live: map[string]*entry{}, heard: map[string][]time.Time{}}
}

// Load resumes the devices heard shortly before the tool stopped (a restart or
// an update), so they are not announced again; older ones stay in the record.
func (t *Tracker) Load() error {
	if t.db == nil {
		return nil
	}
	var recent []model.Sensor
	if err := t.db.Where("last_seen > ?", t.now().Add(-GoneAfter)).Find(&recent).Error; err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range recent {
		e := &entry{Live: Live{Key: s.Key, Model: s.Model, ID: s.SensorID, Channel: s.Channel, Name: nameOf(s.Model, s.SensorID),
			Category: s.Category, FreqHz: s.FreqHz, Values: map[string]any{}, FirstSeen: s.LastSeen, LastSeen: s.LastSeen, Counted: true},
			radioSeen: map[string]time.Time{}, saved: true, announced: true, readingAt: s.LastSeen, stored: s.LastSeen}
		_ = json.Unmarshal([]byte(s.Last), &e.Values)
		e.BatteryLow = batteryLow(e.Values)
		e.battery = e.BatteryLow
		e.storedState = stateOf(e.Values)
		t.live[s.Key] = e
	}
	return nil
}

// Ingest merges a reading into the live picture.
func (t *Tracker) Ingest(cfg decoder.Config, r decoder.Reading) {
	now := t.now()
	at := r.Time
	if at.IsZero() || at.After(now.Add(time.Minute)) || at.Before(now.Add(-time.Hour)) {
		at = now
	}
	key := r.Key()
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.live[key]
	if e == nil {
		e = &entry{Live: Live{Key: key, Model: r.Model, ID: r.ID, Name: r.Name(), FirstSeen: at, Values: map[string]any{}},
			radioSeen: map[string]time.Time{}}
		t.live[key] = e
	}
	repeat := e.Messages > 0 && at.Sub(e.LastSeen) < burst && at.Sub(e.LastSeen) > -burst
	if !repeat {
		if e.Messages > 0 {
			if gap := at.Sub(e.LastSeen).Seconds(); gap > 0 {
				if e.gaps = append(e.gaps, gap); len(e.gaps) > maxGaps {
					e.gaps = e.gaps[1:]
				}
				e.Interval = median(e.gaps)
			}
		}
		e.Messages++
		hs := append(t.heard[cfg.Name], at)
		for len(hs) > 0 && at.Sub(hs[0]) > time.Minute {
			hs = hs[1:]
		}
		t.heard[cfg.Name] = hs
	}
	if at.After(e.LastSeen) {
		e.LastSeen = at
	}
	e.radioSeen[cfg.Name] = at
	if r.Channel != "" {
		e.Channel = r.Channel
	}
	switch {
	case r.FreqHz > 0:
		e.FreqHz = r.FreqHz
	case e.FreqHz == 0 && len(cfg.Freqs) > 0:
		e.FreqHz = cfg.Freqs[0]
	}
	if r.SNR != nil && (!repeat || e.SNR == nil || *r.SNR > *e.SNR) { // the best of a burst
		v := math.Round(*r.SNR*10) / 10
		e.SNR = &v
	}
	if r.RSSI != nil && (!repeat || e.RSSI == nil || *r.RSSI > *e.RSSI) {
		v := math.Round(*r.RSSI*10) / 10
		e.RSSI = &v
	}
	for k, v := range r.Values {
		e.Values[k] = v
	}
	e.Category = Category(r.Model, e.Values)
	e.BatteryLow = batteryLow(e.Values)
	if e.Messages >= minMessages {
		e.Counted = true
	}
	if !repeat {
		t.maybeStore(e, at)
	}
}

// maybeStore queues the device's values as a reading: once a minute at most,
// or whenever a state (a button, a door, an alarm) changes.
func (t *Tracker) maybeStore(e *entry, at time.Time) {
	state := stateOf(e.Values)
	if !e.stored.IsZero() && at.Sub(e.stored) < storeEvery && state == e.storedState {
		return
	}
	data, err := json.Marshal(e.Values)
	if err != nil {
		return
	}
	e.stored, e.storedState = at, state
	rd := model.Reading{Time: at, SensorKey: e.Key, Data: string(data)}
	if e.SNR != nil {
		v := *e.SNR
		rd.SNR = &v
	}
	t.pending = append(t.pending, pending{e: e, r: rd})
}

// Run writes sensors and readings until ctx ends, then once more.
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

// Flush stores the devices heard often enough, writes their readings, emits
// events, and lets silent devices go.
func (t *Tracker) Flush(final bool) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.db == nil {
		return
	}
	for key, e := range t.live {
		silent := now.Sub(e.LastSeen)
		if !e.Counted {
			if silent > LiveFor || final {
				delete(t.live, key) // heard once: a stray decode
			}
			continue
		}
		if silent > GoneAfter {
			if e.announced {
				t.emit(e, "sensor.gone", fmt.Sprintf("%s not heard for %s%s", e.Name, fmtDuration(silent.Round(time.Minute)), lastSaid(e)))
			}
			if e.saved {
				t.saveSensor(e)
			}
			delete(t.live, key)
			continue
		}
		if !e.saved || now.Sub(e.savedAt) >= saveEvery || final {
			t.saveSensor(e)
		}
		if !e.announced {
			e.announced, e.readingAt, e.heardAt = true, e.LastSeen, e.LastSeen
			t.emit(e, "sensor.seen", "Heard "+describe(e))
		} else if e.LastSeen.Sub(e.readingAt) >= readingEvery {
			e.readingAt, e.heardAt = e.LastSeen, e.LastSeen
			t.emit(e, "sensor.reading", e.Name+": "+summary(e.Values))
		} else if e.LastSeen.Sub(e.heardAt) >= events.HeardEvery {
			e.heardAt = e.LastSeen
			t.emit(e, events.Heard, "")
		}
		if e.BatteryLow && !e.battery {
			e.battery = true
			t.emit(e, "sensor.battery", e.Name+": battery low")
		} else if !e.BatteryLow {
			e.battery = false
		}
	}
	if len(t.pending) > 0 {
		rows := make([]model.Reading, 0, len(t.pending))
		keep := t.pending[:0]
		for _, p := range t.pending {
			switch {
			case p.e.saved:
				rows = append(rows, p.r)
			case t.live[p.e.Key] == p.e && !final:
				keep = append(keep, p) // not counted yet: kept until it is, or dropped with it
			}
		}
		t.pending = keep
		if len(rows) > 0 {
			if err := t.db.CreateInBatches(&rows, 500).Error; err != nil {
				slog.Error("store sensor readings", "err", err)
			}
		}
	}
}

// saveSensor upserts the sensor row with the transmissions since the last save.
func (t *Tracker) saveSensor(e *entry) {
	last, _ := json.Marshal(e.Values)
	radios := make([]string, 0, len(e.radioSeen))
	for r := range e.radioSeen {
		radios = append(radios, r)
	}
	sort.Strings(radios)
	s := model.Sensor{Key: e.Key, Model: text.Truncate(e.Model, 64), SensorID: text.Truncate(e.ID, 64), Channel: text.Truncate(e.Channel, 16), Category: e.Category,
		FreqHz: e.FreqHz, FirstSeen: e.FirstSeen, LastSeen: e.LastSeen, Messages: e.Messages - e.savedMsgs, Last: string(last),
		Radios: text.Truncate(strings.Join(radios, ","), 255)}
	if e.SNR != nil {
		s.SNR = *e.SNR
	}
	err := t.db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"channel": gorm.Expr("coalesce(nullif(excluded.channel, ''), sensors.channel)"), "category": gorm.Expr("excluded.category"),
			"freq_hz": gorm.Expr("excluded.freq_hz"), "last": gorm.Expr("excluded.last"), "snr": gorm.Expr("excluded.snr"),
			"radios":    gorm.Expr("CASE WHEN excluded.radios = '' THEN sensors.radios ELSE excluded.radios END"),
			"last_seen": gorm.Expr("greatest(sensors.last_seen, excluded.last_seen)"),
			"messages":  gorm.Expr("sensors.messages + excluded.messages"),
		}),
	}).Create(&s).Error
	e.savedAt = t.now()
	if err != nil {
		slog.Error("store sensor", "key", e.Key, "err", err)
		return
	}
	e.saved, e.savedMsgs = true, e.Messages
}

func (t *Tracker) emit(e *entry, kind, sum string) {
	if t.Emit == nil {
		return
	}
	attrs := map[string]any{"heard_by": "sensors", "service": "ism", "mode": "ISM", "model": e.Model, "category": e.Category}
	if e.Channel != "" {
		attrs["channel"] = e.Channel
	}
	data := map[string]any{}
	for k, v := range e.Values {
		data[k] = v
	}
	var level float64
	if e.SNR != nil {
		level = *e.SNR
	}
	t.Emit(events.Event{
		Time: e.LastSeen, Kind: kind, Source: "sensors", FreqHz: e.FreqHz, LevelDb: level,
		Summary: text.Truncate(sum, 255), Data: events.JSON(data),
		Entity: &events.Entity{Kind: "sensor", Key: e.Key, Name: text.Truncate(e.Name, 128), Source: "sensors",
			FreqHz: e.FreqHz, Attrs: events.JSON(attrs), FirstSeen: e.FirstSeen, LastSeen: e.LastSeen},
	})
}

// View returns the devices heard within LiveFor (counted ones, and stray
// decodes too while fresh), in category order, then by name.
func (t *Tracker) View() View {
	now := t.now()
	v := View{Now: now, Radios: []string{}, Sensors: []Live{}, Stats: Stats{ByCategory: map[string]int{}}}
	if t.Radios != nil {
		v.Radios = append(v.Radios, t.Radios()...)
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
		l.Values = make(map[string]any, len(e.Values))
		for k, x := range e.Values {
			l.Values[k] = x
		}
		l.Radios = make([]string, 0, len(e.radioSeen))
		for r, at := range e.radioSeen {
			if now.Sub(at) <= LiveFor {
				l.Radios = append(l.Radios, r)
			}
		}
		sort.Strings(l.Radios)
		v.Sensors = append(v.Sensors, l)
		if l.Counted {
			v.Stats.Sensors++
			v.Stats.ByCategory[l.Category]++
		}
	}
	t.mu.Unlock()
	order := map[string]int{}
	for i, c := range Categories {
		order[c] = i
	}
	sort.Slice(v.Sensors, func(i, j int) bool {
		a, b := v.Sensors[i], v.Sensors[j]
		if order[a.Category] != order[b.Category] {
			return order[a.Category] < order[b.Category]
		}
		return a.Key < b.Key
	})
	if t.db != nil {
		y, m, d := now.Date()
		t.db.Model(&model.Sensor{}).Where("first_seen >= ?", time.Date(y, m, d, 0, 0, 0, 0, now.Location())).Count(&v.Stats.NewToday)
		t.db.Model(&model.Sensor{}).Count(&v.Stats.Known)
	}
	return v
}

// LiveOf returns one device as currently heard.
func (t *Tracker) LiveOf(key string) (Live, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.live[key]
	if e == nil || t.now().Sub(e.LastSeen) > LiveFor {
		return Live{}, false
	}
	l := e.Live
	l.Values = make(map[string]any, len(e.Values))
	for k, x := range e.Values {
		l.Values[k] = x
	}
	return l, true
}

// Pending returns a device's readings not written yet (the newest ones).
func (t *Tracker) Pending(key string) []model.Reading {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []model.Reading
	for _, p := range t.pending {
		if p.e.Key == key {
			out = append(out, p.r)
		}
	}
	return out
}

// DropRadio forgets a radio's transmission rate (it was handed to another tool).
func (t *Tracker) DropRadio(name string) {
	t.mu.Lock()
	delete(t.heard, name)
	t.mu.Unlock()
}

// ---------------------------------------------------------------- what a device is

// Category says what kind of device sent the values: weather (temperature,
// humidity, rain, wind ...), tyre (TPMS), energy (power and utility meters),
// security (buttons, doors, motion, alarms, remotes) or other.
func Category(model string, v map[string]any) string {
	m := strings.ToUpper(model)
	if typ, _ := v["type"].(string); strings.EqualFold(typ, "TPMS") || strings.Contains(m, "TPMS") {
		return "tyre"
	}
	has := func(keys ...string) bool {
		for k := range v {
			for _, p := range keys {
				if strings.HasPrefix(k, p) {
					return true
				}
			}
		}
		return false
	}
	switch {
	case has("power_W", "energy_kWh", "current_A", "voltage_V", "consumption", "volume_m3", "meter", "gas_", "water_m3") ||
		strings.Contains(m, "METER") || strings.Contains(m, "ENERGY") || strings.Contains(m, "POWER"):
		return "energy"
	case has("temperature_", "humidity", "rain_", "wind_", "pressure_hPa", "uv", "light_lux", "moisture", "lux"):
		return "weather"
	case has("button", "cmd", "command", "event", "alarm", "tamper", "contact_open", "motion", "code", "state", "closed", "opened"):
		return "security"
	}
	return "other"
}

// mains are the measurements a kind of device is there for, the first one it
// sends being the one its card leads with. The page has the same list.
var mains = map[string][]string{
	"weather": {"temperature_C", "humidity", "wind_avg_m_s", "rain_mm", "pressure_hPa", "light_lux"},
	"tyre":    {"pressure_kPa", "pressure_PSI", "temperature_C"},
	"energy":  {"power_W", "energy_kWh", "current_A", "voltage_V", "volume_m3"},
}

// MainValue is the measurement worth a chart on a device's card ("": none). The
// running total of a rain gauge is not one.
func MainValue(category string, v map[string]any) string {
	for _, k := range mains[category] {
		if _, ok := v[k].(float64); ok && k != "rain_mm" {
			return k
		}
	}
	return ""
}

// Fallen adds up the rain between a gauge's running totals, oldest first. A total
// that drops by more than half started again (a new battery, or it was full): what it
// shows since counts. A smaller step back is no rain, and a total that neither the one
// before nor the one after agrees with was garbled on the way: it is skipped.
func Fallen(totals []float64) float64 {
	if len(totals) == 0 {
		return 0
	}
	var mm float64
	last := totals[0]
	for i, x := range totals[1:] {
		if i+2 < len(totals) {
			next := totals[i+2]
			if (x < min(last, next) || x > max(last, next)) && math.Abs(next-last) < math.Abs(x-last) {
				continue
			}
		}
		switch {
		case x >= last:
			mm += x - last
		case x < last/2:
			mm += x
		}
		last = x
	}
	return math.Round(mm*10) / 10
}

func batteryLow(v map[string]any) bool {
	switch b := v["battery_ok"].(type) {
	case float64:
		return b < 0.2 // battery_ok is 0/1, or a level from 0 to 1 on some devices
	case bool:
		return !b
	}
	return false
}

// stateOf fingerprints the values that are states, not measurements: a change
// in them (a button pressed, a door opened) is worth a stored reading at once.
func stateOf(v map[string]any) string {
	var parts []string
	for k, x := range v {
		switch x.(type) {
		case string, bool:
			parts = append(parts, fmt.Sprintf("%s=%v", k, x))
		case float64:
			if k == "button" || k == "cmd" || k == "event" || k == "alarm" || k == "tamper" || k == "contact_open" || k == "motion" || k == "state" {
				parts = append(parts, fmt.Sprintf("%s=%v", k, x))
			}
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// units by key suffix (rtl_433's SI names).
var units = []struct{ suffix, unit string }{
	{"_C", " °C"}, {"_F", " °F"}, {"_kPa", " kPa"}, {"_hPa", " hPa"}, {"_PSI", " psi"}, {"_mm_h", " mm/h"}, {"_mm", " mm"},
	{"_m_s", " m/s"}, {"_km_h", " km/h"}, {"_deg", "°"}, {"_kWh", " kWh"}, {"_W", " W"}, {"_V", " V"}, {"_A", " A"},
	{"_lux", " lx"}, {"_m3", " m³"}, {"_dB", " dB"}, {"_ppm", " ppm"},
}

// names are the values whose key reads badly as a name.
var names = map[string]string{"uv": "UV", "wind_avg_m_s": "wind", "wind_max_m_s": "gust", "wind_dir_deg": "wind direction",
	"rain_rate_mm_h": "rain rate", "contact_open": "contact", "light_lux": "light"}

// flags are yes-or-no states that rtl_433 writes as 0 or 1.
var flags = map[string]bool{"tamper": true, "alarm": true, "motion": true, "learn": true, "heartbeat": true}

// Label names a value for people: "temperature_C" is "temperature".
func Label(k string) string {
	if n, ok := names[k]; ok {
		return n
	}
	for _, u := range units {
		if strings.HasSuffix(k, u.suffix) && len(k) > len(u.suffix) {
			k = strings.TrimSuffix(k, u.suffix)
			break
		}
	}
	return strings.ReplaceAll(k, "_", " ")
}

// Format writes one value with its unit ("12.0 °C", "72 %", "battery low").
func Format(k string, x any) string {
	if k == "battery_ok" {
		if batteryLow(map[string]any{k: x}) {
			return "battery low"
		}
		return "battery ok"
	}
	f, ok := x.(float64)
	if !ok {
		return fmt.Sprintf("%s %v", Label(k), x)
	}
	switch {
	case k == "contact_open" && f == 1:
		return "open"
	case k == "contact_open" && f == 0:
		return "closed"
	case flags[k] && f == 1:
		return Label(k)
	case flags[k] && f == 0:
		return "no " + Label(k)
	}
	unit := ""
	if k == "humidity" || strings.HasSuffix(k, "_pct") || k == "moisture" {
		unit = " %"
	}
	for _, u := range units {
		if strings.HasSuffix(k, u.suffix) {
			unit = u.unit
			break
		}
	}
	num := fmt.Sprintf("%g", f)
	if f != math.Trunc(f) {
		num = fmt.Sprintf("%.1f", f)
	}
	return fmt.Sprintf("%s %s%s", Label(k), num, unit)
}

// summary lists a device's values, the main ones first.
func summary(v map[string]any) string {
	first := []string{"temperature_C", "humidity", "pressure_kPa", "pressure_hPa", "power_W", "energy_kWh", "wind_avg_m_s", "rain_mm"}
	seen := map[string]bool{}
	var parts []string
	for _, k := range first {
		if x, ok := v[k]; ok {
			parts, seen[k] = append(parts, Format(k, x)), true
		}
	}
	rest := make([]string, 0, len(v))
	for k := range v {
		if !seen[k] && k != "type" && k != "subtype" {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		parts = append(parts, Format(k, v[k]))
	}
	return strings.Join(parts, " · ")
}

var categoryWord = map[string]string{"weather": "weather sensor", "tyre": "tyre pressure sensor", "energy": "meter",
	"security": "remote or alarm sensor", "other": "device"}

func describe(e *entry) string {
	s := e.Name + " (" + categoryWord[e.Category]
	if e.Channel != "" {
		s += ", channel " + e.Channel
	}
	s += ")"
	if sum := summary(e.Values); sum != "" {
		s += ": " + sum
	}
	return s
}

func lastSaid(e *entry) string {
	if sum := summary(e.Values); sum != "" {
		return " (last: " + sum + ")"
	}
	return ""
}

func nameOf(model, id string) string {
	if id != "" {
		return model + " #" + id
	}
	return model
}

func median(xs []float64) float64 {
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	n := len(s)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return math.Round(s[n/2])
	}
	return math.Round((s[n/2-1] + s[n/2]) / 2)
}

func fmtDuration(d time.Duration) string {
	if d < time.Minute {
		return "less than a minute"
	}
	h, m := int(d.Hours()), int(d.Minutes())%60
	if h == 0 {
		return fmt.Sprintf("%d min", m)
	}
	if m == 0 {
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d h %02d min", h, m)
}
