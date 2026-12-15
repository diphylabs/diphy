// SPDX-License-Identifier: AGPL-3.0-or-later

package db

import (
	"log/slog"
	"time"

	"gorm.io/gorm"
)

// Keep holds a hypertable to its last days of rows: it drops the older chunks now and every hour
// after, for as long as the process runs. days <= 0 keeps everything.
//
// It uses drop_chunks, which is in TimescaleDB's Apache-2.0 part, the only part the db image
// carries (timescaledb.license=apache). Retention policies (add_retention_policy) belong to the
// Timescale License part; Keep removes any an older Labs registered on the table, since the
// database's scheduler can no longer run them.
func Keep(gdb *gorm.DB, table string, days int) {
	removePolicy(gdb, table)
	if days <= 0 {
		return
	}
	go func() {
		tk := time.NewTicker(time.Hour)
		defer tk.Stop()
		for {
			dropChunks(gdb, table, days)
			<-tk.C
		}
	}()
}

func dropChunks(gdb *gorm.DB, table string, days int) {
	var dropped int64
	err := gdb.Raw("SELECT count(*) FROM drop_chunks(?::regclass, older_than => now() - make_interval(days => ?))",
		table, days).Scan(&dropped).Error
	switch {
	case err != nil:
		slog.Warn("dropping old chunks", "table", table, "err", err)
	case dropped > 0:
		slog.Info("dropped old chunks", "table", table, "chunks", dropped, "older_than_days", days)
	}
}

// removePolicy deletes the table's retention policy, if it has one. remove_retention_policy is
// itself a Timescale License function, so where only the Apache part is loaded the policy's job
// is deleted from TimescaleDB's catalog directly.
func removePolicy(gdb *gorm.DB, table string) {
	var license string
	gdb.Raw("SELECT current_setting('timescaledb.license', true)").Scan(&license)
	if license != "apache" &&
		gdb.Exec("SELECT remove_retention_policy(?::regclass, if_exists => TRUE)", table).Error == nil {
		return
	}
	res := gdb.Exec(`DELETE FROM _timescaledb_config.bgw_job WHERE proc_name = 'policy_retention'
		AND hypertable_id IN (SELECT id FROM _timescaledb_catalog.hypertable
			WHERE schema_name = current_schema() AND table_name = ?)`, table)
	if res.Error != nil {
		slog.Warn("removing the old retention policy", "table", table, "err", res.Error)
	} else if res.RowsAffected > 0 {
		slog.Info("removed the old retention policy; old chunks are now dropped by Labs", "table", table)
	}
}
