// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/tools/observatory/model"
)

// truthFile lists what is known to be on the air at the site (emitters) and
// what is known not to be (spurs: carriers made by the radio or the computers
// around it), for scoring detection changes against.
type truthFile struct {
	Emitters []truthEntry `yaml:"emitters"`
	Spurs    []truthEntry `yaml:"spurs"`
}

type truthEntry struct {
	Name      string `yaml:"name"`
	Freq      string `yaml:"freq"`
	Tolerance string `yaml:"tolerance"` // default 25k
	hz, tol   float64
}

// score reports, for signals seen in the last -since: which known emitters
// were found, which known spurs were stored anyway, and how many other
// signals appeared (and how many of those were seen only a few times, the
// likely junk).
func score(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("score", flag.ExitOnError)
	path := fs.String("truth", config.Env("TRUTH_FILE", "config/groundtruth.yaml"), "known emitters and spurs (YAML)")
	since := fs.Duration("since", 24*time.Hour, "score signals seen within this long")
	_ = fs.Parse(args)

	raw, err := os.ReadFile(*path)
	if err != nil {
		return err
	}
	var tf truthFile
	if err := yaml.Unmarshal(raw, &tf); err != nil {
		return fmt.Errorf("%s: %w", *path, err)
	}
	for _, list := range [][]truthEntry{tf.Emitters, tf.Spurs} {
		for i := range list {
			e := &list[i]
			if e.hz, err = config.ParseFreq(e.Freq); err != nil {
				return fmt.Errorf("%s: %q: %w", *path, e.Name, err)
			}
			e.tol = 25e3
			if e.Tolerance != "" {
				if e.tol, err = config.ParseFreq(e.Tolerance); err != nil {
					return fmt.Errorf("%s: %q: %w", *path, e.Name, err)
				}
			}
		}
	}

	gdb, err := db.Open(ctx, config.Load().DatabaseURL)
	if err != nil {
		return err
	}
	cut := time.Now().Add(-*since)
	var sigs []model.Signal
	if err := gdb.Where("last_seen > ?", cut).Order("center_hz").Find(&sigs).Error; err != nil {
		return err
	}
	match := func(e truthEntry) []model.Signal {
		var out []model.Signal
		for _, s := range sigs {
			if math.Abs(s.CenterHz-e.hz) <= e.tol+s.BandwidthHz/2 {
				out = append(out, s)
			}
		}
		return out
	}
	known := map[uint]bool{}
	line := func(e truthEntry, ms []model.Signal) string {
		if len(ms) == 0 {
			return fmt.Sprintf("  -  %-28s %12.4f MHz  not stored", e.Name, e.hz/1e6)
		}
		sort.Slice(ms, func(i, j int) bool { return ms[i].Hits > ms[j].Hits })
		s := ms[0]
		return fmt.Sprintf("  ✓  %-28s %12.4f MHz  stored as #%d %q, %d hits, duty %.2f, SNR %.0f dB, first seen %s",
			e.Name, e.hz/1e6, s.ID, s.Label, s.Hits, s.Duty, s.SNRDb, s.FirstSeen.Format("01-02 15:04"))
	}

	found := 0
	fmt.Printf("Known emitters (%d):\n", len(tf.Emitters))
	for _, e := range tf.Emitters {
		ms := match(e)
		for _, s := range ms {
			known[s.ID] = true
		}
		if len(ms) > 0 {
			found++
		}
		fmt.Println(line(e, ms))
	}
	stored := 0
	fmt.Printf("Known spurs (%d), which should not be stored:\n", len(tf.Spurs))
	for _, e := range tf.Spurs {
		ms := match(e)
		for _, s := range ms {
			known[s.ID] = true
		}
		if len(ms) > 0 {
			stored++
		}
		fmt.Println(line(e, ms))
	}
	var other, rare int
	for _, s := range sigs {
		if known[s.ID] || s.FirstSeen.Before(cut) {
			continue
		}
		other++
		if s.Hits <= 5 {
			rare++
		}
	}
	fmt.Printf("\nSignals seen in the last %s: %d.\n", *since, len(sigs))
	if len(tf.Emitters) > 0 {
		fmt.Printf("Emitters found: %d of %d (%.0f%%).\n", found, len(tf.Emitters), 100*float64(found)/float64(len(tf.Emitters)))
	}
	if len(tf.Spurs) > 0 {
		fmt.Printf("Spurs stored: %d of %d.\n", stored, len(tf.Spurs))
	}
	fmt.Printf("New signals not in the list: %d, of which %d seen 5 times or fewer (likely junk or rare bursts).\n", other, rare)
	return nil
}
