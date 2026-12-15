// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Satellites tool stores: the orbital elements it
// predicts with, its catalogue as the team has edited it, every pass it recorded
// with what was decoded from it, and the passes someone chose to skip or record.
package model

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Elements is the latest element set of a satellite.
type Elements struct {
	Norad     int       `gorm:"primaryKey;autoIncrement:false" json:"norad"`
	Name      string    `gorm:"size:64" json:"name"`
	Line1     string    `gorm:"size:80" json:"line1"`
	Line2     string    `gorm:"size:80" json:"line2"`
	Epoch     time.Time `gorm:"index" json:"epoch"`
	Source    string    `gorm:"size:32" json:"source"` // celestrak | upload | bundled | simulator
	UpdatedAt time.Time `json:"updated_at"`
}

func (Elements) TableName() string { return "satellite_elements" }

// Entry is one satellite of the catalogue, as JSON (catalog.Satellite).
type Entry struct {
	Norad     int       `gorm:"primaryKey;autoIncrement:false" json:"norad"`
	Data      JSON      `gorm:"type:jsonb;not null" json:"data"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `gorm:"size:64" json:"updated_by"`
}

func (Entry) TableName() string { return "satellite_catalog" }

// Pass statuses.
const (
	Recording = "recording" // on the air now
	Decoding  = "decoding"  // recorded, being decoded (or waiting its turn)
	Done      = "done"      // decoded: pictures, or a recording to play
	Empty     = "empty"     // recorded, but nothing could be decoded
	Failed    = "failed"    // the radio or the decoder failed
)

// Pass is one pass recorded.
type Pass struct {
	ID       uint64     `gorm:"primaryKey" json:"id"`
	Norad    int        `gorm:"index:idx_satellite_passes_norad" json:"norad"`
	Name     string     `gorm:"size:64" json:"name"`
	Downlink string     `gorm:"size:32" json:"downlink"`      // its id in the catalogue
	Link     string     `gorm:"size:64" json:"downlink_name"` // its name then
	FreqHz   float64    `json:"freq_hz"`
	Decoder  string     `gorm:"size:16" json:"decoder"`
	Pipeline string     `gorm:"size:64" json:"pipeline,omitempty"`
	Radio    string     `gorm:"size:128" json:"radio"`
	AOS      time.Time  `gorm:"column:aos;index:idx_satellite_passes_aos,sort:desc" json:"aos"`
	TCA      time.Time  `gorm:"column:tca" json:"tca"`
	LOS      time.Time  `gorm:"column:los" json:"los"`
	MaxEl    float64    `json:"max_el"`
	AOSAz    float64    `gorm:"column:aos_az" json:"aos_az"`
	LOSAz    float64    `gorm:"column:los_az" json:"los_az"`
	Daylight bool       `json:"daylight"`
	Status   string     `gorm:"size:16;index" json:"status"`
	Started  time.Time  `json:"started"`
	Ended    *time.Time `json:"ended,omitempty"`
	Decoded  *time.Time `json:"decoded,omitempty"`
	Rate     float64    `json:"rate"` // the baseband's sample rate
	Bytes    int64      `json:"bytes"`
	PeakSNR  float64    `gorm:"column:peak_snr" json:"peak_snr"`
	MeanSNR  float64    `gorm:"column:mean_snr" json:"mean_snr"`
	Lines    int        `json:"lines"` // picture lines decoded (the longest channel)
	Dir      string     `gorm:"size:128" json:"-"`
	Products JSON       `gorm:"type:jsonb;not null;default:'[]'" json:"products"`       // []Product
	SNR      JSON       `gorm:"column:snr;type:jsonb;not null;default:'[]'" json:"snr"` // [[unix s, dB]] every 2 s
	Kept     bool       `json:"kept"`                                                   // the baseband was kept
	Error    string     `gorm:"type:text" json:"error,omitempty"`
	Log      string     `gorm:"type:text" json:"-"` // the decoder's last lines
}

func (Pass) TableName() string { return "satellite_passes" }

// Product is one file a pass gave.
type Product struct {
	File  string `json:"file"` // relative to the pass's folder
	Name  string `json:"name"` // as shown: "MSU-MR 221 (natural colour)"
	Kind  string `json:"kind"` // picture | audio | data
	W     int    `json:"w,omitempty"`
	H     int    `json:"h,omitempty"`
	Thumb string `json:"thumb,omitempty"` // a small JPEG, relative too
	Main  bool   `json:"main,omitempty"`  // the one to show first
	Bytes int64  `json:"bytes"`
}

// Choice is a pass someone chose to skip, or to record although the plan would not.
type Choice struct {
	Norad    int       `gorm:"primaryKey;autoIncrement:false" json:"norad"`
	Downlink string    `gorm:"primaryKey;size:32" json:"downlink"`
	AOS      time.Time `gorm:"primaryKey;column:aos" json:"aos"` // to the minute
	Action   string    `gorm:"size:8" json:"action"`             // skip | record
	By       string    `gorm:"size:64" json:"by"`
	At       time.Time `json:"at"`
}

func (Choice) TableName() string { return "satellite_choices" }

// JSON is a jsonb column.
type JSON []byte

func (j JSON) Value() (driver.Value, error) {
	if len(j) == 0 {
		return "null", nil
	}
	return string(j), nil
}

func (j *JSON) Scan(v any) error {
	switch x := v.(type) {
	case []byte:
		*j = append((*j)[:0], x...)
	case string:
		*j = JSON(x)
	case nil:
		*j = nil
	default:
		return errors.New("model: JSON from " + fmt.Sprintf("%T", v))
	}
	return nil
}

func (j JSON) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return j, nil
}

func (j *JSON) UnmarshalJSON(b []byte) error {
	*j = append((*j)[:0], b...)
	return nil
}

// Marshal makes a JSON column of a value.
func Marshal(v any) JSON {
	b, _ := json.Marshal(v)
	return b
}

// ProductsOf reads a pass's products.
func (p Pass) ProductsOf() []Product {
	var out []Product
	_ = json.Unmarshal(p.Products, &out)
	return out
}

// Migrate creates the tables.
func Migrate(gdb *gorm.DB) error {
	if err := gdb.AutoMigrate(&Elements{}, &Entry{}, &Pass{}, &Choice{}); err != nil {
		return fmt.Errorf("migrate satellites: %w", err)
	}
	// A pass still "recording" or "decoding" was cut off by a restart: the
	// decoder's queue picks the second up again, the first cannot be resumed.
	return gdb.Model(&Pass{}).Where("status = ?", Recording).
		Updates(map[string]any{"status": Failed, "error": "the tool was restarted during the pass"}).Error
}

// Purge deletes the passes older than days (their files go with them, see the store),
// and the choices about passes long gone.
func Purge(gdb *gorm.DB, days int) (old []Pass) {
	if days > 0 {
		gdb.Where("aos < ?", time.Now().AddDate(0, 0, -days)).Find(&old)
	}
	gdb.Where("aos < ?", time.Now().Add(-48*time.Hour)).Delete(&Choice{})
	return old
}
