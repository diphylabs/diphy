// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/sdr"
)

func TestStartStopWaits(t *testing.T) {
	var finished atomic.Bool
	stop := Start(func(ctx context.Context) {
		<-ctx.Done()
		time.Sleep(10 * time.Millisecond) // saving what it keeps in memory
		finished.Store(true)
	})
	stop()
	if !finished.Load() {
		t.Fatal("stop returned before the work finished")
	}
	stop() // a second stop does nothing
}

func TestEveryRunsAtOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	Every(ctx, time.Hour, func() { calls++; cancel() })
	if calls != 1 {
		t.Fatalf("got %d calls, want 1", calls)
	}
}

func TestReceiverLocation(t *testing.T) {
	t.Setenv("RECEIVER_LAT", "")
	t.Setenv("RECEIVER_LON", "")
	if lat, lon, err := ReceiverLocation(); lat != nil || lon != nil || err != nil {
		t.Fatalf("unset: got %v %v %v", lat, lon, err)
	}
	t.Setenv("RECEIVER_LAT", "52.31")
	t.Setenv("RECEIVER_LON", "4.77")
	if lat, lon, err := ReceiverLocation(); err != nil || *lat != 52.31 || *lon != 4.77 {
		t.Fatalf("set: got %v %v %v", lat, lon, err)
	}
	t.Setenv("RECEIVER_LON", "")
	if _, _, err := ReceiverLocation(); err == nil {
		t.Fatal("latitude without longitude accepted")
	}
}

func TestCheckIn(t *testing.T) {
	var mu sync.Mutex
	var beats []labs.Heartbeat
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/labs/tools/aircraft/heartbeat" {
			http.NotFound(w, r)
			return
		}
		var hb labs.Heartbeat
		_ = json.NewDecoder(r.Body).Decode(&hb)
		mu.Lock()
		beats = append(beats, hb)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"radios": []labs.AssignedRadio{{ID: 7, Name: "rtl0", Kind: "rtlsdr"}}})
	}))
	defer fake.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	assigned := make(chan []labs.AssignedRadio, 10)
	first := 0
	c := CheckIn{
		Labs:         labsclient.New(fake.URL, "aircraft"),
		Tool:         labs.Tool{ID: "aircraft", Name: "Aircraft"},
		URL:          "http://aircraft:8080",
		Radios:       func() []sdr.Status { return []sdr.Status{{Name: "rtl0", State: "decoding"}} },
		Assigned:     func(rs []labs.AssignedRadio) { assigned <- rs },
		FirstCheckIn: func() { first++ },
	}
	go c.Run(ctx)

	select {
	case rs := <-assigned:
		if len(rs) != 1 || rs[0].Name != "rtl0" {
			t.Fatalf("assigned %+v", rs)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no check-in")
	}
	cancel()
	mu.Lock()
	defer mu.Unlock()
	if beats[0].URL != "http://aircraft:8080" || beats[0].Tool.ID != "aircraft" || len(beats[0].Radios) != 1 {
		t.Fatalf("heartbeat %+v", beats[0])
	}
	if first != 1 {
		t.Fatalf("first check-in called %d times", first)
	}
}

func TestServeStopsWithContext(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, addr, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("ok"))
		}), time.Second)
	}()
	var resp *http.Response
	for range 50 {
		if resp, err = http.Get("http://" + addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("clean stop returned %v", err)
	}
}

func TestServeReportsListenError(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close() // the port is taken
	if err := Serve(context.Background(), l.Addr().String(), http.NotFoundHandler(), time.Second); err == nil {
		t.Fatal("no error for a port in use")
	}
}
