// SPDX-License-Identifier: AGPL-3.0-or-later

// Package receivers keeps one decoder running per radio Labs assigns to the
// Wildlife tool: a new radio is leased and its decoder started, changed
// settings restart it, and a radio taken away is stopped and its lease
// released, which is what lets another tool take it over.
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
	"diphy/internal/core/geo"
	"diphy/internal/core/labs"
	"diphy/internal/core/sdr"
	"diphy/tools/wildlife/decoder"
	"diphy/tools/wildlife/track"
)

// Holder is the name the Wildlife tool leases radios under (its Labs tool id).
const Holder = "wildlife"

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
	ctx     context.Context
	leases  Leaser
	bin     string
	onPulse func(decoder.Config, decoder.Pulse)
	onDrop  func(name string)
	// Default receiver location (RECEIVER_LAT/RECEIVER_LON) for radios without one.
	DefaultLat, DefaultLon *float64

	mu       sync.Mutex
	decoders map[string]*decoder.Decoder
	waiting  map[string]sdr.Status // assigned but not decoding: why (lease busy, bad settings)
}

func New(ctx context.Context, leases Leaser, bin string, onPulse func(decoder.Config, decoder.Pulse), onDrop func(string)) *Manager {
	return &Manager{ctx: ctx, leases: leases, bin: bin, onPulse: onPulse, onDrop: onDrop,
		decoders: map[string]*decoder.Decoder{}, waiting: map[string]sdr.Status{}}
}

// ConfigFor turns an assigned radio and its settings into a decoder config.
func (m *Manager) ConfigFor(r Radio) (decoder.Config, error) {
	get := func(k string) string {
		if v, ok := r.Settings[k]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return Default(k, r.Kind)
	}
	c := decoder.Config{Name: r.Name, Kind: r.Kind, Args: r.Args, Gain: get("gain"), DeviceSettings: get("device_settings")}
	var err error
	if mf := get("motus"); mf != "" && mf != "off" {
		if c.Motus, err = decoder.ParseHz(mf); err != nil {
			return c, fmt.Errorf("Motus frequency %q: want e.g. 150.1M", mf)
		}
	}
	if c.Beacons, err = decoder.ParseBands(get("beacons")); err != nil {
		return c, err
	}
	if c.SNR, err = strconv.ParseFloat(get("threshold"), 64); err != nil {
		return c, fmt.Errorf("threshold %q: want dB, e.g. 6", get("threshold"))
	}
	if rate := get("sample_rate"); rate != "" {
		f, err := decoder.ParseHz(rate)
		if err != nil {
			return c, fmt.Errorf("sample rate %q: want e.g. 250k or 2.4M", rate)
		}
		c.SampleRate = int(f)
	} else {
		c.SampleRate = AutoRate(c, r.Kind)
	}
	if p := get("ppm"); p != "" {
		if c.PPM, err = strconv.Atoi(p); err != nil || c.PPM < -150 || c.PPM > 150 {
			return c, fmt.Errorf("frequency correction %q: want whole ppm between -150 and 150", p)
		}
	}
	lat, lon, err := geo.ParseLocation(get("location"))
	if err != nil {
		return c, err
	}
	if lat == nil {
		lat, lon = m.DefaultLat, m.DefaultLon
	}
	c.Lat, c.Lon = lat, lon
	_, err = c.Command() // validates the span, rate, gain and device settings
	return c, err
}

// AutoRate is the lowest sample rate the radio offers that holds every watched
// frequency in the clean middle of its band: 250k on an RTL-SDR for Motus and
// beacons near it, more for a wide beacon range; 2M at least on a HackRF.
func AutoRate(c decoder.Config, kind string) int {
	rates := []int{250e3, 1024e3, 2048e3, 2400e3}
	if kind == "hackrf" {
		rates = []int{2e6, 4e6, 8e6, 10e6, 20e6}
	}
	lo, hi := c.Span()
	for _, r := range rates {
		if hi-lo <= 0.84*float64(r) {
			return r
		}
	}
	return rates[len(rates)-1]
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
		d = decoder.New(cfg, m.bin, m.onPulse)
		m.mu.Lock()
		m.decoders[r.Name] = d
		delete(m.waiting, r.Name)
		m.mu.Unlock()
		d.Start(m.ctx)
		slog.Info("radio started", "radio", r.Name, "kind", r.Kind, "rate", cfg.SampleRate, "motus", cfg.Motus, "beacons", len(cfg.Beacons))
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
	m.waiting[name] = sdr.Status{Name: name, Driver: "diphy-soapy pulses", State: "waiting", Error: why, Unit: "pulses"}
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
	Kind       string               `json:"kind"`
	Location   string               `json:"location,omitempty"`
	SampleRate int                  `json:"sample_rate,omitempty"`
	Motus      float64              `json:"motus,omitempty"`
	Beacons    []decoder.Band       `json:"beacons,omitempty"`
	SNR        float64              `json:"snr,omitempty"`
	Bands      []decoder.BandStatus `json:"bands,omitempty"` // as the radio last said: noise, pulses, carriers
}

