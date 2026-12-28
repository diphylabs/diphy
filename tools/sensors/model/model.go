// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Sensors tool stores: every device it has heard
// (weather stations, tyre sensors, meters, remotes ...) with its last values,
// and the readings over time. Readings are a TimescaleDB hypertable when
// available.
package model

import (
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/db"
)

// Sensor is one device (its entity key), with what it said last and running totals.
type Sensor struct {
	Key       string    `gorm:"primaryKey;size:128" json:"key"` // sensor/<model>/<id>, as in the Logbook
	Model     string    `gorm:"size:64;index" json:"model"`
	SensorID  string    `gorm:"size:64" json:"id"`
	Channel   string    `gorm:"size:16" json:"channel"`
	Category  string    `gorm:"size:16;index" json:"category"` // weather | tyre | energy | security | other
	FreqHz    float64   `json:"freq_hz"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `gorm:"index" json:"last_seen"`
	Messages  int64     `json:"messages"`                                                     // transmissions heard (repeats within one burst count once)
	Last      string    `gorm:"type:jsonb;not null;default:'{}'" json:"last"`                 // the last values
	SNR       float64   `json:"snr"`                                                          // dB, the last transmission
	Radios    string    `gorm:"size:255" json:"radios"`                                       // radios that heard it, comma-separated
	Replaces  string    `gorm:"size:128;not null;default:'';index" json:"replaces,omitempty"` // the key it had before (a new battery often means a new id), as someone linked them
}

func (Sensor) TableName() string { return "sensors" }

// Reading is one stored transmission of a device: its values at that time.
type Reading struct {
	Time      time.Time `json:"time"`
	SensorKey string    `json:"-"`
	Data      string    `json:"data"` // JSON object of the values
	SNR       *float64  `json:"snr,omitempty"`
}

func (Reading) TableName() string { return "sensor_readings" }

// Migrate creates the tables. Readings become a hypertable with a retention
// policy when TimescaleDB is enabled (Labs enables it for events); otherwise
// Purge does the retention.
func Migrate(gdb *gorm.DB, retentionDays int) (hypertable bool, err error) {
	if err := gdb.AutoMigrate(&Sensor{}); err != nil {
		return false, fmt.Errorf("migrate sensors: %w", err)
	}
	err = gdb.Exec(`CREATE TABLE IF NOT EXISTS sensor_readings (
		time       timestamptz NOT NULL,
		sensor_key varchar(128) NOT NULL,
		data       jsonb NOT NULL DEFAULT '{}',
		snr        double precision)`).Error
	if err != nil {
		return false, fmt.Errorf("create sensor_readings: %w", err)
	}
	if err := gdb.Exec("CREATE INDEX IF NOT EXISTS idx_sensor_readings_key ON sensor_readings (sensor_key, time DESC)").Error; err != nil {
		return false, fmt.Errorf("index sensor_readings: %w", err)
	}
	var available int64
	gdb.Raw("SELECT count(*) FROM pg_available_extensions WHERE name = 'timescaledb'").Scan(&available)
	if available == 0 || gdb.Exec("CREATE EXTENSION IF NOT EXISTS timescaledb").Error != nil {
		return false, nil
	}
	if err := gdb.Exec("SELECT create_hypertable('sensor_readings', 'time', if_not_exists => TRUE, migrate_data => TRUE)").Error; err != nil {
		slog.Warn("sensor_readings hypertable", "err", err)
		return false, nil
	}
	db.Keep(gdb, "sensor_readings", retentionDays)
	return true, nil
}

// Purge deletes readings older than days (for plain PostgreSQL; no-op for days <= 0).
func Purge(gdb *gorm.DB, days int) {
	if days <= 0 {
		return
	}
	if r := gdb.Exec("DELETE FROM sensor_readings WHERE time < ?", time.Now().AddDate(0, 0, -days)); r.Error != nil {
		slog.Error("purge sensor readings", "err", r.Error)
	}
}
