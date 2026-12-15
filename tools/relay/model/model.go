// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Relay keeps: the displays linked to it.
package model

import (
	"time"

	"gorm.io/gorm"
)

// Link is a display the Relay sends to, with the link code its setup page showed.
type Link struct {
	Address   string     `gorm:"primaryKey;size:64" json:"address"` // its Bluetooth address (a UUID on macOS)
	Name      string     `gorm:"size:64" json:"name"`
	Code      string     `gorm:"size:16;not null" json:"-"`
	LinkedBy  string     `gorm:"size:64" json:"linked_by"`
	CreatedAt time.Time  `json:"created_at"`
	LastSeen  *time.Time `json:"last_seen"` // last connected
	ID        string     `gorm:"size:16" json:"id"`
	IP        string     `gorm:"size:64" json:"ip"`
	Host      string     `gorm:"size:96" json:"host"`
}

func (Link) TableName() string { return "relay_links" }

// Migrate makes the table of links, and drops relay_settings, where the Relay kept
// the FM station it played before it stopped playing one.
func Migrate(gdb *gorm.DB) error {
	if err := gdb.AutoMigrate(&Link{}); err != nil {
		return err
	}
	return gdb.Migrator().DropTable("relay_settings")
}
