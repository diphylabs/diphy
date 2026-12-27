// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"sync"
	"time"

	"diphy/internal/core/events"
	"diphy/internal/core/text"
	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
	"diphy/tools/observatory/recordings"
)

// Band activity: a band saved in the Logbook (a "band" entry) is heard while any
// signal in it is on the air, identified or not (band.active), and each signal that
// comes on the air in it, new or back after going quiet, is reported on it
// (band.signal): a watch on the band alerts on each one, and when the band goes
// quiet. The signals themselves are not logged. The bands are the Logbook's: one
// stays followed, as a locked band is, after its lock is removed, until it leaves
// the Logbook.
const (
	bandEvery   = time.Minute      // while a signal stays on the air, the band is heard this often
	bandAtMost  = 10 * time.Second // and never more often than this
	bandsReread = 10 * time.Second // the logged bands are read again after this
	bandGone    = 2 * time.Minute  // a band taken out of the Logbook here is left out of what Labs lists for this long
)

type bandActivity struct {
	fetch func(context.Context) ([]events.Entity, error) // the bands in the Logbook, from Labs
	tr    *detect.Tracker
	emit  func(events.Event)

	mu    sync.Mutex
	bands []model.Lock         // the logged bands; ID is the Logbook entry's
	gone  map[string]time.Time // band key → when it was taken out of the Logbook here
	sent  map[uint]time.Time   // entry id → when its band was last heard
}

func newBandActivity(fetch func(context.Context) ([]events.Entity, error), tr *detect.Tracker, emit func(events.Event)) *bandActivity {
	return &bandActivity{fetch: fetch, tr: tr, emit: emit, gone: map[string]time.Time{}, sent: map[uint]time.Time{}}
}

// logged returns the bands saved in the Logbook.
func (b *bandActivity) logged() []model.Lock {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bands
}

// read reads the logged bands from Labs, and follows them in the tracker.
func (b *bandActivity) read(ctx context.Context) {
	ents, err := b.fetch(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Debug("logged bands", "err", err)
		}
		return
	}
	b.mu.Lock()
	ls := make([]model.Lock, 0, len(ents))
	for _, e := range ents {
		var a struct {
			Lo float64 `json:"lo_hz"`
			Hi float64 `json:"hi_hz"`
		}
		if e.Kind != "band" || json.Unmarshal([]byte(e.Attrs), &a) != nil || a.Hi <= a.Lo {
			continue
		}
		if t, ok := b.gone[e.Key]; ok && time.Since(t) < bandGone {
			continue // Labs has not taken it out yet
		}
		ls = append(ls, model.Lock{ID: e.ID, Lo: a.Lo, Hi: a.Hi, Name: e.Name, Logged: true})
	}
	for k, t := range b.gone {
		if time.Since(t) >= bandGone {
			delete(b.gone, k)
		}
	}
	b.bands = ls
	b.mu.Unlock()
	ranges := make([][2]float64, len(ls))
	for i, l := range ls {
		ranges[i] = [2]float64{l.Lo, l.Hi}
	}
	b.tr.SetBands(ranges)
}

// unlogged drops a band taken out of the Logbook (by its key) at once: nothing more is
// reported on it, which would bring the entry back.
func (b *bandActivity) unlogged(key string) {
	b.mu.Lock()
	b.gone[key] = time.Now()
	b.bands = slices.DeleteFunc(slices.Clone(b.bands), func(l model.Lock) bool { return events.BandKey(l.Lo, l.Hi) == key })
	b.mu.Unlock()
}

