// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Exposure tool stores: one row per band and
// minute (a TimescaleDB hypertable when available), and its settings.
package model

import (
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/db"
)

// Sample is one band over one minute. X is the band's power referenced to the
// receiver's noise floor (Hz: Σ (power/floor − 1) × bin width), so the field
// follows from today's calibration, not the one at the time.
type Sample struct {
	Time time.Time `gorm:"not null"`
	Band string    `gorm:"size:16;not null"`
	Rx   string    `gorm:"size:16"` // receiver kind, for its noise figure
	X    float64
	XMax float64
	N    int // sweeps in the minute
}

func (Sample) TableName() string { return "exposure_samples" }

// Setting is a stored settings document.
type Setting struct {
	Key   string `gorm:"primaryKey;size:32"`
	Value string `gorm:"type:jsonb;not null"`
}

func (Setting) TableName() string { return "exposure_settings" }

// Migrate creates the tables. Samples become a hypertable with a retention
// policy when TimescaleDB is enabled; otherwise Purge does the retention.
func Migrate(gdb *gorm.DB, retentionDays int) (hypertable bool, err error) {
	if err := gdb.AutoMigrate(&Sample{}, &Setting{}); err != nil {
		return false, fmt.Errorf("migrate exposure: %w", err)
	}
	if err := gdb.Exec("CREATE INDEX IF NOT EXISTS idx_exposure_samples_time ON exposure_samples (time DESC)").Error; err != nil {
		return false, fmt.Errorf("index exposure_samples: %w", err)
	}
	var available int64
	gdb.Raw("SELECT count(*) FROM pg_available_extensions WHERE name = 'timescaledb'").Scan(&available)
	if available == 0 || gdb.Exec("CREATE EXTENSION IF NOT EXISTS timescaledb").Error != nil {
		return false, nil
	}
	if err := gdb.Exec("SELECT create_hypertable('exposure_samples', 'time', if_not_exists => TRUE, migrate_data => TRUE)").Error; err != nil {
		slog.Warn("exposure_samples hypertable", "err", err)
		return false, nil
	}
	db.Keep(gdb, "exposure_samples", retentionDays)
	return true, nil
}

// Purge deletes samples older than days (for plain PostgreSQL; no-op for days <= 0).
func Purge(gdb *gorm.DB, days int) {
	if days <= 0 {
		return
	}
	if r := gdb.Exec("DELETE FROM exposure_samples WHERE time < ?", time.Now().AddDate(0, 0, -days)); r.Error != nil {
		slog.Error("purge exposure samples", "err", r.Error)
	}
}
