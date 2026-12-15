// SPDX-License-Identifier: AGPL-3.0-or-later

// Package receivers keeps one measurement running per radio Labs assigns to the
// Science tool: a new radio is leased and its measurement started, changed
// settings restart it, and a radio taken away is stopped and its lease
// released, which is what lets another tool take it over.
package receivers

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"diphy/internal/core/broker"
	"diphy/internal/core/labs"
	"diphy/internal/core/sdr"
	"diphy/tools/science/measure"
)

// Holder is the name the Science tool leases radios under (its Labs tool id).
const Holder = "science"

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

// Manager runs the measurements.
type Manager struct {
	ctx    context.Context
	leases Leaser
	bin    string
	sink   measure.Sink
	onDrop func(name string)

	mu      sync.Mutex
	running map[string]*measure.Measurer
	waiting map[string]Status // assigned but not measuring: why (lease busy, bad settings)
}

func New(ctx context.Context, leases Leaser, bin string, sink measure.Sink, onDrop func(string)) *Manager {
	return &Manager{ctx: ctx, leases: leases, bin: bin, sink: sink, onDrop: onDrop,
		running: map[string]*measure.Measurer{}, waiting: map[string]Status{}}
}

// ConfigFor turns an assigned radio and its settings into a measurement config.
func ConfigFor(r Radio) (measure.Config, error) {
	get := func(k string) string {
		if v, ok := r.Settings[k]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return Default(k, r.Kind)
	}
	c := measure.Config{Name: r.Name, Kind: r.Kind, Args: r.Args, Measurement: get("measurement"), Gain: get("gain"),
		DeviceSettings: get("device_settings"), DirectSampling: get("direct_sampling") == "true"}
	var err error
	rate := get("sample_rate")
	if rate == "" {
		rate = AutoRate(c.Measurement, r.Kind)
	}
	f, err := measure.ParseHz(rate)
	if err != nil || f == 0 {
		return c, fmt.Errorf("sample rate %q: want e.g. 250k or 2.4M", rate)
	}
	c.SampleRate = int(f)
	if p := get("ppm"); p != "" {
		if c.PPM, err = strconv.Atoi(p); err != nil || c.PPM < -150 || c.PPM > 150 {
			return c, fmt.Errorf("frequency correction %q: want whole ppm between -150 and 150", p)
		}
	}
	switch c.Measurement {
	case measure.Hydrogen:
		if c.Integrate, err = strconv.Atoi(get("integration")); err != nil {
			return c, fmt.Errorf("integration %q: want seconds, e.g. 60", get("integration"))
		}
		if c.Switch, err = measure.ParseHz(get("switch")); err != nil {
			return c, fmt.Errorf("switching offset %q: want e.g. 3M, or 0 for none", get("switch"))
		}
		if c.Lat, c.Lon, c.Height, err = ParseLocation(get("location")); err != nil {
			return c, err
		}
		if c.Az, c.El, err = ParsePointing(get("pointing")); err != nil {
			return c, err
		}
	case measure.Meteors:
		if c.Freq, err = measure.ParseHz(get("transmitter")); err != nil {
			return c, fmt.Errorf("transmitter %q: want e.g. 143.05M", get("transmitter"))
		}
		if c.Up, err = strconv.ParseFloat(get("threshold"), 64); err != nil {
			return c, fmt.Errorf("threshold %q: want dB, e.g. 6", get("threshold"))
		}
	case measure.Doppler:
		if c.Carriers, err = measure.ParseFreqs(get("carriers")); err != nil {
			return c, err
		}
		if ref := get("reference"); ref != "" {
			if c.Ref, err = measure.ParseHz(ref); err != nil {
				return c, fmt.Errorf("reference %q: want a frequency, e.g. 9.9M", ref)
			}
		}
	}
	_, err = c.Command() // validates the rest
	return c, err
}

// AutoRate is the sample rate a measurement uses when none is set: wide for the
// hydrogen line (it needs ±400 km/s, about ±2 MHz, plus room for the baseline),
// narrow for a carrier, within what each radio can do (an RTL-SDR takes 250k or
// 1–2.4M, a HackRF 2M or more).
func AutoRate(measurement, kind string) string {
	if measurement == measure.Hydrogen {
		if kind == "hackrf" {
			return "4M"
		}
		return "2.4M"
	}
	if kind == "hackrf" {
		return "2M"
	}
	return "250k"
}

