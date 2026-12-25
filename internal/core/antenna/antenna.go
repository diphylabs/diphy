// SPDX-License-Identifier: AGPL-3.0-or-later

// Package antenna knows the common receiving antennas and roughly where each one
// works, so a radio tagged with its antenna can be matched to a frequency. The
// ranges are where an antenna of that type is useful, not where it is resonant:
// they tell a long wire from a 1090 MHz collinear, no more.
package antenna

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Range is a stretch of spectrum in Hz.
type Range struct {
	Lo float64 `json:"lo"`
	Hi float64 `json:"hi"`
}

// Type is a kind of antenna a radio can be tagged with.
type Type struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Ranges []Range `json:"ranges"` // empty: the operator gives them (Other)
}

// Other is the antenna that is not in the list: its ranges are typed.
const Other = "other"

// Types lists the antennas, from low frequencies to high ones.
var Types = []Type{
	{"wire", "Long wire or HF dipole", []Range{{1.5e6, 30e6}}},
	{"loop", "Active loop", []Range{{100e3, 30e6}}},
	{"mini-whip", "Active whip (Mini-Whip)", []Range{{10e3, 30e6}}},
	{"discone", "Discone", []Range{{25e6, 1300e6}}},
	{"whip", "Telescopic whip or small dipole", []Range{{70e6, 1000e6}}},
	{"airband", "Airband", []Range{{108e6, 137e6}}},
	{"satellite-vhf", "137 MHz satellite (QFH, V-dipole)", []Range{{136e6, 138e6}}},
	{"dual-band", "2 m and 70 cm", []Range{{144e6, 148e6}, {430e6, 450e6}}},
	{"marine", "Marine VHF and AIS", []Range{{156e6, 163e6}}},
	{"ism433", "433 MHz", []Range{{430e6, 440e6}}},
	{"ism868", "868 and 915 MHz", []Range{{860e6, 930e6}}},
	{"adsb", "1090 MHz (ADS-B)", []Range{{1030e6, 1150e6}}},
	{"hydrogen", "1420 MHz (hydrogen line)", []Range{{1400e6, 1440e6}}},
	{"lband", "L-band patch or helix", []Range{{1500e6, 1710e6}}},
	{"ism2400", "2.4 GHz", []Range{{2400e6, 2500e6}}},
	{Other, "Other", nil},
}

// Find returns the type with this id.
func Find(id string) (Type, bool) {
	for _, t := range Types {
		if t.ID == id {
			return t, true
		}
	}
	return Type{}, false
}

// Check says what is wrong with a tag: an unknown type, ranges that cannot be
// read, or an antenna of another kind without any. An empty tag is fine.
func Check(id, ranges string) error {
	if id == "" {
		if strings.TrimSpace(ranges) != "" {
			return errors.New("say which antenna it is, then where it works")
		}
		return nil
	}
	if _, ok := Find(id); !ok {
		return fmt.Errorf("unknown antenna %q", id)
	}
	rs, err := Parse(ranges)
	if err != nil {
		return err
	}
	if id == Other && len(rs) == 0 {
		return errors.New("say where this antenna works, e.g. 144M-148M")
	}
	return nil
}

// RangesOf is where a tagged antenna works: the operator's own ranges when they
// gave some, else the type's. Nil when the radio has no tag.
func RangesOf(id, ranges string) []Range {
	t, ok := Find(id)
	if !ok {
		return nil
	}
	if rs, err := Parse(ranges); err == nil && len(rs) > 0 {
		return rs
	}
	return t.Ranges
}

// Fit is how well an antenna suits a frequency.
type Fit string

const (
	Good    Fit = "good"
	Unknown Fit = "unknown" // the radio's antenna is not tagged
	Poor    Fit = "poor"
)

// FitOf says how a tagged antenna suits a frequency.
func FitOf(id, ranges string, hz float64) Fit {
	rs := RangesOf(id, ranges)
	if len(rs) == 0 {
		return Unknown
	}
	for _, r := range rs {
		if hz >= r.Lo && hz <= r.Hi {
			return Good
		}
	}
	return Poor
}

// Parse reads "144M-148M, 430M-440M". An empty text is no ranges.
func Parse(s string) ([]Range, error) {
	var out []Range
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		bad := fmt.Errorf("%q is not a range of frequencies, e.g. 144M-148M", part)
		a, b, ok := strings.Cut(part, "-")
		if !ok {
			return nil, bad
		}
		lo, err1 := parseHz(a)
		hi, err2 := parseHz(b)
		if err1 != nil || err2 != nil || !(lo >= 0 && lo < hi && hi <= 100e9) {
			return nil, bad
		}
		out = append(out, Range{lo, hi})
	}
	return out, nil
}

func parseHz(s string) (float64, error) {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "hz")
	mul := 1.0
	for suffix, m := range map[string]float64{"k": 1e3, "m": 1e6, "g": 1e9} {
		if strings.HasSuffix(s, suffix) {
			s, mul = strings.TrimSuffix(s, suffix), m
			break
		}
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v * mul, err
}
