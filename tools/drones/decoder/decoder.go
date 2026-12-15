// SPDX-License-Identifier: AGPL-3.0-or-later

// Package decoder receives drone Remote ID on one radio: diphy-soapy (over
// SoapySDR, so any radio with a SoapySDR module that reaches 2.4 GHz, such as a
// HackRF) demodulates Bluetooth LE advertising on the advertising channels and
// prints every Remote ID advertisement with a good CRC as a JSON line. It is
// restarted with backoff when it exits (radio unplugged, radio host restarting)
// or falls silent.
package decoder

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"diphy/internal/core/sdr"
)

// Channels are the Bluetooth LE advertising channels and their frequencies.
var Channels = map[int]float64{37: 2402e6, 38: 2426e6, 39: 2480e6}

// Config is how one radio receives.
type Config struct {
	Name           string // radio name in Labs
	Kind           string // hackrf | diphysim ...
	Args           string // SoapySDR device args
	Gain           string // auto | dB | per stage: LNA=32,VGA=30
	SampleRate     int
	Channels       []int // advertising channels: 37, 38, 39
	Dwell          int   // seconds on each when there are several
	PPM            int
	DeviceSettings string // driver settings, k=v,k=v
	Lat, Lon       *float64
}

// Key identifies the settings: decoders with equal keys run alike.
func (c Config) Key() string {
	ch := make([]string, len(c.Channels))
	for i, x := range c.Channels {
		ch[i] = strconv.Itoa(x)
	}
	return strings.Join([]string{c.Name, c.Kind, c.Args, c.Gain, strconv.Itoa(c.SampleRate), strings.Join(ch, ","), strconv.Itoa(c.Dwell),
		strconv.Itoa(c.PPM), c.DeviceSettings, c.Location()}, "|")
}

// Location is the antenna position as "lat,lon" ("" when not set).
func (c Config) Location() string {
	if c.Lat == nil || c.Lon == nil {
		return ""
	}
	return strconv.FormatFloat(*c.Lat, 'f', -1, 64) + "," + strconv.FormatFloat(*c.Lon, 'f', -1, 64)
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
	if c.Kind == "rtlsdr" {
		return nil, errors.New("an RTL-SDR does not reach 2.4 GHz: give Drones a HackRF (or another radio that does)")
	}
	if c.SampleRate%1000000 != 0 || c.SampleRate < 2e6 || c.SampleRate > 20e6 {
		return nil, fmt.Errorf("sample rate %d: want a whole number of MS/s from 2M to 20M (4M is best)", c.SampleRate)
	}
	if len(c.Channels) == 0 {
		return nil, errors.New("channels: want 37, 38 or 39, or several, e.g. 37,38,39")
	}
	ch := make([]string, len(c.Channels))
	for i, x := range c.Channels {
		if _, ok := Channels[x]; !ok {
			return nil, fmt.Errorf("channel %d: the advertising channels are 37 (2402 MHz), 38 (2426 MHz) and 39 (2480 MHz)", x)
		}
		ch[i] = strconv.Itoa(x)
	}
	if c.Dwell < 1 || c.Dwell > 600 {
		return nil, fmt.Errorf("dwell %d s: want 1 to 600", c.Dwell)
	}
	args := []string{"ble", "--args", c.SoapyArgs(), "--rate", strconv.Itoa(c.SampleRate), "--channels", strings.Join(ch, ","),
		"--dwell", strconv.Itoa(c.Dwell)}
	g := strings.TrimSpace(c.Gain)
	bad := fmt.Errorf("gain %q: want auto, a value in dB, or stages like LNA=32,VGA=30", c.Gain)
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

// ParseHz reads a rate: "4M", "2000000".
func ParseHz(s string) (float64, error) {
	s = strings.TrimSpace(s)
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "M") || strings.HasSuffix(s, "m"):
		mult, s = 1e6, s[:len(s)-1]
	case strings.HasSuffix(s, "k") || strings.HasSuffix(s, "K"):
		mult, s = 1e3, s[:len(s)-1]
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || f <= 0 {
		return 0, fmt.Errorf("%q is not a rate", s)
	}
	return f * mult, nil
}

