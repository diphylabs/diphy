// SPDX-License-Identifier: AGPL-3.0-or-later

// Package relay sends the vessels Vessels hears to vessel tracking networks. While a
// network is on it streams one radio's AIS sentences from Vessels (GET api/nmea)
// and sends each one, as received, in a UDP datagram to the host and port that
// network gave the station. MarineTraffic, VesselFinder and AISHub all take AIS
// this way. When Vessels stops sending (its radio restarted or was taken away)
// the stream is opened again.
package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"diphy/internal/core/auth"
)

// Network is a vessel tracker the connector can feed.
type Network struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Networks are the trackers, most used first.
var Networks = []Network{
	{ID: "marinetraffic", Name: "MarineTraffic"},
	{ID: "vesselfinder", Name: "VesselFinder"},
	{ID: "aishub", Name: "AISHub"},
}

// NameOf is a network's name ("" for none).
func NameOf(id string) string {
	for _, n := range Networks {
		if n.ID == id {
			return n.Name
		}
	}
	return ""
}

// Dest is where one network takes the station's sentences.
type Dest struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"` // the address the network gave the station
	Port    int    `json:"port"`
}

// Addr is host:port.
func (d Dest) Addr() string { return net.JoinHostPort(d.Host, strconv.Itoa(d.Port)) }

// Normalize checks a destination: on needs a host and a port.
func (d *Dest) Normalize(name string) error {
	d.Host = strings.TrimSpace(d.Host)
	if strings.ContainsAny(d.Host, " /:@") && net.ParseIP(d.Host) == nil {
		return fmt.Errorf("%s: give the host alone, like 5.9.207.224 or data.aishub.net", name)
	}
	if d.Port < 0 || d.Port > 65535 {
		return fmt.Errorf("%s: the port is a number up to 65535", name)
	}
	if d.Enabled && (d.Host == "" || d.Port == 0) {
		return fmt.Errorf("%s needs the host and port it gave the station", name)
	}
	return nil
}

// Status is how the stream from Vessels is doing.
type Status struct {
	Radio     string    `json:"radio,omitempty"` // streamed now
	Sentences int64     `json:"sentences"`       // read since start
	LastData  time.Time `json:"last_data,omitzero"`
	Error     string    `json:"error,omitempty"` // why Vessels is not sending
}

// DestStatus is how sending to one network is doing.
type DestStatus struct {
	Enabled  bool      `json:"enabled"`
	Addr     string    `json:"addr,omitempty"` // host:port as resolved
	Sent     int64     `json:"sent"`           // sentences since start
	LastSent time.Time `json:"last_sent,omitzero"`
	Error    string    `json:"error,omitempty"`
}

const (
	retryDial = 30 * time.Second // after a failed lookup or send
	redial    = 10 * time.Minute // look the host up again now and then: networks move servers
	retryFeed = 5 * time.Second  // after Vessels did not send
)

// sender sends to one network.
type sender struct {
	dest    Dest
	conn    net.Conn
	dialed  time.Time
	retryAt time.Time
	st      DestStatus
}

func (s *sender) close() {
	if s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}
}

// send writes one sentence, dialing first when needed. A failure is kept in the
// status and tried again after retryDial; nothing is queued meanwhile.
func (s *sender) send(line []byte, now time.Time) {
	if s.conn != nil && now.Sub(s.dialed) > redial {
		s.close()
	}
	if s.conn == nil {
		if now.Before(s.retryAt) {
			return
		}
		c, err := net.DialTimeout("udp", s.dest.Addr(), 5*time.Second)
		if err != nil {
			s.st.Error, s.retryAt = "cannot reach "+s.dest.Host+": "+cause(err), now.Add(retryDial)
			return
		}
		s.conn, s.dialed, s.st.Addr = c, now, c.RemoteAddr().String()
	}
	if _, err := s.conn.Write(line); err != nil {
		s.st.Error, s.retryAt = "sending failed: "+cause(err), now.Add(retryDial)
		s.close()
		return
	}
	s.st.Sent++
	s.st.LastSent, s.st.Error = now, ""
}

// cause is the end of a network error, without the addresses Go puts before it.
func cause(err error) string {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		if dns.IsNotFound {
			return "no such host"
		}
		return "the name lookup failed (no internet?)"
	}
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	return msg
}