// ParseLocation reads "lat,lon" or "lat,lon,height" (degrees, metres; "" is none).
// RECEIVER_LAT / RECEIVER_LON are the default.
func ParseLocation(s string) (lat, lon, height *float64, err error) {
	if s == "" && os.Getenv("RECEIVER_LAT") != "" && os.Getenv("RECEIVER_LON") != "" {
		s = os.Getenv("RECEIVER_LAT") + "," + os.Getenv("RECEIVER_LON")
	}
	if s = strings.TrimSpace(s); s == "" {
		return nil, nil, nil, nil
	}
	p := strings.Split(s, ",")
	bad := fmt.Errorf("location %q: want latitude,longitude in degrees, and the height in metres if you like, e.g. 52.31,4.77,10", s)
	if len(p) < 2 || len(p) > 3 {
		return nil, nil, nil, bad
	}
	v := make([]float64, len(p))
	for i, x := range p {
		if v[i], err = strconv.ParseFloat(strings.TrimSpace(x), 64); err != nil {
			return nil, nil, nil, bad
		}
	}
	if v[0] < -90 || v[0] > 90 || v[1] < -180 || v[1] > 180 {
		return nil, nil, nil, bad
	}
	lat, lon = &v[0], &v[1]
	if len(v) == 3 {
		height = &v[2]
	}
	return lat, lon, height, nil
}

// ParsePointing reads "az,el" in degrees ("" is not known).
func ParsePointing(s string) (az, el *float64, err error) {
	if s = strings.TrimSpace(s); s == "" {
		return nil, nil, nil
	}
	a, b, ok := strings.Cut(s, ",")
	x, err1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
	y, err2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
	if !ok || err1 != nil || err2 != nil || x < 0 || x >= 360 || y < 0 || y > 90 {
		return nil, nil, fmt.Errorf("pointing %q: want azimuth,elevation in degrees, e.g. 180,60 (south, 60° up)", s)
	}
	return &x, &y, nil
}

