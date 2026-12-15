// SPDX-License-Identifier: AGPL-3.0-or-later

// Package measure runs one Science measurement on one radio: diphy-soapy
// (over SoapySDR, so any radio with a SoapySDR module) integrates the hydrogen
// line, watches a carrier for meteor echoes, or tracks carriers' Doppler, and
// prints its results as JSON lines, which are handed on here. It is restarted
// with backoff when it exits (radio unplugged, radio host restarting) or falls
// silent.
package measure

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

// The measurements.
const (
	Hydrogen = "hydrogen" // the 21 cm line of neutral hydrogen
	Meteors  = "meteors"  // forward-scatter echoes of a distant transmitter
	Doppler  = "doppler"  // carriers heard over the ionosphere: their Doppler shift and level
)

// Measurements lists them in the order they are offered.
var Measurements = []string{Meteors, Hydrogen, Doppler}

// HIRest is the rest frequency of the hydrogen line (Hz).
const HIRest = 1420405751.768

// Config is what one radio measures, and how.
type Config struct {
	Name           string // radio name in Labs
	Kind           string // rtlsdr | hackrf | diphysim ...
	Args           string // SoapySDR device args
	Measurement    string
	Gain           string // auto | dB | per stage: LNA=32,VGA=20
	SampleRate     int
	PPM            int
	DeviceSettings string // driver settings, k=v,k=v (e.g. biastee=true)
	DirectSampling bool   // RTL-SDR below 24 MHz (the Q branch)

	// Hydrogen
	Integrate        int     // seconds per spectrum
	Switch           float64 // Hz: OFF offset for frequency switching (0: none)
	Lat, Lon, Height *float64
	Az, El           *float64

	// Meteors
	Freq float64 // the transmitter's carrier (Hz)
	Up   float64 // dB above the noise's usual peak that starts an echo

	// Doppler
	Carriers []float64 // Hz
	Ref      float64   // Hz: a ground-wave carrier that measures the radio's clock error (0: none)
}

// Key identifies the settings: measurements with equal keys run alike.
func (c Config) Key() string {
	f := func(p *float64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatFloat(*p, 'f', -1, 64)
	}
	cs := make([]string, len(c.Carriers))
	for i, x := range c.Carriers {
		cs[i] = FormatHz(x)
	}
	return strings.Join([]string{c.Name, c.Kind, c.Args, c.Measurement, c.Gain, strconv.Itoa(c.SampleRate), strconv.Itoa(c.PPM),
		c.DeviceSettings, strconv.FormatBool(c.DirectSampling), strconv.Itoa(c.Integrate), FormatHz(c.Switch),
		f(c.Lat), f(c.Lon), f(c.Height), f(c.Az), f(c.El), FormatHz(c.Freq), strconv.FormatFloat(c.Up, 'f', -1, 64),
		strings.Join(cs, ","), FormatHz(c.Ref)}, "|")
}

// SoapyArgs returns the device string: remote radios always stream over TCP
// (UDP needs the radio host to connect back, which NAT breaks).
func (c Config) SoapyArgs() string {
	a := c.Args
	if strings.Contains(a, "driver=remote") && !strings.Contains(a, "remote:prot=") {
		a += ",remote:prot=tcp"
	}
	return a
}

// Band is what the radio listens to (Hz), for Labs' radio list.
func (c Config) Band() (lo, hi float64) {
	switch c.Measurement {
	case Hydrogen:
		return HIRest - float64(c.SampleRate)/2, HIRest + float64(c.SampleRate)/2
	case Meteors:
		return c.Freq - 1500, c.Freq + 1500
	case Doppler:
		lo, hi = math.Inf(1), math.Inf(-1)
		for _, f := range append(append([]float64{}, c.Carriers...), c.Ref) {
			if f > 0 {
				lo, hi = math.Min(lo, f-20), math.Max(hi, f+20)
			}
		}
		if lo > hi {
			return 0, 0
		}
		return lo, hi
	}
	return 0, 0
}

