// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"diphy/internal/core/labs"
	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
	"diphy/tools/observatory/scan"
)

// Recording for the Planner: a watch with Record makes the Observatory record the
// IQ of the signals it covers the moment they come on the air (signal.new, or
// signal.active after going quiet), and of every signal coming on the air in a
// band it watches. What a watch starts to cover while it is already on the air (a
// broadcast that never goes quiet) is recorded once then: when the watch is made or
// starts to record, when it comes to cover more, and when the Observatory starts.
// Labs says which signals and bands each watch covers; each watch records at most
// its per-hour number in any hour.
//
// A watch may record its bands whole instead: all of the band at once, when it starts
// to cover it and then each time a signal comes on the air in it. A band no radio is on
// yet is recorded as soon as one is.
const (
	rulesEvery = 15 * time.Second // the rules are read again from Labs this often
	wholeEvery = time.Minute      // signals coming on the air this close together are in one recording of their band
)

type watchRecorder struct {
	rules  func(context.Context) ([]labs.RecordRule, error)
	record func(id uint, what scan.Ask) error
	live   func() []detect.LiveSignal // the signals tracked now
	// whole records a whole band for a watch, and returns once that is done.
	whole func(watch uint, band [2]float64) error
	spawn func(func()) // runs what takes its time

	mu      sync.Mutex
	cur     []labs.RecordRule
	sigs    map[uint][]int       // signal id → the rules (indexes in cur) that cover it
	covered map[uint]coverage    // watch id → what it covered at the last read
	taken   map[uint][]time.Time // watch id → its recordings of the last hour
	bands   map[wholeBand]*wholeState
	now     func() time.Time
}

// wholeBand is a band that a watch records whole, and wholeState how that goes.
type wholeBand struct {
	watch uint
	band  [2]float64
}
type wholeState struct {
	due, busy bool      // to be recorded; being recorded
	last      time.Time // when it was last recorded, or tried
}

// coverage is what a watch records: signals by id, and bands.
type coverage struct {
	sigs  map[uint]bool
	bands map[[2]float64]bool
}

func newWatchRecorder(rules func(context.Context) ([]labs.RecordRule, error), record func(uint, scan.Ask) error,
	live func() []detect.LiveSignal) *watchRecorder {
	return &watchRecorder{rules: rules, record: record, live: live, sigs: map[uint][]int{}, covered: map[uint]coverage{},
		taken: map[uint][]time.Time{}, bands: map[wholeBand]*wholeState{}, now: time.Now, spawn: func(f func()) { go f() }}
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
	covered := make(map[uint]coverage, len(rs))
	for i, r := range rs {
		c := coverage{sigs: map[uint]bool{}, bands: map[[2]float64]bool{}}
		for _, id := range r.Signals {
			sigs[id] = append(sigs[id], i)
			c.sigs[id] = true
		}
		for _, b := range r.Bands {
			c.bands[b] = true
		}
		covered[r.Watch] = c
	}
	w.mu.Lock()
	was := w.covered
	w.cur, w.sigs, w.covered = rs, sigs, covered
	bands := map[wholeBand]*wholeState{}
	for _, r := range rs {
		for _, b := range r.Bands {
			if k := (wholeBand{r.Watch, b}); r.Whole && w.bands[k] != nil {
				bands[k] = w.bands[k]
			} else if r.Whole {
				bands[k] = &wholeState{due: true}
			}
		}
	}
	w.bands = bands
	w.mu.Unlock()
	w.recordDue()
	// What each watch covers now and did not before is recorded if it is on the air.
	var live []detect.LiveSignal
	for _, r := range rs {
		var newSigs []uint
		var newBands [][2]float64
		for id := range covered[r.Watch].sigs {
			if !was[r.Watch].sigs[id] {
				newSigs = append(newSigs, id)
			}
		}
		for b := range covered[r.Watch].bands {
			if !was[r.Watch].bands[b] && !r.Whole {
				newBands = append(newBands, b)
			}
		}
		if len(newSigs) == 0 && len(newBands) == 0 {
			continue
		}
		if live == nil && w.live != nil {
			live = w.live()
			slices.SortFunc(live, func(x, y detect.LiveSignal) int { return cmp.Compare(y.SNR, x.SNR) }) // the strongest first
		}
		w.onAirNow(r, newSigs, newBands, live)
	}
}

