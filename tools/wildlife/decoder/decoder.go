// SPDX-License-Identifier: AGPL-3.0-or-later

// Package decoder receives the pulses of animal radio tags on one radio:
// diphy-soapy (over SoapySDR, so any radio with a SoapySDR module) watches the
// tag bands and prints every pulse of carrier it finds as a JSON line, with its
// time to 10 µs, its frequency, width, SNR and level. Which tag a pulse belongs
// to is worked out by the tool (package tags). The process is restarted with
// backoff when it exits (radio unplugged, radio host restarting) or falls silent.
package decoder

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"diphy/internal/core/sdr"
)

// MotusHalf is how far either side of a Motus frequency is watched: tags sit
// within a few kHz of it, as they drift with temperature and age.
const MotusHalf = 10e3

// Band is a stretch of frequencies watched for pulses.
type Band struct {
	Lo float64 `json:"lo"` // Hz
	Hi float64 `json:"hi"`
}

// Config is how one radio receives.
type Config struct {
	Name           string // radio name in Labs
	Kind           string // rtlsdr | hackrf | diphysim ...
	Args           string // SoapySDR device args
	Gain           string // dB | per stage: LNA=32,VGA=30 | auto
	SampleRate     int
	PPM            int
	DeviceSettings string  // driver settings, k=v,k=v
	Motus          float64 // the Motus frequency watched (0: none)
	Beacons        []Band  // where collar beacons are looked for
	SNR            float64 // dB above a bin's noise that makes a pulse
	Lat, Lon       *float64
}

// Key identifies the settings: decoders with equal keys run alike.
func (c Config) Key() string {
	bs := make([]string, len(c.Beacons))
	for i, b := range c.Beacons {
		bs[i] = fmt.Sprintf("%.0f-%.0f", b.Lo, b.Hi)
	}
	return strings.Join([]string{c.Name, c.Kind, c.Args, c.Gain, strconv.Itoa(c.SampleRate), strconv.Itoa(c.PPM), c.DeviceSettings,
		strconv.FormatFloat(c.Motus, 'f', 0, 64), strings.Join(bs, ","), strconv.FormatFloat(c.SNR, 'f', -1, 64), c.Location()}, "|")
}

// Location is the antenna position as "lat,lon" ("" when not set).
func (c Config) Location() string {
	if c.Lat == nil || c.Lon == nil {
		return ""
	}
	return strconv.FormatFloat(*c.Lat, 'f', -1, 64) + "," + strconv.FormatFloat(*c.Lon, 'f', -1, 64)
}

// Bands are the stretches watched, overlapping ones joined, lowest first.
func (c Config) Bands() []Band {
	var bs []Band
	if c.Motus > 0 {
		bs = append(bs, Band{c.Motus - MotusHalf, c.Motus + MotusHalf})
	}
	bs = append(bs, c.Beacons...)
	sort.Slice(bs, func(i, j int) bool { return bs[i].Lo < bs[j].Lo })
	var out []Band
	for _, b := range bs {
		if n := len(out); n > 0 && b.Lo <= out[n-1].Hi {
			out[n-1].Hi = math.Max(out[n-1].Hi, b.Hi)
			continue
		}
		out = append(out, b)
	}
	return out
}

// Span is the stretch from the lowest watched frequency to the highest.
func (c Config) Span() (lo, hi float64) {
	bs := c.Bands()
	if len(bs) == 0 {
		return 0, 0
	}
	return bs[0].Lo, bs[len(bs)-1].Hi
}

// SoapyArgs returns the device string: remote radios always stream over TCP.
func (c Config) SoapyArgs() string {
	a := c.Args
	if strings.Contains(a, "driver=remote") && !strings.Contains(a, "remote:prot=") {
		a += ",remote:prot=tcp"
	}
	return a
}

