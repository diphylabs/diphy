// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Vessel trackers connector keeps: its settings.
package model

import (
	"fmt"

	"gorm.io/gorm"
)

// Setting is a stored settings document.
type Setting struct {
	Key   string `gorm:"primaryKey;size:32"`
	Value string `gorm:"type:jsonb;not null"`
}

func (Setting) TableName() string { return "shipfeeds_settings" }

func Migrate(gdb *gorm.DB) error {
	if err := gdb.AutoMigrate(&Setting{}); err != nil {
		return fmt.Errorf("migrate ship feeds: %w", err)
	}
	return nil
}
