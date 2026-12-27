// SPDX-License-Identifier: AGPL-3.0-or-later

package ident

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"diphy/internal/core/bandplan"
	"diphy/internal/core/iq"
)

// Input is what is known about an emission.
type Input struct {
	Fc, Bw, Bw3, Bw20 float64 // centre and widths at -26 / -3 / -20 dB
	Step              float64 // sweep bin width it was measured with
	CarrierDb         float64
	Duty              float64 // share of sweeps it was present in
	Sweeps            int64   // how many sweeps covered it (duty means little before ~20)
	IQ                *iq.Features
}

// Candidate is one scored interpretation.
type Candidate struct {
	Name  string  `json:"name"`
	Svc   string  `json:"svc"`
	Mod   string  `json:"mod"`
	Score float64 `json:"score"`
	Why   string  `json:"why"`
}

// Result is the classification.
type Result struct {
	Service, Band, Label, Modulation string
	Shape                            string
	Score                            float64
	Source                           string // iq | spectrum | band
	Candidates                       []Candidate
}

const accept = 45 // minimum score for a profile to name the emission

// ShapeOf describes the emission's spectral shape from its sweep measurements.
func ShapeOf(in Input) string {
	if in.Step <= 0 || in.Bw < 4*in.Step {
		return ShapeNarrow
	}
	r := in.Bw3 / in.Bw
	switch {
	case in.CarrierDb >= 8 && r <= 0.35:
		return ShapeCarrier
	case r >= 0.6:
		return ShapeFlat
	default:
		return ShapeRounded
	}
}

// Classify scores every profile whose frequency windows contain the emission.
func Classify(in Input) Result {
	shape := ShapeOf(in)
	useIQ := in.IQ != nil && in.IQ.Mod != "" && in.IQ.Mod != "Noise"
	var cands []Candidate
	for i := range Profiles {
		p := &Profiles[i]
		if !inside(in.Fc, p.Where, in.Step/2) {
			continue
		}
		sc, why := score(p, in, shape, useIQ)
		if sc >= 30 {
			cands = append(cands, Candidate{Name: p.Name, Svc: p.Svc, Mod: p.Mod, Score: math.Round(sc), Why: strings.Join(why, ", ")})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].Score > cands[j].Score })
	if len(cands) > 4 {
		cands = cands[:4]
	}

	r := Result{Shape: shape, Band: bandName(in.Fc), Candidates: cands}
	if len(cands) > 0 && cands[0].Score >= accept {
		c := cands[0]
		r.Service, r.Label, r.Modulation, r.Score = c.Svc, c.Name, c.Mod, c.Score
		r.Source = "spectrum"
		if useIQ {
			r.Source = "iq"
		}
		return r
	}
	// Nothing specific: fall back to the allocation.
	r.Source = "band"
	r.Service, r.Label = "unknown", "Unidentified · "+fmtHz(in.Fc)
	if b := allocation(in.Fc); b != nil {
		r.Service, r.Label = b.Svc, b.Name
	}
	switch {
	case useIQ:
		r.Modulation = in.IQ.Mod + " (measured)"
	case shape == ShapeFlat:
		r.Modulation = "OFDM / wideband digital (est.)"
	case shape == ShapeCarrier:
		r.Modulation = "AM / carrier (est.)"
	default:
		r.Modulation = bandplan.GuessModulation(in.Bw)
	}
	return r
}

