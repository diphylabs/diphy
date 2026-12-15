// SPDX-License-Identifier: AGPL-3.0-or-later

// Package bandplan holds the frequency allocations (region 1 flavoured): the
// "band" a signal sits in, and the UI's allocation overlay.
package bandplan

const kHz, MHz = 1e3, 1e6

// Band is an allocation. Mod is the typical emission found in it.
type Band struct {
	Lo   float64 `json:"lo"`
	Hi   float64 `json:"hi"`
	Svc  string  `json:"svc"`
	Name string  `json:"name"`
	Mod  string  `json:"mod,omitempty"`
}

func b(lo, hi float64, svc, name, mod string) Band { return Band{lo, hi, svc, name, mod} }

var Bands = []Band{
	b(505*kHz, 526.5*kHz, "aero", "NDB beacons", "CW"),
	b(526.5*kHz, 1606.5*kHz, "broadcast", "MW AM broadcast", "AM"),
	b(1810*kHz, 2000*kHz, "amateur", "160 m amateur", "SSB"),
	b(2300*kHz, 2495*kHz, "broadcast", "120 m SW broadcast", "AM"),
	b(2850*kHz, 3025*kHz, "aero", "HF aero (MWARA)", "USB"),
	b(3200*kHz, 3400*kHz, "broadcast", "90 m SW broadcast", "AM"),
	b(3500*kHz, 3800*kHz, "amateur", "80 m amateur", "SSB"),
	b(3900*kHz, 4000*kHz, "broadcast", "75 m SW broadcast", "AM"),
	b(4063*kHz, 4438*kHz, "maritime", "HF maritime 4 MHz", "USB"),
	b(4750*kHz, 5060*kHz, "broadcast", "60 m SW broadcast", "AM"),
	b(4995*kHz, 5005*kHz, "science", "Standard frequency 5 MHz", "AM"),
	b(5450*kHz, 5680*kHz, "aero", "HF aero 5.6 MHz", "USB"),
	b(5900*kHz, 6200*kHz, "broadcast", "49 m SW broadcast", "AM"),
	b(7000*kHz, 7200*kHz, "amateur", "40 m amateur", "SSB"),
	b(7200*kHz, 7450*kHz, "broadcast", "41 m SW broadcast", "AM"),
	b(8195*kHz, 8815*kHz, "maritime", "HF maritime 8 MHz", "USB"),
	b(8815*kHz, 9040*kHz, "aero", "HF aero 8.9 MHz", "USB"),
	b(9400*kHz, 9900*kHz, "broadcast", "31 m SW broadcast", "AM"),
	b(9995*kHz, 10005*kHz, "science", "Standard frequency 10 MHz", "AM"),
	b(10100*kHz, 10150*kHz, "amateur", "30 m amateur", "CW"),
	b(11600*kHz, 12100*kHz, "broadcast", "25 m SW broadcast", "AM"),
	b(13260*kHz, 13360*kHz, "aero", "HF aero 13.3 MHz", "USB"),
	b(13553*kHz, 13567*kHz, "ism", "13.56 MHz ISM (RFID / NFC)", "ASK"),
	b(13570*kHz, 13870*kHz, "broadcast", "22 m SW broadcast", "AM"),
	b(14000*kHz, 14350*kHz, "amateur", "20 m amateur", "SSB"),
	b(15100*kHz, 15800*kHz, "broadcast", "19 m SW broadcast", "AM"),
	b(17480*kHz, 17900*kHz, "broadcast", "16 m SW broadcast", "AM"),
	b(18068*kHz, 18168*kHz, "amateur", "17 m amateur", "SSB"),
	b(21000*kHz, 21450*kHz, "amateur", "15 m amateur", "SSB"),
	b(21450*kHz, 21850*kHz, "broadcast", "13 m SW broadcast", "AM"),
	b(24890*kHz, 24990*kHz, "amateur", "12 m amateur", "SSB"),
	b(26957*kHz, 27283*kHz, "ism", "CB radio / 27 MHz ISM", "AM"),
	b(28000*kHz, 29700*kHz, "amateur", "10 m amateur", "SSB"),
	b(50*MHz, 52*MHz, "amateur", "6 m amateur", "SSB"),
	b(68*MHz, 74.8*MHz, "land", "VHF low land mobile", "NFM"),
	b(87.5*MHz, 108*MHz, "broadcast", "FM broadcast", "WFM"),
	b(108*MHz, 117.975*MHz, "aero", "VOR / ILS navaids", "AM"),
	b(118*MHz, 137*MHz, "aero", "VHF airband (voice)", "AM"),
	b(137*MHz, 138*MHz, "satellite", "Weather satellites (APT)", "APT"),
	b(144*MHz, 146*MHz, "amateur", "2 m amateur", "NFM"),
	b(148*MHz, 156*MHz, "land", "VHF land mobile / paging", "NFM"),
	b(156*MHz, 162.05*MHz, "maritime", "Marine VHF", "NFM"),
	b(174*MHz, 240*MHz, "broadcast", "DAB+ Band III", "DAB OFDM"),
	b(240*MHz, 380*MHz, "aero", "Military aero UHF", "AM"),
	b(380*MHz, 400*MHz, "land", "TETRA public safety", "π/4-DQPSK"),
	b(400.15*MHz, 406*MHz, "science", "Radiosondes / met aids", "GFSK"),
	b(430*MHz, 440*MHz, "amateur", "70 cm amateur", "NFM"),
	b(433.05*MHz, 434.79*MHz, "ism", "LPD433 ISM", "OOK"),
	b(446*MHz, 446.2*MHz, "land", "PMR446", "NFM"),
	b(470*MHz, 694*MHz, "broadcast", "DVB-T UHF TV", "DVB-T OFDM"),
	b(758*MHz, 788*MHz, "mobile", "LTE B28 downlink", "LTE OFDM"),
	b(791*MHz, 821*MHz, "mobile", "LTE B20 downlink", "LTE OFDM"),
	b(832*MHz, 862*MHz, "mobile", "LTE B20 uplink", "LTE SC-FDMA"),
	b(863*MHz, 870*MHz, "ism", "SRD868 / LoRa", "LoRa CSS"),
	b(880*MHz, 915*MHz, "mobile", "GSM/LTE 900 uplink", "GMSK"),
	b(925*MHz, 960*MHz, "mobile", "GSM/LTE 900 downlink", "GMSK"),
	b(960*MHz, 1215*MHz, "aero", "DME / SSR / ADS-B", "Pulse"),
	b(1164*MHz, 1215*MHz, "satellite", "GNSS L5 / E5", "GNSS BPSK"),
	b(1215*MHz, 1300*MHz, "satellite", "GNSS L2 / E6", "GNSS BPSK"),
	b(1240*MHz, 1300*MHz, "amateur", "23 cm amateur", "NFM"),
	b(1400*MHz, 1427*MHz, "science", "Radio astronomy (H I line) · protected", ""),
	b(1452*MHz, 1492*MHz, "mobile", "L-band SDL (LTE B32)", "LTE OFDM"),
	b(1525*MHz, 1559*MHz, "satellite", "Inmarsat L-band downlink", "QPSK"),
	b(1559*MHz, 1610*MHz, "satellite", "GNSS L1 / E1 / G1", "GNSS"),
	b(1616*MHz, 1626.5*MHz, "satellite", "Iridium", "DE-QPSK"),
	b(1710*MHz, 1785*MHz, "mobile", "LTE B3 uplink", "LTE SC-FDMA"),
	b(1805*MHz, 1880*MHz, "mobile", "LTE/GSM 1800 downlink", "LTE OFDM"),
	b(1880*MHz, 1900*MHz, "land", "DECT cordless", "GFSK"),
	b(1920*MHz, 1980*MHz, "mobile", "UMTS/LTE B1 uplink", "WCDMA"),
	b(1980*MHz, 2000*MHz, "satellite", "MSS uplink (S-band)", ""),
}

// GuessModulation gives a coarse emission class from occupied bandwidth alone.
func GuessModulation(bw float64) string {
	switch {
	case bw < 1*kHz:
		return "CW / narrow (est.)"
	case bw < 4*kHz:
		return "SSB / data (est.)"
	case bw < 15*kHz:
		return "AM / NFM (est.)"
	case bw < 40*kHz:
		return "NFM / digital (est.)"
	case bw < 300*kHz:
		return "WFM / wideband (est.)"
	case bw < 3*MHz:
		return "Wideband digital (est.)"
	default:
		return "OFDM / spread (est.)"
	}
}
