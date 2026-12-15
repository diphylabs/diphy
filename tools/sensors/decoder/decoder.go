// SPDX-License-Identifier: AGPL-3.0-or-later

// Package decoder runs rtl_433 on one radio (over SoapySDR, so any radio with a
// SoapySDR module: RTL-SDR, HackRF, Airspy, SDRplay ...) and reads what it
// decodes: rtl_433 writes one JSON line per device message to stdout, and a
// statistics line every 15 s that says the radio still streams. rtl_433 is
// restarted with backoff when it exits (radio unplugged, radio host restarting)
// or stops reporting.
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

	"diphy/internal/core/ism"
	"diphy/internal/core/sdr"
)

// Reading is one message from a device, as rtl_433 decoded it.
type Reading struct {
	Model   string
	ID      string // the device's own id ("" when its protocol has none)
	Channel string // the channel switch some devices have
	Time    time.Time
	FreqHz  float64  // where it was heard (0: unknown)
	RSSI    *float64 // dB
	SNR     *float64 // dB
	Mod     string   // ASK | FSK
	Values  map[string]any
}

// Key is the device's entity key, shared with the Receiver's sensor decoder.
func (r Reading) Key() string { return ism.Key(r.Model, r.ID) }

// Name is how the device is called: its model and id.
func (r Reading) Name() string { return ism.Name(r.Model, r.ID) }

// meta are rtl_433's own fields: what the device reports is everything else.
var meta = map[string]bool{"time": true, "model": true, "id": true, "channel": true, "protocol": true, "mod": true,
	"freq": true, "freq1": true, "freq2": true, "rssi": true, "snr": true, "noise": true, "mic": true}

// Line is what one line of rtl_433's output is.
type Line int

const (
	Other   Line = iota // not JSON: a log line
	Data                // a device message
	Stats               // the statistics report (the heartbeat)
	Unknown             // JSON, but neither
)

// Parse reads one line of rtl_433's JSON output.
func Parse(line []byte) (Reading, Line) {
	var r Reading
	if len(line) == 0 || line[0] != '{' {
		return r, Other
	}
	var v map[string]any
	if json.Unmarshal(line, &v) != nil {
		return r, Other
	}
	if _, ok := v["enabled"]; ok && v["frames"] != nil {
		return r, Stats
	}
	model, _ := v["model"].(string)
	if model = strings.TrimSpace(model); model == "" {
		return r, Unknown
	}
	r.Model, r.ID, r.Channel = model, ism.ID(v["id"]), ism.ID(v["channel"])
	r.Mod, _ = v["mod"].(string)
	if s, ok := v["time"].(string); ok {
		if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 {
			r.Time = time.Unix(0, int64(f*1e9))
		}
	}
	if f, ok := v["freq"].(float64); ok && f > 0 { // MHz
		r.FreqHz = math.Round(f * 1e6)
	} else if f1, ok := v["freq1"].(float64); ok && f1 > 0 { // FSK: its two tones
		f2, _ := v["freq2"].(float64)
		r.FreqHz = math.Round((f1 + max(f2, f1)) / 2 * 1e6)
	}
	if f, ok := v["rssi"].(float64); ok && f != 0 {
		r.RSSI = &f
	}
	if f, ok := v["snr"].(float64); ok && f != 0 {
		r.SNR = &f
	}
	r.Values = map[string]any{}
	for k, x := range v {
		if meta[k] {
			continue
		}
		switch x.(type) {
		case string, float64, bool:
			r.Values[k] = x
		}
	}
	return r, Data
}

// Config is how rtl_433 runs on one radio.
type Config struct {
	Name           string    // radio name in Labs
	Kind           string    // rtlsdr | hackrf | diphysim ...
	Args           string    // SoapySDR device args
	Gain           string    // auto | dB | per stage: LNA=32,VGA=20
	SampleRate     int       // samples per second
	Freqs          []float64 // Hz; more than one: rtl_433 hops between them
	Hop            int       // seconds on each frequency when hopping
	PPM            int       // frequency correction
	DeviceSettings string    // driver settings, k=v,k=v (e.g. biastee=true)
}

