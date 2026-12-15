// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Aircraft tool stores: every aircraft it has heard,
// each flight (a continuous stretch of reception of one aircraft), and the
// positions along it. Positions are a TimescaleDB hypertable when available.
package model

import (
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/db"
)

// Aircraft is one transponder (ICAO 24-bit address), with what the aircraft
// database says about it and running totals.
type Aircraft struct {
	Hex          string    `gorm:"primaryKey;size:6" json:"hex"`
	Registration string    `gorm:"size:16" json:"registration"`
	TypeCode     string    `gorm:"size:8" json:"type_code"`  // ICAO type designator, e.g. A320
	TypeDesc     string    `gorm:"size:8" json:"type_desc"`  // ICAO description, e.g. L2J (landplane, 2 jets)
	WTC          string    `gorm:"size:2" json:"wtc"`        // wake turbulence category: L, M, H, J
	TypeName     string    `gorm:"size:96" json:"type_name"` // manufacturer and model, e.g. Airbus A-320
	Country      string    `gorm:"size:64" json:"country"`   // State of registry, from the address block
	Callsign     string    `gorm:"size:8" json:"callsign"`   // the last one heard
	Category     string    `gorm:"size:2" json:"category"`   // ADS-B emitter category, e.g. A3
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `gorm:"index" json:"last_seen"`
	Flights      int       `json:"flights"`
	Messages     int64     `json:"messages"`
	MaxAltFt     int       `json:"max_alt_ft"`
	MaxRangeKm   float64   `json:"max_range_km"`
}

func (Aircraft) TableName() string { return "aircraft" }

// Flight is one continuous stretch of reception of an aircraft: it starts when
// the aircraft is first heard and ends after it has been silent for a while.
type Flight struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	Hex        string    `gorm:"size:6;index" json:"hex"`
	Callsign   string    `gorm:"size:8;index" json:"callsign"`
	Operator   string    `gorm:"size:96" json:"operator"` // the airline behind the callsign, if it is one
	Squawk     string    `gorm:"size:4" json:"squawk"`
	Start      time.Time `gorm:"index" json:"start"`
	End        time.Time `gorm:"index" json:"end"`
	Messages   int64     `json:"messages"`
	Positions  int       `json:"positions"`
	MinAltFt   *int      `json:"min_alt_ft"`
	MaxAltFt   *int      `json:"max_alt_ft"`
	MaxRangeKm float64   `json:"max_range_km"`
	MaxRSSI    float64   `json:"max_rssi"`
	Radios     string    `gorm:"size:255" json:"radios"`   // radios that heard it, comma-separated
	Emergency  string    `gorm:"size:16" json:"emergency"` // emergency status or squawk 7500/7600/7700, if any
	Open       bool      `gorm:"index" json:"open"`        // still being received
}

func (Flight) TableName() string { return "aircraft_flights" }

// Position is one stored point of a flight's track.
type Position struct {
	Time     time.Time `json:"time"`
	FlightID uint      `json:"flight_id"`
	Hex      string    `json:"hex"`
	Lat      float64   `json:"lat"`
	Lon      float64   `json:"lon"`
	AltFt    *int      `json:"alt_ft"` // barometric; nil on the ground or unknown
	GS       *float64  `json:"gs"`     // ground speed, knots
	Track    *float64  `json:"track"`  // degrees true
	RSSI     float64   `json:"rssi"`   // dBFS
}

func (Position) TableName() string { return "aircraft_positions" }

// Migrate creates the tables. Positions become a hypertable with a retention
// policy when TimescaleDB is enabled (Labs enables it for events); otherwise
// Purge does the retention.
func Migrate(gdb *gorm.DB, retentionDays int) (hypertable bool, err error) {
	if err := gdb.AutoMigrate(&Aircraft{}, &Flight{}); err != nil {
		return false, fmt.Errorf("migrate aircraft: %w", err)
	}
	err = gdb.Exec(`CREATE TABLE IF NOT EXISTS aircraft_positions (
		time      timestamptz NOT NULL,
		flight_id bigint NOT NULL,
		hex       varchar(6) NOT NULL,
		lat       double precision NOT NULL,
		lon       double precision NOT NULL,
		alt_ft    integer,
		gs        double precision,
		track     double precision,
		rssi      double precision)`).Error
	if err != nil {
		return false, fmt.Errorf("create aircraft_positions: %w", err)
	}
	for _, ix := range []string{
		"CREATE INDEX IF NOT EXISTS idx_aircraft_positions_flight ON aircraft_positions (flight_id, time)",
		"CREATE INDEX IF NOT EXISTS idx_aircraft_positions_time ON aircraft_positions (time DESC)",
	} {
		if err := gdb.Exec(ix).Error; err != nil {
			return false, fmt.Errorf("index aircraft_positions: %w", err)
		}
	}
	var available int64
	gdb.Raw("SELECT count(*) FROM pg_available_extensions WHERE name = 'timescaledb'").Scan(&available)
	if available == 0 || gdb.Exec("CREATE EXTENSION IF NOT EXISTS timescaledb").Error != nil {
		return false, nil
	}
	if err := gdb.Exec("SELECT create_hypertable('aircraft_positions', 'time', if_not_exists => TRUE, migrate_data => TRUE)").Error; err != nil {
		slog.Warn("aircraft_positions hypertable", "err", err)
		return false, nil
	}
	db.Keep(gdb, "aircraft_positions", retentionDays)
	return true, nil
}

// Purge deletes positions older than days (for plain PostgreSQL; no-op for days <= 0).
func Purge(gdb *gorm.DB, days int) {
	if days <= 0 {
		return
	}
	if r := gdb.Exec("DELETE FROM aircraft_positions WHERE time < ?", time.Now().AddDate(0, 0, -days)); r.Error != nil {
		slog.Error("purge aircraft positions", "err", r.Error)
	}
}
