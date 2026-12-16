// SPDX-License-Identifier: AGPL-3.0-or-later

package recordings

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
)

// Listening to a recording: the IQ demodulated to sound, as a short WAV (16 bit,
// mono), for the analogue modes a person can hear. Wide FM is de-emphasised (50 µs,
// as in Europe) and played as mono (left and right together).

// Modes are the ways a recording can be heard.
var Modes = []string{"wfm", "nfm", "am", "usb", "lsb"}

// audioRate is the rate of the sound, near enough: the decimations are whole numbers,
// and the WAV says the rate it is.
const audioRate = 32000

// lowpass is a windowed-sinc FIR (Blackman), cutoff fc at rate fs, unit gain.
func lowpass(n int, fc, fs float64) []float64 {
	h := make([]float64, n)
	m := float64(n - 1)
	sum := 0.0
	for i := range h {
		x := float64(i) - m/2
		v := 2 * fc / fs
		if x != 0 {
			v = math.Sin(2*math.Pi*fc/fs*x) / (math.Pi * x)
		}
		h[i] = v * (0.42 - 0.5*math.Cos(2*math.Pi*float64(i)/m) + 0.08*math.Cos(4*math.Pi*float64(i)/m))
		sum += h[i]
	}
	for i := range h {
		h[i] /= sum
	}
	return h
}

// decimate filters x with h and keeps every d-th sample.
func decimate(x []complex64, h []float64, d int) []complex64 {
	out := make([]complex64, 0, len(x)/d+1)
	for i := len(h); i < len(x); i += d {
		var re, im float64
		for k, c := range h {
			v := x[i-k]
			re += float64(real(v)) * c
			im += float64(imag(v)) * c
		}
		out = append(out, complex(float32(re), float32(im)))
	}
	return out
}

func decimateReal(x []float64, h []float64, d int) []float64 {
	out := make([]float64, 0, len(x)/d+1)
	for i := len(h); i < len(x); i += d {
		var acc float64
		for k, c := range h {
			acc += x[i-k] * c
		}
		out = append(out, acc)
	}
	return out
}

// audioMeta is what demodulating needs from a recording's metadata.
type audioMeta struct {
	Global struct {
		Datatype string  `json:"core:datatype"`
		Rate     float64 `json:"core:sample_rate"`
	} `json:"global"`
	Captures []struct {
		Freq float64 `json:"core:frequency"`
	} `json:"captures"`
	Annotations []struct {
		Center float64 `json:"diphy:center_hz"`
		Bw     float64 `json:"diphy:bandwidth_hz"`
	} `json:"annotations"`
}

// ErrMode is returned for a mode Audio does not know.
var ErrMode = errors.New("a recording is heard as wfm, nfm, am, usb or lsb")

// Audio writes recording name, demodulated in mode, as a WAV to w.
func (s *Store) Audio(w io.Writer, name, mode string) error {
	if !slices.Contains(Modes, mode) {
		return ErrMode
	}
	raw, err := os.ReadFile(filepath.Join(s.Dir, name+".sigmf-meta"))
	if err != nil {
		return err
	}
	var m audioMeta
	if err := json.Unmarshal(raw, &m); err != nil || m.Global.Rate <= 0 || len(m.Captures) == 0 {
		return errors.New("unreadable metadata")
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, name+".sigmf-data"))
	if err != nil {
		return err
	}
	center, bw := m.Captures[0].Freq, 0.0
	if len(m.Annotations) > 0 {
		if m.Annotations[0].Center > 0 {
			center = m.Annotations[0].Center
		}
		bw = m.Annotations[0].Bw
	}
	pcm, rate := demodulate(data, m.Global.Datatype, m.Global.Rate, center-m.Captures[0].Freq, bw, mode)
	return writeWAV(w, pcm, rate)
}

