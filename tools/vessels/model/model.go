// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Vessels tool stores: every station it has heard
// (ships, base stations, aids to navigation), each passage (a continuous
// stretch of reception of one of them), and the positions along it. Positions
// are a TimescaleDB hypertable when available.
package model

import (
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/db"
)

// Vessel is one AIS station (MMSI), with what it says about itself and running totals.
type Vessel struct {
	MMSI        uint32    `gorm:"primaryKey;autoIncrement:false" json:"mmsi"`
	Class       string    `gorm:"size:8" json:"class"` // A | B | base | aton | sar
	Name        string    `gorm:"size:32;index" json:"name"`
	Callsign    string    `gorm:"size:8" json:"callsign"`
	IMO         uint32    `json:"imo"`
	ShipType    int       `json:"ship_type"` // AIS ship type code; for an aid to navigation its aid type
	Length      int       `json:"length"`    // m (to bow + to stern)
	Beam        int       `json:"beam"`      // m (to port + to starboard)
	Draught     float64   `json:"draught"`   // m, the last one reported
	Destination string    `gorm:"size:32" json:"destination"`
	FirstSeen   time.Time `json:"first_seen"`
	LastSeen    time.Time `gorm:"index" json:"last_seen"`
	Passages    int       `json:"passages"`
	Messages    int64     `json:"messages"`
	MaxRangeKm  float64   `json:"max_range_km"`
}

func (Vessel) TableName() string { return "vessels" }

// Passage is one continuous stretch of reception of a station: it starts when it
// is first heard and ends after it has been silent for a while.
type Passage struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	MMSI        uint32    `gorm:"index" json:"mmsi"`
	Name        string    `gorm:"size:32;index" json:"name"`
	Destination string    `gorm:"size:32" json:"destination"`
	Start       time.Time `gorm:"index" json:"start"`
	End         time.Time `gorm:"index" json:"end"`
	Messages    int64     `json:"messages"`
	Positions   int       `json:"positions"`
	Draught     float64   `json:"draught"` // m, the last one reported (0: none, or a passage from before it was kept)
	MaxSpeedKn  float64   `json:"max_speed_kn"`
	MaxRangeKm  float64   `json:"max_range_km"`
	MaxSignal   float64   `json:"max_signal"`
	Radios      string    `gorm:"size:255" json:"radios"` // radios that heard it, comma-separated
	Open        bool      `gorm:"index" json:"open"`      // still being received
}

func (Passage) TableName() string { return "vessel_passages" }

// Position is one stored point of a passage's track.
type Position struct {
	Time      time.Time `json:"time"`
	PassageID uint      `json:"passage_id"`
	MMSI      uint32    `json:"mmsi"`
	Lat       float64   `json:"lat"`
	Lon       float64   `json:"lon"`
	SOG       *float64  `json:"sog"`     // speed over ground, knots
	COG       *float64  `json:"cog"`     // course over ground, degrees true
	Heading   *int      `json:"heading"` // degrees true
	Status    *int      `json:"status"`  // navigation status
	Signal    float64   `json:"signal"`  // dB
}

func (Position) TableName() string { return "vessel_positions" }

// Migrate creates the tables. Positions become a hypertable with a retention
// policy when TimescaleDB is enabled (Labs enables it for events); otherwise
// Purge does the retention.
func Migrate(gdb *gorm.DB, retentionDays int) (hypertable bool, err error) {
	if err := gdb.AutoMigrate(&Vessel{}, &Passage{}); err != nil {
		return false, fmt.Errorf("migrate vessels: %w", err)
	}
	err = gdb.Exec(`CREATE TABLE IF NOT EXISTS vessel_positions (
		time       timestamptz NOT NULL,
		passage_id bigint NOT NULL,
		mmsi       bigint NOT NULL,
		lat        double precision NOT NULL,
		lon        double precision NOT NULL,
		sog        double precision,
		cog        double precision,
		heading    integer,
		status     integer,
		signal     double precision)`).Error
	if err != nil {
		return false, fmt.Errorf("create vessel_positions: %w", err)
	}
	for _, ix := range []string{
		"CREATE INDEX IF NOT EXISTS idx_vessel_positions_passage ON vessel_positions (passage_id, time)",
		"CREATE INDEX IF NOT EXISTS idx_vessel_positions_time ON vessel_positions (time DESC)",
	} {
		if err := gdb.Exec(ix).Error; err != nil {
			return false, fmt.Errorf("index vessel_positions: %w", err)
		}
	}
	var available int64
	gdb.Raw("SELECT count(*) FROM pg_available_extensions WHERE name = 'timescaledb'").Scan(&available)
	if available == 0 || gdb.Exec("CREATE EXTENSION IF NOT EXISTS timescaledb").Error != nil {
		return false, nil
	}
	if err := gdb.Exec("SELECT create_hypertable('vessel_positions', 'time', if_not_exists => TRUE, migrate_data => TRUE)").Error; err != nil {
		slog.Warn("vessel_positions hypertable", "err", err)
		return false, nil
	}
	db.Keep(gdb, "vessel_positions", retentionDays)
	return true, nil
}

// Purge deletes positions older than days (for plain PostgreSQL; no-op for days <= 0).
func Purge(gdb *gorm.DB, days int) {
	if days <= 0 {
		return
	}
	if r := gdb.Exec("DELETE FROM vessel_positions WHERE time < ?", time.Now().AddDate(0, 0, -days)); r.Error != nil {
		slog.Error("purge vessel positions", "err", r.Error)
	}
}
