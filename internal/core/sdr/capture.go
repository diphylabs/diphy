// SPDX-License-Identifier: AGPL-3.0-or-later

package sdr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/iq"
)

// CapturePlan says how to record one signal: where to tune, how fast to sample
// and where the signal then sits in the recording.
type CapturePlan struct {
	TuneHz   float64 `json:"tune_hz"`
	RateHz   float64 `json:"rate_hz"`
	OffsetHz float64 `json:"offset_hz"` // signal centre relative to TuneHz
	Samples  int     `json:"samples"`
}

// Recording is the IQ a capture recorded, as the radio tool wrote it: interleaved
// 8 bit I and Q, unsigned from rtl_sdr and signed from hackrf_transfer and diphy-soapy.
type Recording struct {
	Start    time.Time   `json:"start"`
	Plan     CapturePlan `json:"plan"`
	Datatype string      `json:"datatype"` // in SigMF's words: cu8 or ci8
	Hardware string      `json:"hardware"` // rtlsdr, hackrf…
	Raw      []byte      `json:"raw"`
}

const maxCaptureSamples = 4 << 20

// Plan picks a sample rate that covers the signal comfortably and tunes beside
// it so the receiver's DC spike stays out of the way.
func Plan(s config.Scanner, fc, bw float64) CapturePlan {
	secs := s.CaptureSeconds
	var rate, off float64
	switch s.Hardware() {
	case "hackrf":
		if secs <= 0 {
			secs = 0.5
		}
		rate = math.Min(20e6, math.Max(2e6, 3*bw))
		if bw < rate/4 {
			off = rate / 4
		}
	default: // rtlsdr
		if secs <= 0 {
			secs = 1.5
		}
		if bw <= 60e3 {
			rate = 240000 // valid rtl rates: 225001-300000 and 900001-3200000
			off = 40e3
		} else {
			rate = math.Min(2.4e6, math.Max(1.024e6, 3*bw))
			if bw < rate/4 {
				off = rate / 5
			}
		}
	}
	n := min(maxCaptureSamples, int(secs*rate))
	return CapturePlan{TuneHz: fc - off, RateHz: rate, OffsetHz: off, Samples: n}
}

// captureIQ records the plan with rtl_sdr or hackrf_transfer.
func captureIQ(ctx context.Context, s config.Scanner, p CapturePlan, directSampling bool) (*Recording, error) {
	var name string
	var args []string
	switch s.Driver {
	case "rtlsdr":
		name = "rtl_sdr"
		args = []string{"-f", fmt.Sprintf("%.0f", p.TuneHz), "-s", fmt.Sprintf("%.0f", p.RateHz), "-n", strconv.Itoa(p.Samples)}
		if s.Device != "" {
			args = append(args, "-d", s.Device)
		}
		if s.Gain != "" && s.Gain != "auto" {
			args = append(args, "-g", s.Gain)
		}
		if s.PPM != 0 {
			args = append(args, "-p", strconv.Itoa(s.PPM))
		}
		if directSampling {
			args = append(args, "-D")
		}
	case "soapy": // signed 8 bit, like hackrf_transfer
		name = "diphy-soapy"
		args = []string{"capture", "--args", s.Soapy, "--freq", fmt.Sprintf("%.0f", p.TuneHz), "--rate", fmt.Sprintf("%.0f", p.RateHz),
			"--samples", strconv.Itoa(p.Samples)}
		if s.Gain != "" {
			args = append(args, "--gain", s.Gain)
		}
		if directSampling {
			args = append(args, "--direct-sampling")
		}
	case "hackrf":
		name = "hackrf_transfer"
		args = []string{"-r", "-", "-f", fmt.Sprintf("%.0f", p.TuneHz), "-s", fmt.Sprintf("%.0f", p.RateHz), "-n", strconv.Itoa(p.Samples),
			"-l", strconv.Itoa(clampStep(s.LNAGain, 0, 40, 8)), "-g", strconv.Itoa(clampStep(s.VGAGain, 0, 62, 2)), "-a", boolArg(s.Amp)}
		if s.Device != "" {
			args = append(args, "-d", s.Device)
		}
	default:
		return nil, fmt.Errorf("IQ capture is not supported by the %s driver", s.Driver)
	}
	args = append(args, s.CaptureArgs...)
	if s.Driver == "rtlsdr" {
		args = append(args, "-")
	}
	timeout := time.Duration(float64(p.Samples)/p.RateHz*float64(time.Second)) + 15*time.Second
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	start := time.Now()
	var out bytes.Buffer
	out.Grow(2 * p.Samples)
	cmd.Stdout = &out
	tail := &tailWriter{max: 40}
	cmd.Stderr = tail
	err := cmd.Run()
	raw := out.Bytes()
	if len(raw) < 2*p.Samples/2 { // tools may stop a little short; half is the least we accept
		if err == nil {
			err = errors.New("short capture")
		}
		return nil, fmt.Errorf("%s: %v: %s", name, err, tail.String())
	}
	rec := &Recording{Start: start, Plan: p, Datatype: "ci8", Hardware: s.Hardware(), Raw: raw[:len(raw)&^1]}
	if s.Driver == "rtlsdr" {
		rec.Datatype = "cu8"
	}
	rec.Plan.Samples = len(rec.Raw) / 2
	return rec, nil
}

// Samples converts the recording to complex samples of magnitude up to 1.
func (r *Recording) Samples() []complex64 {
	x := make([]complex64, len(r.Raw)/2)
	for i := range x {
		if r.Datatype == "cu8" { // unsigned 8 bit, centred on 127.5
			x[i] = complex((float32(r.Raw[2*i])-127.5)/127.5, (float32(r.Raw[2*i+1])-127.5)/127.5)
		} else { // signed 8 bit
			x[i] = complex(float32(int8(r.Raw[2*i]))/128, float32(int8(r.Raw[2*i+1]))/128)
		}
	}
	return x
}

// segmentFor returns the segment covering fc (for its direct-sampling setting).
func segmentFor(s config.Scanner, fc float64) (config.Segment, bool) {
	for _, g := range s.Segments {
		if fc >= g.Lo && fc <= g.Hi {
			return g, true
		}
	}
	return config.Segment{}, false
}

// IdentifyCapture records the signal and measures its fingerprint. The recording
// comes back too, for keeping.
func IdentifyCapture(ctx context.Context, s config.Scanner, fc, bw float64) (iq.Features, *Recording, error) {
	seg, ok := segmentFor(s, fc)
	if !ok {
		return iq.Features{}, nil, fmt.Errorf("%.0f Hz is outside %s's segments", fc, s.Name)
	}
	p := Plan(s, fc, bw)
	rec, err := captureIQ(ctx, s, p, seg.DirectSampling)
	if err != nil {
		return iq.Features{}, nil, err
	}
	return iq.Analyze(rec.Samples(), p.RateHz, p.OffsetHz, bw), rec, nil
}
