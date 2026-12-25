// SPDX-License-Identifier: AGPL-3.0-or-later

// Package receiver is the Receiver tool: OpenWebRX+ as the receiver and decoder
// engine for the radios Labs assigns to it, with its own page in the Labs design.
package receiver

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"diphy/internal/core/broker"
	"diphy/internal/core/geo"
	"diphy/internal/core/sdr"
	"diphy/tools/receiver/owrx"
)

// Holder is the name the tool leases radios under (its Labs tool id).
const Holder = "receiver"

// Leaser is the part of the Labs broker the tool needs (labsclient.Client).
type Leaser interface {
	Acquire(device, holder, mode string) (broker.Lease, error)
	Release(device, holder string) error
}

// Manager keeps OpenWebRX+ configured with the radios Labs assigns.
type Manager struct {
	Leases     Leaser
	Proc       *owrx.Process
	DefaultLat *float64 // RECEIVER_LAT / RECEIVER_LON
	DefaultLon *float64
	// Busy says whether a booking has a radio (nil: there are none). It is not taken
	// for the pages until the booking has let go of it.
	Busy func(radio string) bool

	mu      sync.Mutex
	held    map[string]owrx.Radio // leased and configured
	leaving map[string]bool       // no longer configured, not yet released
	waiting map[string]string     // assigned but not usable: why
	sources map[string]bool       // radios OpenWebRX+ has working (polled)
	viewers map[string]*viewer    // sdr id -> pages on it
}

type viewer struct {
	count  int
	lo, hi float64 // band shown (from OpenWebRX+'s config messages)
}

func (m *Manager) init() {
	if m.held == nil {
		m.leaving = map[string]bool{}
		m.held, m.waiting, m.sources, m.viewers = map[string]owrx.Radio{}, map[string]string{}, map[string]bool{}, map[string]*viewer{}
	}
}

// Sync makes OpenWebRX+'s radios match the ones Labs assigns. A radio taken
// away is released only once OpenWebRX+ has restarted without it.
func (m *Manager) Sync(radios []owrx.Radio) {
	m.mu.Lock()
	m.init()
	want := map[string]bool{}
	next := map[string]owrx.Radio{}
	waiting := map[string]string{}
	for _, r := range radios {
		want[r.Name] = true
		if _, err := owrx.Settings([]owrx.Radio{r}, owrx.Global{}); err != nil {
			waiting[r.Name] = "settings: " + err.Error()
			continue
		}
		if _, ok := m.held[r.Name]; !ok {
			if m.leaving[r.Name] || m.Busy != nil && m.Busy(r.Name) {
				waiting[r.Name] = "a booking is ending on it"
				continue
			}
			if _, err := m.Leases.Acquire(r.Name, Holder, "receiver"); err != nil {
				waiting[r.Name] = err.Error()
				continue
			}
			slog.Info("radio added", "radio", r.Name, "kind", r.Kind)
		}
		next[r.Name] = r
	}
	var release []string
	for n := range m.held {
		if _, ok := next[n]; !ok {
			release = append(release, n)
			m.leaving[n] = true
		}
	}
	m.held, m.waiting = next, waiting
	settings := m.settingsLocked()
	m.mu.Unlock()

	done := m.Proc.Apply(settings)
	if len(release) > 0 {
		go func() {
			select {
			case <-done:
			case <-time.After(20 * time.Second):
			}
			for _, n := range release {
				if err := m.Leases.Release(n, Holder); err != nil {
					slog.Warn("release radio", "radio", n, "err", err)
				} else {
					slog.Info("radio handed back", "radio", n)
				}
				m.left(n)
			}
		}()
	}
}

