// SPDX-License-Identifier: AGPL-3.0-or-later

package iq

import (
	"fmt"
	"math"
	"math/cmplx"
	"sort"
	"strings"
)

func sortFloats(v []float64) { sort.Float64s(v) }

// Features is the measured fingerprint of one capture.
type Features struct {
	Mod           string     `json:"mod"` // Noise, Carrier, CW, AM, FM, GMSK, 2FSK, 4FSK, BPSK, QPSK, 8PSK, QAM, OFDM, Chirp, SSB, Voice, Unknown
	SNRDb         float64    `json:"snr_db"`
	ObwHz         float64    `json:"obw_hz"` // 99 % occupied bandwidth
	Bw3Hz         float64    `json:"bw3_hz"`
	CarrierDb     float64    `json:"carrier_db"` // centre line over the in-band median
	EnvKurt       float64    `json:"env_kurt"`   // E|x|^4 / (E|x|^2)^2 while on: 1 constant envelope, ~2 Gaussian (OFDM)
	Duty          float64    `json:"duty"`
	SymRate       float64    `json:"sym_rate,omitempty"`
	SymLineDb     float64    `json:"sym_line_db,omitempty"`
	FSKLevels     int        `json:"fsk_levels,omitempty"`
	FSKShiftHz    float64    `json:"fsk_shift_hz,omitempty"` // 2FSK: mark-space; 4FSK: outer to outer
	DevHz         []float64  `json:"dev_hz,omitempty"`
	PSKLineDb     [4]float64 `json:"psk_line_db"` // strongest line of (x/|x|)^1, ^2, ^4, ^8 over its neighbourhood
	OFDMTuSec     float64    `json:"ofdm_tu_sec,omitempty"`
	OFDMCorr      float64    `json:"ofdm_corr,omitempty"`
	AmpKurt       float64    `json:"amp_kurt,omitempty"`       // E|s|^4/(E|s|^2)^2 at the symbol instants, noise removed: 1 PSK, 1.32 16-QAM
	SpecAsym      float64    `json:"spec_asym,omitempty"`      // power centroid off the middle of the occupied band, in half-widths: SSB leans to its carrier
	Sideband      string     `json:"sideband,omitempty"`       // SSB: USB or LSB
	ChirpHzPerSec float64    `json:"chirp_hz_per_s,omitempty"` // the steady sweep rate of a chirp
	ChirpFrac     float64    `json:"chirp_frac,omitempty"`     // share of the time on that rate
	LoRaSF        int        `json:"lora_sf,omitempty"`        // spreading factor, when the sweep fits LoRa's
	// Confidence in Mod, 0 to 1. Below minConfidence Mod is Unknown and Guess holds what it would have been.
	Confidence float64 `json:"confidence"`
	Guess      string  `json:"guess,omitempty"`
	Summary    string  `json:"summary"`

	noiseVar float64 // per-sample variance of the noise in the analysed (downconverted) signal
	fskSep   float64 // FSK: gap between levels over their spread
}

// OFDM useful-symbol lengths worth testing (seconds): DRM A-D, DRM+, DAB I-IV,
// DVB-T/T2 2k/8k/1k/4k/16k (8 MHz), LTE.
var ofdmTu = []float64{24e-3, 21.333e-3, 14.667e-3, 9.333e-3, 2.25e-3, 1e-3, 0.5e-3, 0.25e-3, 0.125e-3,
	224e-6, 896e-6, 112e-6, 448e-6, 1792e-6, 66.667e-6}

