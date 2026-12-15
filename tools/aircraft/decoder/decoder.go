// SPDX-License-Identifier: AGPL-3.0-or-later

// Package decoder runs dump1090-fa on one radio (over SoapyRemote) and reads
// what it decodes: dump1090 writes aircraft.json every second into a private
// directory, and the decoder hands each new snapshot on. dump1090 is restarted
// with backoff when it exits (radio unplugged, radio host restarting) or stalls.
package decoder

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"diphy/internal/core/sdr"
)

// Snapshot is dump1090's aircraft.json.
type Snapshot struct {
	Now      float64    `json:"now"`      // seconds since the epoch
	Messages int64      `json:"messages"` // decoded since start
	Aircraft []Aircraft `json:"aircraft"`
}

// Aircraft is one entry of aircraft.json (the fields the tool uses).
type Aircraft struct {
	Hex       string   `json:"hex"`  // ICAO address; "~" prefix for non-ICAO (TIS-B)
	Type      string   `json:"type"` // adsb_icao, mode_s, tisb_icao, ...
	Flight    string   `json:"flight"`
	AltBaro   Alt      `json:"alt_baro"`
	AltGeom   *int     `json:"alt_geom"`
	GS        *float64 `json:"gs"`
	Track     *float64 `json:"track"`
	BaroRate  *int     `json:"baro_rate"`
	GeomRate  *int     `json:"geom_rate"`
	Squawk    string   `json:"squawk"`
	Emergency string   `json:"emergency"`
	Category  string   `json:"category"`
	Lat       *float64 `json:"lat"`
	Lon       *float64 `json:"lon"`
	SeenPos   *float64 `json:"seen_pos"` // seconds since the position was received
	NavAlt    *int     `json:"nav_altitude_mcp"`
	NavQNH    *float64 `json:"nav_qnh"`
	Messages  int64    `json:"messages"`
	Seen      float64  `json:"seen"` // seconds since anything was received
	RSSI      float64  `json:"rssi"` // dBFS, recent average
}

// Alt is a barometric altitude: feet, or on the ground ("ground" in the JSON).
type Alt struct {
	Ft     *int
	Ground bool
}

func (a *Alt) UnmarshalJSON(b []byte) error {
	if string(b) == `"ground"` {
		a.Ground = true
		return nil
	}
	if string(b) == "null" {
		return nil
	}
	var v float64
	if err := json.Unmarshal(b, &v); err != nil {
		return nil // anything else: unknown
	}
	ft := int(v)
	a.Ft = &ft
	return nil
}

func (a Alt) MarshalJSON() ([]byte, error) {
	switch {
	case a.Ground:
		return []byte(`"ground"`), nil
	case a.Ft != nil:
		return []byte(strconv.Itoa(*a.Ft)), nil
	}
	return []byte("null"), nil
}

// Config is how dump1090 runs on one radio.
type Config struct {
	Name           string   // radio name in Labs
	Kind           string   // rtlsdr | hackrf | diphysim ...
	Args           string   // SoapySDR device args
	Gain           string   // max | auto | dB | per stage: LNA=40,VGA=30,AMP=0
	Adaptive       bool     // dump1090 adjusts the gain for the best dynamic range
	DeviceSettings string   // driver settings, k=v,k=v (e.g. biastee=true)
	Lat, Lon       *float64 // receiver location: local position decoding and ranges
	BeastPort      int      // Beast output on 127.0.0.1 (0: none); not part of Key, it is picked at each start
}

// Simulated reports whether a kind of radio is the simulator, whose aircraft are
// made up: they never leave the station.
func Simulated(kind string) bool { return kind == "diphysim" }

// Location formats the receiver location ("" when unknown).
func (c Config) Location() string {
	if c.Lat == nil || c.Lon == nil {
		return ""
	}
	return fmt.Sprintf("%.5f,%.5f", *c.Lat, *c.Lon)
}

// Key identifies the settings: decoders with equal keys run alike.
func (c Config) Key() string {
	return strings.Join([]string{c.Name, c.Kind, c.Args, c.Gain, strconv.FormatBool(c.Adaptive), c.DeviceSettings, c.Location()}, "|")
}

// ParseLocation reads "lat,lon" in decimal degrees ("" is no location).
func ParseLocation(s string) (lat, lon *float64, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil, nil
	}
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return nil, nil, fmt.Errorf("location %q: want latitude,longitude", s)
	}
	la, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lo, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil || la < -90 || la > 90 || lo < -180 || lo > 180 {
		return nil, nil, fmt.Errorf("location %q: want latitude,longitude in degrees, e.g. 52.31,4.77", s)
	}
	return &la, &lo, nil
}

// SoapyArgs returns the device string dump1090 opens: remote radios always
// stream over TCP (UDP needs the radio host to connect back, which NAT breaks).
func (c Config) SoapyArgs() string {
	a := c.Args
	if strings.Contains(a, "driver=remote") && !strings.Contains(a, "remote:prot=") {
		a += ",remote:prot=tcp"
	}
	return a
}

