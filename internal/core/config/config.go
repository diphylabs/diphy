// SPDX-License-Identifier: AGPL-3.0-or-later

// Package config loads process settings from the environment and the scanner
// definitions from a YAML file.
package config

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds server-wide settings, all overridable through environment variables.
type Config struct {
	HTTPAddr     string
	DatabaseURL  string
	ScannersFile string
	WebRoot      string // holds shell/, ui/ and tools/<tool>/web/

	// Signals: when on (the default), the Observatory tracks what it detects and
	// stores it as signals; only the signals someone picks go to the Labs record
	// (the Logbook). Off, the Observatory is a spectrum analyser only.
	Signals bool

	// Detection
	ThresholdDB   float64       // default dB above the estimated floor to call a bin "occupied"
	ConfirmHits   int           // detections needed before a candidate becomes a stored signal
	ConfirmWindow time.Duration // ...all within this long of the first one (bursty signals are caught rarely)
	InactiveAfter int           // consecutive missed sweeps before a signal is marked idle
	InactiveMin   time.Duration // ...and at least this long unseen (fast sweepers miss 3 sweeps in under a second)
	MinSNRDb      float64       // a candidate must reach this SNR once before it is stored
	PFA           float64       // target false-alarm probability per bin and look: raises the threshold when the noise is rough (few averages)

	IdentifyInterval time.Duration // automatic IQ identification: at most one capture per scanner per interval

	ObservationInterval time.Duration // min time between stored observations per signal
	SweepLogInterval    time.Duration // min time between stored sweep summaries per trace
	LiveWindow          time.Duration // signals last seen within this window are streamed to the UI
	TrackRetain         time.Duration // signals kept in memory for matching
	RetentionDays       int           // observations/sweeps older than this are purged (0 = keep)
	EventsRetentionDays int           // Labs events older than this are dropped (0 = keep)
}

func Load() Config {
	return Config{
		HTTPAddr:            Env("HTTP_ADDR", ":8080"),
		DatabaseURL:         Env("DATABASE_URL", "postgres://observatory:observatory@localhost:5432/observatory?sslmode=disable"),
		ScannersFile:        Env("SCANNERS_FILE", "config/scanners.yaml"),
		WebRoot:             Env("WEB_ROOT", "."),
		Signals:             envBool("OBSERVATORY_SIGNALS", true),
		ThresholdDB:         EnvFloat("DETECT_THRESHOLD_DB", 10),
		ConfirmHits:         int(EnvFloat("DETECT_CONFIRM_HITS", 2)),
		ConfirmWindow:       envDur("DETECT_CONFIRM_WINDOW", 10*time.Minute),
		InactiveAfter:       int(EnvFloat("DETECT_INACTIVE_AFTER", 3)),
		InactiveMin:         envDur("DETECT_INACTIVE_MIN", 15*time.Second),
		MinSNRDb:            EnvFloat("DETECT_MIN_SNR_DB", 15),
		PFA:                 EnvFloat("DETECT_PFA", 1e-9),
		IdentifyInterval:    envDur("IDENTIFY_INTERVAL", time.Minute),
		ObservationInterval: envDur("OBSERVATION_INTERVAL", 60*time.Second),
		SweepLogInterval:    envDur("SWEEP_LOG_INTERVAL", 60*time.Second),
		LiveWindow:          envDur("LIVE_WINDOW", time.Hour),
		TrackRetain:         envDur("TRACK_RETAIN", 7*24*time.Hour),
		RetentionDays:       int(EnvFloat("RETENTION_DAYS", 14)),
		EventsRetentionDays: int(EnvFloat("EVENTS_RETENTION_DAYS", 90)),
	}
}

// Env is the environment variable k, or def when it is unset or empty.
func Env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	switch strings.ToLower(Env(k, "")) {
	case "1", "true", "on", "yes":
		return true
	case "0", "false", "off", "no":
		return false
	}
	return def
}

// EnvFloat is the environment variable k as a number, or def when it is unset or not a number.
func EnvFloat(k string, def float64) float64 {
	if v, err := strconv.ParseFloat(Env(k, ""), 64); err == nil {
		return v
	}
	return def
}

// EnvInt is the environment variable k as a whole number, or def when it is unset or not one.
func EnvInt(k string, def int) int {
	if v, err := strconv.Atoi(Env(k, "")); err == nil {
		return v
	}
	return def
}

