// SPDX-License-Identifier: AGPL-3.0-or-later

package fr24

import (
	"strings"
	"testing"
	"time"
)

func TestSettings(t *testing.T) {
	s := Settings{Enabled: true}
	if s.Normalize() == nil {
		t.Error("on without a key")
	}
	s = Settings{Key: "abc def"}
	if s.Normalize() == nil {
		t.Error("key with a space")
	}
	s = Settings{Enabled: true, Key: " 0123456789abcdef ", MLAT: true}
	if err := s.Normalize(); err != nil || s.Key != "0123456789abcdef" {
		t.Fatalf("%v %q", err, s.Key)
	}
	if m := s.Masked().Key; m != "01••••••••••••ef" {
		t.Errorf("masked %q", m)
	}
	ini := s.INI("127.0.0.1:30005", "/tmp/fr")
	for _, want := range []string{`receiver="beast-tcp"`, `fr24key="0123456789abcdef"`, `host="127.0.0.1:30005"`,
		`bs="no"`, `raw="no"`, `mlat="yes"`, `mlat-without-gps="yes"`, `logpath="/tmp/fr"`} {
		if !strings.Contains(ini, want+"\n") {
			t.Errorf("ini lacks %s:\n%s", want, ini)
		}
	}
	s.MLAT = false
	if ini := s.INI("h:1", "d"); !strings.Contains(ini, `mlat="no"`) {
		t.Errorf("mlat off:\n%s", ini)
	}
}

func TestParseStatus(t *testing.T) {
	f := ParseStatus("time_update_utc_s=1761323000\nfeed_status=connected\nfeed_current_mode=UDP\nfeed_alias=T-EHAM123\n" +
		"feed_num_ac_tracked=17\nrx_connected=1\nnum_messages=48211\nnum_resyncs=0\nmlat-ok=YES\nmlat-number-seen=9\n")
	want := Feed{Status: "connected", Mode: "UDP", Alias: "T-EHAM123", Tracked: 17, Receiver: true, Messages: 48211,
		MLAT: true, MLATSeen: 9, UpdatedAt: time.Unix(1761323000, 0).UTC()}
	if f != want {
		t.Errorf("got %+v\nwant %+v", f, want)
	}
	if f := ParseStatus("feed_status=connecting\nrx_connected=0\n"); f.Receiver || f.Status != "connecting" || !f.UpdatedAt.IsZero() {
		t.Errorf("connecting: %+v", f)
	}
}