// Analyze measures x, sampled at fs, whose signal of interest sits offsetHz from
// the centre with an approximate occupied width bwHint (0 = unknown).
func Analyze(x []complex64, fs, offsetHz, bwHint float64) (f Features) {
	defer f.sanitize()
	if len(x) < 4096 {
		f.Mod, f.Summary = "Unknown", "capture too short"
		return f
	}
	// 1. Bring the signal to 0 Hz and decimate to ~4x its width.
	if bwHint <= 0 {
		bwHint = fs / 4
	}
	want := math.Max(4*bwHint, 4000)
	D := max(1, int(fs/want))
	cut := math.Min(0.45*fs/float64(D), 1.2*bwHint)
	if D == 1 {
		cut = fs / 2
	}
	y, fs2 := downconvert(x, fs, offsetHz, D, cut)

	// 2. Spectrum: floor, occupied width, carrier line (inside the filter's passband only).
	centre := spectralFeatures(y, fs2, cut, &f)
	// The sweep often over-states a narrow signal's width (one coarse bin holds a
	// whole channel): narrow down around what was actually measured.
	if f.SNRDb >= minSNR && f.ObwHz > 0 && 3*f.ObwHz < bwHint {
		bw2 := math.Max(1.3*f.ObwHz, 300)
		offsetHz += centre
		D = max(1, int(fs/math.Max(4*bw2, 2000)))
		cut = math.Min(0.45*fs/float64(D), 1.2*bw2)
		y, fs2 = downconvert(x, fs, offsetHz, D, cut)
		f = Features{}
		spectralFeatures(y, fs2, cut, &f)
	}
	if f.SNRDb < minSNR {
		f.Mod = "Noise"
		f.Summary = fmt.Sprintf("no clear signal (SNR %.0f dB)", f.SNRDb)
		return f
	}

	f.noiseVar = noiseNear(x, fs, offsetHz, f.ObwHz) * fs2 / fs

	// 3. Envelope: duty cycle and kurtosis while on.
	on := envelope(y, fs2, &f)

	// 4. Constant-envelope family: FM discriminator levels.
	disc := discriminator(y, on, fs2, math.Max(f.ObwHz, 50))
	fskLevels(disc, &f)

	// 5. Symbol rate: clock line of the discriminator's transitions or of |x|^2.
	symbolRate(y, on, disc, fs2, &f)

	// 6. PSK order and OFDM; QAM against PSK from the symbols' amplitudes.
	pskLines(y, on, fs2, &f)
	ofdm(y, on, fs2, &f)
	if f.SymRate > 0 && f.PSKLineDb[2] >= linePresent {
		// The clock line sometimes shows at twice the symbol rate; sampling that fast
		// lands between symbols too and spreads the amplitudes like QAM. At half the
		// rate a true rate still samples symbols only, so the lower spread is right.
		k1 := ampKurt(y, on, fs2, f.SymRate, f.noiseVar)
		k2 := ampKurt(y, on, fs2, f.SymRate/2, f.noiseVar)
		f.AmpKurt = k1
		if k2 > 0 && (k1 == 0 || k2 < k1-0.05) {
			f.AmpKurt, f.SymRate = k2, f.SymRate/2
		}
	}

	// 7. Chirps: a constant envelope whose frequency sweeps at one rate.
	if f.EnvKurt < 1.3 {
		chirp(disc, fs2, &f)
	}

	classify(&f)
	return f
}

// downconvert mixes by -offset, low-pass filters (windowed sinc, cutoff Hz) and keeps every D-th sample.
func downconvert(x []complex64, fs, offset float64, D int, cutoff float64) ([]complex128, float64) {
	w := -2 * math.Pi * offset / fs
	mixed := make([]complex128, len(x))
	for n, v := range x {
		s, c := math.Sincos(w * float64(n))
		mixed[n] = complex128(v) * complex(c, s)
	}
	if D == 1 {
		return mixed, fs
	}
	taps := min(8*D+1, 1025) | 1
	h := make([]float64, taps)
	fc := cutoff / fs
	m := float64(taps-1) / 2
	sum := 0.0
	for i := range h {
		t := float64(i) - m
		sinc := 2 * fc
		if t != 0 {
			sinc = math.Sin(2*math.Pi*fc*t) / (math.Pi * t)
		}
		win := 0.42 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(taps-1)) + 0.08*math.Cos(4*math.Pi*float64(i)/float64(taps-1))
		h[i] = sinc * win
		sum += h[i]
	}
	for i := range h {
		h[i] /= sum
	}
	out := make([]complex128, 0, len(x)/D)
	for n := taps; n < len(mixed); n += D {
		var acc complex128
		for k, hk := range h {
			acc += mixed[n-k] * complex(hk, 0)
		}
		out = append(out, acc)
	}
	return out, fs / float64(D)
}

