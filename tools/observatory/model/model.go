// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model defines the Observatory's own tables: tracked signals, their
// sampled observations and the sweep summaries.
package model

import (
	"fmt"
	"log/slog"
	"math"
	"time"

	"gorm.io/gorm"
)

// Signal is a tracked emitter: one row per distinct transmission identified in the spectrum.
type Signal struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	CenterHz    float64   `gorm:"index;not null" json:"center_hz"`
	BandwidthHz float64   `json:"bandwidth_hz"`
	PeakDbm     float64   `json:"peak_dbm"`
	AvgDbm      float64   `json:"avg_dbm"`
	LastDbm     float64   `json:"last_dbm"`
	NoiseDbm    float64   `json:"noise_dbm"`
	SNRDb       float64   `json:"snr_db"`
	Duty        float64   `json:"duty"` // smoothed share of sweeps in which the signal was present
	Hits        int64     `json:"hits"`
	Sweeps      int64     `json:"sweeps"`
	Service     string    `gorm:"size:16;index" json:"service"`
	Band        string    `gorm:"size:96" json:"band"`
	Label       string    `gorm:"size:128" json:"label"`
	Modulation  string    `gorm:"size:64" json:"modulation"`
	Active      bool      `gorm:"index" json:"active"`
	FirstSeen   time.Time `gorm:"index" json:"first_seen"`
	LastSeen    time.Time `gorm:"index" json:"last_seen"`
	DeviceID    uint      `gorm:"index" json:"device_id"` // device that last detected it
	Notes       string    `gorm:"type:text" json:"notes"`
	Logged      bool      `gorm:"not null;default:false;index" json:"logged"` // picked to go to the Logbook

	// Fingerprint and identification
	Bw3Hz        float64    `json:"bw3_hz"`
	Bw20Hz       float64    `json:"bw20_hz"`
	CarrierDb    float64    `json:"carrier_db"`
	Shape        string     `gorm:"size:16" json:"shape"`
	IdentScore   float64    `json:"ident_score"`
	IdentSource  string     `gorm:"size:16" json:"ident_source"`                // iq | spectrum | band
	Candidates   string     `gorm:"type:text" json:"candidates"`                // JSON list of scored interpretations
	LabelLocked  bool       `gorm:"not null;default:false" json:"label_locked"` // label set by the analyst: not overwritten
	IQSummary    string     `gorm:"size:255" json:"iq_summary"`
	IQFeatures   string     `gorm:"type:text" json:"iq_features"` // JSON of the last IQ analysis
	IdentifiedAt *time.Time `json:"identified_at"`                // last IQ identification
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// Lock is a band someone locked to study. The Observatory tracks and identifies
// signals inside locked bands (and in what is saved in the Logbook); everyone using it shares them.
type Lock struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	N         int       `gorm:"not null" json:"n"` // L1, L2… as the page names it
	Lo        float64   `gorm:"not null" json:"lo"`
	Hi        float64   `gorm:"not null" json:"hi"`
	Notes     string    `gorm:"type:text" json:"notes"`
	Logged    bool      `gorm:"not null;default:false" json:"logged"` // saved as a band in the Logbook
	Name      string    `gorm:"size:128" json:"name"`                 // what the band is called there
	CreatedBy string    `gorm:"size:64" json:"created_by"`
	CreatedAt time.Time `json:"created"`
}

// BandKey is the Logbook key of a band saved from a lock: observatory/band/<lo>-<hi> (Hz).
func BandKey(lo, hi float64) string {
	return fmt.Sprintf("observatory/band/%.0f-%.0f", math.Round(lo), math.Round(hi))
}

// BandAttrs are a band entry's attributes: its range.
func BandAttrs(lo, hi float64) string {
	return fmt.Sprintf(`{"lo_hz":%.0f,"hi_hz":%.0f,"bandwidth_hz":%.0f}`, math.Round(lo), math.Round(hi), math.Round(hi)-math.Round(lo))
}

// Observation is a sampled measurement of a signal (rate-limited per signal).
type Observation struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	SignalID    uint      `gorm:"index:idx_obs_signal_time,priority:1;not null" json:"signal_id"`
	Signal      *Signal   `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	DeviceID    uint      `gorm:"index" json:"device_id"`
	Time        time.Time `gorm:"index:idx_obs_signal_time,priority:2;index" json:"time"`
	CenterHz    float64   `json:"center_hz"`
	BandwidthHz float64   `json:"bandwidth_hz"`
	PowerDbm    float64   `json:"power_dbm"`
	NoiseDbm    float64   `json:"noise_dbm"`
	SNRDb       float64   `json:"snr_db"`
}

// Sweep is a periodic summary of the sweeps a scanner segment completed.
type Sweep struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	DeviceID   uint      `gorm:"index" json:"device_id"`
	Segment    int       `json:"segment"`
	StartedAt  time.Time `gorm:"index" json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
	Frames     int       `json:"frames"` // sweeps summarised by this row
	LoHz       float64   `json:"lo_hz"`
	HiHz       float64   `json:"hi_hz"`
	BinHz      float64   `json:"bin_hz"`
	Bins       int       `json:"bins"`
	NoiseDbm   float64   `json:"noise_dbm"` // median floor of the last sweep
	Detections int       `json:"detections"`
}

// Migrate creates or updates the Observatory tables.
func Migrate(gdb *gorm.DB) error {
	// Rows from before a column existed: give them its default before migrating (NOT NULL needs it).
	if gdb.Migrator().HasColumn(&Signal{}, "label_locked") {
		gdb.Exec("UPDATE signals SET label_locked = false WHERE label_locked IS NULL")
	}
	if err := gdb.AutoMigrate(&Signal{}, &Observation{}, &Sweep{}, &Lock{}); err != nil {
		return fmt.Errorf("migrate observatory: %w", err)
	}
	return nil
}

// Purge deletes observations and sweep summaries older than days (no-op for days <= 0).
func Purge(gdb *gorm.DB, days int) {
	if days <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	if r := gdb.Where("time < ?", cutoff).Delete(&Observation{}); r.Error != nil {
		slog.Error("purge observations", "err", r.Error)
	} else if r.RowsAffected > 0 {
		slog.Info("purged observations", "rows", r.RowsAffected)
	}
	if r := gdb.Where("started_at < ?", cutoff).Delete(&Sweep{}); r.Error != nil {
		slog.Error("purge sweeps", "err", r.Error)
	}
}
