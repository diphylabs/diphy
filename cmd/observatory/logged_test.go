// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"testing"
	"time"

	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
)

// A logged signal that stays on the air is reported every time; one that is not logged,
// or has gone quiet, is not.
func TestLoggedOnAir(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	signals := map[uint]model.Signal{
		1: {ID: 1, CenterHz: 98e6, Label: "FM broadcast", Logged: true, LastSeen: now.Add(-time.Hour)},
		2: {ID: 2, CenterHz: 97.2e6, Logged: false},
		3: {ID: 3, CenterHz: 99.8e6, Logged: true},
	}
	live := []detect.LiveSignal{
		{ID: 1, Fc: 98e6, Active: true, Logged: true},
		{ID: 2, Fc: 97.2e6, Active: true},
		{ID: 3, Fc: 99.8e6, Active: false, Logged: true}, // logged, but quiet
		{ID: 4, Fc: 100e6, Active: true, Logged: true},   // no longer tracked
	}
	got := loggedOnAir(live, func(id uint) (model.Signal, bool) { s, ok := signals[id]; return s, ok }, now)
	if len(got) != 1 {
		t.Fatalf("got %d reports, want 1: %+v", len(got), got)
	}
	ev := got[0]
	if ev.Kind != "signal.heard" || ev.Summary != "On the air: FM broadcast" || ev.Entity == nil || ev.Entity.Key != "observatory/signal/1" ||
		ev.Entity.Kind != "rf.signal" || !ev.Entity.LastSeen.Equal(now) {
		t.Errorf("the report: %+v, entity %+v", ev, ev.Entity)
	}
}