// noiseNear returns the per-sample variance of white noise at the level found
// just beside the signal (centred offsetHz, obw wide) in the raw capture x. The
// raw capture is used because the downconverted one has been shaped by its
// filter, whose roll-off would read as a lower floor. 0 when there is too little
// room beside the signal.
func noiseNear(x []complex64, fs, offsetHz, obw float64) float64 {
	if obw <= 0 {
		return 0
	}
	nfft := min(65536, max(256, nextPow2(int(16*fs/obw))), nextPow2(len(x)/8))
	res := fs / float64(nfft)
	inner := 0.6*obw + 2*res
	outer := inner + math.Max(1.5*obw, 32*res)
	var idx []int
	for i := 0; i < nfft; i++ {
		f := (float64(i) - float64(nfft/2)) * res
		if d := math.Abs(f - offsetHz); d >= inner && d <= outer && math.Abs(f) <= 0.45*fs {
			idx = append(idx, i)
		}
	}
	if len(idx) < 16 {
		return 0
	}
	win := make([]float64, nfft)
	w2 := 0.0
	for i := range win {
		win[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(nfft))
		w2 += win[i] * win[i]
	}
	ps := make([]float64, nfft)
	buf := make([]complex128, nfft)
	segs := 0
	for s := 0; s+nfft <= len(x); s += nfft / 2 {
		for i := range buf {
			buf[i] = complex128(x[s+i]) * complex(win[i], 0)
		}
		fft(buf)
		for i, v := range buf {
			ps[(i+nfft/2)%nfft] += real(v)*real(v) + imag(v)*imag(v)
		}
		segs++
	}
	v := make([]float64, len(idx))
	for k, i := range idx {
		v[k] = ps[i]
	}
	// The median, not the mean: another signal beside this one should not count as noise.
	// An average of many periodograms has its median within a few % of its mean.
	return median(v) / (float64(segs) * w2)
}

// spectralFeatures fills the spectral measurements and returns the centre of the
// occupied band relative to 0 Hz.
func spectralFeatures(y []complex128, fs, cut float64, f *Features) float64 {
	nfft := min(4096, nextPow2(len(y)/8))
	nfft = max(nfft, 256)
	ps := make([]float64, nfft)
	win := make([]float64, nfft)
	for i := range win {
		win[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(nfft))
	}
	buf := make([]complex128, nfft)
	segs := 0
	for s := 0; s+nfft <= len(y); s += nfft / 2 {
		for i := range buf {
			buf[i] = y[s+i] * complex(win[i], 0)
		}
		fft(buf)
		for i, v := range buf {
			ps[(i+nfft/2)%nfft] += real(v)*real(v) + imag(v)*imag(v) // centred: index nfft/2 = 0 Hz
		}
		segs++
	}
	res := fs / float64(nfft)
	c := nfft / 2
	pass := max(8, min(nfft/2-1, int(0.9*cut/res)))
	for i := range ps { // outside the passband there is only filter roll-off
		if i < c-pass || i > c+pass {
			ps[i] = 0
		}
	}
	var inband []float64
	for i := c - pass; i <= c+pass; i++ {
		inband = append(inband, ps[i])
	}
	noise := percentile(inband, 0.2)
	pk, pki := 0.0, c
	for i := c - pass; i <= c+pass; i++ { // the signal is near the centre
		if ps[i] > pk {
			pk, pki = ps[i], i
		}
	}
	f.SNRDb = 10 * math.Log10(pk/math.Max(noise, 1e-30))
	// 99 % occupied bandwidth of the power above the floor, centred on the signal.
	excess := make([]float64, nfft)
	total := 0.0
	for i, v := range ps {
		excess[i] = math.Max(0, v-noise)
		total += excess[i]
	}
	centre := 0.0
	if total > 0 {
		lo, hi, acc := 0, nfft-1, 0.0
		for lo = 0; lo < nfft; lo++ {
			if acc += excess[lo]; acc > 0.005*total {
				break
			}
		}
		acc = 0
		for hi = nfft - 1; hi > 0; hi-- {
			if acc += excess[hi]; acc > 0.005*total {
				break
			}
		}
		f.ObwHz = float64(hi-lo+1) * res
		centre = (float64(lo+hi)/2 - float64(c)) * res
		var m, w float64
		for i := lo; i <= hi; i++ {
			m += excess[i] * float64(i)
			w += excess[i]
		}
		if w > 0 && hi > lo {
			f.SpecAsym = (m/w - float64(lo+hi)/2) / (float64(hi-lo) / 2)
		}
	}
	a, b := pki, pki
	for a > 0 && ps[a-1] >= pk/2 {
		a--
	}
	for b < nfft-1 && ps[b+1] >= pk/2 {
		b++
	}
	f.Bw3Hz = float64(b-a+1) * res
	// Carrier: the peak over the median of the occupied band around it.
	half := max(8, int(f.ObwHz/res/2))
	var band []float64
	for i := max(0, pki-half); i <= min(nfft-1, pki+half); i++ {
		if i < pki-1 || i > pki+1 {
			band = append(band, ps[i])
		}
	}
	if len(band) >= 4 {
		f.CarrierDb = 10 * math.Log10(pk/math.Max(median(band), 1e-30))
	}
	return centre
}

