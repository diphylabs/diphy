// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Science tool stores: hydrogen-line spectra,
// meteor echoes and carrier Doppler readings, each over time. All three are
// TimescaleDB hypertables when available.
package model

import (
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/db"
)

// Spectrum is one integration of the hydrogen line.
type Spectrum struct {
	Time      time.Time `json:"time"` // its end
	Radio     string    `json:"radio"`
	Seconds   float64   `json:"seconds"` // how long it integrated (start to end)
	Rest      float64   `json:"rest"`
	F0        float64   `json:"f0"`
	DF        float64   `json:"df"`
	Ratio     []byte    `json:"-"` // float32, little endian
	Noise     float64   `json:"noise"`
	Peak      float64   `json:"peak"`
	PeakHz    float64   `gorm:"column:peak_hz" json:"peak_hz"`
	SNR       float64   `json:"snr"`
	Area      float64   `json:"area"`
	PowerDB   float64   `gorm:"column:power_db" json:"power_db"`
	SecondsOn float64   `json:"seconds_on"`
	Switched  bool      `json:"switched"`
	RA        *float64  `gorm:"column:ra" json:"ra,omitempty"`
	Dec       *float64  `json:"dec,omitempty"`
	L         *float64  `json:"l,omitempty"`
	B         *float64  `json:"b,omitempty"`
	VLSRCorr  *float64  `gorm:"column:vlsr_corr" json:"vlsr_corr,omitempty"`
}

func (Spectrum) TableName() string { return "science_spectra" }

// Echo is one meteor echo.
type Echo struct {
	Time     time.Time `json:"time"` // its start
	Radio    string    `json:"radio"`
	FreqHz   float64   `json:"freq_hz"`
	Duration float64   `json:"duration"`
	PeakSNR  float64   `gorm:"column:peak_snr" json:"peak_snr"`
	Doppler  float64   `json:"doppler"`
	Long     bool      `json:"long"`
	Img      []byte    `json:"-"`
	ImgW     int       `json:"img_w"`
	ImgH     int       `json:"img_h"`
	ImgDT    float64   `gorm:"column:img_dt" json:"img_dt"`
}

func (Echo) TableName() string { return "science_echoes" }

// Reading is a carrier over ten seconds: the median of its once-a-second
// readings, with the radio's clock error taken out when there is a reference.
type Reading struct {
	Time    time.Time `json:"time"`
	Radio   string    `json:"radio"`
	FreqHz  float64   `json:"freq_hz"`
	Doppler float64   `json:"doppler"` // Hz
	Raw     float64   `json:"raw"`     // Hz, as measured (before the reference)
	LevelDB float64   `gorm:"column:level_db" json:"level_db"`
	SNRDB   float64   `gorm:"column:snr_db" json:"snr_db"`
}

func (Reading) TableName() string { return "science_doppler" }

// Floats packs values as float32.
func Floats(v []float64) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(float32(x)))
	}
	return b
}

// Unfloats unpacks what Floats packed.
func Unfloats(b []byte) []float64 {
	v := make([]float64, len(b)/4)
	for i := range v {
		v[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:])))
	}
	return v
}

var tables = []struct{ name, create, index string }{
	{"science_spectra", `CREATE TABLE IF NOT EXISTS science_spectra (
		time timestamptz NOT NULL, radio varchar(128) NOT NULL, seconds double precision NOT NULL DEFAULT 0,
		rest double precision NOT NULL, f0 double precision NOT NULL, df double precision NOT NULL, ratio bytea NOT NULL,
		noise double precision NOT NULL DEFAULT 0, peak double precision NOT NULL DEFAULT 0, peak_hz double precision NOT NULL DEFAULT 0,
		snr double precision NOT NULL DEFAULT 0, area double precision NOT NULL DEFAULT 0, power_db double precision NOT NULL DEFAULT 0,
		seconds_on double precision NOT NULL DEFAULT 0, switched boolean NOT NULL DEFAULT false,
		ra double precision, dec double precision, l double precision, b double precision, vlsr_corr double precision)`,
		"CREATE INDEX IF NOT EXISTS idx_science_spectra_radio ON science_spectra (radio, time DESC)"},
	{"science_echoes", `CREATE TABLE IF NOT EXISTS science_echoes (
		time timestamptz NOT NULL, radio varchar(128) NOT NULL, freq_hz double precision NOT NULL,
		duration double precision NOT NULL, peak_snr double precision NOT NULL, doppler double precision NOT NULL DEFAULT 0,
		long boolean NOT NULL DEFAULT false, img bytea, img_w integer NOT NULL DEFAULT 0, img_h integer NOT NULL DEFAULT 0,
		img_dt double precision NOT NULL DEFAULT 0)`,
		"CREATE INDEX IF NOT EXISTS idx_science_echoes_freq ON science_echoes (freq_hz, time DESC)"},
	{"science_doppler", `CREATE TABLE IF NOT EXISTS science_doppler (
		time timestamptz NOT NULL, radio varchar(128) NOT NULL, freq_hz double precision NOT NULL,
		doppler double precision NOT NULL, raw double precision NOT NULL, level_db double precision NOT NULL,
		snr_db double precision NOT NULL)`,
		"CREATE INDEX IF NOT EXISTS idx_science_doppler_freq ON science_doppler (freq_hz, time DESC)"},
}

// Migrate creates the tables. They become hypertables with a retention policy
// when TimescaleDB is enabled (Labs enables it for events); otherwise Purge
// does the retention.
func Migrate(gdb *gorm.DB, retentionDays int) (hypertable bool, err error) {
	for _, t := range tables {
		if err := gdb.Exec(t.create).Error; err != nil {
			return false, fmt.Errorf("create %s: %w", t.name, err)
		}
		if err := gdb.Exec(t.index).Error; err != nil {
			return false, fmt.Errorf("index %s: %w", t.name, err)
		}
	}
	var available int64
	gdb.Raw("SELECT count(*) FROM pg_available_extensions WHERE name = 'timescaledb'").Scan(&available)
	if available == 0 || gdb.Exec("CREATE EXTENSION IF NOT EXISTS timescaledb").Error != nil {
		return false, nil
	}
	for _, t := range tables {
		if err := gdb.Exec(fmt.Sprintf("SELECT create_hypertable('%s', 'time', if_not_exists => TRUE, migrate_data => TRUE)", t.name)).Error; err != nil {
			slog.Warn("hypertable", "table", t.name, "err", err)
			return false, nil
		}
		db.Keep(gdb, t.name, retentionDays)
	}
	return true, nil
}

// Purge deletes what is older than days (for plain PostgreSQL; no-op for days <= 0).
func Purge(gdb *gorm.DB, days int) {
	if days <= 0 {
		return
	}
	for _, t := range tables {
		if r := gdb.Exec("DELETE FROM "+t.name+" WHERE time < ?", time.Now().AddDate(0, 0, -days)); r.Error != nil {
			slog.Error("purge", "table", t.name, "err", r.Error)
		}
	}
}