// Command returns dump1090's arguments, writing its JSON into dir.
func (c Config) Command(dir string) ([]string, error) {
	args := []string{"--device-type", "soapy", "--device", c.SoapyArgs(),
		"--write-json", dir, "--write-json-every", "1", "--json-location-accuracy", "2", "--fix", "--quiet"}
	if c.Lat != nil && c.Lon != nil {
		args = append(args, "--lat", strconv.FormatFloat(*c.Lat, 'f', 5, 64), "--lon", strconv.FormatFloat(*c.Lon, 'f', 5, 64))
	}
	g := strings.TrimSpace(c.Gain)
	switch {
	case g == "" || strings.EqualFold(g, "max"):
		// dump1090's default: the radio's maximum gain
	case strings.EqualFold(g, "auto"):
		args = append(args, "--enable-agc")
	case strings.Contains(g, "="):
		for _, kv := range strings.Split(g, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
			if _, err := strconv.ParseFloat(strings.TrimSpace(v), 64); !ok || k == "" || err != nil {
				return nil, fmt.Errorf("gain %q: want max, auto, a value in dB, or stages like LNA=40,VGA=30", c.Gain)
			}
			args = append(args, "--gain-element", strings.TrimSpace(k)+":"+strings.TrimSpace(v))
		}
	default:
		if _, err := strconv.ParseFloat(g, 64); err != nil {
			return nil, fmt.Errorf("gain %q: want max, auto, a value in dB, or stages like LNA=40,VGA=30", c.Gain)
		}
		args = append(args, "--gain", g)
	}
	if c.Adaptive {
		args = append(args, "--adaptive-range")
	}
	if c.BeastPort > 0 { // Beast output only, and only for this container
		args = append(args, "--net", "--net-bind-address", "127.0.0.1", "--net-bo-port", strconv.Itoa(c.BeastPort),
			"--net-ri-port", "0", "--net-ro-port", "0", "--net-sbs-port", "0", "--net-bi-port", "0")
	}
	for _, kv := range strings.Split(c.DeviceSettings, ",") {
		if kv = strings.TrimSpace(kv); kv == "" {
			continue
		}
		if !strings.Contains(kv, "=") {
			return nil, fmt.Errorf("device setting %q: want key=value", kv)
		}
		args = append(args, "--device-setting", kv)
	}
	return args, nil
}

// Decoder runs dump1090 on one radio.
type Decoder struct {
	cfg    Config
	bin    string
	onSnap func(Config, Snapshot)

	mu     sync.Mutex
	st     sdr.Status
	cancel context.CancelFunc
	done   chan struct{}
}

// New prepares a decoder; bin is the dump1090 binary, onSnap receives every new snapshot.
func New(cfg Config, bin string, onSnap func(Config, Snapshot)) *Decoder {
	return &Decoder{cfg: cfg, bin: bin, onSnap: onSnap,
		st: sdr.Status{Name: cfg.Name, Driver: "dump1090", State: "stopped", Unit: "messages"}}
}

func (d *Decoder) Config() Config { return d.cfg }

func (d *Decoder) Status() sdr.Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st
}

func (d *Decoder) Running() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cancel != nil
}

func (d *Decoder) set(f func(*sdr.Status)) {
	d.mu.Lock()
	f(&d.st)
	d.mu.Unlock()
}

// Start runs dump1090 until Stop or ctx ends.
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

// Stop ends dump1090 and waits for it, so the radio is free when it returns.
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
	stallAfter = 15 * time.Second // no new aircraft.json for this long: dump1090 is stuck, restart it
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
		msg := "dump1090 exited"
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
	dir, err := os.MkdirTemp("", "dump1090-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	args, err := d.cfg.Command(dir)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, d.bin, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) } // lets dump1090 close the stream
	cmd.WaitDelay = 5 * time.Second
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
	slog.Info("decoder started", "radio", d.cfg.Name, "args", d.cfg.SoapyArgs())

	// Keep dump1090's last words: they say why it stopped.
	var lastMu sync.Mutex
	var last []string
	logDone := make(chan struct{})
	go func() {
		defer close(logDone)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			slog.Debug("dump1090", "radio", d.cfg.Name, "line", line)
			lastMu.Lock()
			if last = append(last, line); len(last) > 4 {
				last = last[1:]
			}
			lastMu.Unlock()
		}
	}()
	exited := make(chan error, 1)
	go func() { <-logDone; exited <- cmd.Wait() }()

	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	var lastNow float64
	lastNew := time.Now()
	for {
		select {
		case err := <-exited:
			lastMu.Lock()
			why := strings.Join(last, " · ")
			lastMu.Unlock()
			if why == "" && err != nil {
				why = err.Error()
			}
			if why == "" {
				return nil
			}
			return errors.New(why)
		case <-tk.C:
		}
		snap, err := readSnapshot(filepath.Join(dir, "aircraft.json"))
		if err != nil || snap.Now <= lastNow {
			if time.Since(lastNew) > stallAfter {
				slog.Warn("decoder stalled, restarting", "radio", d.cfg.Name)
				_ = cmd.Process.Kill()
			}
			continue
		}
		lastNow, lastNew = snap.Now, time.Now()
		d.set(func(s *sdr.Status) {
			s.State, s.Error = "decoding", ""
			s.LastRow = time.Unix(0, int64(snap.Now*1e9))
			s.Rows = snap.Messages
		})
		if d.onSnap != nil {
			d.onSnap(d.cfg, snap)
		}
	}
}

func readSnapshot(path string) (Snapshot, error) {
	var s Snapshot
	raw, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(raw, &s)
	return s, err
}