// signal is a signal coming on the air (signal.new, or signal.active after going
// quiet): it is reported on each logged band it is in, which is heard now.
func (b *bandActivity) signal(kind string, s model.Signal, at time.Time) {
	sig := fmt.Sprintf("%.4f MHz", s.CenterHz/1e6)
	if s.Label != "" {
		sig = s.Label + " on " + sig
	}
	// summary for the timeline; what follows the band's name in a watch's alert.
	summary, what := "New signal: "+sig, "has a new signal: "+sig
	if kind != "signal.new" {
		summary, what = "Back on the air: "+sig, "has a signal back on the air: "+sig
	}
	for _, l := range b.logged() {
		if s.CenterHz < l.Lo || s.CenterHz > l.Hi {
			continue
		}
		b.mu.Lock()
		b.sent[l.ID] = at // heard now: the next band.active can wait
		b.mu.Unlock()
		b.emit(events.Event{
			Time: at, Kind: "band.signal", Source: "observatory", FreqHz: s.CenterHz, LevelDb: s.SNRDb,
			Summary: text.Truncate(summary, 255),
			Data:    events.JSON(map[string]any{"what": what, "signal_id": s.ID, "freq_hz": s.CenterHz, "label": s.Label, "new": kind == "signal.new"}),
			Entity:  b.entity(l, at),
		})
	}
}

// name is what the band lo–hi is called in the Logbook, or its range.
func (b *bandActivity) name(band [2]float64) string {
	for _, l := range b.logged() {
		if l.Name != "" && events.BandKey(l.Lo, l.Hi) == events.BandKey(band[0], band[1]) {
			return l.Name
		}
	}
	return fmt.Sprintf("%.4f – %.4f MHz", band[0]/1e6, band[1]/1e6)
}

func (b *bandActivity) entity(l model.Lock, at time.Time) *events.Entity {
	name := l.Name
	if name == "" {
		name = fmt.Sprintf("%.4f – %.4f MHz", l.Lo/1e6, l.Hi/1e6)
	}
	return events.BandEntity(text.Truncate(name, 128), l.Lo, l.Hi, at)
}

// recording puts an IQ recording of signal s, made for a watch on the band lo–hi,
// on that band's Logbook entry (when the band is still in the Logbook).
func (b *bandActivity) recording(s model.Signal, in recordings.Info, watch uint, band [2]float64) (events.Event, bool) {
	for _, l := range b.logged() {
		if math.Round(l.Lo) != math.Round(band[0]) || math.Round(l.Hi) != math.Round(band[1]) {
			continue
		}
		ev := recordingEvent(s, in, watch)
		sig := fmt.Sprintf("%.4f MHz", s.CenterHz/1e6)
		if s.Label != "" {
			sig = s.Label + " on " + sig
		}
		ev.Summary = text.Truncate(fmt.Sprintf("IQ recording of %s, %.1f s", sig, in.Seconds), 255)
		ev.Entity = b.entity(l, in.Start)
		return ev, true
	}
	return events.Event{}, false
}

// whole puts an IQ recording of the whole band lo–hi on its Logbook entry. One made for
// a watch is left out when the band left the Logbook meanwhile, as it would bring it
// back; one made by hand logs the band.
func (b *bandActivity) whole(band [2]float64, name string, in recordings.Info, watch uint) (events.Event, bool) {
	l := model.Lock{Lo: band[0], Hi: band[1], Name: name}
	b.mu.Lock()
	_, gone := b.gone[events.BandKey(l.Lo, l.Hi)]
	for _, x := range b.bands {
		if events.BandKey(x.Lo, x.Hi) == events.BandKey(l.Lo, l.Hi) {
			l = x // under the name it has there
		}
	}
	b.mu.Unlock()
	if gone && watch != 0 {
		return events.Event{}, false
	}
	data := recordingData(in)
	data["name"], data["whole_band"], data["lo_hz"], data["hi_hz"] = l.Name, true, l.Lo, l.Hi
	if watch != 0 {
		data["recorded_for"] = watch
	}
	return events.Event{
		Time: in.Start, Kind: "signal.recording", Source: "observatory", FreqHz: (l.Lo + l.Hi) / 2,
		Summary: fmt.Sprintf("IQ recording of the whole band, %.1f s at %.1f MS/s", in.Seconds, in.RateHz/1e6),
		Data:    events.JSON(data), Entity: b.entity(l, in.Start),
	}, true
}

