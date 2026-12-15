// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"diphy/internal/core/labs"
	"diphy/tools/observatory/model"
)

// Recording for the Watchlist: a watch with Record makes the Observatory record the
// IQ of the signals it covers the moment they come on the air (signal.new, or
// signal.active after going quiet), and of every signal coming on the air in a
// band it watches. Labs says which signals and bands each watch covers; each
// watch records at most its per-hour number in any hour.
const rulesEvery = 15 * time.Second // the rules are read again from Labs this often

type watchRecorder struct {
	rules  func(context.Context) ([]labs.RecordRule, error)
	record func(id uint, band *[2]float64) error

	mu    sync.Mutex
	cur   []labs.RecordRule
	sigs  map[uint][]int       // signal id → the rules (indexes in cur) that cover it
	taken map[uint][]time.Time // watch id → its recordings of the last hour
	now   func() time.Time
}

func newWatchRecorder(rules func(context.Context) ([]labs.RecordRule, error), record func(uint, *[2]float64) error) *watchRecorder {
	return &watchRecorder{rules: rules, record: record, sigs: map[uint][]int{}, taken: map[uint][]time.Time{}, now: time.Now}
}

// run reads the rules from Labs every rulesEvery until ctx is done. While Labs does
// not answer, the last rules stay.
func (w *watchRecorder) run(ctx context.Context) {
	tk := time.NewTicker(rulesEvery)
	defer tk.Stop()
	for {
		rs, err := w.rules(ctx)
		if err == nil {
			w.set(rs)
		} else if ctx.Err() == nil {
			slog.Debug("recording rules not read", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

func (w *watchRecorder) set(rs []labs.RecordRule) {
	sigs := map[uint][]int{}
	for i, r := range rs {
		for _, id := range r.Signals {
			sigs[id] = append(sigs[id], i)
		}
	}
	w.mu.Lock()
	w.cur, w.sigs = rs, sigs
	w.mu.Unlock()
}

// signal is a signal coming on the air: it is recorded once for the first watch
// that covers it with room left this hour, for the signal itself before a band.
func (w *watchRecorder) signal(kind string, s model.Signal, _ time.Time) {
	if kind != "signal.new" && kind != "signal.active" {
		return
	}
	w.mu.Lock()
	now := w.now()
	var pick *labs.RecordRule
	var band *[2]float64
	room := func(r *labs.RecordRule) bool {
		keep := w.taken[r.Watch][:0]
		for _, t := range w.taken[r.Watch] {
			if now.Sub(t) < time.Hour {
				keep = append(keep, t)
			}
		}
		w.taken[r.Watch] = keep
		return len(keep) < r.PerHour
	}
	for _, i := range w.sigs[s.ID] {
		if r := &w.cur[i]; room(r) {
			pick = r
			break
		}
	}
	for i := 0; pick == nil && i < len(w.cur); i++ {
		r := &w.cur[i]
		for _, b := range r.Bands {
			if s.CenterHz >= b[0] && s.CenterHz <= b[1] && room(r) {
				pick, band = r, &[2]float64{b[0], b[1]}
				break
			}
		}
	}
	if pick == nil {
		w.mu.Unlock()
		return
	}
	watch, name := pick.Watch, pick.Name
	w.taken[watch] = append(w.taken[watch], now)
	w.mu.Unlock()
	if err := w.record(s.ID, band); err != nil {
		w.mu.Lock() // not recorded: it does not count
		if t := w.taken[watch]; len(t) > 0 {
			w.taken[watch] = t[:len(t)-1]
		}
		w.mu.Unlock()
		slog.Warn("IQ recording for a watch not queued", "watch", name, "signal", s.ID, "err", err)
		return
	}
	slog.Info("IQ recording for a watch", "watch", name, "signal", s.ID, "fc_hz", int64(s.CenterHz))
}
