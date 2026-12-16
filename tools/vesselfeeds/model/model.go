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

func (Setting) TableName() string { return "vesselfeeds_settings" }

// oldTable is the table's name before the connector was renamed (shipfeeds, 0.2.x):
// a station that has it keeps its settings under the new name.
const oldTable = "shipfeeds_settings"

func Migrate(gdb *gorm.DB) error {
	if m := gdb.Migrator(); m.HasTable(oldTable) && !m.HasTable(&Setting{}) {
		if err := m.RenameTable(oldTable, &Setting{}); err != nil {
			return fmt.Errorf("rename %s: %w", oldTable, err)
		}
	}
	if err := gdb.AutoMigrate(&Setting{}); err != nil {
		return fmt.Errorf("migrate vessel feeds: %w", err)
	}
	return nil
}
