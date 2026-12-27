// SPDX-License-Identifier: AGPL-3.0-or-later

package scan

import (
	"errors"
	"strings"
	"testing"

	"diphy/internal/core/config"
)

// A whole band is recorded on a radio that listens there and is wide enough for it.
func TestBandCapturer(t *testing.T) {
	seg := []config.Segment{{Lo: 24e6, Hi: 1700e6}}
	rtl := capturer{name: "a-rtl", cfg: config.Scanner{Name: "a-rtl", Driver: "soapy", Kind: "rtlsdr", Segments: seg}}
	hackrf := capturer{name: "hackrf", cfg: config.Scanner{Name: "hackrf", Driver: "soapy", Kind: "hackrf", Segments: seg}}
	sim := capturer{name: "sim", cfg: config.Scanner{Name: "sim", Driver: "simulator", Segments: seg}}

	if c, err := bandCapturer([]capturer{sim, rtl, hackrf}, 801e6, 811e6); err != nil || c.name != "hackrf" {
		t.Errorf("10 MHz: %q %v", c.name, err)
	}
	if c, err := bandCapturer([]capturer{sim, rtl, hackrf}, 433.05e6, 434.79e6); err != nil || c.name != "a-rtl" {
		t.Errorf("1.74 MHz: %q %v", c.name, err)
	}
	if _, err := bandCapturer([]capturer{rtl, hackrf}, 791e6, 821e6); !errors.Is(err, ErrTooWide) || !strings.Contains(err.Error(), "takes 14 MHz") {
		t.Errorf("30 MHz: %v", err)
	}
	if _, err := bandCapturer([]capturer{rtl}, 801e6, 811e6); !errors.Is(err, ErrTooWide) || !strings.Contains(err.Error(), "takes 2 MHz") {
		t.Errorf("10 MHz with an RTL-SDR only: %v", err)
	}
	if _, err := bandCapturer([]capturer{sim, hackrf}, 2400e6, 2410e6); !errors.Is(err, ErrNoRadio) {
		t.Errorf("where nothing listens: %v", err)
	}
}