// envelope sets Duty and EnvKurt and returns which samples belong to the signal being on.
func envelope(y []complex128, fs float64, f *Features) []bool {
	n := len(y)
	p := make([]float64, n)
	for i, v := range y {
		p[i] = real(v)*real(v) + imag(v)*imag(v)
	}
	L := max(1, int(fs*0.002)) // 2 ms smoothing
	sm := make([]float64, n)
	acc := 0.0
	for i := 0; i < n; i++ {
		acc += p[i]
		if i >= L {
			acc -= p[i-L]
		}
		sm[i] = acc / float64(min(i+1, L))
	}
	lo, hi := percentile(sm, 0.1), percentile(sm, 0.9)
	on := make([]bool, n)
	f.Duty = 1
	if hi > 10*lo { // bursts: more than 10 dB between quiet and busy
		thr := math.Sqrt(lo * hi)
		cnt := 0
		for i, v := range sm {
			if v > thr {
				on[i] = true
				cnt++
			}
		}
		f.Duty = float64(cnt) / float64(n)
	} else {
		for i := range on {
			on[i] = true
		}
	}
	var m2, m4 float64
	cnt := 0
	for i, v := range p {
		if on[i] {
			m2 += v
			m4 += v * v
			cnt++
		}
	}
	if cnt > 0 && m2 > 0 {
		m2 /= float64(cnt)
		m4 /= float64(cnt)
		f.EnvKurt = m4 / (m2 * m2)
	}
	return on
}

// discriminator returns the instantaneous frequency (Hz) of the samples that are
// on, lightly smoothed relative to the signal width. Off samples are NaN.
func discriminator(y []complex128, on []bool, fs, bw float64) []float64 {
	n := len(y)
	d := make([]float64, n)
	d[0] = math.NaN()
	for i := 1; i < n; i++ {
		if !on[i] || !on[i-1] {
			d[i] = math.NaN()
			continue
		}
		d[i] = cmplx.Phase(y[i]*cmplx.Conj(y[i-1])) * fs / (2 * math.Pi)
	}
	L := max(1, int(fs/bw/2))
	if L == 1 {
		return d
	}
	out := make([]float64, n)
	for i := range out {
		s, c := 0.0, 0
		for k := i - L/2; k <= i+L/2; k++ {
			if k >= 0 && k < n && !math.IsNaN(d[k]) {
				s += d[k]
				c++
			}
		}
		if c > 0 {
			out[i] = s / float64(c)
		} else {
			out[i] = math.NaN()
		}
	}
	return out
}

