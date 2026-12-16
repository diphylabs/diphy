// SPDX-License-Identifier: AGPL-3.0-or-later

package bridge

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A Beast frame (a short squitter), with a 0x1a in it doubled as on the wire.
var frame = []byte{0x1a, '2', 0, 0, 0x1a, 0x1a, 0, 1, 2, 0x80, 0x5d, 0x4c, 0xa2, 0x1f, 0x11, 0x22, 0x33}

func TestForwards(t *testing.T) {
	var asked string
	air := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.RequestURI()
		w.Header().Set("X-Radio", "rtlsdr-1")
		w.Write(frame)
		w.Write(frame)
	}))
	defer air.Close()
	got, b := feedOnce(t, air.URL+"/", "rtlsdr-1")
	if asked != "/api/beast?radio=rtlsdr-1" {
		t.Errorf("asked %s", asked)
	}
	if !bytes.Equal(got, append(append([]byte{}, frame...), frame...)) {
		t.Errorf("forwarded % x", got)
	}
	if st := b.Status(); st.Bytes != int64(2*len(frame)) || !strings.Contains(st.Error, "stopped sending") {
		t.Errorf("status %+v", st)
	}
}

func TestAircraftRefuses(t *testing.T) {
	air := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":"radio sim-a is a simulated radio: its aircraft are made up and never leave the station"}`)
	}))
	defer air.Close()
	got, b := feedOnce(t, air.URL+"/", "sim-a")
	if len(got) != 0 {
		t.Errorf("forwarded % x", got)
	}
	if st := b.Status(); !strings.Contains(st.Error, "simulated radio") {
		t.Errorf("status %+v", st)
	}
}

// feedOnce connects one feeder and reads what it gets until the bridge hangs up.
func feedOnce(t *testing.T, aircraft, radio string) ([]byte, *Bridge) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &Bridge{Aircraft: aircraft}
	b.SetRadio(radio)
	go b.Serve(ctx, l)
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	got, _ := io.ReadAll(c)
	return got, b
}
