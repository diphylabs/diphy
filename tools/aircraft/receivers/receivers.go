// SPDX-License-Identifier: AGPL-3.0-or-later

// Package receivers keeps one decoder running per radio Labs assigns to the
// Aircraft tool: a new radio is leased and its decoder started, changed
// settings restart it, and a radio taken away is stopped and its lease
// released, which is what lets another tool take it over.
package receivers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"sync"

	"diphy/internal/core/broker"
	"diphy/internal/core/geo"
	"diphy/internal/core/labs"
	"diphy/internal/core/sdr"
	"diphy/tools/aircraft/decoder"
)

// Holder is the name the Aircraft tool leases radios under (its Labs tool id).
const Holder = "aircraft"

// Leaser is the part of the Labs broker the tool needs (labsclient.Client).
type Leaser interface {
	Acquire(device, holder, mode string) (broker.Lease, error)
	Release(device, holder string) error
}

// Radio is a radio Labs assigned to the tool, with its settings there.
type Radio struct {
	ID       uint
	Name     string
	Kind     string
	Args     string
	Settings map[string]string
}

// Manager runs the decoders.
type Manager struct {
	ctx    context.Context
	leases Leaser
	bin    string
	onSnap func(decoder.Config, decoder.Snapshot)
	onDrop func(name string)
	// Default receiver location (RECEIVER_LAT/RECEIVER_LON) for radios without one.
	DefaultLat, DefaultLon *float64

	mu       sync.Mutex
	decoders map[string]*decoder.Decoder
	waiting  map[string]sdr.Status // assigned but not decoding: why (lease busy, bad settings)
}

func New(ctx context.Context, leases Leaser, bin string, onSnap func(decoder.Config, decoder.Snapshot), onDrop func(string)) *Manager {
	return &Manager{ctx: ctx, leases: leases, bin: bin, onSnap: onSnap, onDrop: onDrop,
		decoders: map[string]*decoder.Decoder{}, waiting: map[string]sdr.Status{}}
}

// ConfigFor turns an assigned radio and its settings into a decoder config.
func (m *Manager) ConfigFor(r Radio) (decoder.Config, error) {
	get := func(k string) string {
		if v, ok := r.Settings[k]; ok && v != "" {
			return v
		}
		return Default(k, r.Kind)
	}
	c := decoder.Config{Name: r.Name, Kind: r.Kind, Args: r.Args, Gain: get("gain"),
		Adaptive: get("adaptive_gain") == "true", DeviceSettings: get("device_settings")}
	lat, lon, err := geo.ParseLocation(get("location"))
	if err != nil {
		return c, err
	}
	if lat == nil {
		lat, lon = m.DefaultLat, m.DefaultLon
	}
	c.Lat, c.Lon = lat, lon
	_, err = c.Command("") // validates gain and device settings
	return c, err
}

// Sync makes the running decoders match the radios Labs assigns.
func (m *Manager) Sync(radios []Radio) {
	want := map[string]bool{}
	for _, r := range radios {
		want[r.Name] = true
		cfg, err := m.ConfigFor(r)
		m.mu.Lock()
		d := m.decoders[r.Name]
		m.mu.Unlock()
		if err != nil {
			if d != nil {
				m.stop(r.Name, d)
			}
			m.wait(r.Name, "settings: "+err.Error())
			continue
		}
		if d != nil && d.Config().Key() != cfg.Key() { // settings changed: restart with the new ones
			slog.Info("radio settings changed, restarting", "radio", r.Name)
			m.stop(r.Name, d)
			d = nil
		}
		if d != nil {
			continue
		}
		if _, err := m.leases.Acquire(r.Name, Holder, "decode"); err != nil {
			m.wait(r.Name, err.Error())
			continue
		}
		if !decoder.Simulated(cfg.Kind) {
			if cfg.BeastPort, err = freePort(); err != nil {
				slog.Warn("no port for the Beast output, starting without it", "radio", r.Name, "err", err)
			}
		}
		d = decoder.New(cfg, m.bin, m.onSnap)
		m.mu.Lock()
		m.decoders[r.Name] = d
		delete(m.waiting, r.Name)
		m.mu.Unlock()
		d.Start(m.ctx)
		slog.Info("radio started", "radio", r.Name, "kind", r.Kind, "location", cfg.Location())
	}
	m.mu.Lock()
	var gone []string
	for n := range m.decoders {
		if !want[n] {
			gone = append(gone, n)
		}
	}
	for n := range m.waiting {
		if !want[n] {
			delete(m.waiting, n)
		}
	}
	m.mu.Unlock()
	for _, n := range gone {
		m.Drop(n)
	}
}

func (m *Manager) wait(name, why string) {
	m.mu.Lock()
	m.waiting[name] = sdr.Status{Name: name, Driver: "dump1090", State: "waiting", Error: why, Unit: "messages"}
	m.mu.Unlock()
}

