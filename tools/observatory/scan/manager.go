// SPDX-License-Identifier: AGPL-3.0-or-later

// Package scan owns the Observatory's scanners: radios Labs assigns to it (reached
// over SoapyRemote), local runners from the config file (the simulator) and
// remote scanners streamed in by agents. The devices belong to the Labs broker:
// a scanner sweeps only while it holds the device's lease.
package scan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"diphy/internal/core/broker"
	"diphy/internal/core/config"
	"diphy/internal/core/iq"
	"diphy/internal/core/labs"
	"diphy/internal/core/models"
	"diphy/internal/core/sdr"
	"diphy/tools/observatory/spectrum"
)

// DeviceStatus is what the API reports per scanner.
type DeviceStatus struct {
	ID       uint             `json:"id"`
	Name     string           `json:"name"`
	Driver   string           `json:"driver"`
	Kind     string           `json:"kind,omitempty"` // the radio behind a SoapyRemote scanner: rtlsdr | hackrf | diphysim
	Gain     string           `json:"gain,omitempty"`
	Remote   bool             `json:"remote"`
	Enabled  bool             `json:"enabled"`
	Lo       float64          `json:"lo"`
	Hi       float64          `json:"hi"`
	Segments []config.Segment `json:"segments"`
	sdr.Status
}

type remote struct {
	cfg       config.Scanner
	st        sdr.Status
	connected bool
	link      RemoteLink
}

// RemoteLink asks the agent that owns a scanner to capture and analyse a signal.
type RemoteLink interface {
	// keep asks for the recording too (it is sent only then: it is large).
	Capture(ctx context.Context, scanner string, fc, bw float64, keep bool) (iq.Features, *sdr.Recording, error)
	// CaptureBand records the whole of lo–hi.
	CaptureBand(ctx context.Context, scanner string, lo, hi float64) (*sdr.Recording, error)
}

// Holder is the name the Observatory leases devices under (its Labs tool id).
const Holder = "observatory"

// Broker is the device broker as the Observatory uses it: Labs, over HTTP
// (labsclient), or an in-process broker.Broker.
type Broker interface {
	Register(broker.Spec) (models.Device, error)
	Acquire(device, holder, mode string) (broker.Lease, error)
	Release(device, holder string) error
	SetOnline(name string, on bool)
	DeviceID(name string) uint
	NameOf(id uint) (string, bool)
	Touch(name string, at time.Time)
}

type Manager struct {
	broker Broker
	store  *spectrum.Store
	cfg    config.Config
	ctx    context.Context

	mu      sync.RWMutex
	runners map[string]*sdr.Runner
	remotes map[string]*remote
	thresh  map[string]float64

	assigned map[string]string // radios Labs assigned: name -> their scanner config (JSON), to spot changes
	paused   map[string]bool   // stopped by the user: not restarted by syncs
	waiting  map[string]string // assigned but not running yet: why (lease busy, bad settings)
}

func NewManager(ctx context.Context, b Broker, store *spectrum.Store, cfg config.Config) *Manager {
	return &Manager{
		broker: b, store: store, cfg: cfg, ctx: ctx,
		runners: map[string]*sdr.Runner{}, remotes: map[string]*remote{},
		thresh: map[string]float64{}, assigned: map[string]string{}, paused: map[string]bool{}, waiting: map[string]string{},
	}
}

// register adds a scanner's device to the broker's inventory.
func (m *Manager) register(sc config.Scanner, isRemote bool) error {
	raw, _ := json.Marshal(sc)
	lo, hi := sc.Range()
	if _, err := m.broker.Register(broker.Spec{Name: sc.Name, Driver: sc.Driver, Serial: sc.Device,
		Remote: isRemote, Lo: lo, Hi: hi, Config: string(raw), Owner: Holder}); err != nil {
		return err
	}
	m.mu.Lock()
	if sc.ThresholdDB > 0 {
		m.thresh[sc.Name] = sc.ThresholdDB
	}
	m.mu.Unlock()
	return nil
}

