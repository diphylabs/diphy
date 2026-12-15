// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"net/http/httptest"
	"testing"
)

func TestSameOrigin(t *testing.T) {
	for _, c := range []struct {
		origin, host, fwd string
		ok                bool
	}{
		{"", "receiver:8080", "", true},
		{"http://localhost:8080", "receiver:8080", "localhost:8080", true},
		{"http://receiver:8080", "receiver:8080", "", true},
		{"http://evil.example", "receiver:8080", "localhost:8080", false},
		{"http://localhost:8080", "receiver:8080", "", false},
	} {
		r := httptest.NewRequest("GET", "/api/ws", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.fwd != "" {
			r.Header.Set("X-Forwarded-Host", c.fwd)
		}
		if got := SameOrigin(r); got != c.ok {
			t.Errorf("origin %q host %q fwd %q: got %v", c.origin, c.host, c.fwd, got)
		}
	}
}