// Command returns diphy-soapy's arguments, after checking the settings.
func (c Config) Command() ([]string, error) {
	bands := c.Bands()
	if len(bands) == 0 {
		return nil, errors.New("nothing to watch: choose a Motus frequency or enter where the collar beacons are")
	}
	if c.SampleRate < 200e3 || c.SampleRate > 20e6 {
		return nil, fmt.Errorf("sample rate %d: want 200k to 20M", c.SampleRate)
	}
	if lo, hi := c.Span(); hi-lo > 0.84*float64(c.SampleRate) {
		return nil, fmt.Errorf("the frequencies watched span %s, more than %s holds: set a higher sample rate or a narrower beacon range",
			FmtHz(hi-lo), FmtHz(float64(c.SampleRate)))
	}
	if c.SNR < 3 || c.SNR > 30 {
		return nil, fmt.Errorf("threshold %g dB: want 3 to 30", c.SNR)
	}
	args := []string{"pulses", "--args", c.SoapyArgs(), "--rate", strconv.Itoa(c.SampleRate), "--snr", strconv.FormatFloat(c.SNR, 'f', -1, 64)}
	for _, b := range bands {
		args = append(args, "--band", strconv.FormatFloat(b.Lo, 'f', 0, 64)+":"+strconv.FormatFloat(b.Hi, 'f', 0, 64))
	}
	g := strings.TrimSpace(c.Gain)
	bad := fmt.Errorf("gain %q: want a value in dB, stages like LNA=32,VGA=30, or auto", c.Gain)
	switch {
	case g == "" || strings.EqualFold(g, "auto"):
		args = append(args, "--gain", "auto")
	case strings.Contains(g, "="):
		var stages []string
		for _, kv := range strings.Split(g, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if _, err := strconv.ParseFloat(v, 64); !ok || k == "" || err != nil {
				return nil, bad
			}
			stages = append(stages, k+"="+v)
		}
		args = append(args, "--gain", strings.Join(stages, ","))
	default:
		if _, err := strconv.ParseFloat(g, 64); err != nil {
			return nil, bad
		}
		args = append(args, "--gain", g)
	}
	for _, kv := range strings.Split(c.DeviceSettings, ",") {
		if kv = strings.TrimSpace(kv); kv == "" {
			continue
		}
		if !strings.Contains(kv, "=") {
			return nil, fmt.Errorf("device setting %q: want key=value", kv)
		}
		args = append(args, "--setting", kv)
	}
	if c.PPM != 0 {
		args = append(args, "--ppm", strconv.Itoa(c.PPM))
	}
	return args, nil
}

// ParseHz reads a frequency or rate: "150.1M", "250k", "2400000".
func ParseHz(s string) (float64, error) {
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
	if err != nil || f <= 0 {
		return 0, fmt.Errorf("%q is not a frequency", s)
	}
	return f * mult, nil
}

// beaconHalf is how far either side of a single beacon frequency is watched.
const beaconHalf = 5e3

// ParseBands reads where beacons are: ranges ("150.05M-150.2M") and single
// frequencies ("150.123M"), separated by commas.
func ParseBands(s string) ([]Band, error) {
	var out []Band
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		a, b, isRange := strings.Cut(p, "-")
		lo, err := ParseHz(a)
		if err != nil {
			return nil, fmt.Errorf("beacons %q: want frequencies or ranges, e.g. 150.05M-150.2M or 150.123M,150.245M", p)
		}
		hi := lo
		if isRange {
			if hi, err = ParseHz(b); err != nil {
				return nil, fmt.Errorf("beacons %q: want a range such as 150.05M-150.2M", p)
			}
		}
		if hi < lo {
			lo, hi = hi, lo
		}
		if lo < 1e6 || hi > 6e9 {
			return nil, fmt.Errorf("beacons %q: out of any radio's range", p)
		}
		if hi-lo < 2*beaconHalf {
			m := (lo + hi) / 2
			lo, hi = m-beaconHalf, m+beaconHalf
		}
		out = append(out, Band{lo, hi})
	}
	return out, nil
}

