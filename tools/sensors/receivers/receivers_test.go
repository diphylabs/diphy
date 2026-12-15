// SPDX-License-Identifier: AGPL-3.0-or-later

package receivers

import (
	"slices"
	"testing"
)

func TestConfigForDefaults(t *testing.T) {
	c, err := ConfigFor(Radio{Name: "hackrf", Kind: "hackrf", Args: "driver=remote,remote=tcp://h:55132,remote:driver=hackrf"})
	if err != nil {
		t.Fatal(err)
	}
	if c.SampleRate != 2000000 || c.Gain != "LNA=32,VGA=20,AMP=0" || !slices.Equal(c.Freqs, []float64{433.92e6}) || c.Hop != 600 {
		t.Errorf("hackrf defaults: %+v", c)
	}
	c, err = ConfigFor(Radio{Name: "rtl", Kind: "rtlsdr", Settings: map[string]string{"frequencies": "868.3M, 433.92M", "sample_rate": "1024k", "hop": "120"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.SampleRate != 1024000 || c.Gain != "auto" || len(c.Freqs) != 2 || c.Hop != 120 {
		t.Errorf("rtl settings: %+v", c)
	}
	for _, bad := range []map[string]string{{"frequencies": "lots"}, {"sample_rate": "fast"}, {"ppm": "500"}, {"gain": "loud"},
		{"frequencies": "433.92M,868.3M", "hop": "2"}, {"device_settings": "biastee"}} {
		if _, err := ConfigFor(Radio{Name: "rtl", Kind: "rtlsdr", Settings: bad}); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}