// Key identifies the settings: decoders with equal keys run alike.
func (c Config) Key() string {
	return strings.Join([]string{c.Name, c.Kind, c.Args, c.Gain, strconv.Itoa(c.SampleRate), FormatFreqs(c.Freqs),
		strconv.Itoa(c.Hop), strconv.Itoa(c.PPM), c.DeviceSettings}, "|")
}

// SoapyArgs returns the device string rtl_433 opens: remote radios always
// stream over TCP (UDP needs the radio host to connect back, which NAT breaks).
func (c Config) SoapyArgs() string {
	a := c.Args
	if strings.Contains(a, "driver=remote") && !strings.Contains(a, "remote:prot=") {
		a += ",remote:prot=tcp"
	}
	return a
}

// Command returns rtl_433's arguments: the SoapySDR input, JSON on stdout with
// the time, level and protocol of each message in SI units, a statistics line
// every 15 s, and its log lines (why it stopped) on stdout too.
func (c Config) Command() ([]string, error) {
	if c.SampleRate < 200e3 || c.SampleRate > 20e6 {
		return nil, fmt.Errorf("sample rate %d: want 250k to 20M (250k or 1024k on an RTL-SDR, 2M on a HackRF)", c.SampleRate)
	}
	if len(c.Freqs) == 0 {
		return nil, errors.New("no frequency: want e.g. 433.92M")
	}
	args := []string{"-d", c.SoapyArgs()}
	g := strings.TrimSpace(c.Gain)
	switch {
	case g == "" || strings.EqualFold(g, "auto"):
	case strings.Contains(g, "="):
		var stages []string
		for _, kv := range strings.Split(g, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if _, err := strconv.ParseFloat(v, 64); !ok || k == "" || err != nil {
				return nil, fmt.Errorf("gain %q: want auto, a value in dB, or stages like LNA=32,VGA=20", c.Gain)
			}
			stages = append(stages, k+"="+v)
		}
		args = append(args, "-g", strings.Join(stages, ","))
	default:
		if _, err := strconv.ParseFloat(g, 64); err != nil {
			return nil, fmt.Errorf("gain %q: want auto, a value in dB, or stages like LNA=32,VGA=20", c.Gain)
		}
		args = append(args, "-g", g)
	}
	var settings []string
	for _, kv := range strings.Split(c.DeviceSettings, ",") {
		if kv = strings.TrimSpace(kv); kv == "" {
			continue
		}
		if !strings.Contains(kv, "=") {
			return nil, fmt.Errorf("device setting %q: want key=value", kv)
		}
		settings = append(settings, kv)
	}
	if len(settings) > 0 {
		args = append(args, "-t", strings.Join(settings, ","))
	}
	args = append(args, "-s", strconv.Itoa(c.SampleRate))
	for _, f := range c.Freqs {
		args = append(args, "-f", strconv.FormatInt(int64(math.Round(f)), 10))
	}
	if len(c.Freqs) > 1 {
		if c.Hop < 10 {
			return nil, fmt.Errorf("hop interval %d s: want 10 s or more", c.Hop)
		}
		args = append(args, "-H", strconv.Itoa(c.Hop))
	}
	if c.PPM != 0 {
		args = append(args, "-p", strconv.Itoa(c.PPM))
	}
	return append(args, "-F", "json", "-F", "log", "-M", "time:unix:usec", "-M", "level", "-M", "protocol",
		"-M", "stats:1:15", "-C", "si"), nil
}

// ParseHz reads a frequency or rate: "433.92M", "250k", "1.024M", "2000000".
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

// ParseFreqs reads a comma-separated list of frequencies ("433.92M,868.3M").
func ParseFreqs(s string) ([]float64, error) {
	var out []float64
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		f, err := ParseHz(p)
		if err != nil || f < 24e6 || f > 6e9 {
			return nil, fmt.Errorf("frequency %q: want e.g. 433.92M, 868.3M or 915M", p)
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, errors.New("no frequency: want e.g. 433.92M")
	}
	return out, nil
}