func score(p *Profile, in Input, shape string, useIQ bool) (float64, []string) {
	sc := 30.0
	var why []string
	if p.Exact {
		sc += 25
		why = append(why, "on a known channel")
	} else {
		sc += 10
	}

	// Width: a resolved emission must fit; an unresolved one only must not be too narrow for the profile.
	if in.Bw >= 3*in.Step {
		hi := p.BwMax
		if hi == 0 {
			hi = math.Inf(1)
		}
		switch {
		case in.Bw >= p.BwMin && in.Bw <= hi:
			sc += 15
			why = append(why, "width fits")
		case in.Bw >= 0.6*p.BwMin && in.Bw <= 1.6*hi:
			sc += 3
		default:
			sc -= 20
			why = append(why, "width does not fit")
		}
	} else if p.BwMin > 1.5*in.Bw {
		sc -= 20
		why = append(why, "too narrow")
	}

	if p.Shape != ShapeAny && shape != ShapeNarrow {
		if p.Shape == shape {
			sc += 12
			why = append(why, shape+" shape")
		} else {
			sc -= 10
		}
	}

	if in.Sweeps >= 20 {
		switch {
		case p.Duty == DutyContinuous && in.Duty < 0.6, p.Duty == DutyBursty && in.Duty > 0.95:
			sc -= 7
		case p.Duty != DutyAny:
			sc += 4
		}
	}

	if p.Raster > 0 && in.Step <= p.Raster/2 {
		off := math.Mod(in.Fc-p.RasterOff, p.Raster)
		if off < 0 {
			off += p.Raster
		}
		if d := math.Min(off, p.Raster-off); d <= math.Max(0.6*in.Step, 0.15*p.Raster) {
			sc += 6
			why = append(why, "on the channel raster")
		} else {
			sc -= 6
		}
	}

	if useIQ {
		f := in.IQ
		if len(p.IQMods) > 0 {
			if contains(p.IQMods, f.Mod) {
				sc += 30
				why = append(why, "modulation "+f.Mod)
			} else {
				sc -= 25
			}
		}
		if len(p.SymRates) > 0 && f.SymRate > 0 {
			if near(f.SymRate, p.SymRates, 0.04) {
				sc += 20
				why = append(why, fmt.Sprintf("%.4g Bd", f.SymRate))
			} else {
				sc -= 10
			}
		}
		if p.ShiftHz > 0 && f.FSKLevels > 0 {
			if math.Abs(f.FSKShiftHz/p.ShiftHz-1) < 0.25 {
				sc += 10
				why = append(why, fmt.Sprintf("shift %.0f Hz", f.FSKShiftHz))
			} else {
				sc -= 5
			}
		}
		if len(p.OFDMTu) > 0 && f.OFDMTuSec > 0 {
			if near(f.OFDMTuSec, p.OFDMTu, 0.03) {
				sc += 25
				why = append(why, fmt.Sprintf("OFDM Tu %.4g ms", f.OFDMTuSec*1e3))
			} else {
				sc -= 15
			}
		}
	}
	return math.Max(0, math.Min(100, sc)), why
}

// WideCarrier reports whether an emission bw wide around fc can be one wide carrier
// that fades in parts (LTE, DVB-T). Not in Band III, where DAB+ blocks stand so close
// that a few of them look like one DVB-T channel.
func WideCarrier(fc, bw float64) bool {
	for i := range Profiles {
		p := &Profiles[i]
		if p.Fades && fc > 240*MHz && bw >= 0.9*p.BwMin && bw <= p.BwMax && inside(fc, p.Where, 0) {
			return true
		}
	}
	return false
}

func inside(f float64, ws []window, margin float64) bool {
	if len(ws) == 0 {
		return true
	}
	for _, x := range ws {
		if f >= x.lo-margin && f <= x.hi+margin {
			return true
		}
	}
	return false
}

func contains(v []string, s string) bool {
	for _, x := range v {
		if x == s {
			return true
		}
	}
	return false
}

func near(x float64, v []float64, tol float64) bool {
	for _, y := range v {
		if y > 0 && math.Abs(x/y-1) <= tol {
			return true
		}
	}
	return false
}

func allocation(fc float64) *bandplan.Band {
	var best *bandplan.Band
	for i := range bandplan.Bands {
		b := &bandplan.Bands[i]
		if fc >= b.Lo && fc <= b.Hi && (best == nil || b.Hi-b.Lo < best.Hi-best.Lo) {
			best = b
		}
	}
	return best
}

func bandName(fc float64) string {
	if b := allocation(fc); b != nil {
		return b.Name
	}
	return ""
}

func fmtHz(f float64) string {
	switch {
	case f >= 1e9:
		return fmt.Sprintf("%.4f GHz", f/1e9)
	case f >= 1e6:
		return fmt.Sprintf("%.4f MHz", f/1e6)
	default:
		return fmt.Sprintf("%.2f kHz", f/1e3)
	}
}