// Statuses reports every assigned radio, by name.
func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	out := make([]Status, 0, len(m.decoders)+len(m.waiting))
	for _, d := range m.decoders {
		c := d.Config()
		out = append(out, Status{Status: d.Status(), Kind: c.Kind, Location: c.Location(), SampleRate: c.SampleRate, Motus: c.Motus,
			Beacons: c.Beacons, SNR: c.SNR, Bands: d.Heard().Bands})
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

// Receivers lists the radios assigned, with where they listen and how they hear.
func (m *Manager) Receivers() []track.Receiver {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]track.Receiver, 0, len(m.decoders))
	for _, d := range m.decoders {
		c := d.Config()
		bands := d.Heard().Bands
		if bands == nil {
			for _, b := range c.Bands() {
				bands = append(bands, decoder.BandStatus{Lo: b.Lo, Hi: b.Hi})
			}
		}
		out = append(out, track.Receiver{Radio: c.Name, Lat: c.Lat, Lon: c.Lon, Motus: c.Motus, Bands: bands, Decoding: d.Status().State == "decoding"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Radio < out[j].Radio })
	return out
}

// Settings are what the tool asks for on each radio assigned to it; Labs shows
// them as a form on the radio.
var Settings = []labs.Field{
	{Key: "motus", Label: "Motus frequency", Type: "choice",
		Help: "the frequency of the coded tags of the Motus network where the antenna is",
		Options: []labs.Option{
			{Value: "150.1M", Label: "150.100 MHz: Europe and Africa"},
			{Value: "166.38M", Label: "166.380 MHz: the Americas"},
			{Value: "151.5M", Label: "151.500 MHz: Australia"},
			{Value: "off", Label: "None: collar beacons only"},
		},
		Defaults: map[string]string{"*": "150.1M"}},
	{Key: "beacons", Label: "Collar beacons", Type: "text",
		Help:     "where collars are expected: a range such as 150.05M-150.2M, or their frequencies, 150.123M,150.245M. With the Motus frequency they must fit in the sample rate (empty: none)",
		Defaults: map[string]string{"diphysim": "150.05M-150.2M"}},
	{Key: "threshold", Label: "Threshold, dB", Type: "number",
		Help:     "how far above the noise a pulse must stand (empty: 6). Lower finds fainter tags and more noise; the tag finder sorts it out",
		Defaults: map[string]string{"*": "6"}},
	{Key: "location", Label: "Antenna location", Type: "text",
		Help: "latitude,longitude in degrees, e.g. 52.31,4.77: kept with the detections (empty: RECEIVER_LAT/RECEIVER_LON)"},
	{Key: "sample_rate", Label: "Sample rate", Type: "text",
		Help: "empty: the lowest that holds every watched frequency (250k on an RTL-SDR for Motus and a beacon range up to 200 kHz wide, 2M on a HackRF)"},
	{Key: "gain", Label: "Gain", Type: "text",
		Help:     "a fixed value in dB, or per stage: LNA=32,VGA=30,AMP=0. Tags are faint: high, but below where nearby transmitters overload the radio. Avoid auto",
		Defaults: map[string]string{"rtlsdr": "40", "hackrf": "LNA=32,VGA=30,AMP=0", "diphysim": "20", "*": "auto"}},
	{Key: "ppm", Label: "Frequency correction", Type: "number",
		Help: "the radio's crystal error in ppm (empty: 0). A tag's frequency helps tell it apart: worth setting on a radio without a TCXO"},
	{Key: "device_settings", Label: "Driver settings", Type: "text",
		Help: "key=value pairs for the radio's SoapySDR driver, e.g. biastee=true to power an LNA at the antenna"},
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