// ParseLocation reads "lat,lon" in degrees ("" is no location).
func ParseLocation(s string) (lat, lon *float64, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil, nil
	}
	a, b, ok := strings.Cut(s, ",")
	la, err1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
	lo, err2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
	if !ok || err1 != nil || err2 != nil || la < -90 || la > 90 || lo < -180 || lo > 180 {
		return nil, nil, fmt.Errorf("location %q: want latitude,longitude in degrees, e.g. 52.31,4.77", s)
	}
	return &la, &lo, nil
}

// FmtHz writes a frequency for people: 150.1 MHz, 250 kHz.
func FmtHz(f float64) string {
	switch {
	case f >= 1e6:
		return strconv.FormatFloat(f/1e6, 'f', -1, 64) + " MHz"
	case f >= 1e3:
		return strconv.FormatFloat(f/1e3, 'f', -1, 64) + " kHz"
	}
	return strconv.FormatFloat(f, 'f', 0, 64) + " Hz"
}

// ---------------------------------------------------------------- what it prints

// Pulse is one pulse of carrier.
type Pulse struct {
	TS      float64 `json:"ts"`       // unix seconds, to 10 µs: the centre of the pulse
	Band    int     `json:"band"`     // which watched band
	Freq    float64 `json:"freq"`     // Hz
	WidthMs float64 `json:"width_ms"` // between its half-power points
	SNR     float64 `json:"snr"`      // dB above the noise in its bin
	Sig     float64 `json:"sig"`      // dBFS
	Noise   float64 `json:"noise"`    // dBFS, the bin's noise
}

// Time is the pulse's time.
func (p Pulse) Time() time.Time {
	s, f := math.Modf(p.TS)
	return time.Unix(int64(s), int64(math.Round(f*1e9)))
}

// BandStatus is how a watched band is doing.
type BandStatus struct {
	Lo      float64   `json:"lo"`
	Hi      float64   `json:"hi"`
	Pulses  int64     `json:"pulses"`   // since the start
	NoiseDB float64   `json:"noise_db"` // the median bin's noise, dBFS
	Busy    []float64 `json:"busy"`     // where carriers are now (pulses there are not seen)
}

// Status is a status line (every 10 s).
type Status struct {
	T      time.Time    `json:"t"`
	Centre float64      `json:"centre"`
	Rate   float64      `json:"rate"`
	Bands  []BandStatus `json:"bands"`
}

// ParseLine reads one line of diphy-soapy's output: a *Pulse or a *Status (nil
// for anything else).
func ParseLine(line []byte) (any, error) {
	if len(line) == 0 || line[0] != '{' {
		return nil, nil
	}
	var t struct{ Type string }
	if err := json.Unmarshal(line, &t); err != nil {
		return nil, err
	}
	var v any
	switch t.Type {
	case "pulse":
		v = &Pulse{}
	case "status":
		v = &Status{}
	default:
		return nil, nil
	}
	return v, json.Unmarshal(line, v)
}

// ---------------------------------------------------------------- the process

// Decoder runs diphy-soapy pulses for one radio.
type Decoder struct {
	cfg     Config
	bin     string
	onPulse func(Config, Pulse)

	mu     sync.Mutex
	st     sdr.Status
	last   Status // the last status line
	cancel context.CancelFunc
	done   chan struct{}
}

// New prepares a decoder: bin is diphy-soapy, onPulse receives every pulse.
func New(cfg Config, bin string, onPulse func(Config, Pulse)) *Decoder {
	lo, hi := cfg.Span()
	return &Decoder{cfg: cfg, bin: bin, onPulse: onPulse,
		st: sdr.Status{Name: cfg.Name, Driver: "diphy-soapy pulses", State: "stopped", Unit: "pulses", Lo: lo, Hi: hi}}
}

func (d *Decoder) Config() Config { return d.cfg }

func (d *Decoder) Status() sdr.Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st
}

// Heard is the last status line: each band's noise, pulses and carriers.
func (d *Decoder) Heard() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last
}

