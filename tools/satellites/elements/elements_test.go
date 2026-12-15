// SPDX-License-Identifier: AGPL-3.0-or-later

package elements

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// Without internet every group fails; the catalogue's satellites are then not
// tried one by one, each waiting out its timeout.
func TestFetchOfflineSkipsPerSatellite(t *testing.T) {
	var perSat atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("CATNR") {
			perSat.Add(1)
		}
		http.Error(w, "unreachable", http.StatusBadGateway)
	}))
	defer srv.Close()
	s := New(nil)
	s.URLs = []string{srv.URL + "/?GROUP=weather", srv.URL + "/?GROUP=amateur", srv.URL + "/?CATNR={NORAD}"}
	s.Wanted = func() []int { return []int{25544, 33591} }
	if err := s.Fetch(context.Background()); err == nil {
		t.Fatal("no error with every source failing")
	}
	if n := perSat.Load(); n != 0 {
		t.Errorf("%d per-satellite requests, want none", n)
	}
	if st := s.Status(); st.Problem == "" || !st.Online {
		t.Errorf("status %+v: want the problem shown, fetching still configured", st)
	}
}
