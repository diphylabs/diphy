// SPDX-License-Identifier: AGPL-3.0-or-later

// Package owrx drives OpenWebRX+ for the Receiver tool: it writes its settings
// (the radios Labs assigns, reached over SoapyRemote, with band presets) and runs
// it. Only OpenWebRX+'s receiver engine is used: its WebSocket, bridged by the
// tool; its own web pages are never exposed.
package owrx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Radio is a radio Labs assigned to the tool, with its settings there.
type Radio struct {
	Name     string
	Kind     string // rtlsdr | hackrf | diphysim ...
	Label    string
	Args     string // SoapySDR device args (driver=remote,remote=tcp://...,remote:driver=...,serial=...)
	Settings map[string]string
}

// Band is a preset offered as an OpenWebRX+ profile.
type Band struct {
	ID     string
	Name   string
	Centre float64 // Hz
	Start  float64 // Hz, the first tuned frequency
	Mode   string  // OpenWebRX+ modulation: wfm, nfm, am, usb, lsb ...
	Step   int     // tuning step (Hz)
	HF     bool    // below 30 MHz
}

// Bands are the presets every radio gets (after its own start profile).
var Bands = []Band{
	{ID: "fm", Name: "FM broadcast", Centre: 98e6, Start: 98e6, Mode: "wfm", Step: 100000},
	{ID: "air", Name: "Airband", Centre: 122.5e6, Start: 121.5e6, Mode: "am", Step: 25000},
	{ID: "2m", Name: "2 m amateur (APRS 144.800)", Centre: 145e6, Start: 144.8e6, Mode: "nfm", Step: 12500},
	{ID: "marine", Name: "Marine VHF", Centre: 156.8e6, Start: 156.8e6, Mode: "nfm", Step: 25000},
	{ID: "ais", Name: "AIS", Centre: 162e6, Start: 161.975e6, Mode: "nfm", Step: 25000},
	{ID: "70cm", Name: "70 cm amateur", Centre: 438.8e6, Start: 439.275e6, Mode: "nfm", Step: 12500},
	{ID: "pmr", Name: "PMR446", Centre: 446.1e6, Start: 446.00625e6, Mode: "nfm", Step: 12500},
	{ID: "ism433", Name: "ISM 433 MHz (sensors)", Centre: 433.92e6, Start: 433.92e6, Mode: "nfm", Step: 25000},
	{ID: "ism868", Name: "ISM 868 MHz (sensors)", Centre: 868.3e6, Start: 868.3e6, Mode: "nfm", Step: 25000},
	{ID: "cb", Name: "CB 27 MHz", Centre: 27.2e6, Start: 27.185e6, Mode: "am", Step: 10000, HF: true},
	{ID: "20m", Name: "20 m amateur (FT8 14.074)", Centre: 14.15e6, Start: 14.074e6, Mode: "usb", Step: 500, HF: true},
	{ID: "40m", Name: "40 m amateur (FT8 7.074)", Centre: 7.1e6, Start: 7.074e6, Mode: "usb", Step: 500, HF: true},
	{ID: "80m", Name: "80 m amateur", Centre: 3.65e6, Start: 3.7e6, Mode: "lsb", Step: 500, HF: true},
	{ID: "mw", Name: "Medium wave", Centre: 1.1e6, Start: 1.215e6, Mode: "am", Step: 9000, HF: true},
}

// Global is the receiver-wide part of the settings.
type Global struct {
	Lat, Lon *float64 // receiver location (bookmarks, distances); nil: unknown
}

var idRe = regexp.MustCompile(`[^a-z0-9_]`)

// SdrID is the OpenWebRX+ id of a Labs radio.
func SdrID(name string) string { return idRe.ReplaceAllString(strings.ToLower(name), "_") }

// Setting returns a radio setting or its default.
func (r Radio) Setting(key string) string {
	if v, ok := r.Settings[key]; ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return Default(key, r.Kind)
}

// soapyParts splits the Labs device args into what OpenWebRX+'s soapy_remote
// source wants: the server, the driver there, and the rest of the device string.
func soapyParts(args string) (remote, driver, device string) {
	var rest []string
	for _, kv := range strings.Split(args, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(kv), "=")
		switch k {
		case "", "driver", "remote:prot":
		case "remote":
			remote = v
		case "remote:driver":
			driver = v
		default:
			rest = append(rest, k+"="+v)
		}
	}
	rest = append(rest, "remote:prot=tcp") // UDP needs the server to reach us: NAT breaks it
	return remote, driver, strings.Join(rest, ",")
}

// Tuned builds the settings of an engine for one booking: the radio alone, on one
// frequency, beside its centre so the DC spike stays out of the passband.
func Tuned(r Radio, g Global, freq float64) ([]byte, error) {
	set := map[string]string{}
	for k, v := range r.Settings {
		set[k] = v
	}
	// The radio's own start frequency and mode are for the pages.
	set["freq"], set["mode"] = strconv.FormatFloat(freq, 'f', 0, 64), "usb"
	r.Settings = set
	sdr, err := sdrFor(r)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", r.Name, err)
	}
	rate, _ := parseHz(r.Setting("rate"))
	centre := math.Max(freq+rate/4, rate/2+100e3)
	sdr["profiles"] = ordered{{"start", profile("Booking", centre, freq, "usb", stepFor("usb"), rate)}}
	s := global(map[string]any{SdrID(r.Name): sdr}, g)
	s["allow_center_freq_changes"] = false
	s["fft_fps"] = 5 // nobody looks at the waterfall
	return json.MarshalIndent(s, "", "  ")
}

