// SPDX-License-Identifier: AGPL-3.0-or-later

package scan

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"diphy/internal/core/iq"
	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
	"diphy/tools/observatory/recordings"
)

// Ask is what a recording is asked for: the watch that wants it (0: someone by hand),
// and the band it is for, when it is for one.
type Ask struct {
	Watch uint
	Band  *[2]float64
}

// Identifier runs IQ captures: on request (API) and, for scanners with
// iq_identify, automatically for active signals that are not yet identified.
// The IQ of a signal in the Logbook is kept in Recordings, when it keeps any, and
// so is that of a signal recorded for a band (Record).
type Identifier struct {
	Mgr      *Manager
	Tracker  *detect.Tracker
	Interval time.Duration // at most one automatic capture per scanner per interval
	// Recordings keeps the IQ of signals in the Logbook (nil or without a Dir: none kept),
	// and Recorded hears of each one kept, with what it was asked for.
	Recordings *recordings.Store
	Recorded   func(model.Signal, recordings.Info, Ask)
	// RecordedBand hears of each recording kept of a whole band: the band, what it is
	// called, and the watch it was for (0: someone by hand).
	RecordedBand func(band [2]float64, name string, in recordings.Info, watch uint)

	mu       sync.Mutex
	queue    []uint
	queued   map[uint]bool
	busy     map[uint]bool
	lastAuto map[string]time.Time
	tried    map[uint]time.Time
	asked    map[uint]Ask // signals to record, and what for
	kick     chan struct{}
}

// IdentifyStatus is reported by the API.
type IdentifyStatus struct {
	Queued  []uint `json:"queued"`
	Running []uint `json:"running"`
}

func NewIdentifier(m *Manager, t *detect.Tracker, interval time.Duration) *Identifier {
	return &Identifier{Mgr: m, Tracker: t, Interval: interval, queued: map[uint]bool{}, busy: map[uint]bool{},
		lastAuto: map[string]time.Time{}, tried: map[uint]time.Time{}, asked: map[uint]Ask{}, kick: make(chan struct{}, 1)}
}

var ErrUnknownSignal = errors.New("signal is not currently tracked")

// Request queues a capture of signal id ahead of automatic ones.
func (d *Identifier) Request(id uint) error {
	if _, ok := d.Tracker.TargetOf(id); !ok {
		return ErrUnknownSignal
	}
	d.mu.Lock()
	if !d.queued[id] && !d.busy[id] {
		d.queue = append([]uint{id}, d.queue...)
		d.queued[id] = true
	}
	d.mu.Unlock()
	select {
	case d.kick <- struct{}{}:
	default:
	}
	return nil
}

// Record queues a capture of signal id that is kept, ahead of automatic ones: for a
// watch on the signal (it is in the Logbook), or with a band, for a watch on a band
// it is in (the signal itself need not be in the Logbook).
func (d *Identifier) Record(id uint, what Ask) error {
	d.mu.Lock()
	d.asked[id] = what
	d.mu.Unlock()
	err := d.Request(id)
	if err != nil {
		d.mu.Lock()
		delete(d.asked, id)
		d.mu.Unlock()
	}
	return err
}

// RecordBand records the whole of a band at once, whatever is on the air in it, and
// keeps it: for a watch, or someone by hand (0). It returns once it is recorded.
func (d *Identifier) RecordBand(ctx context.Context, band [2]float64, name string, watch uint) (recordings.Info, error) {
	if !d.Recordings.Enabled() {
		return recordings.Info{}, errors.New("recordings are not kept here (RECORDINGS_DIR)")
	}
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	rec, scanner, err := d.Mgr.CaptureBand(cctx, band[0], band[1])
	if err != nil {
		return recordings.Info{}, err
	}
	in, err := d.Recordings.SaveBand(rec, name, band[0], band[1], scanner)
	if err != nil {
		return recordings.Info{}, err
	}
	slog.Info("IQ recording of a band kept", "lo_hz", int64(band[0]), "hi_hz", int64(band[1]), "scanner", scanner, "name", in.Name, "bytes", in.Bytes)
	if d.RecordedBand != nil {
		d.RecordedBand(band, name, in, watch)
	}
	return in, nil
}

