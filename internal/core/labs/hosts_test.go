// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import "testing"

func TestHostAddress(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.20":           "192.168.1.20:55132",
		" tcp://radios.local:1 ": "radios.local:1",
		"radios-sim:55132":       "radios-sim:55132",
		"[fe80::1]:55132":        "[fe80::1]:55132",
		"fe80::1":                "[fe80::1]:55132",
	} {
		if got, err := hostAddress(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "not a host:99999", "x:0", "x:http", "-x", "a/b:1", ":55132"} {
		if got, err := hostAddress(in); err == nil {
			t.Errorf("%q taken as %q", in, got)
		}
	}
}