func envDur(k string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(Env(k, "")); err == nil {
		return v
	}
	return def
}

// ---------------------------------------------------------------- scanners

// Scanner describes one SDR (or the simulator) and how to sweep it.
type Scanner struct {
	Name    string `yaml:"name" json:"name"`
	Driver  string `yaml:"driver" json:"driver"` // rtlsdr | hackrf | simulator | soapy
	Enabled bool   `yaml:"enabled" json:"enabled"`
	Device  string `yaml:"device" json:"device"` // rtlsdr: index or serial; hackrf: serial

	// SoapySDR (driver soapy): a radio reached through SoapyRemote, swept and
	// captured with the diphy-soapy helper. Gain is "auto", dB, or "LNA=32,VGA=20".
	Soapy string `yaml:"soapy" json:"soapy,omitempty"` // device args: driver=remote,remote=tcp://host:55132,...
	Kind  string `yaml:"kind" json:"kind,omitempty"`   // the radio behind it: rtlsdr | hackrf | diphysim

	// RTL-SDR (rtl_power)
	Gain        string `yaml:"gain" json:"gain,omitempty"`               // tuner gain in dB; empty = automatic
	PPM         int    `yaml:"ppm" json:"ppm,omitempty"`                 // frequency correction
	Crop        string `yaml:"crop" json:"crop,omitempty"`               // e.g. "20%"
	Integration string `yaml:"integration" json:"integration,omitempty"` // -i, seconds
	Window      string `yaml:"window" json:"window,omitempty"`           // FFT window
	BiasTee     bool   `yaml:"bias_tee" json:"bias_tee,omitempty"`

	// HackRF (hackrf_sweep)
	LNAGain      int  `yaml:"lna_gain" json:"lna_gain,omitempty"`
	VGAGain      int  `yaml:"vga_gain" json:"vga_gain,omitempty"`
	Amp          bool `yaml:"amp" json:"amp,omitempty"`
	AntennaPower bool `yaml:"antenna_power" json:"antenna_power,omitempty"`

	ThresholdDB float64 `yaml:"threshold_db" json:"threshold_db,omitempty"` // overrides DETECT_THRESHOLD_DB

	// IQ identification: short captures of individual signals (rtl_sdr / hackrf_transfer)
	IQIdentify     bool      `yaml:"iq_identify" json:"iq_identify,omitempty"`         // capture new / unidentified signals automatically
	CaptureSeconds float64   `yaml:"capture_seconds" json:"capture_seconds,omitempty"` // default 1.5 s (RTL-SDR), 0.5 s (HackRF)
	CaptureArgs    []string  `yaml:"capture_args" json:"capture_args,omitempty"`       // extra arguments for the capture tool
	ExtraArgs      []string  `yaml:"extra_args" json:"extra_args,omitempty"`
	Segments       []Segment `yaml:"segments" json:"segments"`
}

// Segment is one frequency range swept by a scanner. With several segments the
// scanner cycles through them, spending Dwell on each, except for SoapySDR
// radios: diphy-soapy runs all segments of a scan plan in one process, as layers.
type Segment struct {
	Range          string   `yaml:"range" json:"range"` // "24M-1766M"
	Bin            string   `yaml:"bin" json:"bin"`     // "25k"
	Dwell          string   `yaml:"dwell" json:"dwell,omitempty"`
	DirectSampling bool     `yaml:"direct_sampling" json:"direct_sampling,omitempty"`
	ExtraArgs      []string `yaml:"extra_args" json:"extra_args,omitempty"`

	// Scan plan (SoapySDR radios). A segment with Revisit is a band layer, swept
	// once per Revisit between the hops of the segments without one; Band names
	// the services it was made for. Mask lists ranges another layer owns: this
	// segment's bins there are dropped.
	Revisit string       `yaml:"revisit" json:"revisit,omitempty"`
	Band    string       `yaml:"band" json:"band,omitempty"`
	Mask    [][2]float64 `yaml:"-" json:"mask,omitempty"`

	Lo         float64       `yaml:"-" json:"lo"`
	Hi         float64       `yaml:"-" json:"hi"`
	BinHz      float64       `yaml:"-" json:"bin_hz"`
	DwellDur   time.Duration `yaml:"-" json:"-"`
	RevisitDur time.Duration `yaml:"-" json:"-"`
}

