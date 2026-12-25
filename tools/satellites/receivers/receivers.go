// SPDX-License-Identifier: AGPL-3.0-or-later

// Package receivers runs the radios Labs assigns to the Satellites tool. Each
// radio is leased and held; between passes it waits ("standby"), and for each pass
// the plan gives it, it records the downlink from rise to set with diphy-soapy
// satrec, the Doppler shift taken out, while a rotator (hamlib's rotctld), if
// there is one, follows the satellite. What it records goes to the store, which
// decodes it.
package receivers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"diphy/internal/core/broker"
	"diphy/internal/core/labs"
	"diphy/internal/core/sdr"
	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/orbit"
	"diphy/tools/satellites/plan"
	"diphy/tools/satellites/record"
)

// Holder is the name the tool leases radios under (its Labs tool id).
const Holder = "satellites"

// Radio states besides sdr's: waiting for the next pass, and recording one.
const (
	Standby   = "standby"
	Recording = "recording"
)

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

// Config is how one radio records.
type Config struct {
	Name, Kind, Args string
	Station          orbit.Station
	Located          string // where the location came from: setting | default | simulator
	Satellites       string // the setting: groups or satellites
	MinEl            float64
	Gain             string
	PPM              int
	DeviceSettings   string
	Rate             float64 // the radio's sample rate, when set (0: chosen per pass)
	Rotator          string  // host:port of rotctld, or ""
	Keep             bool    // keep the baseband after decoding
}

// Key identifies the settings.
func (c Config) Key() string {
	return fmt.Sprint(c.Name, c.Kind, c.Args, c.Station, c.Satellites, c.MinEl, c.Gain, c.PPM, c.DeviceSettings, c.Rate, c.Rotator, c.Keep)
}

// SoapyArgs is the device string: remote radios always stream over TCP.
func (c Config) SoapyArgs() string {
	a := c.Args
	if strings.Contains(a, "driver=remote") && !strings.Contains(a, "remote:prot=") {
		a += ",remote:prot=tcp"
	}
	return a
}

// The simulated radio's satellites fly around its own reference point.
const simLat, simLon = 52.3105, 4.7683

// SimStation is where the simulated radio is.
func SimStation() orbit.Station { return orbit.Station{Lat: simLat, Lon: simLon} }

// ConfigFor reads a radio's settings.
func ConfigFor(r Radio) (Config, error) {
	get := func(k string) string {
		if v, ok := r.Settings[k]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return Default(k, r.Kind)
	}
	c := Config{Name: r.Name, Kind: r.Kind, Args: r.Args, Satellites: get("satellites"), Gain: get("gain"),
		DeviceSettings: get("device_settings"), Rotator: get("rotator"), Keep: get("keep_baseband") == "true"}
	var err error
	loc, src := get("location"), "setting"
	if loc == "" && os.Getenv("RECEIVER_LAT") != "" && os.Getenv("RECEIVER_LON") != "" {
		loc, src = os.Getenv("RECEIVER_LAT")+","+os.Getenv("RECEIVER_LON"), "default"
	}
	if loc == "" && r.Kind == "diphysim" {
		loc, src = fmt.Sprintf("%g,%g", simLat, simLon), "simulator"
	}
	if loc == "" {
		return c, errors.New("antenna location: needed to predict the passes, e.g. 52.31,4.77 (or set RECEIVER_LAT and RECEIVER_LON)")
	}
	if c.Station, err = ParseLocation(loc); err != nil {
		return c, err
	}
	c.Located = src
	if c.MinEl, err = strconv.ParseFloat(get("min_elevation"), 64); err != nil || c.MinEl < 0 || c.MinEl > 80 {
		return c, fmt.Errorf("minimum elevation %q: want degrees from 0 to 80, e.g. 20", get("min_elevation"))
	}
	if p := get("ppm"); p != "" {
		if c.PPM, err = strconv.Atoi(p); err != nil || c.PPM < -150 || c.PPM > 150 {
			return c, fmt.Errorf("frequency correction %q: want whole ppm between -150 and 150", p)
		}
	}
	if s := get("sample_rate"); s != "" {
		if c.Rate, err = parseHz(s); err != nil || c.Rate < 200e3 || c.Rate > 20e6 {
			return c, fmt.Errorf("sample rate %q: want e.g. 2.048M, or empty to choose it for each pass", s)
		}
	}
	if c.Rotator != "" && !strings.Contains(c.Rotator, ":") {
		c.Rotator += ":4533"
	}
	if _, err := gainArg(c.Gain); err != nil {
		return c, err
	}
	for _, kv := range strings.Split(c.DeviceSettings, ",") {
		if kv = strings.TrimSpace(kv); kv != "" && !strings.Contains(kv, "=") {
			return c, fmt.Errorf("driver setting %q: want key=value", kv)
		}
	}
	return c, nil
}