func (m *Manager) settingsLocked() []byte {
	rs := make([]owrx.Radio, 0, len(m.held))
	for _, r := range m.held {
		rs = append(rs, r)
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
	g := owrx.Global{Lat: m.DefaultLat, Lon: m.DefaultLon}
	for _, r := range rs { // the first radio with a location places the receiver
		if la, lo, err := geo.ParseLocation(r.Setting("location")); err == nil && la != nil {
			g.Lat, g.Lon = la, lo
			break
		}
	}
	raw, err := owrx.Settings(rs, g)
	if err != nil { // checked per radio in Sync
		slog.Error("OpenWebRX+ settings", "err", err)
	}
	return raw
}

// Drop forgets a radio whose lease was lost (reassigned elsewhere).
func (m *Manager) Drop(name string) {
	m.mu.Lock()
	m.init()
	if _, ok := m.held[name]; !ok {
		m.mu.Unlock()
		return
	}
	delete(m.held, name)
	m.leaving[name] = true
	settings := m.settingsLocked()
	m.mu.Unlock()
	done := m.Proc.Apply(settings)
	go func() { // free it at once rather than when the lease expires
		select {
		case <-done:
		case <-time.After(20 * time.Second):
		}
		_ = m.Leases.Release(name, Holder)
		m.left(name)
		slog.Info("radio handed back", "radio", name)
	}()
}

func (m *Manager) left(name string) {
	m.mu.Lock()
	delete(m.leaving, name)
	m.mu.Unlock()
}

// Holding says whether the pages' engine still has a radio, or is letting go of it.
func (m *Manager) Holding(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, held := m.held[name]
	return held || m.leaving[name]
}

// ReleaseAll gives every radio back (shutdown, after OpenWebRX+ stopped).
func (m *Manager) ReleaseAll() {
	m.mu.Lock()
	names := make([]string, 0, len(m.held))
	for n := range m.held {
		names = append(names, n)
	}
	m.held = map[string]owrx.Radio{}
	m.mu.Unlock()
	for _, n := range names {
		_ = m.Leases.Release(n, Holder)
	}
}

// Watch polls which radios OpenWebRX+ has working, until ctx ends.
func (m *Manager) Watch(ctx context.Context) {
	tk := time.NewTicker(3 * time.Second)
	defer tk.Stop()
	for {
		src, err := m.Proc.Sources(ctx)
		m.mu.Lock()
		m.init()
		if err != nil {
			src = map[string]bool{}
		}
		m.sources = src
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// Viewer registers a page on a radio (sdr id) and the band it shows; done unregisters.
func (m *Manager) Viewer(sdrID string, lo, hi float64, delta int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	v := m.viewers[sdrID]
	if v == nil {
		v = &viewer{}
		m.viewers[sdrID] = v
	}
	v.count += delta
	if hi > lo {
		v.lo, v.hi = lo, hi
	}
}

// RadioInfo is a radio as the page lists it.
type RadioInfo struct {
	Name   string     `json:"name"`
	SdrID  string     `json:"sdr_id"`
	Kind   string     `json:"kind"`
	Label  string     `json:"label"`
	Status sdr.Status `json:"status"`
}

// Radios lists the assigned radios with their state.
func (m *Manager) Radios() []RadioInfo {
	up, lastErr := m.Proc.Up()
	m.mu.Lock()
	m.init()
	out := make([]RadioInfo, 0, len(m.held)+len(m.waiting))
	now := time.Now()
	for n, r := range m.held {
		id := owrx.SdrID(n)
		st := sdr.Status{Name: n, Driver: "openwebrx", Unit: "listeners"}
		switch {
		case !up && lastErr != "":
			st.State, st.Error = "backoff", lastErr
		case !up:
			st.State = "starting"
		case m.sources[n]:
			st.State, st.LastRow = "streaming", now
		default:
			st.State, st.Error = "backoff", "OpenWebRX+ could not open the radio (is the radio host reachable?)"
		}
		if v := m.viewers[id]; v != nil {
			st.Rows = int64(v.count)
			st.Lo, st.Hi = v.lo, v.hi
		}
		out = append(out, RadioInfo{Name: n, SdrID: id, Kind: r.Kind, Label: r.Label, Status: st})
	}
	for n, why := range m.waiting {
		out = append(out, RadioInfo{Name: n, SdrID: owrx.SdrID(n), Status: sdr.Status{Name: n, Driver: "openwebrx", State: "waiting", Error: why}})
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Has reports whether an sdr id is one of the radios in use.
func (m *Manager) Has(sdrID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for n := range m.held {
		if owrx.SdrID(n) == sdrID {
			return true
		}
	}
	return false
}

// RadioStatuses is what the tool reports to Labs with its heartbeat.
func (m *Manager) RadioStatuses() []sdr.Status {
	rs := m.Radios()
	out := make([]sdr.Status, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Status)
	}
	return out
}
