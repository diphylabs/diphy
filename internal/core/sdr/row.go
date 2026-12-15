// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sdr contains the scanner connectors: RTL-SDR (rtl_power), HackRF
// (hackrf_sweep) and a simulator. Each produces power rows in the shared
// rtl_power / hackrf_sweep CSV layout.
package sdr

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Row is one line of sweep output: evenly spaced power bins from Lo to Hi.
// Bin i covers [Lo+i*Step, Lo+(i+1)*Step).
type Row struct {
	Time    time.Time `json:"t"`
	Lo      float64   `json:"lo"`
	Hi      float64   `json:"hi"`
	Step    float64   `json:"step"`
	Samples int       `json:"n,omitempty"`
	DB      []float32 `json:"db"`            // mean over the look (the averaged spectrum)
	Max     []float32 `json:"max,omitempty"` // max over the look's FFT frames: keeps short bursts at full level

	// Scan-plan rows (diphy-soapy): the layer (segment index) the row belongs
	// to, the hop grid it was taken on (PhaseRevisit: a hop retuned to confirm
	// a new detection) and how many FFT frames the look averaged (0: unknown).
	Layer  int  `json:"layer,omitempty"`
	Phase  int  `json:"phase,omitempty"`
	Frames int  `json:"frames,omitempty"`
	Tagged bool `json:"tagged,omitempty"`
}

// PhaseRevisit marks a row from a hop retuned on request, centred off the
// frequency it confirms (diphy-soapy's grids are phases 0 and 1).
const PhaseRevisit = 2

// ParseLine parses "date, time, hz_low, hz_high, hz_bin_width, num_samples, dB, dB, ..."
// as printed by both rtl_power and hackrf_sweep.
func ParseLine(line string) (Row, error) {
	r, end, err := ParsePlanLine(line)
	if err == nil && end {
		err = fmt.Errorf("end marker")
	}
	return r, err
}

// ParsePlanLine also reads diphy-soapy's scan-plan output: rows prefixed with
// "@layer/phase/frames" whose max-detector bins follow the mean ones after a
// "|" field, and "@layer/phase/frames, end" closing a pass over a layer (end).
func ParsePlanLine(line string) (r Row, end bool, err error) {
	f := strings.Split(line, ",")
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	if strings.HasPrefix(f[0], "@") {
		var l, p, k int
		if _, err := fmt.Sscanf(f[0], "@%d/%d/%d", &l, &p, &k); err != nil {
			return Row{}, false, fmt.Errorf("bad tag %q", f[0])
		}
		r.Layer, r.Phase, r.Frames, r.Tagged = l, p, k, true
		if len(f) == 2 && f[1] == "end" {
			return r, true, nil
		}
		f = f[1:]
	}
	if len(f) < 7 {
		return Row{}, false, fmt.Errorf("short line (%d fields)", len(f))
	}
	ts := f[0] + " " + f[1]
	t, err := time.ParseInLocation("2006-01-02 15:04:05.999999999", ts, time.Local)
	if err != nil {
		t = time.Now()
	}
	r.Time = t
	if r.Lo, err = strconv.ParseFloat(f[2], 64); err != nil {
		return Row{}, false, fmt.Errorf("hz_low: %w", err)
	}
	if r.Hi, err = strconv.ParseFloat(f[3], 64); err != nil {
		return Row{}, false, fmt.Errorf("hz_high: %w", err)
	}
	if r.Step, err = strconv.ParseFloat(f[4], 64); err != nil || r.Step <= 0 {
		return Row{}, false, fmt.Errorf("bad hz_bin_width %q", f[4])
	}
	r.Samples, _ = strconv.Atoi(f[5])
	vals, peak := f[6:], []string(nil)
	for i, s := range vals {
		if s == "|" {
			vals, peak = vals[:i], vals[i+1:]
			break
		}
	}
	r.DB = parseDB(vals)
	if len(peak) == len(vals) {
		r.Max = parseDB(peak)
	}
	return r, false, nil
}

func parseDB(f []string) []float32 {
	out := make([]float32, len(f))
	for i, s := range f {
		v, err := strconv.ParseFloat(s, 32)
		if err != nil || math.IsInf(v, 0) {
			v = math.NaN()
		}
		out[i] = float32(v)
	}
	return out
}

// Clip drops the bins whose centre lies outside [lo, hi]. It returns false when nothing is left.
func (r *Row) Clip(lo, hi float64) bool {
	a, b := 0, len(r.DB)
	for a < b && r.Lo+(float64(a)+0.5)*r.Step < lo {
		a++
	}
	for b > a && r.Lo+(float64(b)-0.5)*r.Step > hi {
		b--
	}
	if a == b {
		return false
	}
	if a > 0 || b < len(r.DB) {
		r.Lo += float64(a) * r.Step
		r.DB = r.DB[a:b]
		if r.Max != nil {
			r.Max = r.Max[a:b]
		}
		r.Hi = r.Lo + float64(len(r.DB))*r.Step
	}
	return true
}

// MaskOut blanks (NaN) the bins whose centre lies in any of the ranges.
func (r *Row) MaskOut(ranges [][2]float64) {
	for _, m := range ranges {
		if m[1] <= r.Lo || m[0] >= r.Hi {
			continue
		}
		for i := range r.DB {
			if c := r.Lo + (float64(i)+0.5)*r.Step; c >= m[0] && c < m[1] {
				r.DB[i] = float32(math.NaN())
				if r.Max != nil {
					r.Max[i] = float32(math.NaN())
				}
			}
		}
	}
}
