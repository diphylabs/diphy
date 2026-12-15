// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"time"

	"diphy/internal/core/events"
	"diphy/tools/observatory/detect"
)

// Channel activity: a channel saved from the Receiver is heard by the Receiver only
// while someone listens to it there and it decodes something. The Observatory follows
// the signals in each saved channel's passband, as in a locked band, whether one is
// locked around it or not, and hears the channel while one is on the air: it tells
// Labs so (events.Heard, no event on the timeline), so a watch on the channel alerts
// when it comes on the air, stays on the air and goes quiet.
const (
	channelsReread = 30 * time.Second // the saved channels are read again after this, as the Receiver does
	channelSlack   = 500              // a channel without a passband covers its frequency give or take this, in Hz
)

type channelActivity struct {
	fetch func(context.Context) ([]events.Entity, error) // the saved channels, from Labs
	tr    *detect.Tracker
	emit  func(events.Event)
}

type savedChannel struct {
	key, name    string
	freq, lo, hi float64
}

func channelsOf(ents []events.Entity) []savedChannel {
	out := make([]savedChannel, 0, len(ents))
	for _, e := range ents {
		var a struct {
			Lo float64 `json:"lo_hz"`
			Hi float64 `json:"hi_hz"`
		}
		if e.Kind != "channel" || e.FreqHz <= 0 {
			continue
		}
		_ = json.Unmarshal([]byte(e.Attrs), &a)
		if a.Hi <= a.Lo {
			a.Lo, a.Hi = e.FreqHz-channelSlack, e.FreqHz+channelSlack
		}
		out = append(out, savedChannel{key: e.Key, name: e.Name, freq: e.FreqHz, lo: a.Lo, hi: a.Hi})
	}
	return out
}

// run tells Labs, every events.HeardEvery, which saved channels have a signal on the air, until ctx is done.
func (c *channelActivity) run(ctx context.Context) {
	tk := time.NewTicker(events.HeardEvery)
	defer tk.Stop()
	var chans []savedChannel
	var readAt time.Time
	for {
		if time.Since(readAt) > channelsReread {
			ents, err := c.fetch(ctx)
			if err != nil {
				if ctx.Err() == nil {
					slog.Debug("saved channels", "err", err)
				}
			} else {
				chans = channelsOf(ents)
				ranges := make([][2]float64, len(chans))
				for i, ch := range chans {
					ranges[i] = [2]float64{ch.lo, ch.hi}
				}
				c.tr.SetChannels(ranges) // followed from now on, locked or not
			}
			readAt = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
		if len(chans) == 0 {
			continue
		}
		live, _ := c.tr.Live()
		now := time.Now()
		for _, ch := range chans {
			best := -1
			for i, s := range live {
				if s.Active && s.Fc >= ch.lo && s.Fc <= ch.hi && (best < 0 || s.SNR > live[best].SNR) {
					best = i
				}
			}
			if best < 0 {
				continue
			}
			// The channel's own name and frequency, so the Logbook entry stays as the Receiver saved it.
			c.emit(events.Event{Time: now, Kind: events.Heard, Source: "observatory", FreqHz: live[best].Fc, LevelDb: live[best].SNR,
				Entity: &events.Entity{Kind: "channel", Key: ch.key, Name: ch.name, Source: "receiver", FreqHz: ch.freq, LastSeen: now}})
		}
	}
}

func savedChannels(entities func(context.Context, url.Values) ([]events.Entity, error)) func(context.Context) ([]events.Entity, error) {
	return func(ctx context.Context) ([]events.Entity, error) {
		return entities(ctx, url.Values{"kind": {"channel"}, "source": {"receiver"}, "limit": {"1000"}})
	}
}