// Command returns diphy-soapy's arguments, after checking the settings.
func (c Config) Command() ([]string, error) {
	if c.SampleRate < 200e3 || c.SampleRate > 20e6 {
		return nil, fmt.Errorf("sample rate %d: want 250k to 20M (250k or 2.4M on an RTL-SDR, 2M or more on a HackRF)", c.SampleRate)
	}
	var args []string
	switch c.Measurement {
	case Hydrogen:
		if c.Integrate < 5 || c.Integrate > 3600 {
			return nil, fmt.Errorf("integration %d s: want 5 to 3600 seconds", c.Integrate)
		}
		if c.Switch != 0 && c.Switch < float64(c.SampleRate)/2 {
			return nil, fmt.Errorf("switching offset %s: want more than half the sample rate (the line must leave the band), or 0", FormatHz(c.Switch))
		}
		args = []string{"hline", "--args", c.SoapyArgs(), "--rate", strconv.Itoa(c.SampleRate),
			"--integrate", strconv.Itoa(c.Integrate), "--switch", strconv.FormatInt(int64(math.Round(c.Switch)), 10)}
		if c.Lat != nil && c.Lon != nil && c.Az != nil && c.El != nil {
			args = append(args, "--lat", ff(*c.Lat), "--lon", ff(*c.Lon), "--az", ff(*c.Az), "--el", ff(*c.El))
			if c.Height != nil {
				args = append(args, "--height", ff(*c.Height))
			}
		}
	case Meteors:
		if c.Freq < 24e6 || c.Freq > 2e9 {
			return nil, fmt.Errorf("transmitter %s: want e.g. 143.05M (GRAVES)", FormatHz(c.Freq))
		}
		if c.Up < 3 || c.Up > 40 {
			return nil, fmt.Errorf("threshold %g dB: want 3 to 40", c.Up)
		}
		args = []string{"meteors", "--args", c.SoapyArgs(), "--rate", strconv.Itoa(c.SampleRate),
			"--freq", strconv.FormatInt(int64(math.Round(c.Freq)), 10), "--up", ff(c.Up), "--down", ff(math.Max(1, c.Up/2))}
	case Doppler:
		if len(c.Carriers) == 0 {
			return nil, errors.New("carriers: want at least one, e.g. 10M")
		}
		all := append(append([]float64{}, c.Carriers...), c.Ref)
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, f := range all {
			if f == 0 {
				continue
			}
			if f < 100e3 || f > 2e9 {
				return nil, fmt.Errorf("carrier %s: want e.g. 10M", FormatHz(f))
			}
			lo, hi = math.Min(lo, f), math.Max(hi, f)
		}
		if hi-lo > 0.75*float64(c.SampleRate) {
			return nil, fmt.Errorf("the carriers span %s, more than the sample rate allows: raise it or measure fewer", FormatHz(hi-lo))
		}
		cs := make([]string, len(c.Carriers))
		for i, f := range c.Carriers {
			cs[i] = strconv.FormatInt(int64(math.Round(f)), 10)
		}
		args = []string{"doppler", "--args", c.SoapyArgs(), "--rate", strconv.Itoa(c.SampleRate), "--carriers", strings.Join(cs, ",")}
		if c.Ref > 0 {
			args = append(args, "--ref", strconv.FormatInt(int64(math.Round(c.Ref)), 10))
		}
	default:
		return nil, fmt.Errorf("measurement %q: want %s", c.Measurement, strings.Join(Measurements, ", "))
	}
	g, err := gainArg(c.Gain)
	if err != nil {
		return nil, err
	}
	args = append(args, "--gain", g)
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
	if c.DirectSampling {
		args = append(args, "--direct-sampling")
	}
	return args, nil
}

func gainArg(g string) (string, error) {
	g = strings.TrimSpace(g)
	bad := fmt.Errorf("gain %q: want auto, a value in dB, or stages like LNA=32,VGA=20", g)
	switch {
	case g == "" || strings.EqualFold(g, "auto"):
		return "auto", nil
	case strings.Contains(g, "="):
		var stages []string
		for _, kv := range strings.Split(g, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if _, err := strconv.ParseFloat(v, 64); !ok || k == "" || err != nil {
				return "", bad
			}
			stages = append(stages, k+"="+v)
		}
		return strings.Join(stages, ","), nil
	default:
		if _, err := strconv.ParseFloat(g, 64); err != nil {
			return "", bad
		}
		return g, nil
	}
}

func ff(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// ParseHz reads a frequency or rate: "143.05M", "250k", "2.4M", "2000000".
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
	if err != nil || f < 0 {
		return 0, fmt.Errorf("%q is not a frequency", s)
	}
	return f * mult, nil
}

// ParseFreqs reads a list of frequencies: "10M" or "5M,10M,15M".
func ParseFreqs(s string) ([]float64, error) {
	var out []float64
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		f, err := ParseHz(p)
		if err != nil || f == 0 {
			return nil, fmt.Errorf("frequency %q: want e.g. 10M", p)
		}
		out = append(out, f)
	}
	sort.Float64s(out)
	return out, nil
}