type scannersFile struct {
	Scanners []Scanner `yaml:"scanners"`
}

// LoadScanners reads the YAML scanner file. ${VAR} and ${VAR:-default} are
// expanded from the environment before parsing.
func LoadScanners(path string) ([]Scanner, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f scannersFile
	if err := yaml.Unmarshal([]byte(expandEnv(string(raw))), &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seen := map[string]bool{}
	for i := range f.Scanners {
		s := &f.Scanners[i]
		if s.Name == "" {
			return nil, fmt.Errorf("scanner #%d has no name", i+1)
		}
		if seen[s.Name] {
			return nil, fmt.Errorf("duplicate scanner name %q", s.Name)
		}
		seen[s.Name] = true
		if err := s.Normalize(); err != nil {
			return nil, fmt.Errorf("scanner %q: %w", s.Name, err)
		}
	}
	return f.Scanners, nil
}

// Normalize validates the scanner and parses its segment ranges.
func (s *Scanner) Normalize() error {
	switch s.Driver {
	case "rtlsdr", "hackrf", "simulator":
	case "soapy":
		if s.Soapy == "" {
			return fmt.Errorf("driver soapy needs soapy device args")
		}
	default:
		return fmt.Errorf("unknown driver %q (want rtlsdr, hackrf, soapy or simulator)", s.Driver)
	}
	if len(s.Segments) == 0 {
		return fmt.Errorf("no segments")
	}
	for i := range s.Segments {
		g := &s.Segments[i]
		lo, hi, ok := strings.Cut(g.Range, "-")
		if !ok {
			return fmt.Errorf("segment %d: range %q must look like 24M-1766M", i+1, g.Range)
		}
		var err error
		if g.Lo, err = ParseFreq(lo); err != nil {
			return fmt.Errorf("segment %d: %w", i+1, err)
		}
		if g.Hi, err = ParseFreq(hi); err != nil {
			return fmt.Errorf("segment %d: %w", i+1, err)
		}
		if g.Hi <= g.Lo {
			return fmt.Errorf("segment %d: empty range %q", i+1, g.Range)
		}
		if g.BinHz, err = ParseFreq(g.Bin); err != nil {
			return fmt.Errorf("segment %d: bin: %w", i+1, err)
		}
		if g.Dwell != "" {
			if g.DwellDur, err = time.ParseDuration(g.Dwell); err != nil {
				return fmt.Errorf("segment %d: dwell: %w", i+1, err)
			}
		}
		if g.Revisit != "" {
			if g.RevisitDur, err = time.ParseDuration(g.Revisit); err != nil {
				return fmt.Errorf("segment %d: revisit: %w", i+1, err)
			}
		}
		if len(s.Segments) > 1 && g.DwellDur <= 0 {
			g.DwellDur = time.Minute
		}
	}
	return nil
}

// Hardware is the kind of radio: the driver, or for SoapySDR radios the device behind it.
func (s *Scanner) Hardware() string {
	if s.Driver == "soapy" {
		return s.Kind
	}
	return s.Driver
}

// Range returns the lowest and highest frequency covered by any segment.
func (s *Scanner) Range() (lo, hi float64) {
	for i, g := range s.Segments {
		if i == 0 || g.Lo < lo {
			lo = g.Lo
		}
		if g.Hi > hi {
			hi = g.Hi
		}
	}
	return
}

var freqRe = regexp.MustCompile(`(?i)^\s*([0-9]*\.?[0-9]+(?:e[+-]?[0-9]+)?)\s*([kmg]?)(?:hz)?\s*$`)

// ParseFreq parses "500k", "24M", "1.766G" or plain Hz.
func ParseFreq(s string) (float64, error) {
	m := freqRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("bad frequency %q", s)
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, fmt.Errorf("bad frequency %q", s)
	}
	switch strings.ToLower(m[2]) {
	case "k":
		v *= 1e3
	case "m":
		v *= 1e6
	case "g":
		v *= 1e9
	}
	return v, nil
}

var envRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

func expandEnv(s string) string {
	return envRe.ReplaceAllStringFunc(s, func(m string) string {
		p := envRe.FindStringSubmatch(m)
		if v, ok := os.LookupEnv(p[1]); ok && v != "" {
			return v
		}
		return p[2]
	})
}
