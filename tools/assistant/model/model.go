// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds what the Assistant keeps: its settings, and the questions
// the Handbook could not answer.
package model

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Setting is a stored settings document.
type Setting struct {
	Key   string `gorm:"primaryKey;size:32"`
	Value string `gorm:"type:jsonb;not null"`
}

func (Setting) TableName() string { return "assistant_settings" }

// Missed is a question the Assistant found nothing for in the Handbook, or could not
// answer from what it found. They show what the Handbook still lacks.
type Missed struct {
	ID       uint      `gorm:"primaryKey" json:"id"`
	At       time.Time `gorm:"index;not null" json:"at"`
	Question string    `gorm:"not null" json:"question"`
	Found    int       `gorm:"not null" json:"found"` // Handbook sections found for it
}

func (Missed) TableName() string { return "assistant_missed" }

func Migrate(gdb *gorm.DB) error {
	if err := gdb.AutoMigrate(&Setting{}, &Missed{}); err != nil {
		return fmt.Errorf("migrate assistant: %w", err)
	}
	return nil
}