func (d *Identifier) Status() IdentifyStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := IdentifyStatus{Queued: append([]uint{}, d.queue...), Running: []uint{}}
	for id := range d.busy {
		st.Running = append(st.Running, id)
	}
	return st
}

// Run processes the queue, one capture at a time (a scanner can only record one signal at once).
func (d *Identifier) Run(ctx context.Context) {
	tk := time.NewTicker(5 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			d.pickAutomatic()
		case <-d.kick:
		}
		for ctx.Err() == nil {
			id, ok := d.next()
			if !ok {
				break
			}
			d.process(ctx, id)
		}
	}
}

func (d *Identifier) next() (uint, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.queue) == 0 {
		return 0, false
	}
	id := d.queue[0]
	d.queue = d.queue[1:]
	delete(d.queued, id)
	d.busy[id] = true
	return id, true
}

// pickAutomatic queues, per auto-identifying scanner, the strongest-unidentified active signal.
func (d *Identifier) pickAutomatic() {
	now := time.Now()
	best := map[string]detect.Target{}
	for _, t := range d.Tracker.Targets() {
		if t.IQDone || (t.Service != "unknown" && t.Score >= 60) {
			continue
		}
		name, auto := d.Mgr.AutoIdentify(t.DeviceID)
		if !auto {
			continue
		}
		d.mu.Lock()
		recent := now.Sub(d.tried[t.ID]) < 6*time.Hour || now.Sub(d.lastAuto[name]) < d.Interval || d.queued[t.ID] || d.busy[t.ID]
		d.mu.Unlock()
		if recent {
			continue
		}
		// Unknown first, then the least confident.
		if b, ok := best[name]; !ok || (t.Service == "unknown" && b.Service != "unknown") || (t.Service == b.Service && t.Score < b.Score) {
			best[name] = t
		}
	}
	d.mu.Lock()
	for name, t := range best {
		d.queue = append(d.queue, t.ID)
		d.queued[t.ID] = true
		d.lastAuto[name] = now
	}
	d.mu.Unlock()
}

func (d *Identifier) process(ctx context.Context, id uint) {
	defer func() {
		d.mu.Lock()
		delete(d.busy, id)
		d.tried[id] = time.Now()
		d.mu.Unlock()
	}()
	t, ok := d.Tracker.TargetOf(id)
	if !ok {
		return
	}
	sig, _ := d.Tracker.Snapshot(id)
	d.mu.Lock()
	what := d.asked[id]
	delete(d.asked, id)
	d.mu.Unlock()
	keep := d.Recordings.Enabled() && (sig.Logged || what.Band != nil)
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	f, rec, scanner, err := d.Mgr.Capture(cctx, t.DeviceID, t.CenterHz, t.Bw, keep)
	if err != nil {
		slog.Warn("IQ identification failed", "signal", id, "fc_hz", int64(t.CenterHz), "scanner", scanner, "err", err)
		f = iq.Features{Mod: "Noise", Summary: "capture failed: " + err.Error()}
	} else {
		slog.Info("IQ identification", "signal", id, "fc_hz", int64(t.CenterHz), "scanner", scanner, "result", f.Summary)
	}
	if err := d.Tracker.ApplyIQ(id, f, time.Now()); err != nil {
		slog.Warn("IQ result not applied", "signal", id, "err", err)
	}
	if rec == nil {
		return
	}
	// Kept with what the capture told of the signal, unless it left the Logbook meanwhile.
	if sig, ok := d.Tracker.Snapshot(id); ok && (sig.Logged || what.Band != nil) {
		in, err := d.Recordings.Save(rec, sig, scanner)
		if err != nil {
			slog.Warn("IQ recording not kept", "signal", id, "err", err)
			return
		}
		slog.Info("IQ recording kept", "signal", id, "name", in.Name, "bytes", in.Bytes)
		if d.Recorded != nil {
			d.Recorded(sig, in, what)
		}
	}
}