// ParseLocation reads "lat,lon" or "lat,lon,height" (degrees, metres).
func ParseLocation(s string) (orbit.Station, error) {
	p := strings.Split(s, ",")
	bad := fmt.Errorf("antenna location %q: want latitude,longitude in degrees, and the height in metres if you like, e.g. 52.31,4.77,10", s)
	if len(p) < 2 || len(p) > 3 {
		return orbit.Station{}, bad
	}
	v := make([]float64, 3)
	for i, x := range p {
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return orbit.Station{}, bad
		}
		v[i] = f
	}
	if v[0] < -90 || v[0] > 90 || v[1] < -180 || v[1] > 180 {
		return orbit.Station{}, bad
	}
	return orbit.Station{Lat: v[0], Lon: v[1], Height: v[2]}, nil
}

func parseHz(s string) (float64, error) {
	s = strings.TrimSpace(s)
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "G") || strings.HasSuffix(s, "g"):
		mult, s = 1e9, s[:len(s)-1]
	case strings.HasSuffix(s, "M") || strings.HasSuffix(s, "m"):
		mult, s = 1e6, s[:len(s)-1]
	case strings.HasSuffix(s, "k") || strings.HasSuffix(s, "K"):
		mult, s = 1e3, s[:len(s)-1]
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("%q is not a frequency", s)
	}
	return f * mult, nil
}

func gainArg(g string) (string, error) {
	g = strings.TrimSpace(g)
	bad := fmt.Errorf("gain %q: want auto, a value in dB, or stages like LNA=32,VGA=20", g)
	switch {
	case g == "" || strings.EqualFold(g, "auto"):
		return "auto", nil
	case strings.Contains(g, "="):
		var st []string
		for _, kv := range strings.Split(g, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
			if _, err := strconv.ParseFloat(strings.TrimSpace(v), 64); !ok || strings.TrimSpace(k) == "" || err != nil {
				return "", bad
			}
			st = append(st, strings.TrimSpace(k)+"="+strings.TrimSpace(v))
		}
		return strings.Join(st, ","), nil
	default:
		if _, err := strconv.ParseFloat(g, 64); err != nil {
			return "", bad
		}
		return g, nil
	}
}

// ---------------------------------------------------------------- the manager

// Catalog gives the satellites the tool knows, as edited.
type Catalog interface {
	All() []catalog.Satellite
}

// Elements gives a satellite's orbit.
type Elements interface {
	Get(norad int) (*orbit.Satellite, string)
}

// Manager holds the radios, keeps the plan, and records the passes.
type Manager struct {
	ctx      context.Context
	leases   Leaser
	bin      string
	store    *record.Store
	cat      Catalog
	elements Elements

	mu      sync.Mutex
	radios  map[string]*radio
	waiting map[string]Status
	items   []plan.Item
	planned time.Time
	dirty   bool
	wake    chan struct{}
}

type radio struct {
	cfg      Config
	sats     []catalog.Satellite
	state    string
	err      string
	cur      *recording
	recorded int64
	last     time.Time
}

// New makes the manager; Run starts it.
func New(ctx context.Context, leases Leaser, bin string, store *record.Store, cat Catalog, el Elements) *Manager {
	return &Manager{ctx: ctx, leases: leases, bin: bin, store: store, cat: cat, elements: el,
		radios: map[string]*radio{}, waiting: map[string]Status{}, dirty: true, wake: make(chan struct{}, 1)}
}

