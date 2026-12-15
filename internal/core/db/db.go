// SPDX-License-Identifier: AGPL-3.0-or-later

// Package db opens the PostgreSQL connection and migrates the schema.
package db

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"diphy/internal/core/models"
)

// Open connects to PostgreSQL, retrying until ctx is done, and migrates the core tables.
// Tools migrate their own tables (and core/events its own) afterwards.
func Open(ctx context.Context, dsn string) (*gorm.DB, error) {
	var (
		gdb *gorm.DB
		err error
	)
	for attempt := 1; ; attempt++ {
		gdb, err = gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Warn)})
		if err == nil {
			sqlDB, _ := gdb.DB()
			if err = sqlDB.PingContext(ctx); err == nil {
				sqlDB.SetMaxOpenConns(10)
				sqlDB.SetMaxIdleConns(5)
				break
			}
		}
		slog.Warn("database not ready", "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("database: %w", err)
		case <-time.After(2 * time.Second):
		}
	}
	if err := gdb.AutoMigrate(&models.Device{}, &models.RadioHost{}); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return gdb, nil
}