// fskLevels clusters the discriminator output: well separated clusters of
// roughly equal population mean 2- or 4-level FSK.
func fskLevels(d []float64, f *Features) {
	var v []float64
	step := max(1, len(d)/40000)
	for i := 0; i < len(d); i += step {
		if !math.IsNaN(d[i]) {
			v = append(v, d[i])
		}
	}
	if len(v) < 500 {
		return
	}
	sortFloats(v)
	// Trim the extreme 1 % (clicks).
	v = v[len(v)/100 : len(v)-len(v)/100]
	try := func(k int) (cent []float64, frac []float64, within float64) {
		cent = make([]float64, k)
		for j := range cent {
			cent[j] = v[(2*j+1)*len(v)/(2*k)]
		}
		assign := make([]int, len(v))
		for iter := 0; iter < 30; iter++ {
			sum := make([]float64, k)
			cnt := make([]int, k)
			for i, x := range v {
				best := 0
				for j := 1; j < k; j++ {
					if math.Abs(x-cent[j]) < math.Abs(x-cent[best]) {
						best = j
					}
				}
				assign[i] = best
				sum[best] += x
				cnt[best]++
			}
			for j := range cent {
				if cnt[j] > 0 {
					cent[j] = sum[j] / float64(cnt[j])
				}
			}
		}
		frac = make([]float64, k)
		ss := 0.0
		for i, x := range v {
			frac[assign[i]]++
			ss += (x - cent[assign[i]]) * (x - cent[assign[i]])
		}
		for j := range frac {
			frac[j] /= float64(len(v))
		}
		return cent, frac, math.Sqrt(ss / float64(len(v)))
	}
	minGap := func(c []float64) float64 {
		g := math.Inf(1)
		for j := 1; j < len(c); j++ {
			g = math.Min(g, c[j]-c[j-1])
		}
		return g
	}
	minFrac := func(fr []float64) float64 {
		m := 1.0
		for _, x := range fr {
			m = math.Min(m, x)
		}
		return m
	}
	c2, fr2, w2 := try(2)
	c4, fr4, w4 := try(4)
	ok4 := minFrac(fr4) > 0.08 && minGap(c4) > 3.5*w4 && w4 < 0.6*w2
	ok2 := minFrac(fr2) > 0.2 && minGap(c2) > 4*w2
	switch {
	case ok4:
		f.FSKLevels, f.DevHz, f.FSKShiftHz, f.fskSep = 4, c4, c4[3]-c4[0], minGap(c4)/w4
	case ok2:
		f.FSKLevels, f.DevHz, f.FSKShiftHz, f.fskSep = 2, c2, c2[1]-c2[0], minGap(c2)/w2
	}
}

func symbolRate(y []complex128, on []bool, disc []float64, fs float64, f *Features) {
	const maxN = 1 << 20
	maxRate := fs / 2.2
	try := func(series []complex128) (float64, float64) {
		ps := powerSpectrum(series, maxN)
		res := fs / float64(len(ps))
		return lineIn(ps, fs, math.Max(1.0, 4*res), maxRate)
	}
	best, bestDb := 0.0, 0.0
	if f.FSKLevels > 0 || f.EnvKurt < 1.3 {
		// Transitions of the discriminator carry the symbol clock of FSK / GMSK.
		t := make([]complex128, len(disc))
		for i := 1; i < len(disc); i++ {
			if !math.IsNaN(disc[i]) && !math.IsNaN(disc[i-1]) {
				t[i] = complex(math.Abs(disc[i]-disc[i-1]), 0)
			}
		}
		removeMean(t)
		best, bestDb = try(t)
	}
	// |x|^2 carries it for filtered PSK / QAM.
	e := make([]complex128, len(y))
	for i, v := range y {
		if on[i] {
			e[i] = complex(real(v)*real(v)+imag(v)*imag(v), 0)
		}
	}
	removeMean(e)
	if r, db := try(e); db > bestDb {
		best, bestDb = r, db
	}
	if bestDb >= linePresent-4 {
		f.SymRate, f.SymLineDb = best, bestDb
	}
}

