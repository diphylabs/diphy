// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/tools/observatory/model"
)

// pruneNoise removes signals whose average level never stood clear of the floor:
// the false emitters stored before the slice-ripple and minimum-SNR fixes.
// Signals the analyst labelled or annotated are kept.
func pruneNoise(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("prune-noise", flag.ExitOnError)
	apply := fs.Bool("apply", false, "delete (default: only report)")
	minSNR := fs.Float64("min-snr", 15, "keep signals whose average SNR is at least this (dB)")
	_ = fs.Parse(args)

	gdb, err := db.Open(ctx, config.Load().DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	where := "avg_dbm - noise_dbm < ? AND NOT coalesce(label_locked, false) AND coalesce(notes, '') = ''"
	type row struct {
		Device string
		N      int64
		Obs    int64
	}
	var rows []row
	err = gdb.Raw(`SELECT coalesce(d.name, 'unknown') AS device, count(*) AS n,
		(SELECT count(*) FROM observations o WHERE o.signal_id IN (SELECT id FROM signals s2 WHERE s2.device_id = s.device_id AND `+
		strings.ReplaceAll(where, "avg_dbm", "s2.avg_dbm")+`)) AS obs
		FROM signals s LEFT JOIN devices d ON d.id = s.device_id WHERE `+where+` GROUP BY d.name, s.device_id`, *minSNR, *minSNR).Scan(&rows).Error
	if err != nil {
		return err
	}
	var total, kept int64
	gdb.Model(&model.Signal{}).Count(&total)
	var n, obs int64
	for _, r := range rows {
		fmt.Printf("  %-12s %7d signals, %9d observations below %.0f dB average SNR\n", r.Device, r.N, r.Obs, *minSNR)
		n += r.N
		obs += r.Obs
	}
	kept = total - n
	fmt.Printf("%d of %d signals (%d observations) would be removed, %d kept.\n", n, total, obs, kept)
	if !*apply {
		fmt.Println("Nothing deleted. Run again with -apply to delete.")
		return nil
	}
	res := gdb.Where(where, *minSNR).Delete(&model.Signal{})
	if res.Error != nil {
		return res.Error
	}
	fmt.Printf("Deleted %d signals and their observations.\n", res.RowsAffected)
	gdb.Exec("VACUUM (ANALYZE) observations")
	return nil
}