// Replan asks for a new plan (settings, catalogue, elements or choices changed).
func (m *Manager) Replan() {
	m.mu.Lock()
	m.dirty = true
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Sync makes the radios match those Labs assigns.
func (m *Manager) Sync(radios []Radio) {
	want := map[string]bool{}
	for _, r := range radios {
		want[r.Name] = true
		cfg, err := ConfigFor(r)
		var sats []catalog.Satellite
		if err == nil {
			sats, err = m.satsFor(cfg)
		}
		m.mu.Lock()
		cur := m.radios[r.Name]
		m.mu.Unlock()
		if err != nil {
			if cur != nil {
				m.drop(r.Name, cur)
			}
			m.wait(r, "settings: "+err.Error())
			continue
		}
		if cur != nil {
			if cur.cfg.Key() != cfg.Key() || !sameSats(cur.sats, sats) {
				m.mu.Lock()
				cur.cfg, cur.sats = cfg, sats // a recording under way keeps going with what it started with
				m.mu.Unlock()
				m.Replan()
			}
			continue
		}
		if _, err := m.leases.Acquire(r.Name, Holder, "record"); err != nil {
			m.wait(r, err.Error())
			continue
		}
		m.mu.Lock()
		m.radios[r.Name] = &radio{cfg: cfg, sats: sats, state: Standby}
		delete(m.waiting, r.Name)
		m.mu.Unlock()
		slog.Info("radio ready", "radio", r.Name, "kind", r.Kind, "satellites", cfg.Satellites, "at", fmt.Sprintf("%.4f,%.4f", cfg.Station.Lat, cfg.Station.Lon))
		m.Replan()
	}
	m.mu.Lock()
	var gone []string
	for n := range m.radios {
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

func sameSats(a, b []catalog.Satellite) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

// satsFor is what a radio may record: the simulated radio its own satellites
// only, a real radio never those.
func (m *Manager) satsFor(c Config) ([]catalog.Satellite, error) {
	sats, err := catalog.ForGroups(m.cat.All(), c.Satellites)
	if err != nil {
		return nil, err
	}
	out := sats[:0]
	for _, s := range sats {
		if s.Sim() == (c.Kind == "diphysim") {
			out = append(out, s)
		}
	}
	if len(out) == 0 && c.Kind == "diphysim" {
		for _, s := range m.cat.All() {
			if s.Sim() {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

// Recatalog takes catalogue changes to the radios.
func (m *Manager) Recatalog() {
	m.mu.Lock()
	for _, r := range m.radios {
		if sats, err := m.satsFor(r.cfg); err == nil {
			r.sats = sats
		}
	}
	m.mu.Unlock()
	m.Replan()
}

func (m *Manager) wait(r Radio, why string) {
	m.mu.Lock()
	m.waiting[r.Name] = Status{Status: sdr.Status{Name: r.Name, Driver: "diphy-soapy satrec", State: "waiting", Error: why}, Kind: r.Kind}
	m.mu.Unlock()
}

// drop stops a radio's recording and releases it.
func (m *Manager) drop(name string, r *radio) {
	m.mu.Lock()
	if m.radios[name] == r {
		delete(m.radios, name)
	}
	cur := r.cur
	m.mu.Unlock()
	if cur != nil {
		cur.stop()
	}
	if err := m.leases.Release(name, Holder); err != nil {
		slog.Warn("release radio", "radio", name, "err", err)
	}
	m.Replan()
}

// Drop stops a radio Labs no longer assigns (or whose lease was lost).
func (m *Manager) Drop(name string) {
	m.mu.Lock()
	r := m.radios[name]
	delete(m.waiting, name)
	m.mu.Unlock()
	if r != nil {
		m.drop(name, r)
		slog.Info("radio handed back", "radio", name)
	}
}

// StopAll stops every recording and releases the radios (shutdown).
func (m *Manager) StopAll() {
	m.mu.Lock()
	names := make([]string, 0, len(m.radios))
	for n := range m.radios {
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

// Run keeps the plan and starts each recording on time, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		case <-m.wake:
		}
		m.mu.Lock()
		due := m.dirty || time.Since(m.planned) > 2*time.Minute
		m.mu.Unlock()
		if due {
			m.replan()
		}
		m.startDue()
	}
}

// Horizon is how far ahead the plan looks.
const Horizon = 36 * time.Hour

// lead is how long before a pass rises its recording starts (the radio opens, and settles).
const lead = 8 * time.Second

func (m *Manager) replan() {
	m.mu.Lock()
	var radios []plan.Radio
	active := map[string]string{}
	for name, r := range m.radios {
		radios = append(radios, plan.Radio{Name: name, Kind: r.cfg.Kind, Station: r.cfg.Station, Sats: r.sats, MinEl: r.cfg.MinEl,
			MaxRate: maxRate(r.cfg)})
		if r.cur != nil {
			active[r.cur.item.Key] = name
		}
	}
	m.dirty = false
	m.mu.Unlock()
	sort.Slice(radios, func(i, j int) bool { return radios[i].Name < radios[j].Name })
	get := func(n int) *orbit.Satellite { s, _ := m.elements.Get(n); return s }
	now := time.Now().UTC()
	items := plan.Make(radios, get, m.store.Choices(), active, now, now.Add(Horizon))
	m.mu.Lock()
	m.items, m.planned = items, time.Now()
	m.mu.Unlock()
}

func maxRate(c Config) float64 {
	if c.Rate > 0 {
		return c.Rate
	}
	return plan.MaxRate(c.Kind)
}

// Plan is the current plan, and when it was made.
func (m *Manager) Plan() ([]plan.Item, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]plan.Item{}, m.items...), m.planned // never nil: the page reads a list
}

// Radios are the radios ready to record and their settings, by name.
func (m *Manager) Radios() []plan.Radio {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]plan.Radio, 0, len(m.radios))
	for name, r := range m.radios {
		out = append(out, plan.Radio{Name: name, Kind: r.cfg.Kind, Station: r.cfg.Station, Sats: r.sats, MinEl: r.cfg.MinEl, MaxRate: maxRate(r.cfg)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *Manager) startDue() {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, it := range m.items {
		if it.State != plan.Record {
			continue
		}
		r := m.radios[it.Radio]
		if r == nil || r.cur != nil || now.Before(it.AOS.Add(-lead)) || now.After(it.LOS.Add(-30*time.Second)) {
			continue
		}
		sat, _ := m.elements.Get(it.Norad)
		if sat == nil {
			continue
		}
		rec := &recording{m: m, item: it, cfg: r.cfg, sat: sat, done: make(chan struct{})}
		r.cur, r.state, r.err = rec, Recording, ""
		go m.record(it.Radio, r, rec)
		m.dirty = true // the plan shows it as recording
	}
}

func (m *Manager) record(name string, r *radio, rec *recording) {
	err := rec.run()
	m.mu.Lock()
	if r.cur == rec {
		r.cur, r.state = nil, Standby
		r.recorded++
		r.last = time.Now()
		if err != nil {
			r.err = err.Error()
		}
	}
	m.mu.Unlock()
	if err != nil {
		slog.Warn("recording", "radio", name, "satellite", rec.item.Name, "err", err)
	}
	m.Replan()
}

// ---------------------------------------------------------------- status

// Status is a radio as the tool runs it.
type Status struct {
	sdr.Status
	Kind       string     `json:"kind"`
	Satellites string     `json:"satellites,omitempty"`
	Located    string     `json:"located,omitempty"`
	Lat        float64    `json:"lat,omitempty"`
	Lon        float64    `json:"lon,omitempty"`
	MinEl      float64    `json:"min_el,omitempty"`
	Rotator    string     `json:"rotator,omitempty"`
	Keep       bool       `json:"keep,omitempty"`
	Pass       *plan.Item `json:"pass,omitempty"` // being recorded
	Next       *plan.Item `json:"next,omitempty"` // the next it will record
	PassID     uint64     `json:"pass_id,omitempty"`
}

// Statuses reports every assigned radio.
func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(m.radios)+len(m.waiting))
	for name, r := range m.radios {
		st := Status{Status: sdr.Status{Name: name, Driver: "diphy-soapy satrec", State: r.state, Error: r.err, Rows: r.recorded, Unit: "passes", LastRow: r.last},
			Kind: r.cfg.Kind, Satellites: r.cfg.Satellites, Located: r.cfg.Located, Lat: r.cfg.Station.Lat, Lon: r.cfg.Station.Lon,
			MinEl: r.cfg.MinEl, Rotator: r.cfg.Rotator, Keep: r.cfg.Keep}
		if r.cur != nil {
			it := r.cur.item
			st.Pass, st.PassID = &it, r.cur.id
			st.Command = r.cur.command
			st.Lo, st.Hi = it.Downlink.Freq-it.Downlink.Bandwidth/2, it.Downlink.Freq+it.Downlink.Bandwidth/2
			if e := r.cur.problem(); e != "" {
				st.Error = e
			}
		}
		for _, it := range m.items {
			if it.State == plan.Record && it.Radio == name && (r.cur == nil || it.Key != r.cur.item.Key) {
				it := it
				st.Next = &it
				break
			}
		}
		out = append(out, st)
	}
	for _, st := range m.waiting {
		out = append(out, st)
	}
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

// ---------------------------------------------------------------- one recording

type recording struct {
	m    *Manager
	item plan.Item
	cfg  Config
	sat  *orbit.Satellite
	id   uint64

	mu      sync.Mutex
	command string
	err     string
	cancel  context.CancelFunc
	done    chan struct{}
}

func (r *recording) problem() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *recording) stop() {
	r.mu.Lock()
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
		<-r.done
	}
}

// rates are the radio's sample rate for the pass and the recorded channel's.
func (r *recording) rates() (radio, channel float64) {
	want := r.item.Downlink.Rate
	radio = r.cfg.Rate
	if radio == 0 {
		radio = plan.RadioRate(r.cfg.Kind, want)
	}
	k := math.Max(1, math.Floor(radio/want))
	return radio, radio / k
}

func (r *recording) run() error {
	defer close(r.done)
	ctx, cancel := context.WithCancel(r.m.ctx)
	r.mu.Lock()
	r.cancel = cancel
	r.mu.Unlock()
	defer cancel()

	it := r.item
	radioRate, chRate := r.rates()
	mode := "baseband"
	if it.Downlink.Decoder == catalog.Audio {
		mode = "audio"
	}
	p, err := r.m.store.Begin(it, r.cfg.Name, r.cfg.Keep, chRate)
	if err != nil {
		return err
	}
	r.id = p.ID
	// The Doppler shift through the pass, every second, for the recorder.
	start, end := time.Now().Add(-5*time.Second), it.LOS.Add(15*time.Second)
	var hz []float64
	for t := start; !t.After(end); t = t.Add(time.Second) {
		l, err := r.sat.Look(r.cfg.Station, t)
		if err != nil {
			hz = append(hz, 0)
			continue
		}
		hz = append(hz, math.Round(l.Doppler(it.Downlink.Freq)*10)/10)
	}
	dop, _ := json.Marshal(map[string]any{"t0": start.Unix(), "dt": 1, "hz": hz})
	dopFile := r.m.store.Path(p, "doppler.json")
	if err := os.WriteFile(dopFile, dop, 0o644); err != nil {
		return err
	}
	until := it.LOS.Add(3 * time.Second)

	if r.cfg.Rotator != "" {
		go r.rotate(ctx, until)
	}
	g, _ := gainArg(r.cfg.Gain)
	args := []string{"satrec", "--args", r.cfg.SoapyArgs(), "--rate", strconv.FormatFloat(radioRate, 'f', 0, 64),
		"--freq", strconv.FormatFloat(it.Downlink.Freq, 'f', 0, 64), "--out-rate", strconv.FormatFloat(chRate, 'f', 0, 64),
		"--bandwidth", strconv.FormatFloat(it.Downlink.Bandwidth, 'f', 0, 64), "--mode", mode, "--doppler", dopFile,
		"--until", strconv.FormatInt(until.Unix(), 10), "--out", r.m.store.Path(p, record.RawFile(mode)), "--gain", g}
	for _, kv := range strings.Split(r.cfg.DeviceSettings, ",") {
		if kv = strings.TrimSpace(kv); kv != "" {
			args = append(args, "--setting", kv)
		}
	}
	if r.cfg.PPM != 0 {
		args = append(args, "--ppm", strconv.Itoa(r.cfg.PPM))
	}
	r.mu.Lock()
	r.command = r.m.bin + " " + strings.Join(args, " ")
	r.mu.Unlock()
	r.m.store.Started(p, r.cfg.Name)

	// The radio can drop out (a radio host restarting): run again, adding to the same file, while the pass lasts.
	var last error
	for attempt := 0; ctx.Err() == nil && time.Until(until) > 20*time.Second; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
		started := time.Now()
		last = r.runOnce(ctx, p.ID, args)
		if last == nil && time.Until(until) <= 20*time.Second {
			break
		}
		msg := "the recorder stopped early"
		if last != nil {
			msg = last.Error()
		}
		r.mu.Lock()
		r.err = msg
		r.mu.Unlock()
		if time.Since(started) < 5*time.Second && attempt >= 4 {
			break
		}
	}
	r.m.store.Finish(p.ID, ctx.Err() != nil, errText(last))
	return last
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (r *recording) runOnce(ctx context.Context, id uint64, args []string) error {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, r.m.bin, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) } // closes the radio's stream cleanly
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	errOut, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var mu sync.Mutex
	var tail []string
	alive := time.Now()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(errOut)
		for sc.Scan() {
			if l := strings.TrimSpace(sc.Text()); l != "" {
				slog.Debug("satrec", "radio", r.cfg.Name, "line", l)
				mu.Lock()
				if tail = append(tail, l); len(tail) > 4 {
					tail = tail[1:]
				}
				mu.Unlock()
			}
		}
	}()
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			mu.Lock()
			alive = time.Now()
			mu.Unlock()
			r.m.store.Line(id, sc.Bytes())
			r.mu.Lock()
			r.err = ""
			r.mu.Unlock()
		}
	}()
	exited := make(chan error, 1)
	go func() { wg.Wait(); exited <- cmd.Wait() }()
	tk := time.NewTicker(5 * time.Second)
	defer tk.Stop()
	for {
		select {
		case err := <-exited:
			mu.Lock()
			why := strings.Join(tail, " · ")
			mu.Unlock()
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				if why == "" {
					why = err.Error()
				}
				return errors.New(why)
			}
			return nil
		case <-tk.C:
			mu.Lock()
			stalled := time.Since(alive) > 30*time.Second
			mu.Unlock()
			if stalled {
				mu.Lock()
				tail = append(tail, "nothing from the radio for 30 s")
				mu.Unlock()
				cancel()
			}
		}
	}
}

