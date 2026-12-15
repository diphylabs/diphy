// SPDX-License-Identifier: AGPL-3.0-or-later

// Package receivers keeps one rtl_433 running per radio Labs assigns to the
// Sensors tool: a new radio is leased and its decoder started, changed settings
// restart it, and a radio taken away is stopped and its lease released, which is
// what lets another tool take it over.
package receivers

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"

	"diphy/internal/core/broker"
	"diphy/internal/core/labs"
	"diphy/internal/core/sdr"
	"diphy/tools/sensors/decoder"
)

// Holder is the name the Sensors tool leases radios under (its Labs tool id).
const Holder = "sensors"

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
	onRd   func(decoder.Config, decoder.Reading)
	onDrop func(name string)

	mu       sync.Mutex
	decoders map[string]*decoder.Decoder
	waiting  map[string]sdr.Status // assigned but not decoding: why (lease busy, bad settings)
}

func New(ctx context.Context, leases Leaser, bin string, onRd func(decoder.Config, decoder.Reading), onDrop func(string)) *Manager {
	return &Manager{ctx: ctx, leases: leases, bin: bin, onRd: onRd, onDrop: onDrop,
		decoders: map[string]*decoder.Decoder{}, waiting: map[string]sdr.Status{}}
}

// ConfigFor turns an assigned radio and its settings into a decoder config.
func ConfigFor(r Radio) (decoder.Config, error) {
	get := func(k string) string {
		if v, ok := r.Settings[k]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return Default(k, r.Kind)
	}
	c := decoder.Config{Name: r.Name, Kind: r.Kind, Args: r.Args, Gain: get("gain"), DeviceSettings: get("device_settings")}
	var err error
	if c.Freqs, err = decoder.ParseFreqs(get("frequencies")); err != nil {
		return c, err
	}
	rate, err := decoder.ParseHz(get("sample_rate"))
	if err != nil {
		return c, fmt.Errorf("sample rate %q: want e.g. 250k, 1024k or 2M", get("sample_rate"))
	}
	c.SampleRate = int(rate)
	if c.Hop, err = strconv.Atoi(get("hop")); err != nil {
		return c, fmt.Errorf("hop interval %q: want seconds, e.g. 600", get("hop"))
	}
	if p := get("ppm"); p != "" {
		if c.PPM, err = strconv.Atoi(p); err != nil || c.PPM < -150 || c.PPM > 150 {
			return c, fmt.Errorf("frequency correction %q: want whole ppm between -150 and 150", p)
		}
	}
	_, err = c.Command() // validates the rate, gain, hop and device settings
	return c, err
}

// Sync makes the running decoders match the radios Labs assigns.
func (m *Manager) Sync(radios []Radio) {
	want := map[string]bool{}
	for _, r := range radios {
		want[r.Name] = true
		cfg, err := ConfigFor(r)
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
		d = decoder.New(cfg, m.bin, m.onRd)
		m.mu.Lock()
		m.decoders[r.Name] = d
		delete(m.waiting, r.Name)
		m.mu.Unlock()
		d.Start(m.ctx)
		slog.Info("radio started", "radio", r.Name, "kind", r.Kind, "freqs", decoder.FormatFreqs(cfg.Freqs))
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
	m.waiting[name] = sdr.Status{Name: name, Driver: "rtl_433", State: "waiting", Error: why, Unit: "messages"}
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

// Status is a radio as the tool runs it.
type Status struct {
	sdr.Status
	Kind        string `json:"kind"`
	Frequencies string `json:"frequencies,omitempty"` // 433.92M,868.3M
	Hop         int    `json:"hop,omitempty"`         // seconds per frequency when hopping
	SampleRate  int    `json:"sample_rate,omitempty"`
}

// Statuses reports every assigned radio, by name.
func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	out := make([]Status, 0, len(m.decoders)+len(m.waiting))
	for _, d := range m.decoders {
		c := d.Config()
		st := Status{Status: d.Status(), Kind: c.Kind, Frequencies: decoder.FormatFreqs(c.Freqs), SampleRate: c.SampleRate}
		if len(c.Freqs) > 1 {
			st.Hop = c.Hop
		}
		out = append(out, st)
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

// Decoding lists the radios decoding now.
func (m *Manager) Decoding() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.decoders))
	for n, d := range m.decoders {
		if d.Status().State == "decoding" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Settings are what the tool asks for on each radio assigned to it; Labs shows
// them as a form on the radio. rtl_433 reaches the radio through SoapySDR, so
// any radio with a SoapySDR module works; the defaults differ by kind because
// rtl_433's decoders like 250k–1M samples per second, and a HackRF takes 2M or more.
var Settings = []labs.Field{
	{Key: "frequencies", Label: "Frequencies", Type: "text",
		Help:     "where to listen, e.g. 433.92M; several (433.92M,868.3M) take turns, see Hop interval. Europe 433.92M and 868.3M, Americas 315M, 345M and 915M",
		Defaults: map[string]string{"*": "433.92M"}},
	{Key: "hop", Label: "Hop interval", Type: "number", Help: "seconds on each frequency when there are several (empty: 600)",
		Defaults: map[string]string{"*": "600"}},
	{Key: "sample_rate", Label: "Sample rate", Type: "text",
		Help:     "250k (default on an RTL-SDR), 1024k for 868 and 915 MHz devices, 2M on a HackRF (its lowest)",
		Defaults: map[string]string{"rtlsdr": "250k", "hackrf": "2M", "diphysim": "250k", "*": "1024k"}},
	{Key: "gain", Label: "Gain", Type: "text", Help: "auto (AGC), a value in dB, or per stage: LNA=32,VGA=20,AMP=0",
		Defaults: map[string]string{"hackrf": "LNA=32,VGA=20,AMP=0", "*": "auto"}},
	{Key: "ppm", Label: "Frequency correction", Type: "number", Help: "the radio's crystal error in ppm (empty: 0)"},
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