// startRunner leases the device and starts sweeping it.
func (m *Manager) startRunner(r *sdr.Runner) error {
	name := r.Config().Name
	if _, err := m.broker.Acquire(name, Holder, "sweep"); err != nil {
		return err
	}
	r.Start(m.ctx)
	return nil
}

// stopRunner stops sweeping and hands the device back to the broker.
func (m *Manager) stopRunner(r *sdr.Runner) {
	r.Stop()
	if err := m.broker.Release(r.Config().Name, Holder); err != nil {
		slog.Warn("release device", "err", err)
	}
}

// AddLocal registers a scanner from the config file and starts it if enabled.
func (m *Manager) AddLocal(sc config.Scanner) error {
	if err := m.register(sc, false); err != nil {
		return err
	}
	r := sdr.NewRunner(sc, m.store.Ingest)
	m.mu.Lock()
	m.runners[sc.Name] = r
	m.mu.Unlock()
	if sc.Enabled {
		if err := m.startRunner(r); err != nil {
			slog.Warn("scanner not started", "name", sc.Name, "err", err)
		}
	}
	return nil
}

// AddRemote registers a scanner announced by an agent.
func (m *Manager) AddRemote(sc config.Scanner, link RemoteLink) error {
	// An agent may take over a configured scanner the server cannot drive itself
	// (typically: no USB inside Docker Desktop), but never one that is producing data.
	m.mu.RLock()
	local := m.runners[sc.Name]
	m.mu.RUnlock()
	if local != nil {
		if local.Status().State == "scanning" {
			return fmt.Errorf("scanner %q is scanning locally; stop it or rename the agent's scanner", sc.Name)
		}
		m.stopRunner(local)
		m.mu.Lock()
		delete(m.runners, sc.Name)
		m.mu.Unlock()
		slog.Info("agent takes over scanner", "scanner", sc.Name)
	}
	if err := m.register(sc, true); err != nil {
		return err
	}
	if _, err := m.broker.Acquire(sc.Name, Holder, "sweep (agent)"); err != nil {
		return err
	}
	m.mu.Lock()
	m.remotes[sc.Name] = &remote{cfg: sc, connected: true, link: link, st: sdr.Status{Name: sc.Name, Driver: sc.Driver, State: "starting"}}
	m.mu.Unlock()
	return nil
}

// RemoteStatus records a status report from an agent.
func (m *Manager) RemoteStatus(st sdr.Status) {
	m.mu.Lock()
	if r := m.remotes[st.Name]; r != nil {
		r.st = st
	}
	m.mu.Unlock()
}

// RemoteGone marks an agent's scanners as disconnected.
func (m *Manager) RemoteGone(names []string) {
	m.mu.Lock()
	for _, n := range names {
		if r := m.remotes[n]; r != nil {
			r.connected = false
			r.st.State, r.st.Error = "stopped", "agent disconnected"
		}
	}
	m.mu.Unlock()
	for _, n := range names {
		m.broker.SetOnline(n, false) // also ends the lease
	}
}

func (m *Manager) DeviceID(name string) uint { return m.broker.DeviceID(name) }

func (m *Manager) Threshold(name string) float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if v, ok := m.thresh[name]; ok {
		return v
	}
	return m.cfg.ThresholdDB
}

func (m *Manager) Start(name string) error {
	m.mu.RLock()
	r := m.runners[name]
	m.mu.RUnlock()
	if r == nil {
		return fmt.Errorf("no local scanner %q", name)
	}
	m.mu.Lock()
	delete(m.paused, name)
	m.mu.Unlock()
	return m.startRunner(r)
}

func (m *Manager) Stop(name string) error {
	m.mu.RLock()
	r := m.runners[name]
	m.mu.RUnlock()
	if r == nil {
		return fmt.Errorf("no local scanner %q", name)
	}
	m.mu.Lock()
	m.paused[name] = true
	m.mu.Unlock()
	m.stopRunner(r)
	return nil
}

