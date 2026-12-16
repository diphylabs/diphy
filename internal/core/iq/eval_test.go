// SPDX-License-Identifier: AGPL-3.0-or-later

package iq

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
)

// TestEval measures, per class and in-band SNR, how often Analyze names the
// class, says Unknown, or names another class. It takes minutes: run it with
// DIPHY_IQ_EVAL=1 go test ./internal/core/iq -run Eval -v -timeout 30m
func TestEval(t *testing.T) {
	if os.Getenv("DIPHY_IQ_EVAL") == "" {
		t.Skip("set DIPHY_IQ_EVAL=1")
	}
	type class struct {
		name, want string
		fs, bw     float64 // capture rate; signal's occupied width (for the in-band SNR) and the sweep's hint
		gen        func(n int, rnd *rand.Rand) []complex128
		secs       float64
	}
	psk8 := make([]complex128, 8)
	for i := range psk8 {
		psk8[i] = complex(math.Cos(2*math.Pi*float64(i)/8), math.Sin(2*math.Pi*float64(i)/8))
	}
	const lf = 1.024e6
	classes := []class{
		{"Carrier", "Carrier", fsTest, 100, func(n int, r *rand.Rand) []complex128 {
			x := make([]complex128, n)
			for i := range x {
				x[i] = 1
			}
			return x
		}, 1.5},
		{"AM", "AM", fsTest, 8000, func(n int, r *rand.Rand) []complex128 { return am(n, fsTest, r) }, 1.5},
		{"2FSK 100Bd", "2FSK", fsTest, 400, func(n int, r *rand.Rand) []complex128 { return cpfsk(n, fsTest, 100, []float64{-85, 85}, r) }, 1.5},
		{"4FSK 4800", "4FSK", fsTest, 9000, func(n int, r *rand.Rand) []complex128 {
			return cpfsk(n, fsTest, 4800, []float64{-1944, -648, 648, 1944}, r)
		}, 1.5},
		{"BPSK 1200", "BPSK", fsTest, 1620, func(n int, r *rand.Rand) []complex128 { return linear(n, fsTest, 1200, 0.35, []complex128{1, -1}, r) }, 1.5},
		{"QPSK 10k", "QPSK", fsTest, 13500, func(n int, r *rand.Rand) []complex128 { return linear(n, fsTest, 10000, 0.35, qpskPoints, r) }, 1.5},
		{"8PSK 10k", "8PSK", fsTest, 13500, func(n int, r *rand.Rand) []complex128 { return linear(n, fsTest, 10000, 0.35, psk8, r) }, 1.5},
		{"16QAM 10k", "QAM", fsTest, 13500, func(n int, r *rand.Rand) []complex128 { return linear(n, fsTest, 10000, 0.35, qam16(), r) }, 1.5},
		{"OFDM DRM", "OFDM", fsTest, 10000, func(n int, r *rand.Rand) []complex128 { return ofdmDRM(n, fsTest, r) }, 1.5},
		{"USB voice", "SSB", fsTest, 2400, func(n int, r *rand.Rand) []complex128 { return speech(n, fsTest, true, r) }, 1.5},
		{"LSB voice", "SSB", fsTest, 2400, func(n int, r *rand.Rand) []complex128 { return speech(n, fsTest, false, r) }, 1.5},
		{"NFM voice", "FM", fsTest, 10000, func(n int, r *rand.Rand) []complex128 { return nfmVoice(n, fsTest, 2500, r) }, 1.5},
		{"LoRa SF7", "Chirp", lf, 125e3, func(n int, r *rand.Rand) []complex128 { return lora(n, lf, 125e3, 7, r) }, 0.5},
		{"LoRa SF12", "Chirp", lf, 125e3, func(n int, r *rand.Rand) []complex128 { return lora(n, lf, 125e3, 12, r) }, 0.5},
		{"Noise", "Noise", fsTest, 3000, nil, 1.5},
	}
	snrs := []float64{30, 20, 15, 10, 6, 3, 0}
	const trials = 20
	type cell struct {
		ok, unk int
		wrong   map[string]int
		conf    float64
	}
	res := make([][]cell, len(classes))
	for i := range res {
		res[i] = make([]cell, len(snrs))
		for j := range res[i] {
			res[i][j].wrong = map[string]int{}
		}
	}
	var mu sync.Mutex
	jobs := make(chan [3]int)
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for jb := range jobs {
				c, s, k := classes[jb[0]], snrs[jb[1]], jb[2]
				rnd := rand.New(rand.NewSource(int64(1000*jb[0] + 100*jb[1] + k)))
				n := int(c.fs * c.secs)
				var x []complex64
				if c.gen == nil {
					x = make([]complex64, n)
					for i := range x {
						x[i] = complex64(complex(rnd.NormFloat64(), rnd.NormFloat64()))
					}
				} else {
					// In-band SNR over the signal's width, converted to the whole capture's.
					x = addNoise(shift(c.gen(n, rnd), c.fs, offTest), s-10*math.Log10(c.fs/c.bw), rnd)
				}
				f := Analyze(x, c.fs, offTest, c.bw)
				mu.Lock()
				r := &res[jb[0]][jb[1]]
				switch {
				case f.Mod == c.want:
					r.ok++
					r.conf += f.Confidence
				case f.Mod == "Unknown" || (f.Mod == "Noise" && c.want != "Noise"):
					r.unk++
				default:
					r.wrong[f.Mod]++
				}
				mu.Unlock()
			}
		}()
	}
	for i := range classes {
		for j := range snrs {
			if classes[i].gen == nil && j > 0 {
				continue
			}
			for k := 0; k < trials; k++ {
				jobs <- [3]int{i, j, k}
			}
		}
	}
	close(jobs)
	wg.Wait()

	var b strings.Builder
	fmt.Fprintf(&b, "\nright / unknown-or-missed / wrong (of %d), in-band SNR in dB; wrong labels listed\n%-11s", trials, "")
	for _, s := range snrs {
		fmt.Fprintf(&b, "%10.0f", s)
	}
	b.WriteString("\n")
	for i, c := range classes {
		fmt.Fprintf(&b, "%-11s", c.name)
		var notes []string
		for j, s := range snrs {
			r := res[i][j]
			if c.gen == nil && j > 0 {
				break
			}
			w := 0
			var ws []string
			for m, n := range r.wrong {
				w += n
				ws = append(ws, fmt.Sprintf("%s×%d", m, n))
			}
			sort.Strings(ws)
			fmt.Fprintf(&b, "%10s", fmt.Sprintf("%d/%d/%d", r.ok, r.unk, w))
			if len(ws) > 0 {
				notes = append(notes, fmt.Sprintf("%.0f dB: %s", s, strings.Join(ws, " ")))
			}
		}
		if len(notes) > 0 {
			fmt.Fprintf(&b, "   %s", strings.Join(notes, "; "))
		}
		b.WriteString("\n")
	}
	t.Log(b.String())
}
