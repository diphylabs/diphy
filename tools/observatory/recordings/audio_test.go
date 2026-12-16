// SPDX-License-Identifier: AGPL-3.0-or-later

package recordings

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

// synth makes 0.5 s of 8 bit IQ (ci8) at fs of a signal offset Hz from the tuning,
// carrying a tone of tone Hz in mode.
func synth(fs, offset, tone float64, mode string) []byte {
	n := int(fs / 2)
	out := make([]byte, 2*n)
	ph := 0.0
	for i := 0; i < n; i++ {
		t := float64(i) / fs
		a := math.Sin(2 * math.Pi * tone * t)
		var re, im float64
		switch mode {
		case "wfm", "nfm":
			dev := 50e3
			if mode == "nfm" {
				dev = 3e3
			}
			ph += 2 * math.Pi * (offset + dev*a) / fs
			re, im = math.Cos(ph), math.Sin(ph)
		case "am":
			env := 1 + 0.6*a
			re, im = env*math.Cos(2*math.Pi*offset*t)/1.6, env*math.Sin(2*math.Pi*offset*t)/1.6
		case "usb", "lsb": // a carrier at offset, the tone above (USB) or below (LSB) it
			f := offset + tone
			if mode == "lsb" {
				f = offset - tone
			}
			re, im = math.Cos(2*math.Pi*f*t), math.Sin(2*math.Pi*f*t)
		}
		out[2*i], out[2*i+1] = byte(int8(re*100)), byte(int8(im*100))
	}
	return out
}

// strongest finds the loudest tone in pcm at rate, 100 Hz to 8 kHz, in 10 Hz steps.
func strongest(pcm []float64, rate int) float64 {
	best, at := 0.0, 0.0
	for f := 100.0; f <= 8000; f += 10 {
		var re, im float64
		for i, v := range pcm {
			s, c := math.Sincos(2 * math.Pi * f * float64(i) / float64(rate))
			re += v * c
			im -= v * s
		}
		if p := re*re + im*im; p > best {
			best, at = p, f
		}
	}
	return at
}

func TestDemodulate(t *testing.T) {
	for _, fs := range []float64{1.024e6, 2.4e6} {
		for _, c := range []struct {
			mode     string
			bw, tone float64
		}{{"wfm", 150e3, 1000}, {"nfm", 12e3, 800}, {"am", 8e3, 600}, {"usb", 2700, 1200}, {"lsb", 2700, 1200}} {
			// the signal's centre, as the Observatory measures it: for SSB the middle of the voice
			centre := 204.8e3
			carrier := centre
			switch c.mode {
			case "usb":
				carrier = centre - c.bw/2
			case "lsb":
				carrier = centre + c.bw/2
			}
			pcm, rate := demodulate(synth(fs, carrier, c.tone, c.mode), "ci8", fs, centre, c.bw, c.mode)
			if rate < 16000 || rate > 48000 || len(pcm) < rate/3 {
				t.Errorf("%s at %.0f: %d samples at %d Hz", c.mode, fs, len(pcm), rate)
				continue
			}
			if got := strongest(pcm[len(pcm)/10:], rate); math.Abs(got-c.tone) > 20 {
				t.Errorf("%s at %.3f MS/s: the tone comes out at %.0f Hz, want %.0f", c.mode, fs/1e6, got, c.tone)
			}
		}
	}
}

func TestWriteWAV(t *testing.T) {
	var b bytes.Buffer
	if err := writeWAV(&b, []float64{0, 1, -1, 0.5}, 30000); err != nil {
		t.Fatal(err)
	}
	h := b.Bytes()
	if string(h[0:4]) != "RIFF" || string(h[8:16]) != "WAVEfmt " || binary.LittleEndian.Uint32(h[24:]) != 30000 || len(h) != 44+8 {
		t.Fatalf("header: % x", h[:44])
	}
	if v := int16(binary.LittleEndian.Uint16(h[46:])); v < 29000 || v > 29200 { // the peak at -1 dBFS
		t.Errorf("peak %d", v)
	}
}