// Relay streams from Vessels to the networks that are on.
type Relay struct {
	Vessels string       // Vessels' base URL, ending in /
	Client  *http.Client // nil: no timeout (the stream is long)

	mu      sync.Mutex
	radio   string // the radio to stream ("": the first real one)
	senders map[string]*sender
	st      Status
	cancel  context.CancelFunc // ends the stream open now
	wake    chan struct{}
}

func (r *Relay) init() {
	if r.senders == nil {
		r.senders = map[string]*sender{}
		r.wake = make(chan struct{}, 1)
	}
}

// Apply puts the operator's choices to work: the radio, and each network.
func (r *Relay) Apply(radio string, dests map[string]Dest) {
	r.mu.Lock()
	r.init()
	restart := r.radio != radio
	r.radio = radio
	for id, s := range r.senders {
		if d, ok := dests[id]; !ok || !d.Enabled || d != s.dest {
			s.close()
			delete(r.senders, id)
		}
	}
	for id, d := range dests {
		if d.Enabled && r.senders[id] == nil {
			r.senders[id] = &sender{dest: d, st: DestStatus{Enabled: true}}
		}
	}
	if len(r.senders) == 0 {
		restart = true // nothing wants the sentences: close the stream
	}
	cancel := r.cancel
	r.mu.Unlock()
	if restart && cancel != nil {
		cancel()
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Status is the stream's, and each network's by id.
func (r *Relay) Status() (Status, map[string]DestStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]DestStatus{}
	for id, s := range r.senders {
		out[id] = s.st
	}
	return r.st, out
}

// Run streams while a network is on, until ctx ends.
func (r *Relay) Run(ctx context.Context) {
	r.mu.Lock()
	r.init()
	r.mu.Unlock()
	for ctx.Err() == nil {
		r.mu.Lock()
		select { // the settings read now include any change that woke us
		case <-r.wake:
		default:
		}
		on, radio := len(r.senders) > 0, r.radio
		var sctx context.Context
		if on {
			sctx, r.cancel = context.WithCancel(ctx)
		} else {
			r.st.Radio, r.st.Error = "", ""
		}
		r.mu.Unlock()
		if !on {
			select {
			case <-ctx.Done():
			case <-r.wake:
			}
			continue
		}
		err := r.stream(sctx, radio)
		changed := sctx.Err() != nil // the settings changed, or shutdown
		r.mu.Lock()
		r.cancel()
		r.cancel = nil
		r.st.Radio = ""
		if err != nil && !changed {
			r.st.Error = err.Error()
			slog.Debug("no vessels to forward", "err", err)
		}
		r.mu.Unlock()
		if !changed { // Vessels stopped: wait a moment before asking again, or for new settings
			select {
			case <-ctx.Done():
			case <-r.wake:
			case <-time.After(retryFeed):
			}
		}
	}
	r.mu.Lock()
	for _, s := range r.senders {
		s.close()
	}
	r.mu.Unlock()
}

// stream reads one radio's sentences from Vessels and sends them on until the stream ends.
func (r *Relay) stream(ctx context.Context, radio string) error {
	body, name, err := r.open(ctx, radio)
	if err != nil {
		return err
	}
	defer body.Close()
	r.mu.Lock()
	r.st.Radio, r.st.Error = name, ""
	r.mu.Unlock()
	sc := bufio.NewScanner(body)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !Sentence(line) {
			continue
		}
		pkt := []byte(line + "\r\n")
		now := time.Now()
		r.mu.Lock()
		r.st.Sentences++
		r.st.LastData = now
		for _, s := range r.senders {
			s.send(pkt, now)
		}
		r.mu.Unlock()
	}
	if ctx.Err() != nil {
		return nil
	}
	return errors.New("Vessels stopped sending (its radio restarted or was taken away)")
}

// Sentence says a line is an AIS sentence as a radio receives it.
func Sentence(line string) bool {
	return len(line) > 14 && len(line) <= 100 && (strings.HasPrefix(line, "!AIVDM,") || strings.HasPrefix(line, "!AIVDO,")) &&
		line[len(line)-3] == '*'
}

// open asks Vessels for a radio's sentences.
func (r *Relay) open(ctx context.Context, radio string) (io.ReadCloser, string, error) {
	u := r.Vessels + "api/nmea"
	if radio != "" {
		u += "?radio=" + url.QueryEscape(radio)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	hc := r.Client
	if hc == nil {
		hc = http.DefaultClient
	}
	auth.Authorize(req)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("Vessels is not reachable: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		var e struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return nil, "", errors.New("Vessels: " + e.Error)
	}
	return resp.Body, resp.Header.Get("X-Radio"), nil
}