// rotate points a rotator (rotctld) at the satellite once a second through the pass, then leaves it.
func (r *recording) rotate(ctx context.Context, until time.Time) {
	rot := &Rotator{Addr: r.cfg.Rotator}
	defer rot.Close()
	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	for time.Now().Before(until) {
		l, err := r.sat.Look(r.cfg.Station, time.Now().Add(500*time.Millisecond)) // where it will be as the rotator moves
		if err == nil {
			if err := rot.Point(l.Az, math.Max(0, l.El)); err != nil {
				r.mu.Lock()
				r.err = "rotator: " + err.Error()
				r.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// ---------------------------------------------------------------- settings

// Settings are what the tool asks for on each radio assigned to it; Labs shows them as a form.
var Settings = []labs.Field{
	{Key: "satellites", Label: "Satellites", Type: "text",
		Help:     "what this radio records: weather (Meteor-M LRPT on 137 MHz), weather-l (HRPT and AHRPT on 1.7 GHz, with a dish), amateur (the ISS and FM satellites), or satellites by name or number, separated by commas",
		Defaults: map[string]string{"diphysim": catalog.Simulator, "*": catalog.Weather}},
	{Key: "location", Label: "Antenna location", Type: "text",
		Help: "latitude,longitude[,height m], e.g. 52.31,4.77,10: the passes are predicted for this place. Empty: RECEIVER_LAT/RECEIVER_LON"},
	{Key: "min_elevation", Label: "Minimum elevation, °", Type: "number",
		Help:     "passes that rise less high are listed but not recorded (empty: 20). Lower ones are short and weak; you can still record one from the page",
		Defaults: map[string]string{"*": "20"}},
	{Key: "sample_rate", Label: "Sample rate", Type: "text",
		Help: "empty: chosen for each pass (1.024M on an RTL-SDR for LRPT, 2M or more on a HackRF). Set it if your radio needs one rate"},
	{Key: "gain", Label: "Gain", Type: "text",
		Help:     "a value in dB, or per stage: LNA=32,VGA=30,AMP=0; auto lets the radio choose",
		Defaults: map[string]string{"rtlsdr": "40", "hackrf": "LNA=32,VGA=30,AMP=0", "diphysim": "20", "*": "auto"}},
	{Key: "ppm", Label: "Frequency correction", Type: "number", Help: "the radio's crystal error in ppm (empty: 0)"},
	{Key: "device_settings", Label: "Driver settings", Type: "text",
		Help: "key=value pairs for the radio's SoapySDR driver, e.g. biastee=true to power an LNA from an RTL-SDR Blog dongle"},
	{Key: "rotator", Label: "Rotator", Type: "text",
		Help: "host:port of hamlib's rotctld (port 4533) to turn a dish or Yagi after each satellite; empty: a fixed antenna"},
	{Key: "keep_baseband", Label: "Keep the recordings", Type: "bool",
		Help: "keep each pass's raw recording after decoding (about 1 MB a second for LRPT), to decode it again later"},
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
