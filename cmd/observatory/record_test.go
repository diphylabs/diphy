// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"testing"
	"time"

	"diphy/internal/core/labs"
	"diphy/tools/observatory/model"
)

func TestWatchRecorder(t *testing.T) {
	type call struct {
		id   uint
		band *[2]float64
	}
	var calls []call
	fail := false
	w := newWatchRecorder(nil, func(id uint, band *[2]float64) error {
		if fail {
			return errors.New("not tracked")
		}
		calls = append(calls, call{id, band})
		return nil
	})
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }
	w.set([]labs.RecordRule{
		{Watch: 1, Name: "meters", PerHour: 2, Signals: []uint{7}},
		{Watch: 2, Name: "169 MHz", PerHour: 1, Bands: [][2]float64{{169.4e6, 169.8e6}}},
	})
	sig := model.Signal{ID: 7, CenterHz: 169.626e6}

	w.signal("signal.idle", sig, now) // going quiet records nothing
	w.signal("signal.new", sig, now)
	w.signal("signal.active", sig, now)
	if len(calls) != 2 || calls[0].band != nil || calls[1].band != nil {
		t.Fatalf("for the watch on the signal: %+v", calls)
	}
	// The signal's watch is full for the hour: the band's watch takes it, once.
	w.signal("signal.active", sig, now)
	w.signal("signal.active", sig, now)
	if len(calls) != 3 || calls[2].band == nil || calls[2].band[0] != 169.4e6 {
		t.Fatalf("for the watch on the band: %+v", calls)
	}
	// Outside the band and not watched itself: nothing.
	w.signal("signal.new", model.Signal{ID: 9, CenterHz: 433.92e6}, now)
	if len(calls) != 3 {
		t.Fatalf("an unwatched signal was recorded: %+v", calls)
	}
	// An hour on there is room again; a capture that cannot be queued does not count.
	now = now.Add(time.Hour)
	fail = true
	w.signal("signal.new", sig, now)
	fail = false
	w.signal("signal.new", sig, now)
	w.signal("signal.new", sig, now)
	if len(calls) != 5 || calls[3].band != nil || calls[4].band != nil {
		t.Fatalf("an hour later: %+v", calls)
	}
}