func removeMean(x []complex128) {
	var m complex128
	for _, v := range x {
		m += v
	}
	m /= complex(float64(len(x)), 0)
	for i := range x {
		x[i] -= m
	}
}

func pskLines(y []complex128, on []bool, fs float64, f *Features) {
	for k, n := range []int{1, 2, 4, 8} {
		z := make([]complex128, 0, len(y))
		for i, v := range y {
			if on[i] && v != 0 {
				u := v / complex(cmplx.Abs(v), 0)
				p := complex(1, 0)
				for j := 0; j < n; j++ {
					p *= u
				}
				z = append(z, p)
			}
		}
		if len(z) < 1024 {
			return
		}
		ps := powerSpectrum(z, 1<<18)
		bi := 0
		for i, v := range ps {
			if v > ps[bi] {
				bi = i
			}
		}
		f.PSKLineDb[k] = lineDb(ps, bi)
	}
}

// ofdm looks for the cyclic-prefix correlation peak at the useful-symbol length.
func ofdm(y []complex128, on []bool, fs float64, f *Features) {
	n := len(y)
	limit := min(n, 400000)
	energy := 0.0
	for i := 0; i < limit; i++ {
		if on[i] {
			energy += real(y[i])*real(y[i]) + imag(y[i])*imag(y[i])
		}
	}
	if energy == 0 {
		return
	}
	corr := func(N int) float64 {
		var acc complex128
		e := 0.0
		for i := 0; i+N < limit; i++ {
			if on[i] && on[i+N] {
				acc += y[i] * cmplx.Conj(y[i+N])
				e += real(y[i])*real(y[i]) + imag(y[i])*imag(y[i])
			}
		}
		if e == 0 {
			return 0
		}
		return cmplx.Abs(acc) / e
	}
	// OFDM is many carriers (wide against 1/Tu) summing to a Gaussian-like envelope.
	if f.EnvKurt < 1.5 {
		return
	}
	for _, tu := range ofdmTu {
		N := int(math.Round(tu * fs))
		if N < 16 || N*4 > limit || f.ObwHz < 20/tu {
			continue
		}
		c := corr(N)
		if c < 0.06 {
			continue
		}
		// A real CP peak is sharp: the correlation away from N is much lower.
		side := 0.5 * (corr(N*85/100) + corr(N*115/100))
		if c-side > 0.05 && c > 2*side && c > f.OFDMCorr {
			f.OFDMTuSec, f.OFDMCorr = tu, c
		}
	}
}

const (
	lineAbsent  = 17 // dB
	linePresent = 22
	minSNR      = 10 // below this the capture is not worth classifying
)

// minConfidence: below it a class is more likely wrong than right to be worth
// stating, and the capture is called Unknown (with the class kept as Guess).
const minConfidence = 0.4

// Thresholds of the newer tests.
const (
	qamKurt  = 1.16 // AmpKurt above it: QAM (PSK 1, 16-QAM 1.32)
	ssbAsym  = 0.2  // |SpecAsym| above it: one sideband
	voiceObw = 3500 // Hz
)

// ramp maps x from a..b onto 0..1, clamped.
func ramp(x, a, b float64) float64 { return math.Max(0, math.Min(1, (x-a)/(b-a))) }

