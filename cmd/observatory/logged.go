// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"time"

	"diphy/internal/core/events"
	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
)

// Signals in the Logbook are reported while they stay on the air: the tracker reports
// a signal only when something changes (it comes on the air, goes quiet, is identified),
// so one that stayed on the air would be heard last when it was logged, counted no
// more, and a watch on it would say it went quiet. Every loggedEvery each logged signal
// on the air is reported (signal.heard), as a busy band is (band.active): its entry is
// heard, counted, and shows when it is on the air; the Logbook's timeline shows a run
// of these as one line.
const loggedEvery = time.Minute

func heardLogged(ctx context.Context, tr *detect.Tracker, emit func(events.Event)) {
	tk := time.NewTicker(loggedEvery)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
		live, _ := tr.Live()
		for _, ev := range loggedOnAir(live, tr.Snapshot, time.Now()) {
			emit(ev)
		}
	}
}

// loggedOnAir is a report for each signal of live that is in the Logbook and on the air.
func loggedOnAir(live []detect.LiveSignal, snapshot func(uint) (model.Signal, bool), now time.Time) []events.Event {
	var out []events.Event
	for _, l := range live {
		if !l.Active || !l.Logged {
			continue
		}
		if s, ok := snapshot(l.ID); ok {
			out = append(out, signalEvent("signal.heard", s, now))
		}
	}
	return out
}