// Sync makes the running measurements match the radios Labs assigns.
func (m *Manager) Sync(radios []Radio) {
	want := map[string]bool{}
	for _, r := range radios {
		want[r.Name] = true
		cfg, err := ConfigFor(r)
		m.mu.Lock()
		ms := m.running[r.Name]
		m.mu.Unlock()
		if err != nil {
			if ms != nil {
				m.stop(r.Name, ms)
			}
			m.wait(r.Name, cfg.Measurement, "settings: "+err.Error())
			continue
		}
		if ms != nil && ms.Config().Key() != cfg.Key() { // settings changed: restart with the new ones
			slog.Info("radio settings changed, restarting", "radio", r.Name)
			m.stop(r.Name, ms)
			ms = nil
		}
		if ms != nil {
			continue
		}
		if _, err := m.leases.Acquire(r.Name, Holder, "measure"); err != nil {
			m.wait(r.Name, cfg.Measurement, err.Error())
			continue
		}
		ms = measure.New(cfg, m.bin, m.sink)
		m.mu.Lock()
		m.running[r.Name] = ms
		delete(m.waiting, r.Name)
		m.mu.Unlock()
		ms.Start(m.ctx)
		slog.Info("radio started", "radio", r.Name, "kind", r.Kind, "measurement", cfg.Measurement)
	}
	m.mu.Lock()
	var gone []string
	for n := range m.running {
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

func (m *Manager) wait(name, measurement, why string) {
	m.mu.Lock()
	m.waiting[name] = Status{Status: sdr.Status{Name: name, Driver: "diphy-soapy", State: "waiting", Error: why}, Measurement: measurement}
	m.mu.Unlock()
}

// stop ends a measurement and releases its radio.
func (m *Manager) stop(name string, ms *measure.Measurer) {
	m.mu.Lock()
	if m.running[name] == ms {
		delete(m.running, name)
	}
	m.mu.Unlock()
	ms.Stop()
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
	ms := m.running[name]
	delete(m.waiting, name)
	m.mu.Unlock()
	if ms != nil {
		m.stop(name, ms)
		slog.Info("radio handed back", "radio", name)
	}
}

// StopAll stops every measurement and releases the radios (shutdown).
func (m *Manager) StopAll() {
	m.mu.Lock()
	names := make([]string, 0, len(m.running))
	for n := range m.running {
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
	Kind        string    `json:"kind"`
	Measurement string    `json:"measurement"`
	SampleRate  int       `json:"sample_rate,omitempty"`
	Freq        float64   `json:"freq,omitempty"`     // meteors: the transmitter
	Carriers    []float64 `json:"carriers,omitempty"` // doppler
	Ref         float64   `json:"ref,omitempty"`
	Integrate   int       `json:"integrate,omitempty"` // hydrogen: seconds per spectrum
	Switched    bool      `json:"switched,omitempty"`
	Pointing    string    `json:"pointing,omitempty"` // hydrogen: "az,el", when set
	Located     bool      `json:"located,omitempty"`  // hydrogen: the antenna's position is set
}

// Statuses reports every assigned radio, by name.
func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	out := make([]Status, 0, len(m.running)+len(m.waiting))
	for _, ms := range m.running {
		c := ms.Config()
		st := Status{Status: ms.Status(), Kind: c.Kind, Measurement: c.Measurement, SampleRate: c.SampleRate}
		switch c.Measurement {
		case measure.Meteors:
			st.Freq = c.Freq
		case measure.Doppler:
			st.Carriers, st.Ref = c.Carriers, c.Ref
		case measure.Hydrogen:
			st.Integrate, st.Switched, st.Located = c.Integrate, c.Switch > 0, c.Lat != nil
			if c.Az != nil && c.El != nil {
				st.Pointing = strconv.FormatFloat(*c.Az, 'f', -1, 64) + "," + strconv.FormatFloat(*c.El, 'f', -1, 64)
			}
		}
		out = append(out, st)
	}
	for _, st := range m.waiting {
		out = append(out, st)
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
// them as a form on the radio, the ones for the chosen measurement only.
var Settings = []labs.Field{
	{Key: "measurement", Label: "Measurement", Type: "choice",
		Help: "what this radio measures; one radio does one thing at a time",
		Options: []labs.Option{
			{Value: measure.Meteors, Label: "Meteor echoes"},
			{Value: measure.Hydrogen, Label: "Hydrogen line (21 cm)"},
			{Value: measure.Doppler, Label: "Ionosphere (carrier Doppler)"},
		},
		Defaults: map[string]string{"*": measure.Meteors}},

	{Key: "transmitter", Label: "Transmitter", Type: "text", When: "measurement=" + measure.Meteors,
		Help:     "the distant carrier whose echoes you count: 143.05M is the GRAVES radar in France, heard all over Europe; elsewhere a far TV or radar carrier",
		Defaults: map[string]string{"*": "143.05M"}},
	{Key: "threshold", Label: "Threshold, dB", Type: "number", When: "measurement=" + measure.Meteors,
		Help:     "how far above the noise's usual peak an echo must rise (empty: 6). Lower finds fainter meteors and more false ones",
		Defaults: map[string]string{"*": "6"}},

	{Key: "integration", Label: "Integration, s", Type: "number", When: "measurement=" + measure.Hydrogen,
		Help:     "seconds averaged into each spectrum (empty: 60). Longer is steadier; the sky moves 0.25° a minute",
		Defaults: map[string]string{"*": "60"}},
	{Key: "switch", Label: "Switching offset", Type: "text", When: "measurement=" + measure.Hydrogen,
		Help:     "how far the radio steps off the line for the reference spectrum (empty: 3M). 0 turns frequency switching off",
		Defaults: map[string]string{"*": "3M"}},
	{Key: "location", Label: "Antenna location", Type: "text", When: "measurement=" + measure.Hydrogen,
		Help: "latitude,longitude[,height m], e.g. 52.31,4.77,10: with the pointing, gives where in the Galaxy the dish looks and velocities against the local standard of rest"},
	{Key: "pointing", Label: "Pointing", Type: "text", When: "measurement=" + measure.Hydrogen,
		Help: "azimuth,elevation in degrees, e.g. 180,60 (south, 60° up). A fixed dish scans the sky as the Earth turns"},

	{Key: "carriers", Label: "Carriers", Type: "text", When: "measurement=" + measure.Doppler,
		Help:     "time-signal carriers to follow, e.g. 10M, or 5M,10M,15M with a fast enough sample rate: WWV/WWVH 2.5–20 MHz, CHU 3.33M 7.85M 14.67M, BPM 5/10/15M, RWM 4.996M 9.996M 14.996M",
		Defaults: map[string]string{"*": "10M"}},
	{Key: "reference", Label: "Reference carrier", Type: "text", When: "measurement=" + measure.Doppler,
		Help: "a nearby ground-wave carrier (a local AM station) within the same sample rate: its drift is the radio's clock error, taken out of the others. Empty: none (a GPS-locked radio needs none)"},
	{Key: "direct_sampling", Label: "Direct sampling (HF)", Type: "bool", Kinds: []string{"rtlsdr"}, When: "measurement=" + measure.Doppler,
		Help: "receive below 24 MHz on an RTL-SDR's Q branch (for the ionosphere carriers)"},

	{Key: "sample_rate", Label: "Sample rate", Type: "text",
		Help: "empty: automatic (2.4M for the hydrogen line, 250k for carriers; 4M and 2M on a HackRF)"},
	{Key: "gain", Label: "Gain", Type: "text",
		Help:     "a fixed value in dB, or per stage: LNA=32,VGA=30,AMP=0. Avoid auto: the gain must not change while measuring",
		Defaults: map[string]string{"rtlsdr": "40", "hackrf": "LNA=32,VGA=30,AMP=0", "diphysim": "20", "*": "auto"}},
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