// ParseChannels reads "37" or "37,38,39".
func ParseChannels(s string) ([]int, error) {
	var out []int
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if _, ok := Channels[n]; err != nil || !ok {
			return nil, fmt.Errorf("channel %q: the advertising channels are 37, 38 and 39", p)
		}
		out = append(out, n)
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

// ---------------------------------------------------------------- what it prints

// Adv is one advertisement with Remote ID in it.
type Adv struct {
	T       time.Time `json:"t"`
	Ch      int       `json:"ch"`
	RSSI    float64   `json:"rssi"` // dBFS
	SNR     float64   `json:"snr"`  // dB above the channel's noise
	PDUType int       `json:"pdu_type"`
	TxAdd   int       `json:"txadd"` // 1: a random address
	AdvA    string    `json:"adva"`  // the advertiser's address, AA:BB:CC:DD:EE:FF
	RID     []struct {
		Counter int    `json:"counter"`
		Msg     string `json:"msg"` // 25 bytes, hex
	} `json:"rid"`
}

// Messages returns the Remote ID messages, as bytes.
func (a Adv) Messages() [][]byte {
	out := make([][]byte, 0, len(a.RID))
	for _, r := range a.RID {
		if b, err := hex.DecodeString(r.Msg); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// Status is a status line.
type Status struct {
	T       time.Time `json:"t"`
	Ch      int       `json:"ch"`
	Packets int64     `json:"packets"` // advertisements with a good CRC, any kind
	RID     int64     `json:"rid"`     // of them, Remote ID
	NoiseDB float64   `json:"noise_db"`
}

// ParseLine reads one line of diphy-soapy's output: an *Adv or a *Status (nil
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
	case "adv":
		v = &Adv{}
	case "status":
		v = &Status{}
	default:
		return nil, nil
	}
	return v, json.Unmarshal(line, v)
}

// ---------------------------------------------------------------- the process

// Decoder runs diphy-soapy ble for one radio.
type Decoder struct {
	cfg   Config
	bin   string
	onAdv func(Config, Adv)

	mu     sync.Mutex
	st     sdr.Status
	last   Status // the last status line
	cancel context.CancelFunc
	done   chan struct{}
}

// New prepares a decoder: bin is diphy-soapy, onAdv receives every Remote ID advertisement.
func New(cfg Config, bin string, onAdv func(Config, Adv)) *Decoder {
	lo, hi := Channels[cfg.Channels[0]]-1e6, Channels[cfg.Channels[0]]+1e6
	if len(cfg.Channels) > 1 {
		lo, hi = 2401e6, 2481e6
	}
	return &Decoder{cfg: cfg, bin: bin, onAdv: onAdv,
		st: sdr.Status{Name: cfg.Name, Driver: "diphy-soapy ble", State: "stopped", Unit: "Remote ID packets", Lo: lo, Hi: hi}}
}

func (d *Decoder) Config() Config { return d.cfg }

func (d *Decoder) Status() sdr.Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st
}

// Heard is the last status line: advertisements of any kind with a good CRC, and the channel.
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
	slog.Info("decoder started", "radio", d.cfg.Name, "args", d.cfg.SoapyArgs(), "channels", d.cfg.Channels)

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
		case *Adv:
			now := time.Now()
			d.set(func(s *sdr.Status) {
				s.State, s.Error = "decoding", ""
				s.LastRow = now
				s.Rows++
			})
			if d.onAdv != nil {
				d.onAdv(d.cfg, *x)
			}
		case *Status:
			d.mu.Lock()
			d.last = *x
			d.st.State, d.st.Error = "decoding", ""
			if lo, ok := Channels[x.Ch]; ok && len(d.cfg.Channels) > 1 {
				d.st.Lo, d.st.Hi = lo-1e6, lo+1e6
			}
			d.mu.Unlock()
		}
	}
}
