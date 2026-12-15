// SPDX-License-Identifier: AGPL-3.0-or-later

// Package norms holds what the Exposure tool measures against: the cellular
// bands it sums, the exposure limits for the general public (Europe, the United States and
// China), and the physics that turns a receiver's power into a field.
package norms

import "math"

const MHz = 1e6

// Band is a cellular band the tool measures.
type Band struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Lo      float64 `json:"lo"` // Hz
	Hi      float64 `json:"hi"`
	Link    string  `json:"link"` // down (base stations) | up (phones)
	Service string  `json:"service"`
}

// Fc is the band's centre frequency, Hz.
func (b Band) Fc() float64 { return (b.Lo + b.Hi) / 2 }

// Bands are the cellular bands in use in Europe up to 2 GHz (the Observatory's
// sweep). Base stations transmit on the downlinks all the time; the uplinks
// carry phones, so they are mostly quiet unless a phone is close.
var Bands = []Band{
	{ID: "dl700", Name: "700 MHz", Lo: 758 * MHz, Hi: 788 * MHz, Link: "down", Service: "5G NR / LTE (n28)"},
	{ID: "dl800", Name: "800 MHz", Lo: 791 * MHz, Hi: 821 * MHz, Link: "down", Service: "LTE (B20)"},
	{ID: "dl900", Name: "900 MHz", Lo: 925 * MHz, Hi: 960 * MHz, Link: "down", Service: "GSM / LTE / 5G (B8)"},
	{ID: "dl1400", Name: "1400 MHz", Lo: 1452 * MHz, Hi: 1492 * MHz, Link: "down", Service: "LTE / 5G supplementary downlink (B32)"},
	{ID: "dl1800", Name: "1800 MHz", Lo: 1805 * MHz, Hi: 1880 * MHz, Link: "down", Service: "LTE / GSM (B3)"},
	{ID: "ul700", Name: "700 MHz", Lo: 703 * MHz, Hi: 733 * MHz, Link: "up", Service: "phones (n28)"},
	{ID: "ul800", Name: "800 MHz", Lo: 832 * MHz, Hi: 862 * MHz, Link: "up", Service: "phones (B20)"},
	{ID: "ul900", Name: "900 MHz", Lo: 880 * MHz, Hi: 915 * MHz, Link: "up", Service: "phones (B8)"},
	{ID: "ul1800", Name: "1800 MHz", Lo: 1710 * MHz, Hi: 1785 * MHz, Link: "up", Service: "phones (B3)"},
	{ID: "ul2100", Name: "2100 MHz", Lo: 1920 * MHz, Hi: 1980 * MHz, Link: "up", Service: "phones (B1)"},
}

// Unmeasured are the cellular bands above the sweep: the total leaves them out.
var Unmeasured = []string{"2100 MHz downlink (B1)", "2600 MHz (B7)", "3500 MHz 5G (n78)", "Wi-Fi"}

// Standard is an exposure limit for the general public, for all sources together:
// the fields of several frequencies add as Σ (E/E_limit)² ≤ 1.
type Standard struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Region    string `json:"region"`
	AvgMin    int    `json:"avg_min"`    // averaging time, minutes
	LimitText string `json:"limit_text"` // the limit over the cellular bands, in words
	Source    string `json:"source"`
	Summary   string `json:"summary"`

	limit func(f float64) float64 // field limit at f (Hz), V/m
}

// Standards for Europe, the United States and China, over 400–2000 MHz.
var Standards = []Standard{
	{ID: "eu", Name: "EU 1999/519/EC", Region: "Europe", AvgMin: 6,
		LimitText: "1.375·√f V/m: 41 V/m at 900 MHz, 58 V/m at 1800 MHz",
		Source:    "Council Recommendation 1999/519/EC (ICNIRP 1998), reference levels for the general public",
		Summary:   "Most of Europe applies it, some countries with stricter national values. ICNIRP 2020 keeps the same values over 30 minutes.",
		limit: func(f float64) float64 {
			if f >= 2000*MHz {
				return 61
			}
			return 1.375 * math.Sqrt(f/MHz)
		}},
	{ID: "fcc", Name: "FCC", Region: "United States", AvgMin: 30,
		LimitText: "f/1500 mW/cm² up to 1500 MHz, then 1 mW/cm²: 47.6 V/m at 900 MHz, 61 V/m from 1500 MHz",
		Source:    "47 CFR §1.1310, maximum permissible exposure for the general population (uncontrolled)",
		Summary:   "The US limit, as a power density; shown here as the equivalent field.",
		limit: func(f float64) float64 {
			s := 10.0 // W/m², 1500 MHz – 100 GHz
			if f < 1500*MHz {
				s = f / MHz / 150 // f/1500 mW/cm²
			}
			return math.Sqrt(s * Z0)
		}},
	{ID: "cn", Name: "GB 8702-2014", Region: "China", AvgMin: 6,
		LimitText: "12 V/m (0.4 W/m²) at every frequency from 30 to 3000 MHz",
		Source:    "GB 8702-2014, controlling limits for electromagnetic environment, public exposure",
		Summary:   "China's limit: the same field over all cellular bands, about a third of the European one at 900 MHz.",
		limit: func(f float64) float64 {
			if f >= 3000*MHz {
				return 0.22 * math.Sqrt(f/MHz)
			}
			return 12
		}},
}

// StandardByID returns the standard, or the first (EU) for an unknown id.
func StandardByID(id string) Standard {
	for _, s := range Standards {
		if s.ID == id {
			return s
		}
	}
	return Standards[0]
}

// LimitE is the standard's field limit at f (Hz), V/m.
func (s Standard) LimitE(f float64) float64 { return s.limit(f) }

// Z0 is the impedance of free space, Ω.
const Z0 = 376.73

// ThermalDbmHz is kT at 290 K, dBm/Hz.
const ThermalDbmHz = -173.98

// FieldOf turns the power a matched antenna of gain gainDbi delivers at f (Hz)
// into the field strength around it, V/m (far field, 50 Ω):
// E[dBµV/m] = P[dBm] + 107 + AF, with the antenna factor AF = 20·log10(f/MHz) − 29.79 − G.
func FieldOf(pDbm, f, gainDbi float64) float64 {
	af := 20*math.Log10(f/MHz) - 29.79 - gainDbi
	return math.Pow(10, (pDbm+107+af-120)/20)
}

// Density is a field's power density, W/m².
func Density(e float64) float64 { return e * e / Z0 }
