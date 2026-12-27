// SPDX-License-Identifier: AGPL-3.0-or-later

// Package ident classifies detected emissions. Each profile describes what an
// emission looks like in the sweep spectrum (where it lives, how wide it is,
// its spectral shape, continuous or bursty, its channel raster) and, when an IQ
// capture is available, its modulation fingerprint (class, symbol rate, FSK
// shift, OFDM symbol length). Values come from the public standards and
// published frequency plans.
package ident

const kHz, MHz = 1e3, 1e6

// Shapes as seen in a sweep.
const (
	ShapeAny     = ""
	ShapeCarrier = "carrier" // one strong line with weaker sidebands (AM, CW, beacons)
	ShapeFlat    = "flat"    // flat top with steep edges (OFDM, wideband digital)
	ShapeRounded = "rounded" // rounded top (FM, filtered single-carrier digital)
	ShapeNarrow  = "unresolved"
)

// Duty expectations.
const (
	DutyAny = iota
	DutyContinuous
	DutyBursty
)

type window struct{ lo, hi float64 }

// w builds windows from (lo, hi) pairs in Hz.
func w(v ...float64) []window {
	out := make([]window, 0, len(v)/2)
	for i := 0; i+1 < len(v); i += 2 {
		out = append(out, window{v[i], v[i+1]})
	}
	return out
}

// dials builds windows [f+lo, f+hi] around each listed frequency (Hz).
func dials(lo, hi float64, f ...float64) []window {
	out := make([]window, 0, len(f))
	for _, x := range f {
		out = append(out, window{x + lo, x + hi})
	}
	return out
}

// Profile is one kind of emission.
type Profile struct {
	Name  string
	Svc   string
	Mod   string // label for the modulation
	Where []window
	Exact bool // Where lists specific channels / dial frequencies (strong evidence)

	BwMin, BwMax float64 // plausible -26 dB width
	Shape        string
	Duty         int
	Fades        bool    // wide enough for reflections to fade parts of it (WideCarrier)
	Raster       float64 // channel spacing (0 none)
	RasterOff    float64 // a channel centre: centres sit at RasterOff + k*Raster

	// IQ fingerprint (any empty field is not checked)
	IQMods   []string  // acceptable iq.Features.Mod values
	SymRates []float64 // Bd
	ShiftHz  float64   // FSK shift (2FSK mark-space, 4FSK outer-outer)
	OFDMTu   []float64 // seconds
}

var hfBroadcast = w(526.5*kHz, 1606.5*kHz, 2300*kHz, 2495*kHz, 3200*kHz, 3400*kHz, 3900*kHz, 4000*kHz, 4750*kHz, 5060*kHz,
	5900*kHz, 6200*kHz, 7200*kHz, 7450*kHz, 9400*kHz, 9900*kHz, 11600*kHz, 12100*kHz, 13570*kHz, 13870*kHz,
	15100*kHz, 15800*kHz, 17480*kHz, 17900*kHz, 18900*kHz, 19020*kHz, 21450*kHz, 21850*kHz)
var hfAmateur = w(1810*kHz, 2000*kHz, 3500*kHz, 3800*kHz, 5351.5*kHz, 5366.5*kHz, 7000*kHz, 7200*kHz, 10100*kHz, 10150*kHz,
	14000*kHz, 14350*kHz, 18068*kHz, 18168*kHz, 21000*kHz, 21450*kHz, 24890*kHz, 24990*kHz, 28000*kHz, 29700*kHz)
var hfAero = w(2850*kHz, 3025*kHz, 3400*kHz, 3500*kHz, 4650*kHz, 4750*kHz, 5450*kHz, 5730*kHz, 6525*kHz, 6765*kHz,
	8815*kHz, 9040*kHz, 10005*kHz, 10100*kHz, 11175*kHz, 11400*kHz, 13200*kHz, 13360*kHz, 15010*kHz, 15100*kHz,
	17900*kHz, 18030*kHz, 21924*kHz, 22000*kHz)
var hfMaritime = w(4063*kHz, 4438*kHz, 6200*kHz, 6525*kHz, 8195*kHz, 8815*kHz, 12230*kHz, 13200*kHz, 16360*kHz, 17410*kHz,
	18780*kHz, 18900*kHz, 19680*kHz, 19800*kHz, 22000*kHz, 22855*kHz)