// demodulate turns 8 bit IQ (ci8 or cu8) at rate fs into sound at about audioRate:
// the signal offset Hz from the tuning, bw wide (0: not known), heard in mode. It
// returns the sound and its rate.
func demodulate(data []byte, datatype string, fs, offset, bw float64, mode string) ([]float64, int) {
	n := len(data) / 2
	iq := make([]complex64, n)
	bias := 0.0
	if datatype == "cu8" {
		bias = 127.5
	}
	// The signal is moved to 0 Hz. For SSB that is the middle of the voice, 1.5 kHz
	// from the carrier, which is below the voice (USB) or above it (LSB).
	shift := offset
	ssb := min(max(bw, 2700), 4000) / 2
	switch mode {
	case "usb":
		shift = offset - ssb + 1500
	case "lsb":
		shift = offset + ssb - 1500
	}
	step := -2 * math.Pi * shift / fs
	for i := 0; i < n; i++ {
		var re, im float64
		if datatype == "cu8" {
			re, im = (float64(data[2*i])-bias)/128, (float64(data[2*i+1])-bias)/128
		} else {
			re, im = float64(int8(data[2*i]))/128, float64(int8(data[2*i+1]))/128
		}
		s, c := math.Sincos(step * float64(i))
		iq[i] = complex(float32(re*c-im*s), float32(re*s+im*c))
	}
	// The channel: wide FM about 240 kHz, the rest about 48 kHz.
	chRate, half := 48000.0, 0.0
	switch mode {
	case "wfm":
		chRate, half = 240000, 100e3
	case "nfm":
		half = min(max(bw/2, 6e3), 15e3)
	case "am":
		half = min(max(bw/2, 3e3), 10e3)
	case "usb", "lsb":
		half = 1500 // around the voice's middle, after the shift: 0–3 kHz
	}
	d1 := max(1, int(fs/chRate))
	fs1 := fs / float64(d1)
	ch := decimate(iq, lowpass(129, half, fs), d1)
	snd := make([]float64, len(ch))
	switch mode {
	case "wfm", "nfm":
		for i := 1; i < len(ch); i++ {
			p := complex128(ch[i]) * complex(float64(real(ch[i-1])), -float64(imag(ch[i-1])))
			snd[i] = math.Atan2(imag(p), real(p))
		}
		if mode == "wfm" {
			a := math.Exp(-1 / (fs1 * 50e-6))
			y := 0.0
			for i := range snd {
				y = (1-a)*snd[i] + a*y
				snd[i] = y
			}
		}
	case "am":
		for i, v := range ch {
			snd[i] = math.Hypot(float64(real(v)), float64(imag(v)))
		}
	case "usb", "lsb": // the voice back up to 0–3 kHz (LSB mirrored first), then its real part
		s1 := 2 * math.Pi * 1500 / fs1
		for i, v := range ch {
			re, im := float64(real(v)), float64(imag(v))
			if mode == "lsb" {
				im = -im
			}
			s, c := math.Sincos(s1 * float64(i))
			snd[i] = re*c - im*s
		}
	}
	// Take out what does not move (a carrier, an offset), then down to about audioRate.
	var mean float64
	for _, v := range snd {
		mean += v
	}
	if len(snd) > 0 {
		mean /= float64(len(snd))
	}
	for i := range snd {
		snd[i] -= mean
	}
	d2 := max(1, int(math.Round(fs1/audioRate)))
	top := 15e3
	if mode != "wfm" {
		top = 4e3
	}
	return decimateReal(snd, lowpass(127, min(top, fs1/float64(d2)/2*0.9), fs1), d2), int(math.Round(fs1 / float64(d2)))
}

// writeWAV writes pcm (any level) as 16 bit mono at rate, its peak at -1 dBFS.
func writeWAV(w io.Writer, pcm []float64, rate int) error {
	peak := 0.0
	for _, v := range pcm {
		peak = max(peak, math.Abs(v))
	}
	g := 0.0
	if peak > 0 {
		g = 0.89 / peak
	}
	buf := make([]byte, 44+2*len(pcm))
	copy(buf[0:], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:], uint32(36+2*len(pcm)))
	copy(buf[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(buf[16:], 16)
	binary.LittleEndian.PutUint16(buf[20:], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:], 1) // mono
	binary.LittleEndian.PutUint32(buf[24:], uint32(rate))
	binary.LittleEndian.PutUint32(buf[28:], uint32(rate*2))
	binary.LittleEndian.PutUint16(buf[32:], 2)
	binary.LittleEndian.PutUint16(buf[34:], 16)
	copy(buf[36:], "data")
	binary.LittleEndian.PutUint32(buf[40:], uint32(2*len(pcm)))
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(buf[44+2*i:], uint16(int16(math.Round(v*g*32767))))
	}
	_, err := w.Write(buf)
	return err
}
