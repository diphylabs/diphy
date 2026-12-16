// SPDX-License-Identifier: AGPL-3.0-or-later

package relay

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var sentences = []string{
	"!AIVDM,1,1,,A,12vm8`h02lPF6ktMurilg3j`0000,0*4E",
	"!AIVDM,2,1,3,B,52vm8`P00000A0QW800h49>0EQ0hu8E80000001@AP`@@6Tj0LlSm51D,0*0F",
	"!AIVDM,2,2,3,B,Q0C@00000000000,2*46",
}

func TestSentence(t *testing.T) {
	for _, s := range sentences {
		if !Sentence(s) {
			t.Errorf("not taken: %s", s)
		}
	}
	for _, s := range []string{"", "{\"mmsi\":1}", "$GPGGA,123519,4807.038,N,01131.000,E,1,08,0.9,545.4,M,46.9,M,,*47", "!AIVDM,1,1,,A,12vm"} {
		if Sentence(s) {
			t.Errorf("taken: %q", s)
		}
	}
}

func TestDestNormalize(t *testing.T) {
	ok := Dest{Enabled: true, Host: " data.aishub.net ", Port: 2222}
	if err := ok.Normalize("AISHub"); err != nil || ok.Host != "data.aishub.net" {
		t.Errorf("%+v %v", ok, err)
	}
	for _, d := range []Dest{{Enabled: true, Host: "x"}, {Enabled: true, Port: 1}, {Host: "a:1", Port: 1}, {Host: "h", Port: 70000}} {
		if d.Normalize("X") == nil {
			t.Errorf("taken: %+v", d)
		}
	}
	off := Dest{}
	if off.Normalize("X") != nil {
		t.Error("an empty network that is off is fine")
	}
}

// The relay streams Vessels' sentences and sends each in its own datagram.
func TestForwards(t *testing.T) {
	asked := make(chan string, 8)
	ves := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.URL.RequestURI()
		w.Header().Set("X-Radio", "rtlsdr-1")
		w.Write([]byte("not a sentence\r\n" + strings.Join(sentences, "\r\n") + "\r\n"))
	}))
	defer ves.Close()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	port := pc.LocalAddr().(*net.UDPAddr).Port

	r := &Relay{Vessels: ves.URL + "/"}
	r.Apply("rtlsdr-1", map[string]Dest{
		"aishub":       {Enabled: true, Host: "127.0.0.1", Port: port},
		"vesselfinder": {Host: "127.0.0.1", Port: port}, // off
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)

	buf := make([]byte, 512)
	for i, want := range sentences {
		pc.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, _, err := pc.ReadFrom(buf)
		if err != nil {
			t.Fatalf("datagram %d: %v", i, err)
		}
		if got := string(buf[:n]); got != want+"\r\n" {
			t.Errorf("datagram %d: %q", i, got)
		}
	}
	if a := <-asked; a != "/api/nmea?radio=rtlsdr-1" {
		t.Errorf("asked %s", a)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, dests := r.Status()
		if strings.Contains(st.Error, "stopped sending") {
			if st.Sentences != 3 || dests["aishub"].Sent != 3 || len(dests) != 1 {
				t.Errorf("status %+v %+v", st, dests)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stream end not seen: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestVesselsRefuses(t *testing.T) {
	ves := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error":"radio sim-a is a simulated radio"}`))
	}))
	defer ves.Close()
	r := &Relay{Vessels: ves.URL + "/"}
	err := r.stream(context.Background(), "sim-a")
	if err == nil || err.Error() != "Vessels: radio sim-a is a simulated radio" {
		t.Errorf("err %v", err)
	}
}

// Nothing is streamed while every network is off.
func TestIdleWhenOff(t *testing.T) {
	var hits atomic.Int32
	ves := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer ves.Close()
	r := &Relay{Vessels: ves.URL + "/"}
	r.Apply("", map[string]Dest{"marinetraffic": {Host: "127.0.0.1", Port: 9}})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r.Run(ctx)
	if n := hits.Load(); n != 0 {
		t.Errorf("Vessels asked %d times", n)
	}
}