// Profiles, roughly from most to least specific within each range.
var Profiles = []Profile{
	// ------------------------------------------------------------ MF / HF
	{Name: "NAVTEX", Svc: "maritime", Mod: "SITOR-B 2FSK 100 Bd, 170 Hz", Where: dials(-400, 400, 490*kHz, 518*kHz, 4209.5*kHz),
		Exact: true, BwMin: 100, BwMax: 1.2 * kHz, IQMods: []string{"2FSK"}, SymRates: []float64{100}, ShiftHz: 170},
	{Name: "Time signal", Svc: "science", Mod: "AM time code / carrier", Where: dials(-1*kHz, 1*kHz, 2.5*MHz, 5*MHz, 10*MHz, 15*MHz, 20*MHz,
		3.33*MHz, 7.85*MHz, 14.67*MHz, 4.996*MHz, 9.996*MHz, 14.996*MHz), Exact: true, BwMax: 12 * kHz, Duty: DutyContinuous,
		IQMods: []string{"AM", "Carrier", "CW"}},
	{Name: "FT8", Svc: "amateur", Mod: "8-FSK 6.25 Bd (FT8)", Where: dials(0, 3.2*kHz, 1.840*MHz, 3.573*MHz, 5.357*MHz, 7.074*MHz,
		10.136*MHz, 14.074*MHz, 18.100*MHz, 21.074*MHz, 24.915*MHz, 28.074*MHz), Exact: true, BwMax: 3.5 * kHz},
	{Name: "FT4", Svc: "amateur", Mod: "4-FSK 23.4 Bd (FT4)", Where: dials(0, 3.2*kHz, 3.575*MHz, 7.0475*MHz, 10.140*MHz, 14.080*MHz,
		18.104*MHz, 21.140*MHz, 24.919*MHz, 28.180*MHz), Exact: true, BwMax: 3.5 * kHz},
	{Name: "WSPR", Svc: "amateur", Mod: "4-FSK 1.46 Bd (WSPR)", Where: dials(1.35*kHz, 1.65*kHz, 0.4742*MHz, 1.8366*MHz, 3.5686*MHz,
		5.2872*MHz, 7.0386*MHz, 10.1387*MHz, 14.0956*MHz, 18.1046*MHz, 21.0946*MHz, 24.9246*MHz, 28.1246*MHz), Exact: true, BwMax: 1 * kHz},
	{Name: "Weather fax", Svc: "maritime", Mod: "FM fax ±400 Hz (F3C)", Where: dials(-1.5*kHz, 1.5*kHz, 2618.5*kHz, 3855*kHz, 4235*kHz,
		4610*kHz, 6340.5*kHz, 7880*kHz, 8040*kHz, 9110*kHz, 11086.5*kHz, 12750*kHz, 13882.5*kHz), Exact: true, BwMin: 500, BwMax: 3 * kHz,
		IQMods: []string{"2FSK", "FM"}, ShiftHz: 800},
	{Name: "DRM broadcast", Svc: "broadcast", Mod: "DRM OFDM", Where: hfBroadcast, BwMin: 4 * kHz, BwMax: 21 * kHz, Shape: ShapeFlat,
		Duty: DutyContinuous, IQMods: []string{"OFDM"}, OFDMTu: []float64{24e-3, 21.333e-3, 14.667e-3, 9.333e-3}},
	{Name: "MW AM broadcast", Svc: "broadcast", Mod: "AM", Where: w(526.5*kHz, 1606.5*kHz), BwMin: 3 * kHz, BwMax: 20 * kHz,
		Shape: ShapeCarrier, Duty: DutyContinuous, Raster: 9 * kHz, RasterOff: 531 * kHz, IQMods: []string{"AM", "Carrier"}},
	{Name: "SW AM broadcast", Svc: "broadcast", Mod: "AM", Where: hfBroadcast[1:], BwMin: 3 * kHz, BwMax: 20 * kHz, Shape: ShapeCarrier,
		Duty: DutyContinuous, Raster: 5 * kHz, IQMods: []string{"AM", "Carrier"}},
	{Name: "NDB beacon", Svc: "aero", Mod: "keyed carrier (NON/A2A)", Where: w(500*kHz, 526.5*kHz), BwMax: 2 * kHz, Duty: DutyContinuous,
		IQMods: []string{"Carrier", "AM", "CW"}},
	{Name: "Amateur digital", Svc: "amateur", Mod: "PSK31 / RTTY / data", Where: w(3.570*MHz, 3.600*MHz, 7.035*MHz, 7.050*MHz, 10.130*MHz,
		10.150*MHz, 14.070*MHz, 14.099*MHz, 18.095*MHz, 18.109*MHz, 21.070*MHz, 21.110*MHz, 28.070*MHz, 28.190*MHz), BwMax: 2 * kHz,
		IQMods: []string{"BPSK", "2FSK", "4FSK"}, SymRates: []float64{31.25, 45.45, 62.5, 50}},
	{Name: "Amateur CW", Svc: "amateur", Mod: "CW", Where: hfAmateur, BwMax: 600, Duty: DutyBursty, IQMods: []string{"CW", "Carrier"}},
	{Name: "Amateur SSB", Svc: "amateur", Mod: "SSB voice", Where: hfAmateur, BwMin: 1.5 * kHz, BwMax: 3.6 * kHz, Duty: DutyBursty,
		IQMods: []string{"Voice", "Unknown"}},
	{Name: "HFDL", Svc: "aero", Mod: "HFDL PSK 1800 Bd", Where: hfAero, BwMin: 2 * kHz, BwMax: 3.6 * kHz, Duty: DutyBursty,
		IQMods: []string{"BPSK", "QPSK", "8PSK"}, SymRates: []float64{1800}},
	{Name: "HF aero voice", Svc: "aero", Mod: "USB voice", Where: hfAero, BwMin: 1.5 * kHz, BwMax: 3.6 * kHz, Duty: DutyBursty,
		IQMods: []string{"Voice", "Unknown"}},
	{Name: "HF maritime", Svc: "maritime", Mod: "USB voice / data", Where: hfMaritime, BwMax: 3.6 * kHz},
	{Name: "CB radio", Svc: "ism", Mod: "AM / FM", Where: w(26.960*MHz, 27.410*MHz), BwMin: 2 * kHz, BwMax: 12 * kHz, Duty: DutyBursty,
		Raster: 10 * kHz, RasterOff: 26.965 * MHz, IQMods: []string{"AM", "FM", "Voice"}},

	// ------------------------------------------------------------ VHF / UHF
	{Name: "FM broadcast", Svc: "broadcast", Mod: "WFM (stereo)", Where: w(87.5*MHz, 108*MHz), BwMin: 80 * kHz, BwMax: 320 * kHz,
		Shape: ShapeRounded, Duty: DutyContinuous, Raster: 100 * kHz, RasterOff: 87.6 * MHz, IQMods: []string{"FM"}},
	{Name: "DAB+", Svc: "broadcast", Mod: "DAB OFDM (mode I)", Where: w(174*MHz, 240*MHz, 1452*MHz, 1492*MHz), BwMin: 1.2 * MHz,
		BwMax: 1.8 * MHz, Shape: ShapeFlat, Duty: DutyContinuous, Raster: 1.712 * MHz, RasterOff: 174.928 * MHz,
		IQMods: []string{"OFDM"}, OFDMTu: []float64{1e-3}},
	{Name: "DVB-T / T2", Svc: "broadcast", Mod: "DVB-T OFDM", Where: w(174*MHz, 230*MHz, 470*MHz, 862*MHz), BwMin: 5.5 * MHz,
		BwMax: 8.2 * MHz, Shape: ShapeFlat, Fades: true, Duty: DutyContinuous, Raster: 8 * MHz, RasterOff: 474 * MHz,
		IQMods: []string{"OFDM"}, OFDMTu: []float64{224e-6, 896e-6, 448e-6, 1792e-6, 112e-6}},
	{Name: "Airband ACARS", Svc: "aero", Mod: "AM-MSK 2400 bit/s", Where: dials(-5*kHz, 5*kHz, 129.125*MHz, 130.025*MHz, 130.425*MHz,
		130.450*MHz, 131.125*MHz, 131.525*MHz, 131.550*MHz, 131.725*MHz, 131.825*MHz, 136.750*MHz, 136.900*MHz), Exact: true,
		BwMax: 12 * kHz, Duty: DutyBursty, IQMods: []string{"AM"}},
	{Name: "VDL Mode 2", Svc: "aero", Mod: "D8PSK 10.5 kBd", Where: dials(-10*kHz, 10*kHz, 136.725*MHz, 136.775*MHz, 136.875*MHz,
		136.975*MHz), Exact: true, BwMax: 25 * kHz, Duty: DutyBursty, IQMods: []string{"8PSK"}, SymRates: []float64{10500}},
	{Name: "VOR / ILS", Svc: "aero", Mod: "AM navaid", Where: w(108*MHz, 117.975*MHz), BwMax: 40 * kHz, Shape: ShapeCarrier,
		Duty: DutyContinuous, Raster: 50 * kHz, IQMods: []string{"AM", "Carrier"}},
	{Name: "Airband voice", Svc: "aero", Mod: "AM voice", Where: w(118*MHz, 137*MHz), BwMin: 2 * kHz, BwMax: 12 * kHz, Duty: DutyBursty,
		Raster: 25 * kHz / 3, IQMods: []string{"AM"}},
	{Name: "Weather satellite", Svc: "satellite", Mod: "APT (AM on FM) / LRPT QPSK", Where: dials(-60*kHz, 60*kHz, 137.1*MHz, 137.62*MHz,
		137.9125*MHz, 137.9*MHz), Exact: true, BwMin: 20 * kHz, BwMax: 160 * kHz, IQMods: []string{"FM", "QPSK"}, SymRates: []float64{72000}},
	{Name: "APRS", Svc: "amateur", Mod: "AFSK 1200 on FM", Where: dials(-8*kHz, 8*kHz, 144.800*MHz, 144.390*MHz, 144.575*MHz),
		Exact: true, BwMax: 20 * kHz, Duty: DutyBursty, IQMods: []string{"FM", "2FSK"}},
	{Name: "AIS", Svc: "maritime", Mod: "GMSK 9600 Bd", Where: dials(-10*kHz, 10*kHz, 161.975*MHz, 162.025*MHz), Exact: true,
		BwMax: 30 * kHz, Duty: DutyBursty, IQMods: []string{"GMSK", "2FSK"}, SymRates: []float64{9600}},
	{Name: "Marine VHF", Svc: "maritime", Mod: "NFM voice", Where: w(156*MHz, 162.05*MHz), BwMin: 5 * kHz, BwMax: 25 * kHz,
		Duty: DutyBursty, Raster: 25 * kHz, RasterOff: 156.025 * MHz, IQMods: []string{"FM"}},
	{Name: "Pager (POCSAG)", Svc: "land", Mod: "2FSK 512/1200/2400 Bd", Where: w(138*MHz, 174*MHz, 169.4*MHz, 169.825*MHz, 466*MHz, 467*MHz),
		BwMin: 5 * kHz, BwMax: 25 * kHz, Duty: DutyBursty, IQMods: []string{"2FSK"}, SymRates: []float64{512, 1200, 2400}, ShiftHz: 9000},
	{Name: "Digital PMR (DMR / P25 / NXDN)", Svc: "land", Mod: "4FSK 4800 / 2400 Bd", Where: w(136*MHz, 174*MHz, 403*MHz, 470*MHz),
		BwMin: 4 * kHz, BwMax: 14 * kHz, IQMods: []string{"4FSK"}, SymRates: []float64{4800, 2400}},
	{Name: "Analog PMR / amateur FM", Svc: "land", Mod: "NFM voice", Where: w(136*MHz, 174*MHz, 400*MHz, 470*MHz), BwMin: 5 * kHz,
		BwMax: 20 * kHz, Duty: DutyBursty, Raster: 12.5 * kHz, IQMods: []string{"FM"}},
	{Name: "PMR446", Svc: "land", Mod: "NFM / dPMR", Where: w(446*MHz, 446.2*MHz), BwMax: 14 * kHz, Duty: DutyBursty,
		Raster: 12.5 * kHz, RasterOff: 446.00625 * MHz, IQMods: []string{"FM", "4FSK"}},
	{Name: "TETRA", Svc: "land", Mod: "π/4-DQPSK 18 kBd", Where: w(380*MHz, 400*MHz, 410*MHz, 430*MHz, 450*MHz, 470*MHz),
		BwMin: 15 * kHz, BwMax: 32 * kHz, Duty: DutyContinuous, Raster: 25 * kHz, IQMods: []string{"QPSK", "8PSK"}, SymRates: []float64{18000}},
	{Name: "Radiosonde", Svc: "science", Mod: "GFSK 4800 Bd", Where: w(400.15*MHz, 406*MHz), BwMin: 3 * kHz, BwMax: 20 * kHz,
		Duty: DutyContinuous, IQMods: []string{"2FSK", "GMSK"}, SymRates: []float64{4800, 2400, 1200}},
	{Name: "ISM 433 device", Svc: "ism", Mod: "OOK / FSK telemetry", Where: w(433.05*MHz, 434.79*MHz), BwMax: 400 * kHz,
		Duty: DutyBursty, IQMods: []string{"2FSK", "CW", "AM", "Carrier"}},
	{Name: "LoRa / SRD868", Svc: "ism", Mod: "LoRa CSS / FSK", Where: w(863*MHz, 870*MHz), BwMin: 50 * kHz, BwMax: 600 * kHz,
		Duty: DutyBursty},
	{Name: "GSM", Svc: "mobile", Mod: "GMSK 270.833 kBd", Where: w(880*MHz, 960*MHz, 1710*MHz, 1880*MHz), BwMin: 100 * kHz,
		BwMax: 320 * kHz, Raster: 200 * kHz, IQMods: []string{"GMSK"}, SymRates: []float64{270833}},
	{Name: "LTE downlink", Svc: "mobile", Mod: "LTE OFDM", Where: w(758*MHz, 821*MHz, 925*MHz, 960*MHz, 1452*MHz, 1492*MHz,
		1805*MHz, 1880*MHz), BwMin: 1.2 * MHz, BwMax: 20 * MHz, Shape: ShapeFlat, Fades: true, Duty: DutyContinuous,
		IQMods: []string{"OFDM"}, OFDMTu: []float64{66.667e-6}},
	{Name: "LTE / UMTS uplink", Svc: "mobile", Mod: "SC-FDMA / WCDMA", Where: w(832*MHz, 862*MHz, 880*MHz, 915*MHz, 1710*MHz,
		1785*MHz, 1920*MHz, 1980*MHz), BwMin: 150 * kHz, BwMax: 20 * MHz, Duty: DutyBursty},
	{Name: "UMTS", Svc: "mobile", Mod: "WCDMA 3.84 Mcps", Where: w(1920*MHz, 1980*MHz, 2110*MHz, 2170*MHz), BwMin: 3.4 * MHz,
		BwMax: 5.2 * MHz, Raster: 200 * kHz},
	{Name: "ADS-B / Mode S", Svc: "aero", Mod: "PPM 1 Mbit/s", Where: dials(-1.6*MHz, 1.6*MHz, 1090*MHz), Exact: true, BwMax: 4 * MHz,
		Duty: DutyBursty, IQMods: []string{"CW", "AM", "Carrier", "Unknown"}},
	{Name: "SSR interrogation", Svc: "aero", Mod: "1030 MHz pulses", Where: dials(-1.6*MHz, 1.6*MHz, 1030*MHz), Exact: true,
		BwMax: 6 * MHz, Duty: DutyBursty},
	{Name: "DME", Svc: "aero", Mod: "pulse pairs", Where: w(962*MHz, 1213*MHz), BwMax: 1.5 * MHz, Duty: DutyBursty, Raster: 1 * MHz},
	{Name: "Iridium", Svc: "satellite", Mod: "DE-QPSK 25 kBd bursts", Where: w(1616*MHz, 1626.5*MHz), BwMin: 15 * kHz, BwMax: 60 * kHz,
		Duty: DutyBursty, IQMods: []string{"QPSK", "BPSK"}, SymRates: []float64{25000}},
	{Name: "Inmarsat", Svc: "satellite", Mod: "BPSK / QPSK", Where: w(1525*MHz, 1559*MHz), BwMax: 60 * kHz, Duty: DutyContinuous,
		IQMods: []string{"BPSK", "QPSK"}, SymRates: []float64{1200, 600, 5250, 10500}},
	{Name: "DECT", Svc: "land", Mod: "GFSK 1.152 Mbit/s TDMA", Where: w(1880*MHz, 1900*MHz), BwMin: 0.6 * MHz, BwMax: 1.8 * MHz,
		Duty: DutyBursty, Raster: 1.728 * MHz, RasterOff: 1881.792 * MHz},
}