// FormatFreqs writes frequencies as MHz ("433.92M,868.3M").
func FormatFreqs(fs []float64) string {
	s := make([]string, len(fs))
	for i, f := range fs {
		s[i] = strconv.FormatFloat(f/1e6, 'f', -1, 64) + "M"
	}
	return strings.Join(s, ",")
}

// Decoder runs rtl_433 on one radio.
type Decoder struct {
	cfg  Config
	bin  string
	onRd func(Config, Reading)

	mu     sync.Mutex
	st     sdr.Status
	cancel context.CancelFunc
	done   chan struct{}
}

// New prepares a decoder; bin is the rtl_433 binary, onRd receives every reading.
func New(cfg Config, bin string, onRd func(Config, Reading)) *Decoder {
	return &Decoder{cfg: cfg, bin: bin, onRd: onRd,
		st: sdr.Status{Name: cfg.Name, Driver: "rtl_433", State: "stopped", Unit: "messages"}}
}

func (d *Decoder) Config() Config { return d.cfg }

func (d *Decoder) Status() sdr.Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st
}

func (d *Decoder) set(f func(*sdr.Status)) {
	d.mu.Lock()
	f(&d.st)
	d.mu.Unlock()
}

// Start runs rtl_433 until Stop or ctx ends.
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

// Stop ends rtl_433 and waits for it, so the radio is free when it returns.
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
	stallAfter = 60 * time.Second // no statistics line for this long: rtl_433 is stuck, restart it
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
		msg := "rtl_433 exited"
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
	cmd := exec.CommandContext(ctx, d.bin, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) } // lets rtl_433 close the stream
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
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
	slog.Info("decoder started", "radio", d.cfg.Name, "args", d.cfg.SoapyArgs(), "freqs", FormatFreqs(d.cfg.Freqs))

	// The last log lines say why rtl_433 stopped; a statistics line says the radio streams.
	var mu sync.Mutex
	var last []string
	alive := time.Now()
	logLine := func(line string) {
		slog.Debug("rtl_433", "radio", d.cfg.Name, "line", line)
		mu.Lock()
		if last = append(last, line); len(last) > 4 {
			last = last[1:]
		}
		mu.Unlock()
	}
	errDone := make(chan struct{})
	go func() {
		defer close(errDone)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if line := strings.TrimSpace(sc.Text()); line != "" && !strings.HasPrefix(line, "rtl_433 version") {
				logLine(line)
			}
		}
	}()
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		d.read(stdout, logLine, func() {
			mu.Lock()
			alive = time.Now()
			mu.Unlock()
		})
	}()
	exited := make(chan error, 1)
	go func() { <-errDone; <-outDone; exited <- cmd.Wait() }()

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
				slog.Warn("decoder stalled, restarting", "radio", d.cfg.Name)
				_ = cmd.Process.Kill()
			}
		}
	}
}

// read hands on every reading rtl_433 writes; stats lines keep it alive.
func (d *Decoder) read(r io.Reader, logLine func(string), alive func()) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		rd, kind := Parse(sc.Bytes())
		switch kind {
		case Other:
			if line := strings.TrimSpace(sc.Text()); line != "" {
				logLine(line)
			}
			continue
		case Stats:
			alive()
			d.set(func(s *sdr.Status) {
				if s.State == "starting" {
					s.State = "decoding"
				}
			})
			continue
		case Unknown:
			continue
		}
		alive()
		if rd.Time.IsZero() {
			rd.Time = time.Now()
		}
		d.set(func(s *sdr.Status) {
			s.State, s.Error = "decoding", ""
			s.LastRow = rd.Time
			s.Rows++
		})
		if d.onRd != nil {
			d.onRd(d.cfg, rd)
		}
	}
}

// Fields lists a reading's values in a stable order (for summaries and tests).
func (r Reading) Fields() []string {
	ks := make([]string, 0, len(r.Values))
	for k := range r.Values {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