// onAirNow records, for watch r, the signals on the air now among those it has just
// started to cover (newSigs, and the signals in newBands), the strongest first, as
// long as the watch has room this hour.
func (w *watchRecorder) onAirNow(r labs.RecordRule, newSigs []uint, newBands [][2]float64, live []detect.LiveSignal) {
	for _, s := range live {
		if !s.Active {
			continue
		}
		var band *[2]float64
		if !slices.Contains(newSigs, s.ID) {
			i := slices.IndexFunc(newBands, func(b [2]float64) bool { return s.Fc >= b[0] && s.Fc <= b[1] })
			if i < 0 {
				continue
			}
			band = &newBands[i]
		}
		if !w.take(r.Watch, r.PerHour) {
			return
		}
		w.queue(r.Watch, r.Name, s.ID, s.Fc, band, "on the air when the task started recording it")
	}
}

// recordDue records the bands that are due, each for its watch if it has room this hour.
func (w *watchRecorder) recordDue() {
	type job struct {
		wholeBand
		name string
		st   *wholeState
	}
	var jobs []job
	w.mu.Lock()
	for _, r := range w.cur {
		for _, b := range r.Bands {
			k := wholeBand{r.Watch, b}
			st := w.bands[k]
			if !r.Whole || st == nil || !st.due || st.busy {
				continue
			}
			st.due = false
			if !w.room(r.Watch, r.PerHour) {
				continue
			}
			st.busy, st.last = true, w.now()
			w.taken[r.Watch] = append(w.taken[r.Watch], st.last)
			jobs = append(jobs, job{k, r.Name, st})
		}
	}
	w.mu.Unlock()
	for _, j := range jobs {
		w.spawn(func() {
			err := w.whole(j.watch, j.band)
			w.mu.Lock()
			defer w.mu.Unlock()
			j.st.busy = false
			if err == nil {
				return
			}
			if t := w.taken[j.watch]; len(t) > 0 { // it does not count
				w.taken[j.watch] = t[:len(t)-1]
			}
			if errors.Is(err, scan.ErrNoRadio) { // there may be one when the rules are next read
				j.st.due = true
				return
			}
			slog.Warn("band not recorded for a task", "task", j.name, "lo_hz", int64(j.band[0]), "hi_hz", int64(j.band[1]), "err", err)
		})
	}
}

// take counts a recording for watch id when it has room for one this hour.
func (w *watchRecorder) take(id uint, perHour int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.room(id, perHour) {
		return false
	}
	w.taken[id] = append(w.taken[id], w.now())
	return true
}

// room says whether watch id has room for a recording this hour. w.mu is held.
func (w *watchRecorder) room(id uint, perHour int) bool {
	now := w.now()
	keep := w.taken[id][:0]
	for _, t := range w.taken[id] {
		if now.Sub(t) < time.Hour {
			keep = append(keep, t)
		}
	}
	w.taken[id] = keep
	return len(keep) < perHour
}

// queue asks for the recording that take counted; one that cannot be queued does not count.
func (w *watchRecorder) queue(watch uint, name string, id uint, fc float64, band *[2]float64, why string) {
	if err := w.record(id, scan.Ask{Watch: watch, Band: band}); err != nil {
		w.mu.Lock()
		if t := w.taken[watch]; len(t) > 0 {
			w.taken[watch] = t[:len(t)-1]
		}
		w.mu.Unlock()
		slog.Warn("IQ recording for a task not queued", "task", name, "signal", id, "err", err)
		return
	}
	slog.Info("IQ recording for a task", "task", name, "signal", id, "fc_hz", int64(fc), "why", why)
}

// signal is a signal coming on the air: it is recorded once for the first watch
// that covers it with room left this hour, for the signal itself before a band. The
// bands it is in that are recorded whole are recorded too.
func (w *watchRecorder) signal(kind string, s model.Signal, _ time.Time) {
	if kind != "signal.new" && kind != "signal.active" {
		return
	}
	defer w.recordDue()
	w.mu.Lock()
	for k, st := range w.bands {
		if s.CenterHz >= k.band[0] && s.CenterHz <= k.band[1] && w.now().Sub(st.last) >= wholeEvery {
			st.due = true
		}
	}
	var pick *labs.RecordRule
	var band *[2]float64
	for _, i := range w.sigs[s.ID] {
		if r := &w.cur[i]; w.room(r.Watch, r.PerHour) {
			pick = r
			break
		}
	}
	for i := 0; pick == nil && i < len(w.cur); i++ {
		r := &w.cur[i]
		for _, b := range r.Bands {
			if !r.Whole && s.CenterHz >= b[0] && s.CenterHz <= b[1] && w.room(r.Watch, r.PerHour) {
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
	w.taken[watch] = append(w.taken[watch], w.now())
	w.mu.Unlock()
	w.queue(watch, name, s.ID, s.CenterHz, band, kind)
}