func classify(f *Features) {
	// Each case also says how clearly its deciding measurement passed (m, 0 at
	// the threshold, 1 well past it). The confidence is that, scaled down for a
	// weak signal when the test reads the spectrum's shape (carrier, widths,
	// sidebands, FSK levels): noise bends those. Tests for a spectral line (PSK
	// powers, cyclic prefix, chirp rate) set their thresholds against what noise
	// alone reaches, and in trials hardly ever pass wrongly, so they keep theirs.
	m, line := 0.0, false
	lines := func(present float64, absent ...float64) float64 {
		a := math.Inf(-1)
		for _, v := range absent {
			a = math.Max(a, v)
		}
		return math.Min(ramp(present, linePresent, linePresent+10), ramp(lineAbsent-a, 0, 3))
	}
	// OFDM and AM are symmetric about their centre; voiced speech in one sideband
	// is not, though its pitch can mimic a cyclic prefix and its harmonics a carrier.
	sym := math.Abs(f.SpecAsym) < ssbAsym
	switch {
	case f.OFDMTuSec > 0 && sym:
		f.Mod, m, line = "OFDM", ramp(f.OFDMCorr, 0.06, 0.3), true
	case f.ChirpFrac >= chirpFrac:
		f.Mod, m, line = "Chirp", ramp(f.ChirpFrac, chirpFrac, 0.85), true
	case f.CarrierDb >= 15 && f.ObwHz <= 200 && f.FSKLevels == 0:
		if f.Duty < 0.9 {
			f.Mod = "CW"
		} else {
			f.Mod = "Carrier"
		}
		m = ramp(f.CarrierDb, 15, 25)
	case f.CarrierDb >= 8 && f.FSKLevels == 0 && sym:
		f.Mod, m = "AM", ramp(f.CarrierDb, 8, 15)
	case f.FSKLevels == 4:
		f.Mod, m = "4FSK", ramp(f.fskSep, 3.5, 7)
	case f.FSKLevels == 2:
		f.Mod, m = "2FSK", ramp(f.fskSep, 4, 8)
	// PSK: the carrier is suppressed (no x^1 line) and the first power that
	// strips the modulation shows a line.
	// The largest of ~2^18 random spectrum bins already stands ~13 dB above its
	// neighbours, hence "absent" < lineAbsent and "present" >= linePresent.
	case f.PSKLineDb[0] < lineAbsent && f.PSKLineDb[1] >= linePresent && f.SymRate > 0:
		f.Mod, m, line = "BPSK", lines(f.PSKLineDb[1], f.PSKLineDb[0]), true
	case f.PSKLineDb[0] < lineAbsent && f.PSKLineDb[1] < lineAbsent && f.PSKLineDb[2] >= linePresent && f.SymRate > 0:
		// QPSK and QAM both show the 4th-power line: the symbol amplitudes decide.
		m, line = lines(f.PSKLineDb[2], f.PSKLineDb[0], f.PSKLineDb[1]), true
		if f.AmpKurt > qamKurt {
			f.Mod, m = "QAM", math.Min(m, ramp(f.AmpKurt, qamKurt, qamKurt+0.1))
		} else {
			f.Mod = "QPSK"
			if f.AmpKurt > 0 {
				m = math.Min(m, ramp(qamKurt-f.AmpKurt, 0, 0.08))
			}
		}
	case f.PSKLineDb[0] < lineAbsent && f.PSKLineDb[2] < lineAbsent && f.PSKLineDb[3] >= linePresent && f.SymRate > 0:
		f.Mod, m, line = "8PSK", lines(f.PSKLineDb[3], f.PSKLineDb[0], f.PSKLineDb[2]), true
	case f.EnvKurt < 1.2 && f.SymRate > 0:
		f.Mod, m = "GMSK", math.Min(ramp(1.2-f.EnvKurt, 0, 0.1), ramp(f.SymLineDb, linePresent-4, linePresent+6))
	case f.EnvKurt < 1.2:
		f.Mod, m = "FM", ramp(1.2-f.EnvKurt, 0, 0.1)
	case f.ObwHz <= voiceObw && math.Abs(f.SpecAsym) >= ssbAsym:
		// Speech carries most of its power low in the audio band, so a single
		// sideband leans towards its suppressed carrier: low for USB, high for LSB.
		f.Mod, m = "SSB", ramp(math.Abs(f.SpecAsym), ssbAsym, 0.45)
		f.Sideband = "USB"
		if f.SpecAsym > 0 {
			f.Sideband = "LSB"
		}
	case f.ObwHz <= voiceObw:
		f.Mod = "Voice" // by elimination: no test passed, m stays 0
	default:
		f.Mod = "Unknown"
	}
	if f.Mod != "Unknown" {
		f.Confidence = 0.5 + 0.5*m
		if !line {
			f.Confidence *= 0.6 + 0.4*ramp(f.SNRDb, minSNR, minSNR+10)
		}
		f.Confidence = math.Round(f.Confidence*100) / 100
		if f.Confidence < minConfidence {
			f.Guess, f.Mod = f.Mod, "Unknown"
		}
	}
	parts := []string{f.Mod}
	switch {
	case f.Mod == "OFDM" || (f.Mod == "Unknown" && f.Guess == "OFDM"):
		parts = append(parts, fmt.Sprintf("Tu %s", fmtSec(f.OFDMTuSec)))
	case f.Mod == "Chirp":
		parts = append(parts, fmt.Sprintf("sweeps %s in %s", fmtHz(f.ObwHz), fmtSec(f.ObwHz/math.Abs(f.ChirpHzPerSec))))
		if f.ChirpHzPerSec < 0 {
			parts = append(parts, "falling")
		}
		if f.LoRaSF > 0 {
			parts = append(parts, fmt.Sprintf("LoRa-like SF%d", f.LoRaSF))
		}
	case f.Mod == "SSB":
		parts[0] = f.Sideband
	case f.Mod == "Unknown" && f.Guess != "":
		parts = append(parts, "perhaps "+f.Guess)
	case f.SymRate > 0 && f.Mod != "AM" && f.Mod != "FM" && f.Mod != "Carrier" && f.Mod != "Voice" && f.Mod != "Unknown":
		parts = append(parts, fmtRate(f.SymRate))
	}
	if f.FSKLevels > 0 {
		parts = append(parts, fmt.Sprintf("shift %.0f Hz", f.FSKShiftHz))
	}
	parts = append(parts, fmtHz(f.ObwHz)+" wide")
	if f.Duty < 0.97 {
		parts = append(parts, fmt.Sprintf("bursts %.0f %% on", f.Duty*100))
	} else {
		parts = append(parts, "continuous")
	}
	parts = append(parts, fmt.Sprintf("SNR %.0f dB", f.SNRDb))
	if f.Confidence > 0 {
		parts = append(parts, fmt.Sprintf("confidence %.0f %%", f.Confidence*100))
	}
	f.Summary = strings.Join(parts, ", ")
}