func (m *Manager) StopAll() {
	m.mu.RLock()
	rs := make([]*sdr.Runner, 0, len(m.runners))
	for _, r := range m.runners {
		rs = append(rs, r)
	}
	m.mu.RUnlock()
	var wg sync.WaitGroup
	for _, r := range rs {
		wg.Add(1)
		go func() { defer wg.Done(); m.stopRunner(r) }()
	}
	wg.Wait()
}

func (m *Manager) Statuses() []DeviceStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []DeviceStatus
	add := func(sc config.Scanner, st sdr.Status, isRemote, enabled bool) {
		lo, hi := sc.Range()
		out = append(out, DeviceStatus{ID: m.broker.DeviceID(sc.Name), Name: sc.Name, Driver: sc.Driver, Kind: sc.Kind, Gain: sc.Gain, Remote: isRemote,
			Enabled: enabled, Lo: lo, Hi: hi, Segments: sc.Segments, Status: st})
	}
	for n, r := range m.runners {
		st := r.Status()
		if why := m.waiting[n]; why != "" && !r.Running() {
			st.State, st.Error = "waiting", why
		}
		add(r.Config(), st, false, r.Running())
	}
	for _, r := range m.remotes {
		add(r.cfg, r.st, true, r.connected)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// capturer is a scanner able to record a frequency right now.
type capturer struct {
	name   string
	cfg    config.Scanner
	local  *sdr.Runner
	remote RemoteLink
}

func covers(sc config.Scanner, fc float64) bool {
	for _, g := range sc.Segments {
		if fc >= g.Lo && fc <= g.Hi {
			return true
		}
	}
	return false
}

// capturers are the scanners there are, by name.
func (m *Manager) capturers() []capturer {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var all []capturer
	for n, r := range m.runners {
		all = append(all, capturer{name: n, cfg: r.Config(), local: r})
	}
	for n, r := range m.remotes {
		if r.connected && r.link != nil {
			all = append(all, capturer{name: n, cfg: r.cfg, remote: r.link})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].name < all[j].name })
	return all
}

// capturerFor prefers the device that last detected the signal, then any other
// non-simulated scanner covering the frequency.
func (m *Manager) capturerFor(deviceID uint, fc float64) (capturer, bool) {
	all := m.capturers()
	sort.SliceStable(all, func(i, j int) bool {
		return (m.broker.DeviceID(all[i].name) == deviceID) && (m.broker.DeviceID(all[j].name) != deviceID)
	})
	for _, c := range all {
		if c.cfg.Driver != "simulator" && covers(c.cfg, fc) {
			return c, true
		}
	}
	return capturer{}, false
}

// Capture records and analyses the signal at fc on the most suitable scanner.
// With keep, the recording comes back too.
func (m *Manager) Capture(ctx context.Context, deviceID uint, fc, bw float64, keep bool) (iq.Features, *sdr.Recording, string, error) {
	c, ok := m.capturerFor(deviceID, fc)
	if !ok {
		return iq.Features{}, nil, "", fmt.Errorf("no RTL-SDR or HackRF scanner covers %.0f Hz", fc)
	}
	var f iq.Features
	var rec *sdr.Recording
	var err error
	if c.local != nil {
		f, rec, err = c.local.Capture(ctx, fc, bw)
	} else {
		f, rec, err = c.remote.Capture(ctx, c.name, fc, bw, keep)
	}
	if !keep {
		rec = nil
	}
	return f, rec, c.name, err
}

// Why a band is not recorded whole: no radio is on it (one may be later), or it is
// wider than the radios on it can take at once.
var (
	ErrNoRadio = errors.New("no RTL-SDR or HackRF of the Observatory listens there now")
	ErrTooWide = errors.New("too wide to record at once")
)