// run reads the logged bands every bandsReread, and hears each one that has a signal
// on the air every bandEvery, until ctx is done.
func (b *bandActivity) run(ctx context.Context) {
	b.read(ctx)
	rd := time.NewTicker(bandsReread)
	defer rd.Stop()
	tk := time.NewTicker(bandEvery)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-rd.C:
			b.read(ctx)
			continue
		case <-tk.C:
		}
		live, _ := b.tr.Live()
		for _, l := range b.logged() {
			var on []detect.LiveSignal
			for _, s := range live {
				if s.Active && s.Fc >= l.Lo && s.Fc <= l.Hi {
					on = append(on, s)
				}
			}
			if len(on) > 0 {
				b.heard(l, on, time.Now())
			}
		}
	}
}

// onAirMax: the most signals one band.active names, the strongest first.
const onAirMax = 64

// onAir is a signal on the air in a band, as band.active records it: the band's
// Logbook entry keeps which frequencies were busy, minute by minute.
type onAir struct {
	ID     uint    `json:"id"`
	FreqHz float64 `json:"freq_hz"`
	BwHz   float64 `json:"bw_hz,omitempty"`
	SNRDb  float64 `json:"snr_db"`
	Label  string  `json:"label,omitempty"`
	Src    string  `json:"src,omitempty"`     // where the label comes from: iq, spectrum or band (the band plan)
	ByHand bool    `json:"by_hand,omitempty"` // someone gave the label
}

// heard reports band l heard now, with the signals on the air in it.
func (b *bandActivity) heard(l model.Lock, on []detect.LiveSignal, at time.Time) {
	b.mu.Lock()
	if at.Sub(b.sent[l.ID]) < bandAtMost {
		b.mu.Unlock()
		return
	}
	b.sent[l.ID] = at
	b.mu.Unlock()
	slices.SortFunc(on, func(x, y detect.LiveSignal) int { return cmp.Compare(y.SNR, x.SNR) })
	best := on[0]
	sigs := make([]onAir, 0, min(len(on), onAirMax))
	for _, s := range on[:min(len(on), onAirMax)] {
		sigs = append(sigs, onAir{ID: s.ID, FreqHz: s.Fc, BwHz: math.Round(s.Bw), SNRDb: s.SNR, Label: s.Label, Src: s.Src, ByHand: s.Locked})
	}
	slices.SortFunc(sigs, func(x, y onAir) int { return cmp.Compare(x.FreqHz, y.FreqHz) })
	b.emit(events.Event{
		Time: at, Kind: "band.active", Source: "observatory", FreqHz: best.Fc, LevelDb: best.SNR,
		Summary: text.Truncate("Active: "+onAirText(on), 255),
		Data:    events.JSON(map[string]any{"signals": len(on), "freq_hz": best.Fc, "label": best.Label, "on_air": sigs}),
		Entity:  b.entity(l, at),
	})
}

// onAirText says what is on the air in a band (on, the strongest first), in short:
// the Logbook's band views show each signal, from the report's on_air. "FM broadcast on
// 98.0000 MHz", or "5 signals, 3 identified; strongest FM broadcast on 98.0000 MHz".
func onAirText(on []detect.LiveSignal) string {
	best := fmt.Sprintf("%.4f MHz", on[0].Fc/1e6)
	if on[0].Label != "" {
		best = on[0].Label + " on " + best
	}
	if len(on) == 1 {
		return best
	}
	named := 0
	for _, s := range on {
		if s.Label != "" {
			named++
		}
	}
	what := fmt.Sprintf("%d signals", len(on))
	switch named {
	case 0:
	case len(on):
		what += ", all identified"
	default:
		what += fmt.Sprintf(", %d identified", named)
	}
	return what + "; strongest " + best
}

func loggedBands(entities func(context.Context, url.Values) ([]events.Entity, error)) func(context.Context) ([]events.Entity, error) {
	return func(ctx context.Context) ([]events.Entity, error) {
		return entities(ctx, url.Values{"kind": {"band"}, "source": {"observatory"}, "limit": {"1000"}})
	}
}
