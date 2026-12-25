// SPDX-License-Identifier: AGPL-3.0-or-later

// Package models defines the platform-wide GORM models shared by every Diphy Labs tool.
package models

import "time"

// Device is a scanner (local RTL-SDR / HackRF / simulator, or one streamed in by a remote agent).
type Device struct {
	ID     uint    `gorm:"primaryKey" json:"id"`
	Name   string  `gorm:"uniqueIndex;size:64;not null" json:"name"`
	Driver string  `gorm:"size:16;not null" json:"driver"`
	Serial string  `gorm:"size:64" json:"serial"`
	Remote bool    `json:"remote"`
	LoHz   float64 `json:"lo_hz"`
	HiHz   float64 `json:"hi_hz"`
	Config string  `gorm:"type:text" json:"config"` // scanner definition as JSON

	// Radios on a radio host (SoapySDRServer), found by discovery:
	HostID     *uint  `gorm:"index" json:"host_id"`
	Args       string `gorm:"type:text" json:"args,omitempty"` // SoapySDR device args to open it remotely
	Label      string `gorm:"size:128" json:"label"`           // the user's name for it
	AssignedTo string `gorm:"size:32" json:"assigned_to"`      // tool that may use it ("" = free for other apps)
	Settings   string `gorm:"type:text" json:"settings"`       // JSON settings for the tool it is assigned to
	// The antenna on it (internal/core/antenna), so a radio can be matched to a frequency.
	Antenna       string    `gorm:"size:32" json:"antenna"`         // its type, "" when not said
	AntennaRanges string    `gorm:"size:255" json:"antenna_ranges"` // where it works, when not where its type does: 144M-148M, 430M-440M
	LastSeen      time.Time `json:"last_seen"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// RadioHost is a machine serving radios over SoapyRemote (SoapySDRServer).
type RadioHost struct {
	ID        uint       `gorm:"primaryKey" json:"id"`
	Name      string     `gorm:"size:64;not null" json:"name"`
	Address   string     `gorm:"size:255;uniqueIndex;not null" json:"address"` // host:port
	Enabled   bool       `gorm:"not null;default:true" json:"enabled"`
	LastScan  *time.Time `json:"last_scan"`
	LastError string     `gorm:"type:text" json:"last_error"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}