// stop ends a decoder and releases its radio.
func (m *Manager) stop(name string, d *decoder.Decoder) {
	m.mu.Lock()
	if m.decoders[name] == d {
		delete(m.decoders, name)
	}
	m.mu.Unlock()
	d.Stop()
	if err := m.leases.Release(name, Holder); err != nil {
		slog.Warn("release radio", "radio", name, "err", err)
	}
	if m.onDrop != nil {
		m.onDrop(name)
	}
}

// Drop stops a radio Labs no longer assigns (or whose lease was lost).
func (m *Manager) Drop(name string) {
	m.mu.Lock()
	d := m.decoders[name]
	delete(m.waiting, name)
	m.mu.Unlock()
	if d != nil {
		m.stop(name, d)
		slog.Info("radio handed back", "radio", name)
	}
}

// StopAll stops every decoder and releases the radios (shutdown).
func (m *Manager) StopAll() {
	m.mu.Lock()
	names := make([]string, 0, len(m.decoders))
	for n := range m.decoders {
		names = append(names, n)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Add(1)
		go func() { defer wg.Done(); m.Drop(n) }()
	}
	wg.Wait()
}

// freePort finds a port on 127.0.0.1 that nothing listens on, for dump1090's Beast output.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

var (
	ErrNoFeed    = errors.New("no real radio is decoding")
	ErrSimulated = errors.New("a simulated radio: its aircraft are made up and never leave the station")
)

// Beast returns where a radio's dump1090 sends its messages in the Beast format, and
// the radio's name: the named radio, or the first real one decoding when name is empty.
func (m *Manager) Beast(name string) (port int, radio string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != "" {
		d := m.decoders[name]
		switch {
		case d == nil:
			return 0, "", fmt.Errorf("radio %s is not decoding for Aircraft", name)
		case decoder.Simulated(d.Config().Kind):
			return 0, "", fmt.Errorf("radio %s is %w", name, ErrSimulated)
		case d.Config().BeastPort == 0:
			return 0, "", fmt.Errorf("radio %s has no Beast output", name)
		}
		return d.Config().BeastPort, name, nil
	}
	names := make([]string, 0, len(m.decoders))
	for n, d := range m.decoders {
		if d.Config().BeastPort > 0 {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return 0, "", ErrNoFeed
	}
	sort.Strings(names)
	return m.decoders[names[0]].Config().BeastPort, names[0], nil
}

// Status is a radio as the tool runs it.
type Status struct {
	sdr.Status
	Kind      string `json:"kind"`
	Location  string `json:"location,omitempty"`
	Simulated bool   `json:"simulated,omitempty"` // its aircraft are made up: never sent to aircraft trackers
}

// Statuses reports every assigned radio, by name.
func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	out := make([]Status, 0, len(m.decoders)+len(m.waiting))
	for _, d := range m.decoders {
		c := d.Config()
		out = append(out, Status{Status: d.Status(), Kind: c.Kind, Location: c.Location(), Simulated: decoder.Simulated(c.Kind)})
	}
	for _, st := range m.waiting {
		out = append(out, Status{Status: st})
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// RadioStatuses is what the tool reports to Labs with its heartbeat.
func (m *Manager) RadioStatuses() []sdr.Status {
	sts := m.Statuses()
	out := make([]sdr.Status, 0, len(sts))
	for _, s := range sts {
		out = append(out, s.Status)
	}
	return out
}

// Settings are what the tool asks for on each radio assigned to it; Labs shows
// them as a form on the radio.
var Settings = []labs.Field{
	{Key: "location", Label: "Antenna location", Type: "text",
		Help: "latitude,longitude in degrees, e.g. 52.31,4.77: for ranges, the map and faster positions (empty: RECEIVER_LAT/RECEIVER_LON)"},
	{Key: "gain", Label: "Gain", Type: "text", Help: "max, auto (AGC), a value in dB, or per stage: LNA=40,VGA=30,AMP=0",
		Defaults: map[string]string{"hackrf": "LNA=40,VGA=30,AMP=0", "*": "max"}},
	{Key: "adaptive_gain", Label: "Adaptive gain", Type: "bool",
		Help:     "dump1090 lowers the gain when strong nearby aircraft overload the radio",
		Defaults: map[string]string{"rtlsdr": "true"}},
	{Key: "device_settings", Label: "Driver settings", Type: "text",
		Help: "key=value pairs for the radio's SoapySDR driver, e.g. biastee=true to power an LNA on an RTL-SDR"},
}

// Default returns a setting's default for a kind of radio.
func Default(key, kind string) string {
	for _, f := range Settings {
		if f.Key == key {
			if v, ok := f.Defaults[kind]; ok {
				return v
			}
			return f.Defaults["*"]
		}
	}
	return ""
}