// FormatHz writes a frequency in MHz ("143.05M").
func FormatHz(f float64) string { return strconv.FormatFloat(f/1e6, 'f', -1, 64) + "M" }

// ---------------------------------------------------------------- results

// Coords is where the antenna pointed during a spectrum, and the velocity that
// makes its topocentric velocities relative to the local standard of rest.
type Coords struct {
	RA       float64 `json:"ra"`  // hours
	Dec      float64 `json:"dec"` // degrees
	L        float64 `json:"l"`   // Galactic longitude, degrees
	B        float64 `json:"b"`   // Galactic latitude, degrees
	VLSRCorr float64 `json:"vlsr_corr"`
}

// Spectrum is one integration of the hydrogen line: ON / OFF − 1 on a flat
// baseline, in units of the system noise.
type Spectrum struct {
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Rest      float64   `json:"rest"`
	F0        float64   `json:"f0"` // Hz, the first channel
	DF        float64   `json:"df"` // Hz between channels
	Ratio     []float64 `json:"ratio"`
	Noise     float64   `json:"noise"` // the ratio's noise per channel
	Peak      float64   `json:"peak"`
	PeakHz    float64   `json:"peak_hz"`
	SNR       float64   `json:"snr"`
	Area      float64   `json:"area"` // ratio × km/s over the line
	PowerDB   float64   `json:"power_db"`
	SecondsOn float64   `json:"seconds_on"`
	Switched  bool      `json:"switched"`
	Coords    *Coords   `json:"coords,omitempty"`
}

// Velocity is the radial velocity (km/s, radio convention) of a frequency in the
// spectrum: relative to the local standard of rest when the pointing is known.
func (s Spectrum) Velocity(hz float64) float64 {
	v := 299792.458 * (s.Rest - hz) / s.Rest
	if s.Coords != nil {
		v += s.Coords.VLSRCorr
	}
	return v
}

// Echo is one meteor echo.
type Echo struct {
	Start    time.Time `json:"start"`
	Freq     float64   `json:"freq"`
	Duration float64   `json:"duration"` // seconds
	PeakSNR  float64   `json:"peak_snr"` // dB over the median bin
	Doppler  float64   `json:"doppler"`  // Hz from the carrier, at the peak
	Long     bool      `json:"long"`     // cut at the longest an echo may last: likely interference
	Img      string    `json:"img"`      // base64: img_h rows (time) of img_w bytes (frequency), 0–255 for 0–40 dB
	ImgW     int       `json:"img_w"`
	ImgH     int       `json:"img_h"`
	ImgDT    float64   `json:"img_dt"` // seconds per row
}

// Carrier is one reading of a carrier's frequency and level.
type Carrier struct {
	T       time.Time `json:"t"`
	Freq    float64   `json:"freq"`
	Ref     bool      `json:"ref"`
	Offset  float64   `json:"offset"` // Hz from Freq
	LevelDB float64   `json:"level_db"`
	SNRDB   float64   `json:"snr_db"`
}

// Progress is a status line: the measurement is running.
type Progress struct {
	T        time.Time `json:"t"`
	Progress float64   `json:"progress"` // hydrogen: share of the current integration done
	NoiseDB  float64   `json:"noise_db"`
	Masked   int       `json:"masked"` // meteors: bins masked as steady carriers
	InEcho   bool      `json:"in_echo"`
}

// Sink receives the results (any may be nil).
type Sink struct {
	Spectrum func(Config, Spectrum)
	Echo     func(Config, Echo)
	Carriers func(Config, []Carrier) // the readings of one second, together
	Progress func(Config, Progress)
}

// ParseLine reads one line of diphy-soapy's output: a *Spectrum, *Echo,
// *Carrier or *Progress (nil for anything else, such as a log line).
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
	case "spectrum":
		v = &Spectrum{}
	case "echo":
		v = &Echo{}
	case "carrier":
		v = &Carrier{}
	case "status":
		v = &Progress{}
	default:
		return nil, nil
	}
	return v, json.Unmarshal(line, v)
}

// ---------------------------------------------------------------- the process

// Measurer runs diphy-soapy for one radio.
type Measurer struct {
	cfg  Config
	bin  string
	sink Sink

	mu     sync.Mutex
	st     sdr.Status
	cancel context.CancelFunc
	done   chan struct{}
}

