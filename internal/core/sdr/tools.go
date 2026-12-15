// SPDX-License-Identifier: AGPL-3.0-or-later

package sdr

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"diphy/internal/core/config"
)

// RTLPowerArgs builds the rtl_power command line for one segment.
//
// Coverage notes: R820T/R820T2 tuners cover ~24–1766 MHz. Below 24 MHz use an
// RTL-SDR Blog V4 (built-in upconverter, handled by the rtl-sdr-blog driver
// shipped in the image) or a V3 with `direct_sampling: true`.
func RTLPowerArgs(s config.Scanner, g config.Segment) []string {
	args := []string{"-f", fmt.Sprintf("%.0f:%.0f:%.0f", g.Lo, g.Hi, g.BinHz)}
	integ := s.Integration
	if integ == "" {
		integ = "1"
	}
	args = append(args, "-i", integ)
	if s.Device != "" {
		args = append(args, "-d", s.Device)
	}
	if s.Gain != "" && s.Gain != "auto" {
		args = append(args, "-g", s.Gain)
	}
	if s.PPM != 0 {
		args = append(args, "-p", strconv.Itoa(s.PPM))
	}
	crop := s.Crop
	if crop == "" {
		crop = "20%"
	}
	args = append(args, "-c", crop)
	if s.Window != "" {
		args = append(args, "-w", s.Window)
	}
	if g.DirectSampling {
		args = append(args, "-D")
	}
	if s.BiasTee {
		args = append(args, "-T")
	}
	args = append(args, s.ExtraArgs...)
	args = append(args, g.ExtraArgs...)
	return append(args, "-")
}

// SoapySweepArgs builds the diphy-soapy sweep command line for one segment.
func SoapySweepArgs(s config.Scanner, g config.Segment) []string {
	args := []string{"sweep", "--args", s.Soapy, "--range", fmt.Sprintf("%.0f:%.0f:%.0f", g.Lo, g.Hi, g.BinHz)}
	if s.Gain != "" {
		args = append(args, "--gain", s.Gain)
	}
	if g.DirectSampling {
		args = append(args, "--direct-sampling")
	}
	args = append(args, s.ExtraArgs...)
	return append(args, g.ExtraArgs...)
}

// SoapyPlanArgs builds the diphy-soapy command line that runs all of a
// scanner's segments as the layers of one scan plan.
func SoapyPlanArgs(s config.Scanner) []string {
	type layer struct {
		Lo      float64 `json:"lo"`
		Hi      float64 `json:"hi"`
		Bin     float64 `json:"bin"`
		Revisit float64 `json:"revisit,omitempty"`
	}
	var plan struct {
		Layers []layer `json:"layers"`
	}
	direct := false
	for _, g := range s.Segments {
		plan.Layers = append(plan.Layers, layer{g.Lo, g.Hi, g.BinHz, g.RevisitDur.Seconds()})
		direct = direct || g.DirectSampling
	}
	raw, _ := json.Marshal(plan)
	args := []string{"sweep", "--args", s.Soapy, "--plan", string(raw)}
	if s.Gain != "" {
		args = append(args, "--gain", s.Gain)
	}
	if direct {
		args = append(args, "--direct-sampling")
	}
	return append(args, s.ExtraArgs...)
}

// HackRFSweepArgs builds the hackrf_sweep command line for one segment.
// hackrf_sweep takes whole MHz; rows outside the segment are clipped afterwards.
func HackRFSweepArgs(s config.Scanner, g config.Segment) []string {
	lo := math.Max(0, math.Floor(g.Lo/1e6))
	hi := math.Min(7250, math.Ceil(g.Hi/1e6))
	if hi <= lo {
		hi = lo + 1
	}
	bin := math.Min(5e6, math.Max(2445, g.BinHz))
	args := []string{
		"-f", fmt.Sprintf("%.0f:%.0f", lo, hi),
		"-w", fmt.Sprintf("%.0f", bin),
		"-l", strconv.Itoa(clampStep(s.LNAGain, 0, 40, 8)),
		"-g", strconv.Itoa(clampStep(s.VGAGain, 0, 62, 2)),
		"-a", boolArg(s.Amp),
		"-p", boolArg(s.AntennaPower),
	}
	if s.Device != "" {
		args = append(args, "-d", s.Device)
	}
	args = append(args, s.ExtraArgs...)
	return append(args, g.ExtraArgs...)
}

func clampStep(v, lo, hi, step int) int {
	v = max(lo, min(hi, v))
	return v / step * step
}

func boolArg(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// Probe runs the vendor info tools to list attached hardware. Probing an
// RTL-SDR that is currently scanning will report it as busy.
func Probe(ctx context.Context) map[string]string {
	out := map[string]string{}
	for name, args := range map[string][]string{
		"hackrf": {"hackrf_info"},
		"rtlsdr": {"rtl_test", "-t"},
	} {
		c, cancel := context.WithTimeout(ctx, 6*time.Second)
		b, err := exec.CommandContext(c, args[0], args[1:]...).CombinedOutput()
		cancel()
		s := strings.TrimSpace(string(b))
		if err != nil && s == "" {
			s = err.Error()
		}
		out[name] = s
	}
	return out
}
