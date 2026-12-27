// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"slices"
	"testing"
	"time"

	"diphy/internal/core/labs"
	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
	"diphy/tools/observatory/scan"
)

func TestWatchRecorder(t *testing.T) {
	type call struct {
		id    uint
		band  *[2]float64
		watch uint
	}
	var calls []call
	fail := false
	w := newWatchRecorder(nil, func(id uint, what scan.Ask) error {
		if fail {
			return errors.New("not tracked")
		}
		calls = append(calls, call{id, what.Band, what.Watch})
		return nil
	}, nil)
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
	if len(calls) != 2 || calls[0].band != nil || calls[1].band != nil || calls[1].watch != 1 {
		t.Fatalf("for the watch on the signal: %+v", calls)
	}
	// The signal's watch is full for the hour: the band's watch takes it, once.
	w.signal("signal.active", sig, now)
	w.signal("signal.active", sig, now)
	if len(calls) != 3 || calls[2].band == nil || calls[2].band[0] != 169.4e6 || calls[2].watch != 2 {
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

// A broadcast band never goes quiet: a watch starting to record it takes what is on
// the air then, the strongest first, within its hour, and only once.
func TestWatchRecorderOnAirNow(t *testing.T) {
	var calls []uint
	live := []detect.LiveSignal{
		{ID: 1, Fc: 90.4e6, SNR: 20, Active: true},
		{ID: 2, Fc: 94.2e6, SNR: 35, Active: true},
		{ID: 3, Fc: 96.1e6, SNR: 10, Active: false}, // tracked, but not on the air
		{ID: 4, Fc: 101.0e6, SNR: 40, Active: true}, // outside the band
		{ID: 5, Fc: 92.0e6, SNR: 5, Active: true},
	}
	w := newWatchRecorder(nil, func(id uint, what scan.Ask) error {
		if band := what.Band; band == nil || band[0] != 87.6e6 {
			t.Errorf("signal %d recorded for %+v", id, what)
		}
		calls = append(calls, id)
		return nil
	}, func() []detect.LiveSignal { return slices.Clone(live) })
	now := time.Date(2026, 12, 16, 19, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }
	rule := labs.RecordRule{Watch: 1, Name: "FM", PerHour: 2, Bands: [][2]float64{{87.6e6, 97.4e6}}}

	w.set([]labs.RecordRule{rule})
	if !slices.Equal(calls, []uint{2, 1}) {
		t.Fatalf("on the air when the watch started: %v, want the two strongest in the band", calls)
	}
	// Read again with the same rules: nothing new is covered, nothing is recorded.
	now = now.Add(2 * time.Hour)
	w.set([]labs.RecordRule{rule})
	if len(calls) != 2 {
		t.Fatalf("recorded again on a reread: %v", calls)
	}
	// The watch stops recording and starts again: it covers the band anew.
	w.set(nil)
	w.set([]labs.RecordRule{rule})
	if !slices.Equal(calls, []uint{2, 1, 2, 1}) {
		t.Fatalf("started again: %v", calls)
	}
}

// A task that records its band whole: once when it starts, then as signals come on the
// air in it, at most once a minute and within its hour.
func TestWatchRecorderWholeBand(t *testing.T) {
	band := [2]float64{801e6, 811e6}
	var made [][2]float64
	var fail error
	w := newWatchRecorder(nil, func(id uint, _ scan.Ask) error {
		t.Errorf("signal %d recorded by itself", id)
		return nil
	}, func() []detect.LiveSignal { return []detect.LiveSignal{{ID: 1, Fc: 806e6, SNR: 20, Active: true}} })
	w.whole = func(watch uint, b [2]float64) error {
		if watch != 4 {
			t.Errorf("for watch %d", watch)
		}
		if fail == nil {
			made = append(made, b)
		}
		return fail
	}
	w.spawn = func(f func()) { f() }
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }
	rules := []labs.RecordRule{{Watch: 4, Name: "LTE", PerHour: 3, Whole: true, Bands: [][2]float64{band}}}
	sig := model.Signal{ID: 1, CenterHz: 802.6e6}

	fail = scan.ErrNoRadio // its radio is not there yet: it is recorded once it is
	w.set(rules)
	fail = nil
	w.set(rules)
	w.set(rules)
	if len(made) != 1 || made[0] != band {
		t.Fatalf("when it starts: %v", made)
	}
	w.signal("signal.new", sig, now) // in the recording just made
	if len(made) != 1 {
		t.Fatalf("again within a minute: %v", made)
	}
	now = now.Add(2 * time.Minute)
	w.signal("signal.idle", sig, now)
	w.signal("signal.new", model.Signal{ID: 2, CenterHz: 815e6}, now) // outside it
	if len(made) != 1 {
		t.Fatalf("for nothing in it: %v", made)
	}
	w.signal("signal.active", sig, now)
	now = now.Add(2 * time.Minute)
	w.signal("signal.active", sig, now)
	now = now.Add(2 * time.Minute)
	w.signal("signal.active", sig, now) // the hour is full
	if len(made) != 3 {
		t.Fatalf("%d in an hour, want 3", len(made))
	}
	// A failure is not tried again until the next signal, and does not count.
	now = now.Add(time.Hour)
	fail = errors.New("short capture")
	w.signal("signal.new", sig, now)
	fail = nil
	w.set(rules)
	if len(made) != 3 || len(w.taken[4]) != 0 {
		t.Fatalf("after a failure: %d made, %v", len(made), w.taken[4])
	}
	w.set(nil)
	w.set(rules) // it starts again
	if len(made) != 4 {
		t.Fatalf("started again: %v", made)
	}
}
