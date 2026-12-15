// SPDX-License-Identifier: AGPL-3.0-or-later

package iq

import (
	"math"
	"math/cmplx"
	"math/rand"
	"testing"
)

const fsTest = 240000.0 // rtl_sdr's capture rate for HF
const offTest = 30000.0 // the signal sits off-centre, as when steering clear of DC

func addNoise(x []complex128, snrDb float64, rnd *rand.Rand) []complex64 {
	p := 0.0
	for _, v := range x {
		p += real(v)*real(v) + imag(v)*imag(v)
	}
	p /= float64(len(x))
	// Noise over the whole capture bandwidth; SNR quoted in the signal's own band is far higher.
	sigma := math.Sqrt(p / math.Pow(10, snrDb/10) / 2)
	out := make([]complex64, len(x))
	for i, v := range x {
		out[i] = complex64(v + complex(rnd.NormFloat64()*sigma, rnd.NormFloat64()*sigma))
	}
	return out
}

func shift(x []complex128, fs, hz float64) []complex128 {
	for i := range x {
		x[i] *= cmplx.Exp(complex(0, 2*math.Pi*hz*float64(i)/fs))
	}
	return x
}

// cpfsk generates continuous-phase FSK with the given levels (Hz) and symbol rate.
func cpfsk(n int, fs, rate float64, levels []float64, rnd *rand.Rand) []complex128 {
	x := make([]complex128, n)
	ph := 0.0
	sps := fs / rate
	sym := levels[rnd.Intn(len(levels))]
	for i := range x {
		if math.Mod(float64(i), sps) < 1 {
			sym = levels[rnd.Intn(len(levels))]
		}
		ph += 2 * math.Pi * sym / fs
		x[i] = cmplx.Exp(complex(0, ph))
	}
	return x
}

// psk generates raised-cosine shaped M-PSK (amplitude dips between symbols).
func psk(n int, fs, rate float64, m int, rnd *rand.Rand) []complex128 {
	sps := fs / rate
	nsym := int(float64(n)/sps) + 2
	syms := make([]complex128, nsym)
	for i := range syms {
		syms[i] = cmplx.Exp(complex(0, 2*math.Pi*float64(rnd.Intn(m))/float64(m)+math.Pi/4))
	}
	x := make([]complex128, n)
	for i := range x {
		t := float64(i) / sps
		k := int(t)
		frac := t - float64(k)
		w := 0.5 - 0.5*math.Cos(math.Pi*frac) // cosine transition from symbol k to k+1
		x[i] = syms[k]*complex(1-w, 0) + syms[k+1]*complex(w, 0)
	}
	return x
}

func am(n int, fs float64, rnd *rand.Rand) []complex128 {
	x := make([]complex128, n)
	for i := range x {
		t := float64(i) / fs
		audio := 0.4*math.Sin(2*math.Pi*700*t) + 0.3*math.Sin(2*math.Pi*1900*t+1)
		x[i] = complex(1+audio, 0)
	}
	return x
}

// ofdmDRM generates a DRM robustness-mode-B-like signal: Tu 21.33 ms, guard 5.33 ms, ~10 kHz wide.
func ofdmDRM(n int, fs float64, rnd *rand.Rand) []complex128 {
	Nu := int(math.Round(21.333e-3 * fs))
	Ng := Nu / 4
	carriers := 206 // 46.875 Hz spacing x 206 = 9.7 kHz
	var x []complex128
	for len(x) < n {
		sym := make([]complex128, Nu)
		for k := -carriers / 2; k < carriers/2; k++ {
			d := cmplx.Exp(complex(0, math.Pi/2*float64(rnd.Intn(4))+math.Pi/4))
			for i := range sym {
				sym[i] += d * cmplx.Exp(complex(0, 2*math.Pi*float64(k)*float64(i)/float64(Nu)))
			}
		}
		x = append(x, sym[Nu-Ng:]...)
		x = append(x, sym...)
	}
	return x[:n]
}

