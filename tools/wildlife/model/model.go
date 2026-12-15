// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Wildlife tool stores: the tag registry (the
// tags and collars one expects, with what identifies them), every transmitter
// heard, each detection (a continuous stretch of hearing one, such as a bird
// flying past or a bat at its roost for the night), and the hits along it
// (each burst of a coded tag; a beacon's pulses, a few seconds at a time).
// Hits are a TimescaleDB hypertable when available.
package model

import (
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/db"
)

const (
	KindCoded  = "coded"  // a coded tag (Lotek NanoTag, Motus)
	KindBeacon = "beacon" // a collar beacon (plain pulsed VHF)
)

// Tag is a tag or collar in the registry: what is expected on the air, and
// what it is on (the species, the project).
type Tag struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Kind      string    `gorm:"size:8;index" json:"kind"`
	MotusID   int       `gorm:"index" json:"motus_id,omitempty"` // Motus tag ID (coded)
	MfgID     string    `gorm:"size:32" json:"mfg_id,omitempty"` // the manufacturer's ID (the Lotek ID)
	Label     string    `gorm:"size:64" json:"label"`
	Species   string    `gorm:"size:96" json:"species"`
	Project   string    `gorm:"size:96" json:"project"`
	FreqHz    float64   `json:"freq_hz"`              // nominal (coded) or the collar's frequency
	OffsetKHz *float64  `json:"offset_khz,omitempty"` // a coded tag's offset from nominal, as registered
	Gap1      float64   `json:"gap1,omitempty"`       // ms, a coded tag's gaps
	Gap2      float64   `json:"gap2,omitempty"`
	Gap3      float64   `json:"gap3,omitempty"`
	BI        float64   `gorm:"column:bi" json:"bi,omitempty"`             // s, a coded tag's burst interval
	PPM       float64   `gorm:"column:ppm" json:"ppm,omitempty"`           // a collar's usual pulses a minute
	MortPPM   float64   `gorm:"column:mort_ppm" json:"mort_ppm,omitempty"` // its pulses a minute in mortality mode
	Notes     string    `gorm:"size:255" json:"notes"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (Tag) TableName() string { return "wildlife_tags" }

// Key is how a registry tag is known on the air and in the Logbook.
func (t Tag) Key() string {
	if t.Kind == KindCoded && t.MotusID > 0 {
		return fmt.Sprintf("motus/%d", t.MotusID)
	}
	return fmt.Sprintf("tag/%d", t.ID)
}

// Transmitter is a tag or beacon that has been heard, with running totals.
type Transmitter struct {
	Key        string    `gorm:"primaryKey;size:96" json:"key"` // motus/<id>, tag/<id>, coded/..., beacon/...
	Kind       string    `gorm:"size:8" json:"kind"`
	TagID      uint      `json:"tag_id,omitempty"`
	FreqHz     float64   `json:"freq_hz"`
	Gaps       string    `gorm:"size:32" json:"gaps,omitempty"` // ms, "22.0,19.6,24.4"
	BI         float64   `gorm:"column:bi" json:"bi,omitempty"`
	PPM        float64   `gorm:"column:ppm" json:"ppm,omitempty"` // the last steady rate
	FirstSeen  time.Time `json:"first_seen"`
	LastSeen   time.Time `gorm:"index" json:"last_seen"`
	Detections int       `json:"detections"`
	Hits       int64     `json:"hits"`
	MaxSNR     float64   `gorm:"column:max_snr" json:"max_snr"`
}

func (Transmitter) TableName() string { return "wildlife_transmitters" }

// Detection is one continuous stretch of hearing a transmitter: it starts with
// its first hit and ends after it has been silent for a while.
type Detection struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Key       string    `gorm:"size:96;index" json:"key"`
	Kind      string    `gorm:"size:8" json:"kind"`
	Start     time.Time `gorm:"index" json:"start"`
	End       time.Time `gorm:"index" json:"end"`
	Hits      int       `json:"hits"`
	MaxSNR    float64   `gorm:"column:max_snr" json:"max_snr"`
	SumSNR    float64   `gorm:"column:sum_snr" json:"-"`
	PeakAt    time.Time `json:"peak_at"` // the strongest hit: closest to the antenna, or in its beam
	MinPPM    float64   `gorm:"column:min_ppm" json:"min_ppm,omitempty"`
	MaxPPM    float64   `gorm:"column:max_ppm" json:"max_ppm,omitempty"`
	Mortality bool      `json:"mortality"`
	Radios    string    `gorm:"size:255" json:"radios"`
	Open      bool      `gorm:"index" json:"open"`
}

func (Detection) TableName() string { return "wildlife_detections" }

// Hit is a burst of a coded tag, or a beacon's pulses over a few seconds.
type Hit struct {
	Time        time.Time `json:"time"`
	DetectionID uint      `json:"detection_id"`
	Key         string    `json:"key"`
	Radio       string    `json:"radio"`
	SNR         float64   `gorm:"column:snr" json:"snr"`
	Sig         float64   `json:"sig"`
	FreqHz      float64   `json:"freq_hz"`
	PPM         float64   `gorm:"column:ppm" json:"ppm,omitempty"`
	Pulses      int       `json:"pulses"`
}

func (Hit) TableName() string { return "wildlife_hits" }

// Migrate creates the tables. Hits become a hypertable with a retention policy
// when TimescaleDB is enabled; otherwise Purge does the retention.
func Migrate(gdb *gorm.DB, retentionDays int) (hypertable bool, err error) {
	if err := gdb.AutoMigrate(&Tag{}, &Transmitter{}, &Detection{}); err != nil {
		return false, fmt.Errorf("migrate wildlife: %w", err)
	}
	err = gdb.Exec(`CREATE TABLE IF NOT EXISTS wildlife_hits (
		time         timestamptz NOT NULL,
		detection_id bigint NOT NULL,
		key          varchar(96) NOT NULL,
		radio        varchar(128) NOT NULL DEFAULT '',
		snr          double precision NOT NULL,
		sig          double precision NOT NULL DEFAULT 0,
		freq_hz      double precision NOT NULL DEFAULT 0,
		ppm          double precision NOT NULL DEFAULT 0,
		pulses       integer NOT NULL DEFAULT 1)`).Error
	if err != nil {
		return false, fmt.Errorf("create wildlife_hits: %w", err)
	}
	for _, ix := range []string{
		"CREATE INDEX IF NOT EXISTS idx_wildlife_hits_detection ON wildlife_hits (detection_id, time)",
		"CREATE INDEX IF NOT EXISTS idx_wildlife_hits_key ON wildlife_hits (key, time DESC)",
	} {
		if err := gdb.Exec(ix).Error; err != nil {
			return false, fmt.Errorf("index wildlife_hits: %w", err)
		}
	}
	var available int64
	gdb.Raw("SELECT count(*) FROM pg_available_extensions WHERE name = 'timescaledb'").Scan(&available)
	if available == 0 || gdb.Exec("CREATE EXTENSION IF NOT EXISTS timescaledb").Error != nil {
		return false, nil
	}
	if err := gdb.Exec("SELECT create_hypertable('wildlife_hits', 'time', if_not_exists => TRUE, migrate_data => TRUE)").Error; err != nil {
		slog.Warn("wildlife_hits hypertable", "err", err)
		return false, nil
	}
	db.Keep(gdb, "wildlife_hits", retentionDays)
	return true, nil
}

// Purge deletes hits older than days (for plain PostgreSQL; no-op for days <= 0).
func Purge(gdb *gorm.DB, days int) {
	if days <= 0 {
		return
	}
	if r := gdb.Exec("DELETE FROM wildlife_hits WHERE time < ?", time.Now().AddDate(0, 0, -days)); r.Error != nil {
		slog.Error("purge wildlife hits", "err", r.Error)
	}
}