// bandCapturer picks the scanner to record the whole of lo–hi: one that covers its
// middle and takes in all of it.
func bandCapturer(all []capturer, lo, hi float64) (capturer, error) {
	most := 0.0
	for _, c := range all {
		if c.cfg.Driver == "simulator" || !covers(c.cfg, (lo+hi)/2) {
			continue
		}
		if w := sdr.BandMax(c.cfg.Hardware()); hi-lo > w {
			most = max(most, w)
			continue
		}
		return c, nil
	}
	if most > 0 {
		return capturer{}, fmt.Errorf("%.4g MHz is %w: the radio there takes %.4g MHz (a HackRF %.4g, an RTL-SDR %.4g)",
			(hi-lo)/1e6, ErrTooWide, most/1e6, sdr.BandMax("hackrf")/1e6, sdr.BandMax("rtlsdr")/1e6)
	}
	return capturer{}, ErrNoRadio
}

// CaptureBand records the whole of lo–hi, and says on which scanner.
func (m *Manager) CaptureBand(ctx context.Context, lo, hi float64) (*sdr.Recording, string, error) {
	c, err := bandCapturer(m.capturers(), lo, hi)
	if err != nil {
		return nil, "", err
	}
	var rec *sdr.Recording
	if c.local != nil {
		rec, err = c.local.CaptureBand(ctx, lo, hi)
	} else {
		rec, err = c.remote.CaptureBand(ctx, c.name, lo, hi)
	}
	return rec, c.name, err
}

// Revisit asks scanner name to look at fc again straight away, to confirm a new
// detection (scan-plan radios only; others ignore it).
func (m *Manager) Revisit(name string, fc float64) {
	m.mu.RLock()
	r := m.runners[name]
	m.mu.RUnlock()
	if r != nil {
		r.Revisit(fc)
	}
}

