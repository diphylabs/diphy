// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"testing"

	"diphy/internal/core/events"
)

func TestChannelsOf(t *testing.T) {
	got := channelsOf([]events.Entity{
		{Kind: "channel", Key: "receiver/channel/90400000", Name: "Radio Caroline", FreqHz: 90.4e6,
			Attrs: `{"lo_hz":90200000,"hi_hz":90600000}`},
		{Kind: "channel", Key: "receiver/channel/145500000", Name: "Calling", FreqHz: 145.5e6, Attrs: `{}`},
		{Kind: "channel", Key: "receiver/channel/0", Name: "nowhere"},
		{Kind: "station", Key: "station/PA0XYZ", FreqHz: 144.8e6},
	})
	want := []savedChannel{
		{key: "receiver/channel/90400000", name: "Radio Caroline", freq: 90.4e6, lo: 90.2e6, hi: 90.6e6},
		{key: "receiver/channel/145500000", name: "Calling", freq: 145.5e6, lo: 145.5e6 - channelSlack, hi: 145.5e6 + channelSlack},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d channels, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("channel %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}
