// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Pages that were renamed still answer at their old address, with what was asked.
func TestRenamedPages(t *testing.T) {
	mux := http.NewServeMux()
	(&Server{}).Register(mux)
	for old, want := range map[string]string{
		"/watch/?w=3":                  "/planner/?w=3",
		"/watch/?new=lo%3D1%26hi%3D2":  "/planner/?new=lo%3D1%26hi%3D2",
		"/tools/listen/?f=90.4&mode=x": "/tools/receiver/?f=90.4&mode=x",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", old, nil))
		if got := rec.Header().Get("Location"); rec.Code != http.StatusMovedPermanently || got != want {
			t.Errorf("%s: %d %s, want %s", old, rec.Code, got, want)
		}
	}
}