func run(t *testing.T, name string, sig []complex128, fs, bw float64) Features {
	rnd := rand.New(rand.NewSource(7))
	x := addNoise(shift(sig, fs, offTest), 15, rnd)
	f := Analyze(x, fs, offTest, bw)
	t.Logf("%-8s %s  [lines %.0f/%.0f/%.0f/%.0f kurt %.2f carrier %.0f]", name, f.Summary, f.PSKLineDb[0], f.PSKLineDb[1], f.PSKLineDb[2], f.PSKLineDb[3], f.EnvKurt, f.CarrierDb)
	return f
}

func TestAnalyzeClasses(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	n := int(fsTest * 1.5)

	if f := run(t, "AM", am(n, fsTest, rnd), fsTest, 8000); f.Mod != "AM" {
		t.Errorf("AM: got %s", f.Mod)
	}
	// NAVTEX / SITOR-B: 2FSK 100 Bd, 170 Hz shift.
	f := run(t, "NAVTEX", cpfsk(n, fsTest, 100, []float64{-85, 85}, rnd), fsTest, 400)
	if f.Mod != "2FSK" || math.Abs(f.FSKShiftHz-170) > 25 || math.Abs(f.SymRate-100) > 3 {
		t.Errorf("2FSK: got %s shift %.0f rate %.1f", f.Mod, f.FSKShiftHz, f.SymRate)
	}
	// DMR-like 4FSK 4800 Bd, +-648 / +-1944 Hz.
	f = run(t, "4FSK", cpfsk(n, fsTest, 4800, []float64{-1944, -648, 648, 1944}, rnd), fsTest, 9000)
	if f.Mod != "4FSK" || math.Abs(f.SymRate-4800) > 100 || math.Abs(f.FSKShiftHz-3888) > 400 {
		t.Errorf("4FSK: got %s shift %.0f rate %.1f", f.Mod, f.FSKShiftHz, f.SymRate)
	}
	f = run(t, "BPSK", psk(n, fsTest, 1200, 2, rnd), fsTest, 2400)
	if f.Mod != "BPSK" || math.Abs(f.SymRate-1200) > 30 {
		t.Errorf("BPSK: got %s rate %.1f", f.Mod, f.SymRate)
	}
	f = run(t, "QPSK", psk(n, fsTest, 18000, 4, rnd), fsTest, 25000)
	if f.Mod != "QPSK" || math.Abs(f.SymRate-18000) > 400 {
		t.Errorf("QPSK: got %s rate %.1f", f.Mod, f.SymRate)
	}
	f = run(t, "DRM", ofdmDRM(n, fsTest, rnd), fsTest, 10000)
	if f.Mod != "OFDM" || math.Abs(f.OFDMTuSec-21.333e-3) > 0.5e-3 {
		t.Errorf("OFDM: got %s Tu %.5f", f.Mod, f.OFDMTuSec)
	}
	// Width hint from a coarse sweep bin (98 kHz) for a 4FSK channel: the second pass must narrow in.
	f = run(t, "4FSK/98k", cpfsk(n, fsTest, 4800, []float64{-1944, -648, 648, 1944}, rnd), fsTest, 98000)
	if f.Mod != "4FSK" || math.Abs(f.SymRate-4800) > 100 {
		t.Errorf("4FSK with coarse hint: got %s rate %.1f", f.Mod, f.SymRate)
	}
	carrier := make([]complex128, n)
	for i := range carrier {
		carrier[i] = 1
	}
	if f = run(t, "Carrier", carrier, fsTest, 500); f.Mod != "Carrier" {
		t.Errorf("Carrier: got %s", f.Mod)
	}
	noise := addNoise(make([]complex128, n), 0, rnd)
	for i := range noise {
		noise[i] = complex64(complex(rnd.NormFloat64(), rnd.NormFloat64()))
	}
	if f = Analyze(noise, fsTest, offTest, 3000); f.Mod != "Noise" {
		t.Errorf("noise: got %s (%s)", f.Mod, f.Summary)
	}
}
