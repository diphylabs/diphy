// SPDX-License-Identifier: AGPL-3.0-or-later

// Package decoder runs AIS-catcher on one radio (over SoapyRemote) and reads
// what it decodes: AIS-catcher writes one JSON line per AIS message to stdout,
// and the decoder hands each message on. AIS-catcher is restarted with backoff
// when it exits (radio unplugged, radio host restarting) or stops reporting.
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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"diphy/internal/core/sdr"
)

// Message is one decoded AIS message (AIS-catcher's full JSON; the fields the tool uses).
type Message struct {
	Type        int      `json:"type"` // AIS message type: 1-3 class A position, 4 base station, 5 static, 18/19 class B, 21 aid to navigation, 24 class B static
	MMSI        uint32   `json:"mmsi"`
	Channel     string   `json:"channel"`     // A (161.975 MHz) or B (162.025 MHz)
	SignalPower *float64 `json:"signalpower"` // dB (relative)
	RxTime      float64  `json:"rxuxtime"`    // seconds since the epoch
	NMEA        []string `json:"nmea"`        // the message as received: !AIVDM sentences, one per part

	Status      *int     `json:"status"` // navigation status
	StatusText  string   `json:"status_text"`
	Speed       *float64 `json:"speed"`   // knots; 102.3 is not available
	Course      *float64 `json:"course"`  // degrees true; 360 is not available
	Heading     *int     `json:"heading"` // degrees true; 511 is not available
	Turn        *float64 `json:"turn"`    // degrees per minute; -128 is not available
	Lat         *float64 `json:"lat"`     // 91 is not available
	Lon         *float64 `json:"lon"`     // 181 is not available
	Accuracy    *bool    `json:"accuracy"`
	ShipName    string   `json:"shipname"`
	Name        string   `json:"name"` // aid to navigation
	Callsign    string   `json:"callsign"`
	IMO         *uint32  `json:"imo"`
	ShipType    *int     `json:"shiptype"`
	ShipTypeTxt string   `json:"shiptype_text"`
	AidType     *int     `json:"aid_type"`
	AidTypeTxt  string   `json:"aid_type_text"`
	ToBow       *int     `json:"to_bow"`
	ToStern     *int     `json:"to_stern"`
	ToPort      *int     `json:"to_port"`
	ToStarboard *int     `json:"to_starboard"`
	Draught     *float64 `json:"draught"` // m
	Destination string   `json:"destination"`
	Month       *int     `json:"month"` // ETA (message 5); also the date of a base station report (message 4)
	Day         *int     `json:"day"`
	Hour        *int     `json:"hour"`
	Minute      *int     `json:"minute"`
	PartNo      *int     `json:"partno"` // message 24: 0 = A (name), 1 = B (type, call sign, size)
}

// Position returns the reported position, if it has one.
func (m *Message) Position() (lat, lon float64, ok bool) {
	if m.Lat == nil || m.Lon == nil || math.Abs(*m.Lat) > 90 || math.Abs(*m.Lon) > 180 || (*m.Lat == 0 && *m.Lon == 0) {
		return 0, 0, false
	}
	return *m.Lat, *m.Lon, true
}

// SOG returns the speed over ground in knots, if known.
func (m *Message) SOG() *float64 {
	if m.Speed == nil || *m.Speed >= 102.2 || *m.Speed < 0 {
		return nil
	}
	return m.Speed
}

// COG returns the course over ground in degrees, if known.
func (m *Message) COG() *float64 {
	if m.Course == nil || *m.Course >= 360 || *m.Course < 0 {
		return nil
	}
	return m.Course
}

// TrueHeading returns the heading in degrees, if known.
func (m *Message) TrueHeading() *int {
	if m.Heading == nil || *m.Heading >= 360 || *m.Heading < 0 {
		return nil
	}
	return m.Heading
}

// ETA returns the estimated time of arrival of a static report (message 5) as
// "MM-DD HH:MM" UTC ("" when not given).
func (m *Message) ETA() string {
	if m.Type != 5 || m.Month == nil || m.Day == nil || m.Hour == nil || m.Minute == nil ||
		*m.Month < 1 || *m.Month > 12 || *m.Day < 1 || *m.Day > 31 {
		return ""
	}
	h, mi := *m.Hour, *m.Minute
	if h > 23 || mi > 59 {
		return fmt.Sprintf("%02d-%02d", *m.Month, *m.Day)
	}
	return fmt.Sprintf("%02d-%02d %02d:%02d", *m.Month, *m.Day, h, mi)
}

// Parse reads one line of AIS-catcher's JSON output (false for anything else).
func Parse(line []byte) (Message, bool) {
	var m Message
	if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &m) != nil || m.MMSI == 0 || m.Type == 0 {
		return m, false
	}
	return m, true
}

// Config is how AIS-catcher runs on one radio.
type Config struct {
	Name           string   // radio name in Labs
	Kind           string   // rtlsdr | hackrf | diphysim ...
	Args           string   // SoapySDR device args
	Gain           string   // auto | dB | per stage: LNA=40,VGA=30
	SampleRate     int      // samples per second
	PPM            int      // frequency correction
	DeviceSettings string   // driver settings, k=v,k=v (e.g. biastee=true)
	Lat, Lon       *float64 // receiver location: ranges and the map
}

// Simulated says a kind of radio is the built-in simulator: its ships are made up
// and never sent to vessel trackers.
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
	return strings.Join([]string{c.Name, c.Kind, c.Args, c.Gain, strconv.Itoa(c.SampleRate), strconv.Itoa(c.PPM), c.DeviceSettings, c.Location()}, "|")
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