// AutoIdentify reports whether scanner name captures new signals on its own (iq_identify).
func (m *Manager) AutoIdentify(deviceID uint) (string, bool) {
	n, ok := m.broker.NameOf(deviceID)
	if !ok {
		return "", false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if r := m.runners[n]; r != nil {
		return n, r.Config().IQIdentify && r.Running()
	}
	if r := m.remotes[n]; r != nil {
		return n, r.cfg.IQIdentify && r.connected
	}
	return "", false
}

// RadioStatuses is the Observatory's report on every radio it drives, for Labs.
func (m *Manager) RadioStatuses() []sdr.Status {
	sts := m.Statuses()
	out := make([]sdr.Status, 0, len(sts))
	for _, st := range sts {
		out = append(out, st.Status)
	}
	return out
}

// AssignedRadio is a radio Labs assigned to the Observatory, with the settings
// the user gave it there.
type AssignedRadio struct {
	ID       uint
	Name     string
	Kind     string // rtlsdr | hackrf | diphysim
	Args     string // SoapySDR device args
	Settings map[string]string
}

// SyncAssigned makes the running scanners match the radios Labs assigns to the
// Observatory: new radios are leased and started, changed settings restart the
// scanner, and radios taken away are stopped and their lease released (which is
// what lets another tool take them over).
func (m *Manager) SyncAssigned(radios []AssignedRadio) {
	want := map[string]bool{}
	for _, ar := range radios {
		want[ar.Name] = true
		sc, err := ScannerFor(ar)
		raw, _ := json.Marshal(sc)
		m.mu.RLock()
		cur, had := m.assigned[ar.Name]
		r := m.runners[ar.Name]
		paused := m.paused[ar.Name]
		m.mu.RUnlock()
		if err != nil {
			if r != nil {
				m.stopRunner(r)
			}
			m.setWaiting(ar.Name, sc, "settings: "+err.Error())
			continue
		}
		if had && cur != string(raw) && r != nil { // settings changed: restart with the new ones
			slog.Info("radio settings changed, restarting", "radio", ar.Name)
			m.stopRunner(r)
			r = nil
		}
		if r == nil {
			r = sdr.NewRunner(sc, m.store.Ingest)
			m.mu.Lock()
			m.runners[ar.Name], m.assigned[ar.Name] = r, string(raw)
			if sc.ThresholdDB > 0 {
				m.thresh[ar.Name] = sc.ThresholdDB
			} else {
				delete(m.thresh, ar.Name)
			}
			m.mu.Unlock()
		}
		if r.Running() || paused {
			continue
		}
		if err := m.startRunner(r); err != nil {
			m.setWaiting(ar.Name, sc, err.Error())
			continue
		}
		m.mu.Lock()
		delete(m.waiting, ar.Name)
		m.mu.Unlock()
		slog.Info("radio started", "radio", ar.Name, "kind", ar.Kind)
	}
	m.mu.RLock()
	var gone []string
	for n := range m.assigned {
		if !want[n] {
			gone = append(gone, n)
		}
	}
	m.mu.RUnlock()
	for _, n := range gone {
		m.DropRadio(n)
	}
}

// DropRadio stops a radio Labs no longer assigns (or whose lease was lost) and forgets it.
func (m *Manager) DropRadio(name string) {
	m.mu.Lock()
	r := m.runners[name]
	_, assigned := m.assigned[name]
	if assigned {
		delete(m.runners, name)
		delete(m.assigned, name)
		delete(m.waiting, name)
		delete(m.paused, name)
		delete(m.thresh, name)
	}
	m.mu.Unlock()
	if assigned && r != nil {
		m.stopRunner(r)
		slog.Info("radio handed back", "radio", name)
	}
}

func (m *Manager) setWaiting(name string, sc config.Scanner, why string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runners[name] == nil {
		m.runners[name] = sdr.NewRunner(sc, m.store.Ingest)
		raw, _ := json.Marshal(sc)
		m.assigned[name] = string(raw)
	}
	m.waiting[name] = why
}

// ScannerFor turns an assigned radio and its Labs settings into a scanner.
func ScannerFor(ar AssignedRadio) (config.Scanner, error) {
	get := func(k string) string {
		if v := ar.Settings[k]; v != "" {
			return v
		}
		return RadioDefault(k, ar.Kind)
	}
	sc := config.Scanner{Name: ar.Name, Driver: "soapy", Kind: ar.Kind, Soapy: ar.Args, Enabled: true,
		Gain: get("gain"), IQIdentify: get("iq_identify") == "true"}
	if v := get("threshold_db"); v != "" {
		if _, err := fmt.Sscanf(v, "%g", &sc.ThresholdDB); err != nil {
			return sc, fmt.Errorf("threshold %q is not a number", v)
		}
	}
	if v := get("settle_ms"); v != "" {
		var ms float64
		if _, err := fmt.Sscanf(v, "%g", &ms); err != nil || ms < 0 || ms > 1000 {
			return sc, fmt.Errorf("settle time %q: want milliseconds, 0 to 1000", v)
		}
		sc.ExtraArgs = append(sc.ExtraArgs, "--settle", strconv.FormatFloat(ms/1000, 'f', -1, 64))
	}
	direct := get("direct_sampling") == "true"
	var explicit []layerSpec
	for _, rg := range strings.Split(get("ranges"), ",") {
		if rg = strings.TrimSpace(rg); rg == "" {
			continue
		}
		parts := strings.Split(rg, ":")
		if len(parts) == 1 {
			sc.Segments = append(sc.Segments, config.Segment{Range: rg, Bin: get("bin"), DirectSampling: direct})
			continue
		}
		// "169M-170M:5k" or "169M-170M:5k:10s": a band layer with its own bin width (and revisit time).
		l, err := explicitLayer(parts)
		if err != nil {
			return sc, fmt.Errorf("range %q: %w", rg, err)
		}
		explicit = append(explicit, l)
	}
	if len(sc.Segments) == 0 && len(explicit) > 0 { // only band layers: sweep the first as the survey
		l := explicit[0]
		explicit = explicit[1:]
		sc.Segments = append(sc.Segments, config.Segment{Range: fmt.Sprintf("%.0f-%.0f", l.lo, l.hi),
			Bin: fmt.Sprintf("%.0f", l.bin), DirectSampling: direct})
	}
	if err := sc.Normalize(); err != nil {
		return sc, err
	}
	return sc, withBandLayers(&sc, explicit)
}

func explicitLayer(parts []string) (layerSpec, error) {
	lo, hi, ok := strings.Cut(parts[0], "-")
	if !ok {
		return layerSpec{}, fmt.Errorf("want LO-HI:BIN[:REVISIT]")
	}
	var l layerSpec
	var err error
	if l.lo, err = config.ParseFreq(lo); err != nil {
		return l, err
	}
	if l.hi, err = config.ParseFreq(hi); err != nil {
		return l, err
	}
	if l.bin, err = config.ParseFreq(parts[1]); err != nil {
		return l, err
	}
	if l.hi <= l.lo || l.bin <= 0 {
		return l, fmt.Errorf("empty range or bin")
	}
	l.revisit = burstyRevisit
	if len(parts) > 2 {
		if l.revisit, err = time.ParseDuration(parts[2]); err != nil || l.revisit <= 0 {
			return l, fmt.Errorf("bad revisit time %q", parts[2])
		}
	}
	l.names = []string{"custom"}
	return l, nil
}

// RadioSettings are the settings the Observatory asks for on each radio assigned
// to it; Labs shows them as a form on the radio.
var RadioSettings = []labs.Field{
	{Key: "ranges", Label: "Ranges", Type: "text", Help: "Comma-separated, e.g. 500k-24M or 24M-2000M. A range with its own bin width, e.g. 169M-170M:5k (or 169M-170M:5k:10s), is watched every 3 s (or as given) between the others' hops",
		Defaults: map[string]string{"rtlsdr": "500k-24M", "hackrf": "24M-2000M", "*": "88M-108M"}},
	{Key: "bin", Label: "Bin width", Type: "text", Help: "Frequency resolution, e.g. 1k for HF, 25k for VHF/UHF, 100k for wide sweeps",
		Defaults: map[string]string{"rtlsdr": "1k", "hackrf": "100k", "*": "25k"}},
	{Key: "gain", Label: "Gain", Type: "text", Help: "auto, a value in dB, or per stage: LNA=32,VGA=20,AMP=0",
		Defaults: map[string]string{"hackrf": "LNA=32,VGA=20", "*": "auto"}},
	{Key: "direct_sampling", Label: "Direct sampling (HF on a V3)", Type: "bool", Kinds: []string{"rtlsdr"},
		Help: "Q-branch direct sampling for 500 kHz – 24 MHz on an RTL-SDR Blog V3; a V4 does HF without it"},
	{Key: "threshold_db", Label: "Detection threshold (dB)", Type: "number", Help: "Above the noise floor; empty for the default",
		Defaults: map[string]string{"hackrf": "12"}},
	{Key: "settle_ms", Label: "Settle time (ms)", Type: "number",
		Help: "Samples to throw away after each retune, until the radio delivers the new frequency; measure it with `diphy-soapy settle --args …` on the radio host (empty: 50 for an RTL-SDR, 30 for a HackRF, 2 for the simulator)"},
	{Key: "iq_identify", Label: "Identify new signals from IQ", Type: "bool",
		Help:     "Briefly records new or uncertain signals to fingerprint them (pauses the sweep for about a second)",
		Defaults: map[string]string{"rtlsdr": "true"}},
}

// RadioDefault returns a setting's default for a kind of radio.
func RadioDefault(key, kind string) string {
	for _, f := range RadioSettings {
		if f.Key == key {
			if v, ok := f.Defaults[kind]; ok {
				return v
			}
			return f.Defaults["*"]
		}
	}
	return ""
}