func (d *Decoder) set(f func(*sdr.Status)) {
	d.mu.Lock()
	f(&d.st)
	d.mu.Unlock()
}

// Start runs the decoder until Stop or ctx ends.
func (d *Decoder) Start(ctx context.Context) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cancel != nil {
		return
	}
	ctx, d.cancel = context.WithCancel(ctx)
	d.done = make(chan struct{})
	go func() {
		defer close(d.done)
		d.loop(ctx)
	}()
}

// Stop ends the process and waits for it, so the radio is free when it returns.
func (d *Decoder) Stop() {
	d.mu.Lock()
	cancel, done := d.cancel, d.done
	d.cancel = nil
	d.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
	d.set(func(s *sdr.Status) { s.State, s.Error = "stopped", "" })
}

const (
	stallAfter = 45 * time.Second // no line for this long (status comes every 10 s): restart
	maxBackoff = 30 * time.Second
)

func (d *Decoder) loop(ctx context.Context) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := d.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			backoff = 2 * time.Second
		}
		msg := "the decoder exited"
		if err != nil {
			msg = err.Error()
		}
		slog.Warn("decoder stopped, restarting", "radio", d.cfg.Name, "err", msg, "in", backoff)
		d.set(func(s *sdr.Status) { s.State, s.Error = "backoff", msg; s.Restarts++ })
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (d *Decoder) runOnce(ctx context.Context) error {
	args, err := d.cfg.Command()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.bin, args...)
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
	d.set(func(s *sdr.Status) {
		s.State, s.Error = "starting", ""
		s.Command = d.bin + " " + strings.Join(args, " ")
	})
	if err := cmd.Start(); err != nil {
		return err
	}
	slog.Info("decoder started", "radio", d.cfg.Name, "args", d.cfg.SoapyArgs(), "bands", len(d.cfg.Bands()))

	var mu sync.Mutex
	var last []string
	alive := time.Now()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(errOut)
		for sc.Scan() {
			if line := strings.TrimSpace(sc.Text()); line != "" {
				slog.Debug("diphy-soapy", "radio", d.cfg.Name, "line", line)
				mu.Lock()
				if last = append(last, line); len(last) > 4 {
					last = last[1:]
				}
				mu.Unlock()
			}
		}
	}()
	go func() {
		defer wg.Done()
		d.read(out, func() {
			mu.Lock()
			alive = time.Now()
			mu.Unlock()
		})
	}()
	exited := make(chan error, 1)
	go func() { wg.Wait(); exited <- cmd.Wait() }()

	tk := time.NewTicker(5 * time.Second)
	defer tk.Stop()
	for {
		select {
		case err := <-exited:
			mu.Lock()
			why := strings.Join(last, " · ")
			mu.Unlock()
			if why == "" && err != nil {
				why = err.Error()
			}
			if why == "" {
				return nil
			}
			return errors.New(why)
		case <-tk.C:
			mu.Lock()
			stalled := time.Since(alive) > stallAfter
			if stalled {
				last = append(last, "nothing from the radio for "+stallAfter.String())
			}
			mu.Unlock()
			if stalled {
				slog.Warn("nothing from the radio, restarting", "radio", d.cfg.Name)
				cancel()
			}
		}
	}
}

func (d *Decoder) read(r io.Reader, alive func()) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		v, err := ParseLine(sc.Bytes())
		if err != nil || v == nil {
			continue
		}
		alive()
		switch x := v.(type) {
		case *Pulse:
			now := time.Now()
			d.set(func(s *sdr.Status) {
				s.State, s.Error = "decoding", ""
				s.LastRow = now
				s.Rows++
			})
			if d.onPulse != nil {
				d.onPulse(d.cfg, *x)
			}
		case *Status:
			d.mu.Lock()
			d.last = *x
			d.st.State, d.st.Error = "decoding", ""
			d.mu.Unlock()
		}
	}
}
