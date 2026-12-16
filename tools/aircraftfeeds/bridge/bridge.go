// SPDX-License-Identifier: AGPL-3.0-or-later

// Package bridge hands the feeders the aircraft Aircraft hears. It listens on a
// port of the connector's own (127.0.0.1:30005, where feeders look for dump1090's
// Beast output), and for each feeder that connects it streams one radio's Beast
// messages from Aircraft (GET api/beast). When Aircraft stops sending (restarted,
// radio taken away) the feeder's connection is closed and the feeder connects again.
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"diphy/internal/core/auth"
)

// Bridge serves Aircraft's Beast stream to local feeders.
type Bridge struct {
	Aircraft string       // Aircraft's base URL, ending in /
	Client   *http.Client // nil: no timeout (the stream is long)

	mu      sync.Mutex
	radio   string // the radio to forward ("": the first real one)
	st      Status
	cancels map[net.Conn]context.CancelFunc
}

// Status is how the bridge is doing.
type Status struct {
	Feeders  int       `json:"feeders"`         // connected now
	Radio    string    `json:"radio,omitempty"` // forwarded now
	Bytes    int64     `json:"bytes"`           // forwarded since start
	LastData time.Time `json:"last_data,omitzero"`
	Error    string    `json:"error,omitempty"` // why Aircraft is not sending
}

func (b *Bridge) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.st
}

// SetRadio chooses the radio to forward; the feeders connected now get it at once.
func (b *Bridge) SetRadio(radio string) {
	b.mu.Lock()
	changed := b.radio != radio
	b.radio = radio
	var cancels []context.CancelFunc
	if changed {
		for _, c := range b.cancels {
			cancels = append(cancels, c)
		}
	}
	b.mu.Unlock()
	for _, c := range cancels {
		c() // the feeder connects again, to the new radio
	}
}

// Serve accepts feeders on l until ctx ends.
func (b *Bridge) Serve(ctx context.Context, l net.Listener) error {
	go func() { <-ctx.Done(); l.Close() }()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go b.feed(ctx, c)
	}
}

func (b *Bridge) feed(ctx context.Context, c net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	b.mu.Lock()
	if b.cancels == nil {
		b.cancels = map[net.Conn]context.CancelFunc{}
	}
	b.cancels[c] = cancel
	b.st.Feeders++
	radio := b.radio
	b.mu.Unlock()
	defer func() {
		cancel()
		c.Close()
		b.mu.Lock()
		delete(b.cancels, c)
		if b.st.Feeders--; b.st.Feeders == 0 {
			b.st.Radio = ""
		}
		b.mu.Unlock()
	}()
	// A feeder that hangs up ends its stream; feeders send nothing that matters.
	go func() { _, _ = io.Copy(io.Discard, c); cancel() }()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	body, name, err := b.open(ctx, radio)
	if err != nil {
		if ctx.Err() == nil {
			b.fail(err)
			slog.Debug("no aircraft to forward", "err", err)
			// Hold the feeder a moment, so it does not ask again at once.
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
		}
		return
	}
	defer body.Close()
	b.mu.Lock()
	b.st.Radio, b.st.Error = name, ""
	b.mu.Unlock()
	buf := make([]byte, 32<<10)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := c.Write(buf[:n]); werr != nil {
				return
			}
			b.mu.Lock()
			b.st.Bytes += int64(n)
			b.st.LastData = time.Now()
			b.mu.Unlock()
		}
		if err != nil {
			if ctx.Err() == nil {
				b.fail(errors.New("Aircraft stopped sending (its radio restarted or was taken away)"))
			}
			return
		}
	}
}

func (b *Bridge) fail(err error) {
	b.mu.Lock()
	b.st.Error = err.Error()
	b.mu.Unlock()
}

// open asks Aircraft for a radio's Beast stream.
func (b *Bridge) open(ctx context.Context, radio string) (io.ReadCloser, string, error) {
	u := b.Aircraft + "api/beast"
	if radio != "" {
		u += "?radio=" + url.QueryEscape(radio)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	hc := b.Client
	if hc == nil {
		hc = http.DefaultClient
	}
	auth.Authorize(req)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("Aircraft is not reachable: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		var e struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return nil, "", errors.New("Aircraft: " + e.Error)
	}
	return resp.Body, resp.Header.Get("X-Radio"), nil
}
