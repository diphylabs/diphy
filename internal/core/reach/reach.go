// SPDX-License-Identifier: AGPL-3.0-or-later

// Package reach works out how far a station hears in each direction, from the
// positions a tool stored.
package reach

import (
	"math"
	"sync"
	"time"

	"gorm.io/gorm"
)

const (
	hours = 24
	every = 10 * time.Minute // it reads a day of positions: often enough for something that changes this slowly
	step  = 10               // degrees
)

// Reach is how far the station heard in each direction, over the last day.
type Reach struct {
	Hours int       `json:"hours"`
	Step  int       `json:"step"` // degrees between bearings
	Km    []float64 `json:"km"`   // from north, clockwise; empty without an antenna location
}

// Source is a table of positions (time, lat, lon). Table and Where go into the query as they are.
type Source struct {
	Table string
	Where string  // which positions count, when not all of them
	MaxKm float64 // farther than anything can be heard: a wrong position
}

// Reader reads the reach and keeps it a while.
type Reader struct {
	mu       sync.Mutex
	kept     Reach
	lat, lon float64 // the location it is for
	read     time.Time
}

// Read returns the reach around an antenna: none when its location is not known.
func (r *Reader) Read(db *gorm.DB, src Source, lat, lon *float64) (Reach, error) {
	out := Reach{Hours: hours, Step: step, Km: []float64{}}
	if lat == nil || lon == nil {
		return out, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lat == *lat && r.lon == *lon && time.Since(r.read) < every {
		return r.kept, nil
	}
	where := ""
	if src.Where != "" {
		where = " AND " + src.Where
	}
	var rows []struct {
		B  int
		Km float64
	}
	// Flat-earth distances: within 1 % at these ranges, and cheap over a day of positions.
	err := db.Raw(`SELECT (floor((degrees(atan2(x, y)) + 360) / ?)::int % ?) AS b, max(sqrt(x * x + y * y)) AS km FROM (
			SELECT (lon - ?) * 111.32 * cos(radians(?)) AS x, (lat - ?) * 111.32 AS y FROM `+src.Table+` WHERE time >= ?`+where+`) p
		WHERE x * x + y * y < ? GROUP BY 1`,
		step, 360/step, *lon, *lat, *lat, time.Now().Add(-hours*time.Hour), src.MaxKm*src.MaxKm).Scan(&rows).Error
	if err != nil {
		return out, err
	}
	out.Km = make([]float64, 360/step)
	for _, row := range rows {
		out.Km[row.B] = math.Round(row.Km)
	}
	r.kept, r.lat, r.lon, r.read = out, *lat, *lon, time.Now()
	return out, nil
}
