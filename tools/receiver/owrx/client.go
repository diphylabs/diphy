// SPDX-License-Identifier: AGPL-3.0-or-later

package owrx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Tuning is what to listen to, for a client that is not a page.
type Tuning struct {
	FreqHz  float64 // the dial
	Mode    string  // nfm, usb …
	Decoder string  // fax, navtex … or ""
	Low     int     // the passband from the dial; both 0: the mode's own
	High    int
	Pick    int // where a text decoder listens in the passband (0: 1500 Hz)
	// Probe measures the noise beside the channel first, for Handler.Tuned.
	Probe bool
}

// Handler is told what the engine sends, one call at a time.
type Handler struct {
	// Tuned: the engine is on the frequency, with this passband (Hz from the dial).
	// noise is the level beside the channel (dB), when it was asked for. sound is
	// false for a decoder that reads the radio directly, so there is nothing to record.
	Tuned   func(low, high, noise float64, sound bool)
	Audio   func(pcm []byte, rate int) // 16-bit little endian, mono
	Level   func(db float64)           // the signal in the passband
	Decoded func(v map[string]any)     // a decoder's message
	Text    func(s string)             // what a text decoder prints
}

const (
	audioRate   = 12000 // as the page asks for (tools/receiver/web)
	hdAudioRate = 48000
	// silence: the engine sends the spectrum all the time, so nothing for this long
	// means the radio stopped.
	silence = 20 * time.Second
	// A look beside the channel: how long, and how much of it is left out while the
	// filters settle.
	probeFor    = 1200 * time.Millisecond
	probeSettle = 400 * time.Millisecond
)

type modeInfo struct {
	Modulation string   `json:"modulation"`
	Type       string   `json:"type"` // analog | digimode
	Underlying []string `json:"underlying"`
	IfRate     float64  `json:"ifRate"`
	Bandpass   *struct {
		Low  float64 `json:"low_cut"`
		High float64 `json:"high_cut"`
	} `json:"bandpass"`
}

// plan is how a tuning maps to the engine's modes.
type plan struct {
	mod       string
	low, high float64
	filter    bool // false: the decoder takes the radio's whole width, low to high of it
	sound     bool
}

func (t Tuning) plan(modes []modeInfo) (plan, error) {
	find := func(name string) *modeInfo {
		for i := range modes {
			if modes[i].Modulation == name {
				return &modes[i]
			}
		}
		return nil
	}
	p := plan{mod: t.Mode, sound: true}
	var m *modeInfo
	if t.Decoder != "" {
		m = find(t.Decoder)
		if m == nil || m.Type != "digimode" || len(m.Underlying) == 0 {
			return p, fmt.Errorf("the Receiver has no decoder %q", t.Decoder)
		}
		if !slices.Contains(m.Underlying, t.Mode) {
			p.mod = m.Underlying[0]
		}
	}
	under := find(p.mod)
	if p.mod == "empty" {
		p.sound = false
	} else if under == nil {
		return p, fmt.Errorf("the Receiver has no mode %q", p.mod)
	}
	if m == nil {
		m = under
	}
	bp, ifRate := m.Bandpass, m.IfRate
	if bp == nil && under != nil {
		bp = under.Bandpass
		ifRate = math.Max(ifRate, under.IfRate)
	}
	switch {
	case bp == nil:
		if ifRate <= 0 {
			ifRate = audioRate
		}
		p.low, p.high = -ifRate/2, ifRate/2
	case t.Low != 0 || t.High != 0:
		p.filter, p.low, p.high = true, float64(t.Low), float64(t.High)
	default:
		p.filter, p.low, p.high = true, bp.Low, bp.High
	}
	return p, nil
}

func (t Tuning) params(p plan, offset float64) map[string]any {
	pick := t.Pick
	if pick == 0 {
		pick = 1500
	}
	v := map[string]any{"mod": p.mod, "offset_freq": int(math.Round(offset)), "squelch_level": -150, "secondary_mod": false,
		"secondary_offset_freq": pick, "dmr_filter": 3, "audio_service_id": 0, "nr_enabled": false, "nr_threshold": 0,
		"low_cut": nil, "high_cut": nil}
	if p.filter {
		v["low_cut"], v["high_cut"] = p.low, p.high
	}
	if t.Decoder != "" {
		v["secondary_mod"] = t.Decoder
	}
	return v
}