// SampleRates are the rates AIS-catcher's decoder handles.
var SampleRates = []int{192000, 288000, 384000, 576000, 768000, 1152000, 1536000, 2304000, 3072000, 6144000, 12288000}

// gainElement is the gain stage a single dB value sets, per kind of radio.
var gainElement = map[string]string{"rtlsdr": "TUNER", "diphysim": "LNA", "airspy": "LNA", "sdrplay": "IFGR"}

// SoapyArgs returns the device string AIS-catcher opens: remote radios always
// stream over TCP (UDP needs the radio host to connect back, which NAT breaks).
func (c Config) SoapyArgs() string {
	a := c.Args
	if strings.Contains(a, "driver=remote") && !strings.Contains(a, "remote:prot=") {
		a += ",remote:prot=tcp"
	}
	return a
}

// Command returns AIS-catcher's arguments: the SoapySDR input, full JSON on
// stdout with the signal level, and statistics on stderr every 10 s.
func (c Config) Command() ([]string, error) {
	ok := false
	for _, r := range SampleRates {
		ok = ok || r == c.SampleRate
	}
	if !ok {
		return nil, fmt.Errorf("sample rate %d: AIS-catcher takes %s", c.SampleRate, rateList())
	}
	soapy := []string{"DEVICE", c.SoapyArgs()}
	g := strings.TrimSpace(c.Gain)
	switch {
	case g == "" || strings.EqualFold(g, "auto"):
		soapy = append(soapy, "AGC", "on")
	case strings.Contains(g, "="):
		var stages []string
		for _, kv := range strings.Split(g, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if _, err := strconv.ParseFloat(v, 64); !ok || k == "" || err != nil {
				return nil, fmt.Errorf("gain %q: want auto, a value in dB, or stages like LNA=32,VGA=40", c.Gain)
			}
			stages = append(stages, k+"="+v)
		}
		soapy = append(soapy, "AGC", "off", "GAIN", strings.Join(stages, ","))
	default:
		if _, err := strconv.ParseFloat(g, 64); err != nil {
			return nil, fmt.Errorf("gain %q: want auto, a value in dB, or stages like LNA=32,VGA=40", c.Gain)
		}
		el := gainElement[c.Kind]
		if el == "" {
			return nil, fmt.Errorf("gain %q: give the stages for a %s radio, e.g. LNA=32,VGA=40", c.Gain, c.Kind)
		}
		soapy = append(soapy, "AGC", "off", "GAIN", el+"="+g)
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
		soapy = append(soapy, "SETTING", strings.Join(settings, ","))
	}
	args := []string{"-d", "SOAPYSDR", "-s", strconv.Itoa(c.SampleRate)}
	if c.PPM != 0 {
		args = append(args, "-p", strconv.Itoa(c.PPM))
	}
	args = append(args, "-gu")
	args = append(args, soapy...)
	return append(args, "-o", "5", "-M", "DT", "-v", "10"), nil
}

func rateList() string {
	s := make([]string, len(SampleRates))
	for i, r := range SampleRates {
		s[i] = strconv.Itoa(r)
	}
	return strings.Join(s, ", ")
}

// Decoder runs AIS-catcher on one radio.
type Decoder struct {
	cfg   Config
	bin   string
	onMsg func(Config, Message)

	mu     sync.Mutex
	st     sdr.Status
	cancel context.CancelFunc
	done   chan struct{}
}

// New prepares a decoder; bin is the AIS-catcher binary, onMsg receives every message.
func New(cfg Config, bin string, onMsg func(Config, Message)) *Decoder {
	return &Decoder{cfg: cfg, bin: bin, onMsg: onMsg,
		st: sdr.Status{Name: cfg.Name, Driver: "AIS-catcher", State: "stopped", Unit: "messages"}}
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

// Start runs AIS-catcher until Stop or ctx ends.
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

// Stop ends AIS-catcher and waits for it, so the radio is free when it returns.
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
	stallAfter = 45 * time.Second // no statistics line for this long: AIS-catcher is stuck, restart it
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
		msg := "AIS-catcher exited"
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
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) } // lets AIS-catcher close the stream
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
	slog.Info("decoder started", "radio", d.cfg.Name, "args", d.cfg.SoapyArgs())

	// stderr: the statistics line every 10 s says the radio streams; the last
	// other lines say why AIS-catcher stopped.
	var mu sync.Mutex
	var last []string
	alive := time.Now()
	errDone := make(chan struct{})
	go func() {
		defer close(errDone)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			if strings.Contains(line, "msgs, rate:") {
				mu.Lock()
				alive = time.Now()
				mu.Unlock()
				d.set(func(s *sdr.Status) {
					if s.State == "starting" {
						s.State = "decoding"
					}
				})
				continue
			}
			slog.Debug("AIS-catcher", "radio", d.cfg.Name, "line", line)
			mu.Lock()
			if last = append(last, line); len(last) > 4 {
				last = last[1:]
			}
			mu.Unlock()
		}
	}()
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		d.read(stdout)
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

// read hands on every message AIS-catcher writes.
func (d *Decoder) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		m, ok := Parse(sc.Bytes())
		if !ok {
			continue
		}
		if m.RxTime == 0 {
			m.RxTime = float64(time.Now().UnixNano()) / 1e9
		}
		d.set(func(s *sdr.Status) {
			s.State, s.Error = "decoding", ""
			s.LastRow = time.Unix(0, int64(m.RxTime*1e9))
			s.Rows++
		})
		if d.onMsg != nil {
			d.onMsg(d.cfg, m)
		}
	}
}
