// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Drones tool stores: every drone it has heard by
// Remote ID, each flight (a continuous stretch of reception of one of them), and
// the positions along it with where its pilot was. Positions are a TimescaleDB
// hypertable when available.
package model

import (
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/db"
)

// Drone is one drone, by its Remote ID, with what it says about itself and running totals.
type Drone struct {
	Key          string    `gorm:"primaryKey;size:64" json:"key"` // serial:<id>, reg:<id>, session:<id> ... or ble:<address>
	UASID        string    `gorm:"column:uas_id;size:32;index" json:"uas_id"`
	IDType       int       `json:"id_type"`
	UAType       int       `gorm:"column:ua_type" json:"ua_type"`
	Registration string    `gorm:"size:32" json:"registration"` // a CAA registration, when it sends one besides its serial
	OperatorID   string    `gorm:"size:32;index" json:"operator_id"`
	Description  string    `gorm:"size:32" json:"description"` // Self-ID text, the last one
	ClassEU      string    `gorm:"column:class_eu;size:16" json:"class_eu"`
	Address      string    `gorm:"size:17" json:"address"` // the last Bluetooth address
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `gorm:"index" json:"last_seen"`
	Flights      int       `json:"flights"`
	Messages     int64     `json:"messages"`
	MaxHeight    float64   `json:"max_height"`
	MaxRangeKm   float64   `json:"max_range_km"`
}

func (Drone) TableName() string { return "drones" }

// Flight is one continuous stretch of reception of a drone: it starts when it is
// first heard and ends after it has been silent for a while.
type Flight struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	DroneKey    string    `gorm:"size:64;index" json:"drone_key"`
	UASID       string    `gorm:"column:uas_id;size:32;index" json:"uas_id"`
	OperatorID  string    `gorm:"size:32" json:"operator_id"`
	Description string    `gorm:"size:32" json:"description"`
	Start       time.Time `gorm:"index" json:"start"`
	End         time.Time `gorm:"index" json:"end"`
	Messages    int64     `json:"messages"`
	Positions   int       `json:"positions"`
	MaxHeight   float64   `json:"max_height"`   // m above takeoff or ground
	MaxAltitude float64   `json:"max_altitude"` // m, geodetic
	MaxSpeed    float64   `json:"max_speed"`    // m/s
	MaxRangeKm  float64   `json:"max_range_km"` // from the receiver
	MaxPilotKm  float64   `json:"max_pilot_km"` // the farthest it went from its pilot
	PilotLat    *float64  `json:"pilot_lat"`    // where the pilot was first reported
	PilotLon    *float64  `json:"pilot_lon"`
	Radios      string    `gorm:"size:255" json:"radios"`
	Emergency   bool      `json:"emergency"`
	Open        bool      `gorm:"index" json:"open"`
}

func (Flight) TableName() string { return "drone_flights" }

// Position is one stored point of a flight's track, with the pilot's position then.
type Position struct {
	Time     time.Time `json:"time"`
	FlightID uint      `json:"flight_id"`
	DroneKey string    `json:"drone_key"`
	Lat      float64   `json:"lat"`
	Lon      float64   `json:"lon"`
	AltGeo   *float64  `json:"alt_geo"`
	Height   *float64  `json:"height"`
	Speed    *float64  `json:"speed"`
	Course   *float64  `json:"course"`
	VSpeed   *float64  `gorm:"column:vspeed" json:"vspeed"`
	Status   int       `json:"status"`
	PilotLat *float64  `json:"pilot_lat"`
	PilotLon *float64  `json:"pilot_lon"`
	RSSI     float64   `gorm:"column:rssi" json:"rssi"`
}

func (Position) TableName() string { return "drone_positions" }

// Migrate creates the tables. Positions become a hypertable with a retention
// policy when TimescaleDB is enabled; otherwise Purge does the retention.
func Migrate(gdb *gorm.DB, retentionDays int) (hypertable bool, err error) {
	if err := gdb.AutoMigrate(&Drone{}, &Flight{}); err != nil {
		return false, fmt.Errorf("migrate drones: %w", err)
	}
	err = gdb.Exec(`CREATE TABLE IF NOT EXISTS drone_positions (
		time      timestamptz NOT NULL,
		flight_id bigint NOT NULL,
		drone_key varchar(64) NOT NULL,
		lat       double precision NOT NULL,
		lon       double precision NOT NULL,
		alt_geo   double precision,
		height    double precision,
		speed     double precision,
		course    double precision,
		vspeed    double precision,
		status    integer NOT NULL DEFAULT 0,
		pilot_lat double precision,
		pilot_lon double precision,
		rssi      double precision NOT NULL DEFAULT 0)`).Error
	if err != nil {
		return false, fmt.Errorf("create drone_positions: %w", err)
	}
	for _, ix := range []string{
		"CREATE INDEX IF NOT EXISTS idx_drone_positions_flight ON drone_positions (flight_id, time)",
		"CREATE INDEX IF NOT EXISTS idx_drone_positions_time ON drone_positions (time DESC)",
	} {
		if err := gdb.Exec(ix).Error; err != nil {
			return false, fmt.Errorf("index drone_positions: %w", err)
		}
	}
	var available int64
	gdb.Raw("SELECT count(*) FROM pg_available_extensions WHERE name = 'timescaledb'").Scan(&available)
	if available == 0 || gdb.Exec("CREATE EXTENSION IF NOT EXISTS timescaledb").Error != nil {
		return false, nil
	}
	if err := gdb.Exec("SELECT create_hypertable('drone_positions', 'time', if_not_exists => TRUE, migrate_data => TRUE)").Error; err != nil {
		slog.Warn("drone_positions hypertable", "err", err)
		return false, nil
	}
	db.Keep(gdb, "drone_positions", retentionDays)
	return true, nil
}

// Purge deletes positions older than days (for plain PostgreSQL; no-op for days <= 0).
func Purge(gdb *gorm.DB, days int) {
	if days <= 0 {
		return
	}
	if r := gdb.Exec("DELETE FROM drone_positions WHERE time < ?", time.Now().AddDate(0, 0, -days)); r.Error != nil {
		slog.Error("purge drone positions", "err", r.Error)
	}
}