// Settings builds OpenWebRX+'s settings.json for the radios.
func Settings(radios []Radio, g Global) ([]byte, error) {
	sdrs := map[string]any{}
	for _, r := range radios {
		sdr, err := sdrFor(r)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		sdrs[SdrID(r.Name)] = sdr
	}
	return json.MarshalIndent(global(sdrs, g), "", "  ")
}

func global(sdrs map[string]any, g Global) map[string]any {
	gps := map[string]any{"lat": 0.0, "lon": 0.0}
	if g.Lat != nil && g.Lon != nil {
		gps = map[string]any{"lat": *g.Lat, "lon": *g.Lon}
	}
	return map[string]any{
		"version":       8,
		"receiver_name": "Diphy Labs",
		"receiver_gps":  gps,
		"sdrs":          sdrs,
		// The page decodes plain streams: float32 spectrum rows, int16 audio.
		"audio_compression": "none",
		"fft_compression":   "none",
		"fft_fps":           15,
		"fft_size":          4096,
		// Labs is the access control: anyone who can open the page may tune.
		"allow_center_freq_changes": true,
		"magic_key":                 "",
		"key_locked":                false,
		"allow_chat":                false,
		"allow_audio_recording":     true,
		"bot_ban_enabled":           false,
		"max_clients":               20,
		"max_clients_per_ip":        20,
		"session_timeout":           0,
		// No background decoding, reporting or online lookups unless asked for.
		"services_enabled":      false,
		"eibi_bookmarks_range":  0,
		"repeater_range":        0,
		"waterfall_auto_levels": map[string]any{"min": 3, "max": 10},
	}
}

func sdrFor(r Radio) (map[string]any, error) {
	remote, driver, device := soapyParts(r.Args)
	if remote == "" {
		return nil, fmt.Errorf("not on a radio host (args %q)", r.Args)
	}
	rate, err := parseHz(r.Setting("rate"))
	if err != nil || rate < 250e3 || rate > 20e6 {
		return nil, fmt.Errorf("sample rate %q: want e.g. 2.4M", r.Setting("rate"))
	}
	start, err := parseHz(r.Setting("freq"))
	if err != nil || start < 100e3 || start > 6e9 {
		return nil, fmt.Errorf("start frequency %q: want e.g. 98M or 145.5M", r.Setting("freq"))
	}
	mode := r.Setting("mode")
	if !validMode(mode) {
		return nil, fmt.Errorf("mode %q: want one of wfm, nfm, am, usb, lsb, cw", mode)
	}
	gain := r.Setting("gain")
	if gain != "auto" {
		if _, err := strconv.ParseFloat(gain, 64); err != nil && !strings.Contains(gain, "=") {
			return nil, fmt.Errorf("gain %q: want auto, a value in dB, or stages like LNA=32,VGA=20", gain)
		}
	}
	profiles := ordered{{"start", profile(homeName(start, mode), start, start, mode, stepFor(mode), rate)}}
	for _, b := range Bands { // HF too: a HackRF reaches 1 MHz, an RTL-SDR Blog V4 does HF
		c := b.Centre
		if math.Abs(b.Start-c) > 0.4*rate { // a narrower radio: centre on the start frequency
			c = b.Start
		}
		if c-rate/2 < 100e3 { // keep the span above 0 Hz
			c = rate/2 + 100e3
		}
		profiles = append(profiles, kv{b.ID, profile(b.Name, c, b.Start, b.Mode, b.Step, rate)})
	}
	sdr := map[string]any{
		"name":          r.Name,
		"type":          "soapy_remote",
		"remote":        remote,
		"remote_driver": driver,
		"device":        device,
		"rf_gain":       gainValue(gain),
		"always-on":     true, // the radio is the tool's while assigned: keep it streaming
		"profiles":      profiles,
	}
	return sdr, nil
}

// ordered is a JSON object that keeps its keys in order: OpenWebRX+ starts a
// radio on its first profile and lists them as written.
type ordered []kv

type kv struct {
	k string
	v any
}

func (o ordered) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, e := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(e.k)
		v, err := json.Marshal(e.v)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func profile(name string, centre, start float64, mode string, step int, rate float64) map[string]any {
	return map[string]any{
		"name":        name,
		"center_freq": int64(math.Round(centre)),
		"samp_rate":   int64(math.Round(rate)),
		"start_freq":  int64(math.Round(start)),
		"start_mod":   mode,
		"tuning_step": strconv.Itoa(step),
	}
}

func gainValue(g string) any {
	if v, err := strconv.ParseFloat(g, 64); err == nil {
		return v
	}
	return g // "auto" or stages "LNA=32,VGA=20"
}

func validMode(m string) bool {
	switch m {
	case "wfm", "nfm", "am", "usb", "lsb", "cw", "sam":
		return true
	}
	return false
}

func stepFor(mode string) int {
	switch mode {
	case "wfm":
		return 100000
	case "am":
		return 9000
	case "nfm":
		return 12500
	}
	return 500
}

func parseHz(s string) (float64, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	mul := 1.0
	switch {
	case strings.HasSuffix(s, "k"):
		mul, s = 1e3, s[:len(s)-1]
	case strings.HasSuffix(s, "m"):
		mul, s = 1e6, s[:len(s)-1]
	case strings.HasSuffix(s, "g"):
		mul, s = 1e9, s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(s, 64)
	return v * mul, err
}

// homeName names the start profile for visitors: where the operator set the radio
// to start, e.g. "Home: 98 MHz, wide FM".
func homeName(hz float64, mode string) string {
	names := map[string]string{"wfm": "wide FM", "nfm": "FM", "am": "AM", "usb": "USB", "lsb": "LSB", "cw": "CW", "sam": "synchronous AM"}
	return fmt.Sprintf("Home: %s MHz, %s", strconv.FormatFloat(hz/1e6, 'f', -1, 64), names[mode])
}