func fmtRate(r float64) string {
	if r >= 1000 {
		return fmt.Sprintf("%.4g kBd", r/1000)
	}
	return fmt.Sprintf("%.4g Bd", r)
}

func fmtSec(s float64) string {
	if s >= 1e-3 {
		return fmt.Sprintf("%.4g ms", s*1e3)
	}
	return fmt.Sprintf("%.4g µs", s*1e6)
}

func fmtHz(h float64) string {
	switch {
	case h >= 1e6:
		return fmt.Sprintf("%.3g MHz", h/1e6)
	case h >= 1e3:
		return fmt.Sprintf("%.3g kHz", h/1e3)
	default:
		return fmt.Sprintf("%.0f Hz", h)
	}
}

// sanitize replaces NaN / Inf (degenerate captures) so the result can be stored as JSON.
func (f *Features) sanitize() {
	fix := func(v *float64) {
		if math.IsNaN(*v) || math.IsInf(*v, 0) {
			*v = 0
		}
	}
	for _, v := range []*float64{&f.SNRDb, &f.ObwHz, &f.Bw3Hz, &f.CarrierDb, &f.EnvKurt, &f.Duty, &f.SymRate, &f.SymLineDb,
		&f.FSKShiftHz, &f.OFDMTuSec, &f.OFDMCorr, &f.AmpKurt, &f.SpecAsym, &f.ChirpHzPerSec, &f.ChirpFrac, &f.Confidence, &f.PSKLineDb[0], &f.PSKLineDb[1], &f.PSKLineDb[2], &f.PSKLineDb[3]} {
		fix(v)
	}
	for i := range f.DevHz {
		fix(&f.DevHz[i])
	}
}
