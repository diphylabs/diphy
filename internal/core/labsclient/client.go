// SPDX-License-Identifier: AGPL-3.0-or-later

// Package labsclient is how a tool running as its own service talks to Diphy
// Labs: it checks in (and learns which radios are assigned to it), registers the
// devices it attaches itself, takes and renews radio leases, and sends events.
package labsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"diphy/internal/core/auth"
	"diphy/internal/core/booking"
	"diphy/internal/core/broker"
	"diphy/internal/core/events"
	"diphy/internal/core/labs"
	"diphy/internal/core/models"
)

// Client talks to Labs on behalf of one tool. It satisfies the device broker
// interface tools use (Register, Acquire, Release, DeviceID, ...), caching ids.
type Client struct {
	Base string // Labs URL, e.g. http://labs:8080
	Tool string // tool id, the lease holder

	http *http.Client

	mu    sync.Mutex
	ids   map[string]uint
	names map[uint]string
	held  map[string]string // device -> mode, renewed in the background

	evMu    sync.Mutex
	pending []events.Event
}

func New(base, tool string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Tool: tool, http: &http.Client{Timeout: 10 * time.Second},
		ids: map[string]uint{}, names: map[uint]string{}, held: map[string]string{}}
}

// APIError is an error answer from Labs.
type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string { return e.Msg }

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	auth.Authorize(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		_ = json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return &APIError{resp.StatusCode, e.Error}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *Client) remember(name string, id uint) {
	if id == 0 {
		return
	}
	c.mu.Lock()
	c.ids[name], c.names[id] = id, name
	c.mu.Unlock()
}

// Heartbeat checks in and returns the radios assigned to the tool.
func (c *Client) Heartbeat(ctx context.Context, hb labs.Heartbeat) ([]labs.AssignedRadio, error) {
	var out struct {
		Radios []labs.AssignedRadio `json:"radios"`
	}
	if err := c.do(ctx, "POST", "/api/labs/tools/"+url.PathEscape(c.Tool)+"/heartbeat", hb, &out); err != nil {
		return nil, err
	}
	for _, r := range out.Radios {
		c.remember(r.Name, r.ID)
	}
	return out.Radios, nil
}

// ---------------------------------------------------------------- device broker interface

// Register adds a device the tool attaches itself (simulator, agent scanners).
func (c *Client) Register(s broker.Spec) (models.Device, error) {
	s.Owner = c.Tool
	var d models.Device
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.do(ctx, "POST", "/api/labs/devices/register", s, &d); err != nil {
		return d, fmt.Errorf("register %s with Labs: %w", s.Name, err)
	}
	c.remember(d.Name, d.ID)
	return d, nil
}

// Acquire takes (or renews) a lease; it is then renewed in the background until released.
func (c *Client) Acquire(device, holder, mode string) (broker.Lease, error) {
	var l broker.Lease
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.do(ctx, "POST", "/api/labs/leases", map[string]string{"device": device, "holder": holder, "mode": mode}, &l)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Code == http.StatusConflict {
			return l, fmt.Errorf("%w: %s", broker.ErrBusy, strings.TrimPrefix(ae.Msg, broker.ErrBusy.Error()+": ")) // Labs' message already says it
		}
		return l, err
	}
	c.mu.Lock()
	c.held[device] = mode
	c.mu.Unlock()
	return l, nil
}

// Release gives a lease back.
func (c *Client) Release(device, holder string) error {
	c.mu.Lock()
	delete(c.held, device)
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return c.do(ctx, "DELETE", "/api/labs/leases/"+url.PathEscape(device)+"?holder="+url.QueryEscape(holder), nil, nil)
}

// SetOnline reports an attached device going away (or back): offline ends its lease.
func (c *Client) SetOnline(name string, on bool) {
	if on {
		return
	}
	c.mu.Lock()
	delete(c.held, name)
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = c.do(ctx, "POST", "/api/labs/devices/register", broker.Spec{Name: name, Owner: c.Tool, Offline: true}, nil)
}

func (c *Client) DeviceID(name string) uint {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ids[name]
}

func (c *Client) NameOf(id uint) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.names[id]
	return n, ok
}

// Touch is done by Labs from the tool's radio reports.
func (c *Client) Touch(string, time.Time) {}

// RenewLeases keeps held leases alive until ctx is done. A renewal Labs refuses
// (the radio was reassigned, or the lease lapsed and someone else took it) drops
// the lease; the tool's next sync stops using that radio.
func (c *Client) RenewLeases(ctx context.Context, every time.Duration, lost func(device string, err error)) {
	tk := time.NewTicker(every)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
		c.mu.Lock()
		held := make(map[string]string, len(c.held))
		for d, m := range c.held {
			held[d] = m
		}
		c.mu.Unlock()
		for d, mode := range held {
			if _, err := c.Acquire(d, c.Tool, mode); err != nil {
				var ae *APIError
				if errors.Is(err, broker.ErrBusy) || (errors.As(err, &ae) && ae.Code < 500) {
					c.mu.Lock()
					delete(c.held, d)
					c.mu.Unlock()
					if lost != nil {
						lost(d, err)
					}
				} else {
					slog.Warn("lease renewal failed", "device", d, "err", err)
				}
			}
		}
	}
}

// ReportRun tells Labs how a booking's run is going. A booking deleted meanwhile
// needs no report, so that is not an error.
func (c *Client) ReportRun(ctx context.Context, run uint, r booking.Report) error {
	err := c.do(ctx, "POST", fmt.Sprintf("/api/labs/runs/%d", run), r, nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Code == http.StatusNotFound {
		return nil
	}
	return err
}

// ---------------------------------------------------------------- events

// Emit queues an event for Labs; it never blocks.
func (c *Client) Emit(ev events.Event) {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	c.evMu.Lock()
	if len(c.pending) < 20000 {
		c.pending = append(c.pending, ev)
	}
	c.evMu.Unlock()
}

// RunEvents sends queued events every couple of seconds until ctx is done.
func (c *Client) RunEvents(ctx context.Context) {
	tk := time.NewTicker(2 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			c.flushEvents(sctx)
			cancel()
			return
		case <-tk.C:
			c.flushEvents(ctx)
		}
	}
}

func (c *Client) flushEvents(ctx context.Context) {
	c.evMu.Lock()
	batch := c.pending
	c.pending = nil
	c.evMu.Unlock()
	for len(batch) > 0 {
		n := min(len(batch), 500)
		if err := c.do(ctx, "POST", "/api/labs/events", batch[:n], nil); err != nil {
			slog.Warn("send events to Labs", "err", err, "kept", len(batch))
			c.evMu.Lock()
			if len(c.pending)+len(batch) <= 20000 {
				c.pending = append(batch, c.pending...)
			}
			c.evMu.Unlock()
			return
		}
		batch = batch[n:]
	}
}

// Entities lists entities of the Labs record matching a Logbook query
// (kind=channel&source=receiver ...), newest first.
func (c *Client) Entities(ctx context.Context, q url.Values) ([]events.Entity, error) {
	var out struct {
		Entities []events.Entity `json:"entities"`
	}
	err := c.do(ctx, "GET", "/api/labs/entities?"+q.Encode(), nil, &out)
	return out.Entities, err
}

// RecordRules lists the watches that record IQ, with the Observatory signals and
// band ranges each one covers.
func (c *Client) RecordRules(ctx context.Context) ([]labs.RecordRule, error) {
	var out struct {
		Rules []labs.RecordRule `json:"rules"`
	}
	err := c.do(ctx, "GET", "/api/labs/recording-rules", nil, &out)
	return out.Rules, err
}
