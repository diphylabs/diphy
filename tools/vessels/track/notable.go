// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import (
	"fmt"
	"log/slog"
	"time"

	"diphy/internal/core/geo"
	"diphy/tools/vessels/model"
)

const (
	settledAfter = 7 * 24 * time.Hour  // a station this young finds everything new: "first visit" would mean nothing
	rareAfter    = 30 * 24 * time.Hour // and it takes this long to tell what is rare
	rarePassages = 5                   // a type with no more passages than this is rare here
	recordEvery  = 5 * time.Minute     // what the station has heard is read again this often
	bigShip      = 150                 // m: shorter than this is never "the biggest"
	visitorShip  = 100                 // m: first visits of smaller ships are too many to point at
	cruiseShip   = 200                 // m: a passenger ship this long is a cruise ship, not a ferry
	tallShip     = 40                  // m: a sailing ship this long is no yacht
	MaxLength    = 460                 // m: the longest ship ever built was 458; more is a wrong entry
	pilotNearKm  = 0.3                 // a pilot boat this close to a big ship is alongside it
)

// Notable is why a ship is worth a look.
type Notable struct {
	Kind string `json:"kind"` // distress | trouble | biggest | pilot | warship | cruise | tall_ship | towing | rare_type | first_visit
	Text string `json:"text"`
}

// record is what the station has heard so far, for telling what is new, rare or big.
type record struct {
	since   time.Time
	types   map[string]int // passages by type name
	longest [2]struct {    // the two longest ships: a ship is compared with the others
		MMSI   uint32
		Length int
	}
	read time.Time
}

// readRecord reads the record when it is due. It takes the lock only to keep it.
func (t *Tracker) readRecord(now time.Time) {
	t.mu.Lock()
	due := t.db != nil && now.Sub(t.record.read) >= recordEvery
	t.mu.Unlock()
	if !due {
		return
	}
	var rows []struct {
		ShipType int
		Passages int
		First    time.Time
	}
	rec := record{types: map[string]int{}, read: now}
	ships := t.db.Model(&model.Vessel{}).Where("class IN ('A', 'B')")
	err := ships.Select("ship_type, sum(passages) AS passages, min(first_seen) AS first").Group("ship_type").Scan(&rows).Error
	if err == nil {
		longest := rec.longest[:0]
		err = t.db.Model(&model.Vessel{}).Select("mmsi, length").Where("class = 'A' AND length <= ?", MaxLength).
			Order("length DESC, mmsi").Limit(len(rec.longest)).Scan(&longest).Error
		copy(rec.longest[:], longest)
	}
	if err != nil {
		slog.Error("read the ships heard", "err", err)
		return
	}
	for _, r := range rows {
		if rec.since.IsZero() || r.First.Before(rec.since) {
			rec.since = r.First
		}
		if name, _ := ShipType(r.ShipType); name != "" {
			rec.types[name] += r.Passages
		}
	}
	t.mu.Lock()
	t.record = rec
	t.mu.Unlock()
}

// notableOf says why a ship is worth a look, or nil. Only the strongest reason is
// given. Yachts and pleasure craft are mostly somebody's own: they are named only
// when in distress or trouble, so the page never points at a private person.
func notableOf(e *entry, rec record, now time.Time, pilot bool) *Notable {
	if e.Distress {
		return &Notable{"distress", "Distress signal"}
	}
	if e.Class != "A" && e.Class != "B" {
		return nil
	}
	if e.Status != nil && e.Class == "A" {
		switch *e.Status {
		case 2:
			return &Notable{"trouble", "Not under command"}
		case 6:
			return &Notable{"trouble", "Aground"}
		}
	}
	if e.ShipType == 37 || e.ShipType == 36 && e.Length < tallShip {
		return nil
	}
	age := time.Duration(0)
	if !rec.since.IsZero() {
		age = now.Sub(rec.since)
	}
	other := rec.longest[0].Length // the longest of the others
	if rec.longest[0].MMSI == e.MMSI {
		other = rec.longest[1].Length
	}
	passages, heard := rec.types[e.TypeName]
	switch {
	case age >= settledAfter && e.Class == "A" && e.Length >= bigShip && e.Length <= MaxLength && e.Length > other:
		return &Notable{"biggest", fmt.Sprintf("The biggest yet: %d m", e.Length)}
	case pilot:
		return &Notable{"pilot", "Pilot boat alongside"}
	case e.ShipType == 35:
		return &Notable{"warship", "Military"}
	case e.ShipType == 36:
		return &Notable{"tall_ship", "Tall ship"}
	case e.TypeName == "Passenger" && e.Length >= cruiseShip && e.Length <= MaxLength:
		return &Notable{"cruise", "Cruise ship"}
	case e.TypeName == "Towing" && e.moving():
		return &Notable{"towing", "Towing"}
	case age >= rareAfter && e.TypeName != "" && e.TypeName != "Other" && (!heard || passages <= rarePassages):
		return &Notable{"rare_type", "Rare here"}
	case age >= settledAfter && e.earlier == 0 && e.Length >= visitorShip && e.Length <= MaxLength:
		return &Notable{"first_visit", "First visit"}
	}
	return nil
}

// pilotAlongside tells whether a pilot boat is next to a big ship under way. The
// caller holds the lock.
func (t *Tracker) pilotAlongside(e *entry) bool {
	if e.ShipType == 50 || e.Length < visitorShip || !e.moving() || e.Lat == nil {
		return false
	}
	for _, p := range t.live {
		if p.ShipType == 50 && p.moving() && p.Lat != nil && absDur(p.PosAt.Sub(e.PosAt)) < time.Minute &&
			geo.Haversine(*e.Lat, *e.Lon, *p.Lat, *p.Lon) <= pilotNearKm {
			return true
		}
	}
	return false
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
