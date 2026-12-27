// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import (
	"log/slog"
	"math"
	"strings"
	"time"

	"diphy/internal/core/geo"
	"diphy/tools/aircraft/acdb"
	"diphy/tools/aircraft/model"
)

const (
	settledAfter  = 7 * 24 * time.Hour  // a station this young finds everything new: "first time" would mean nothing
	rareAfter     = 30 * 24 * time.Hour // and it takes this long to tell what is rare
	rareFlights   = 5                   // a type with no more flights than this is rare here
	recordEvery   = 5 * time.Minute     // what the station has heard is read again this often
	circleWindow  = 12 * time.Minute
	circleDegrees = 600.0           // turned this far one way within the window: circling
	turnSample    = 4 * time.Second // the track is noted at most this often
	routeDetourKm = 150.0           // an aircraft may be this far off its route,
	routeDetour   = 0.2             // or this share of its length, whichever is more
)

// Notable is why an aircraft is worth a look.
type Notable struct {
	Kind string `json:"kind"` // emergency | new_type | military | circling | rare_type
	Text string `json:"text"`
}

// Route is where a flight usually goes, going by its callsign.
type Route struct {
	From acdb.Airport `json:"from"`
	To   acdb.Airport `json:"to"`
}

// record is what the station has heard so far, for telling what is new or rare.
type record struct {
	since time.Time // when it heard its first aircraft
	types map[string]typeRecord
	read  time.Time
}

type typeRecord struct {
	TypeCode string
	Flights  int
	First    time.Time
}

// readRecord reads the record when it is due. It takes the lock only to keep it.
func (t *Tracker) readRecord(now time.Time) {
	t.mu.Lock()
	due := t.db != nil && now.Sub(t.record.read) >= recordEvery
	t.mu.Unlock()
	if !due {
		return
	}
	var rows []typeRecord
	err := t.db.Model(&model.Aircraft{}).Select("type_code, sum(flights) AS flights, min(first_seen) AS first").Group("type_code").Scan(&rows).Error
	if err != nil {
		slog.Error("read the aircraft types heard", "err", err)
		return
	}
	rec := record{types: map[string]typeRecord{}, read: now}
	for _, r := range rows {
		if rec.since.IsZero() || r.First.Before(rec.since) {
			rec.since = r.First
		}
		if r.TypeCode != "" {
			rec.types[r.TypeCode] = r
		}
	}
	t.mu.Lock()
	t.record = rec
	t.mu.Unlock()
}

// notableOf says why an aircraft is worth a look, or nil. Only the strongest reason
// is given. Aircraft flying under no operator's callsign are mostly somebody's own:
// they are named for an emergency only, so the page never points at a private person.
func notableOf(e *entry, rec record, now time.Time) *Notable {
	if em := emergencyOf(e); em != "" {
		return &Notable{"emergency", strings.ToUpper(em[:1]) + em[1:]}
	}
	rotor := e.Category == "A7" || strings.HasPrefix(e.TypeDesc, "H")
	known := e.Operator != "" || e.Military
	age := time.Duration(0)
	if !rec.since.IsZero() {
		age = now.Sub(rec.since)
	}
	// This very flight may be in the record already, with its start rounded by the database.
	tr, heard := rec.types[e.TypeCode]
	switch {
	case known && e.TypeCode != "" && age >= settledAfter && (!heard || !tr.First.Before(e.FirstSeen.Add(-time.Second))):
		return &Notable{"new_type", "First of its type here"}
	case e.Military:
		return &Notable{"military", "Military"}
	case (known || rotor) && e.circling(now):
		return &Notable{"circling", "Circling"}
	case known && e.TypeCode != "" && age >= rareAfter && tr.Flights <= rareFlights:
		return &Notable{"rare_type", "Rare here"}
	}
	return nil
}

type turn struct {
	at    time.Time
	track float64
	by    float64 // degrees turned since the sample before, right is positive
}

// noteTurn adds the aircraft's track to what circling looks at.
func (e *entry) noteTurn(at time.Time) {
	if e.Track == nil || e.Ground {
		return
	}
	s := turn{at: at, track: *e.Track}
	if n := len(e.turns); n > 0 {
		last := e.turns[n-1]
		if at.Sub(last.at) < turnSample {
			return
		}
		if at.Sub(last.at) < time.Minute { // after a longer gap nobody knows which way it turned
			s.by = math.Mod(s.track-last.track+540, 360) - 180
		}
	}
	e.turns = append(e.turns, s)
	for len(e.turns) > 0 && at.Sub(e.turns[0].at) > circleWindow {
		e.turns = e.turns[1:]
	}
}

func (e *entry) circling(now time.Time) bool {
	sum := 0.0
	for _, s := range e.turns {
		if now.Sub(s.at) <= circleWindow {
			sum += s.by
		}
	}
	return math.Abs(sum) >= circleDegrees
}

// routeAt picks the leg of a route an aircraft is on: the one it is least off, and
// of those about as near, the one it heads along (out and back share their airports).
// It is nil when the aircraft is far from every leg, because the route is then wrong,
// and for a route with stops while the aircraft's position is not known.
func routeAt(stops []acdb.Airport, lat, lon, track *float64) *Route {
	if len(stops) < 2 {
		return nil
	}
	if lat == nil || lon == nil {
		if len(stops) == 2 {
			return &Route{stops[0], stops[1]}
		}
		return nil
	}
	var best *Route
	bestScore := math.Inf(1)
	for i := 1; i < len(stops); i++ {
		a, b := stops[i-1], stops[i]
		long, left := geo.Haversine(a.Lat, a.Lon, b.Lat, b.Lon), geo.Haversine(*lat, *lon, b.Lat, b.Lon)
		off := geo.Haversine(a.Lat, a.Lon, *lat, *lon) + left - long
		if off > math.Max(routeDetourKm, long*routeDetour) {
			continue
		}
		score := off
		if track != nil && left > 30 { // closer in, it follows the runway
			score += math.Abs(math.Mod(bearing(*lat, *lon, b.Lat, b.Lon)-*track+540, 360) - 180)
		}
		if score < bestScore {
			best, bestScore = &Route{a, b}, score
		}
	}
	return best
}

func bearing(lat1, lon1, lat2, lon2 float64) float64 {
	const rad = math.Pi / 180
	dl := (lon2 - lon1) * rad
	y := math.Sin(dl) * math.Cos(lat2*rad)
	x := math.Cos(lat1*rad)*math.Sin(lat2*rad) - math.Sin(lat1*rad)*math.Cos(lat2*rad)*math.Cos(dl)
	return math.Mod(math.Atan2(y, x)/rad+360, 360)
}

// RouteOf is the usual route behind a callsign, for a flight that passed a position.
func (t *Tracker) RouteOf(callsign string, lat, lon, track *float64) *Route {
	return routeAt(t.acdb.Route(callsign), lat, lon, track)
}
