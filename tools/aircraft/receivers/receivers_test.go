// SPDX-License-Identifier: AGPL-3.0-or-later

package receivers

import (
	"errors"
	"testing"

	"diphy/tools/aircraft/decoder"
)

func TestBeast(t *testing.T) {
	m := New(t.Context(), nil, "dump1090-fa", nil, nil)
	if _, _, err := m.Beast(""); !errors.Is(err, ErrNoFeed) {
		t.Errorf("no radios: %v", err)
	}
	m.decoders["sim-a"] = decoder.New(decoder.Config{Name: "sim-a", Kind: "diphysim"}, "", nil)
	m.decoders["rtlsdr-2"] = decoder.New(decoder.Config{Name: "rtlsdr-2", Kind: "rtlsdr", BeastPort: 41002}, "", nil)
	m.decoders["rtlsdr-1"] = decoder.New(decoder.Config{Name: "rtlsdr-1", Kind: "rtlsdr", BeastPort: 41001}, "", nil)
	if port, radio, err := m.Beast(""); err != nil || port != 41001 || radio != "rtlsdr-1" {
		t.Errorf("first real radio: %d %s %v", port, radio, err)
	}
	if port, _, err := m.Beast("rtlsdr-2"); err != nil || port != 41002 {
		t.Errorf("named radio: %d %v", port, err)
	}
	if _, _, err := m.Beast("sim-a"); !errors.Is(err, ErrSimulated) {
		t.Errorf("simulated radio: %v", err)
	}
	if _, _, err := m.Beast("hackrf-9"); err == nil {
		t.Error("unknown radio")
	}
}
