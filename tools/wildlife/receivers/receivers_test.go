// SPDX-License-Identifier: AGPL-3.0-or-later

package receivers

import (
	"strings"
	"testing"
)

func TestConfigFor(t *testing.T) {
	m := &Manager{}
	c, err := m.ConfigFor(Radio{Name: "rtl", Kind: "rtlsdr", Args: "driver=remote,remote=tcp://h:55132"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Motus != 150.1e6 || c.SampleRate != 250000 || c.Gain != "40" || c.SNR != 6 || len(c.Beacons) != 0 {
		t.Errorf("rtl defaults: %+v", c)
	}
	args, _ := c.Command()
	if got := strings.Join(args, " "); !strings.Contains(got, "--band 150090000:150110000") || !strings.Contains(got, "remote:prot=tcp") {
		t.Errorf("command %q", got)
	}
	// A wide beacon range takes a faster rate; beacons overlapping Motus are one band.
	c, err = m.ConfigFor(Radio{Name: "rtl", Kind: "rtlsdr", Settings: map[string]string{"beacons": "149.9M-150.3M, 150.105M"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.SampleRate != 1024000 || len(c.Bands()) != 1 {
		t.Errorf("wide: rate %d, bands %+v", c.SampleRate, c.Bands())
	}
	c, err = m.ConfigFor(Radio{Name: "hackrf", Kind: "hackrf", Settings: map[string]string{"motus": "off", "beacons": "173.2M-173.35M"}})
	if err != nil || c.SampleRate != 2000000 || c.Motus != 0 {
		t.Errorf("hackrf: %+v %v", c, err)
	}
	for _, bad := range []map[string]string{{"motus": "off"}, {"beacons": "150.1M-155M", "sample_rate": "250k"}, {"threshold": "loud"},
		{"threshold": "1"}, {"gain": "loud"}, {"ppm": "500"}, {"beacons": "here"}, {"device_settings": "biastee"}} {
		if _, err := m.ConfigFor(Radio{Name: "rtl", Kind: "rtlsdr", Settings: bad}); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}