// New prepares a measurement: bin is diphy-soapy.
func New(cfg Config, bin string, sink Sink) *Measurer {
	unit := map[string]string{Hydrogen: "spectra", Meteors: "echoes", Doppler: "readings"}[cfg.Measurement]
	lo, hi := cfg.Band()
	return &Measurer{cfg: cfg, bin: bin, sink: sink,
		st: sdr.Status{Name: cfg.Name, Driver: "diphy-soapy " + cfg.Measurement, State: "stopped", Unit: unit, Lo: lo, Hi: hi}}
}

func (m *Measurer) Config() Config { return m.cfg }

func (m *Measurer) Status() sdr.Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st
}

func (m *Measurer) set(f func(*sdr.Status)) {
	m.mu.Lock()
	f(&m.st)
	m.mu.Unlock()
}

// Start runs the measurement until Stop or ctx ends.
func (m *Measurer) Start(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return
	}
	ctx, m.cancel = context.WithCancel(ctx)
	m.done = make(chan struct{})
	go func() {
		defer close(m.done)
		m.loop(ctx)
	}()
}

// Stop ends the process and waits for it, so the radio is free when it returns.
func (m *Measurer) Stop() {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.cancel = nil
	m.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
	m.set(func(s *sdr.Status) { s.State, s.Error = "stopped", "" })
}

const (
	stallAfter = 60 * time.Second // no line for this long: the radio stopped, restart
	maxBackoff = 30 * time.Second
)

func (m *Measurer) loop(ctx context.Context) {
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := m.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			backoff = 2 * time.Second
		}
		msg := "the measurement exited"
		if err != nil {
			msg = err.Error()
		}
		slog.Warn("measurement stopped, restarting", "radio", m.cfg.Name, "err", msg, "in", backoff)
		m.set(func(s *sdr.Status) { s.State, s.Error = "backoff", msg; s.Restarts++ })
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (m *Measurer) runOnce(ctx context.Context) error {
	args, err := m.cfg.Command()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.bin, args...)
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
	m.set(func(s *sdr.Status) {
		s.State, s.Error = "starting", ""
		s.Command = m.bin + " " + strings.Join(args, " ")
	})
	if err := cmd.Start(); err != nil {
		return err
	}
	slog.Info("measurement started", "radio", m.cfg.Name, "measurement", m.cfg.Measurement, "args", m.cfg.SoapyArgs())

	var mu sync.Mutex
	var last []string
	alive := time.Now()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // its log: the last lines say why it stopped
		defer wg.Done()
		sc := bufio.NewScanner(errOut)
		for sc.Scan() {
			if line := strings.TrimSpace(sc.Text()); line != "" {
				slog.Debug("diphy-soapy", "radio", m.cfg.Name, "line", line)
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
		m.read(out, func() {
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
			mu.Unlock()
			if stalled {
				slog.Warn("nothing from the radio, restarting", "radio", m.cfg.Name)
				mu.Lock()
				last = append(last, "nothing from the radio for "+stallAfter.String())
				mu.Unlock()
				cancel()
			}
		}
	}
}

// read hands on every result; the readings of one second go together.
func (m *Measurer) read(r io.Reader, alive func()) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 256*1024), 4*1024*1024)
	var batch []Carrier
	flush := func() {
		if len(batch) > 0 && m.sink.Carriers != nil {
			m.sink.Carriers(m.cfg, batch)
		}
		batch = nil
	}
	for sc.Scan() {
		v, err := ParseLine(sc.Bytes())
		if err != nil {
			slog.Debug("unreadable line", "radio", m.cfg.Name, "err", err)
			continue
		}
		if v == nil {
			continue
		}
		alive()
		now := time.Now()
		result := true
		switch x := v.(type) {
		case *Spectrum:
			if m.sink.Spectrum != nil {
				m.sink.Spectrum(m.cfg, *x)
			}
		case *Echo:
			if m.sink.Echo != nil {
				m.sink.Echo(m.cfg, *x)
			}
		case *Carrier:
			if len(batch) > 0 && !batch[0].T.Equal(x.T) {
				flush()
			}
			batch = append(batch, *x)
			if len(batch) == len(m.cfg.Carriers)+map[bool]int{true: 1}[m.cfg.Ref > 0] {
				flush()
			}
		case *Progress:
			result = false
			if m.sink.Progress != nil {
				m.sink.Progress(m.cfg, *x)
			}
		}
		m.set(func(s *sdr.Status) {
			s.State, s.Error = "measuring", ""
			if result {
				s.LastRow = now
				s.Rows++
			}
		})
	}
	flush()
}