// Listen connects to an OpenWebRX+ as a page would, tunes it and passes on what it
// sends until ctx ends (nil) or the connection does (why).
func Listen(ctx context.Context, addr string, t Tuning, h Handler) error {
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, "ws://"+addr+"/ws/", nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer conn.Close()
	err = (&session{conn: conn, t: t, h: h}).run()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

type session struct {
	conn *websocket.Conn
	t    Tuning
	h    Handler

	centre, rate float64
	modes        []modeInfo
	p            plan
	tuned        bool

	probes  []float64 // offsets still to look at
	since   time.Time // when the engine was put on the one it is on
	levels  []float64
	noise   float64
	probing bool
}

func (s *session) send(kind string, more map[string]any) error {
	m := map[string]any{"type": kind}
	for k, v := range more {
		m[k] = v
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return s.conn.WriteJSON(m)
}

func (s *session) run() error {
	if err := s.conn.WriteMessage(websocket.TextMessage, []byte("SERVER DE CLIENT client=diphy-booking type=receiver")); err != nil {
		return err
	}
	if err := s.send("connectionproperties", map[string]any{"params": map[string]any{"output_rate": audioRate, "hd_output_rate": hdAudioRate}}); err != nil {
		return err
	}
	last := time.Now() // samples came
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(silence))
		kind, msg, err := s.conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("the receiver stopped: %w", err)
		}
		if kind == websocket.BinaryMessage && len(msg) > 1 {
			last = time.Now()
			if !s.tuned || s.h.Audio == nil {
				continue
			}
			switch msg[0] {
			case 2:
				s.h.Audio(msg[1:], audioRate)
			case 4:
				s.h.Audio(msg[1:], hdAudioRate)
			}
			continue
		}
		if time.Since(last) > silence {
			return errors.New("the radio sends no samples")
		}
		if kind == websocket.TextMessage && len(msg) > 0 && msg[0] == '{' {
			if err := s.text(msg); err != nil {
				return err
			}
		}
	}
}

func (s *session) text(msg []byte) error {
	var m struct {
		Type   string          `json:"type"`
		Value  json.RawMessage `json:"value"`
		Reason string          `json:"reason"`
	}
	if json.Unmarshal(msg, &m) != nil {
		return nil
	}
	switch m.Type {
	case "config":
		var c struct {
			Centre *float64 `json:"center_freq"`
			Rate   *float64 `json:"samp_rate"`
		}
		_ = json.Unmarshal(m.Value, &c)
		if c.Centre != nil {
			s.centre = *c.Centre
		}
		if c.Rate != nil {
			s.rate = *c.Rate
		}
		return s.start()
	case "modes":
		if err := json.Unmarshal(m.Value, &s.modes); err != nil {
			return fmt.Errorf("the receiver's modes: %w", err)
		}
		return s.start()
	case "smeter":
		var v float64
		if json.Unmarshal(m.Value, &v) == nil {
			return s.level(10 * math.Log10(math.Max(v, 1e-20)))
		}
	case "secondary_demod":
		if !s.tuned {
			return nil
		}
		var v map[string]any
		var line string
		switch {
		case json.Unmarshal(m.Value, &v) == nil && v != nil:
			if s.h.Decoded != nil {
				s.h.Decoded(v)
			}
		case json.Unmarshal(m.Value, &line) == nil:
			if s.h.Text != nil {
				s.h.Text(line)
			}
		}
	case "sdr_error", "demodulator_error":
		var why string
		_ = json.Unmarshal(m.Value, &why)
		return fmt.Errorf("the receiver: %s", strings.TrimSpace(why))
	case "backoff":
		return fmt.Errorf("the receiver is busy: %s", m.Reason)
	}
	return nil
}

func (s *session) offset() float64 { return s.t.FreqHz - s.centre }

// start tunes once the engine has said where the radio is and which modes it has.
func (s *session) start() error {
	if s.tuned || s.probing || s.centre == 0 || s.rate == 0 || len(s.modes) == 0 {
		return nil
	}
	if math.Abs(s.offset()) > s.rate/2 {
		return fmt.Errorf("%.4f MHz is outside what the radio covers", s.t.FreqHz/1e6)
	}
	var err error
	if s.p, err = s.t.plan(s.modes); err != nil {
		return err
	}
	offset := s.offset()
	if s.t.Probe {
		// Two places on each side, a few passbands away, where there is room. The
		// quietest is the noise: a neighbour on the air does not count.
		w := math.Max(s.p.high-s.p.low, 1000)
		for _, k := range []float64{-7, -4, 4, 7} {
			if o := offset + k*w; math.Abs(o)+w < s.rate/2*0.9 {
				s.probes = append(s.probes, o)
			}
		}
		if len(s.probes) > 0 {
			s.probing, s.noise, offset = true, math.Inf(1), s.probes[0]
		}
	}
	if err := s.send("dspcontrol", map[string]any{"params": s.t.params(s.p, offset)}); err != nil {
		return err
	}
	if err := s.send("dspcontrol", map[string]any{"action": "start"}); err != nil {
		return err
	}
	s.since = time.Now()
	if !s.probing {
		s.ready(math.NaN())
	}
	return nil
}

func (s *session) ready(noise float64) {
	s.tuned, s.probing = true, false
	if s.h.Tuned != nil {
		s.h.Tuned(s.p.low, s.p.high, noise, s.p.sound)
	}
}

func (s *session) level(db float64) error {
	if !s.probing {
		if s.tuned && s.h.Level != nil {
			s.h.Level(db)
		}
		return nil
	}
	on := time.Since(s.since)
	if on >= probeSettle {
		s.levels = append(s.levels, db)
	}
	if on < probeFor || len(s.levels) == 0 {
		return nil
	}
	slices.Sort(s.levels)
	s.noise = math.Min(s.noise, s.levels[len(s.levels)/2])
	s.levels, s.probes = nil, s.probes[1:]
	next := s.offset()
	if len(s.probes) > 0 {
		next = s.probes[0]
	}
	s.since = time.Now()
	if err := s.send("dspcontrol", map[string]any{"params": map[string]any{"offset_freq": int(math.Round(next))}}); err != nil {
		return err
	}
	if len(s.probes) == 0 {
		s.ready(s.noise)
	}
	return nil
}
