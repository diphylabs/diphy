// SPDX-License-Identifier: AGPL-3.0-or-later

package sdr

import (
	"context"
	"hash/fnv"
	"math"
	"math/rand"
	"sort"
	"time"

	"diphy/internal/core/config"
)

// The simulator synthesises sweep rows from a plausible set of emitters so the
// whole pipeline (detection, tracking, storage, UI) can be exercised without
// hardware — e.g. under Docker Desktop on macOS, which cannot pass USB through.

type simEmitter struct {
	fc, bw, pwr, duty, burst float64
	shape                    string
	active                   bool
	fade, cur                float64
}

type simTemplate struct {
	lo, hi, offset, spacing, bw float64
	n                           [2]int
	p, duty                     [2]float64
	burst                       float64
	shape                       string
}

const kHz, MHz = 1e3, 1e6

var simTemplates = []simTemplate{
	{505 * kHz, 526.5 * kHz, 0, 1 * kHz, 1 * kHz, [2]int{2, 4}, [2]float64{-95, -70}, [2]float64{1, 1}, 0, "cw"},
	{526.5 * kHz, 1606.5 * kHz, 531 * kHz, 9 * kHz, 9 * kHz, [2]int{16, 26}, [2]float64{-82, -35}, [2]float64{1, 1}, 0, "am"},
	{3500 * kHz, 3800 * kHz, 0, 500, 2.7 * kHz, [2]int{4, 9}, [2]float64{-105, -65}, [2]float64{.25, .7}, 25, "gen"},
	{5900 * kHz, 6200 * kHz, 0, 5 * kHz, 9 * kHz, [2]int{6, 12}, [2]float64{-95, -45}, [2]float64{1, 1}, 0, "am"},
	{7000 * kHz, 7200 * kHz, 0, 500, 2.7 * kHz, [2]int{6, 12}, [2]float64{-105, -65}, [2]float64{.25, .7}, 25, "gen"},
	{9400 * kHz, 9900 * kHz, 0, 5 * kHz, 9 * kHz, [2]int{8, 16}, [2]float64{-95, -45}, [2]float64{1, 1}, 0, "am"},
	{14000 * kHz, 14350 * kHz, 0, 500, 2.7 * kHz, [2]int{8, 16}, [2]float64{-105, -65}, [2]float64{.25, .7}, 25, "gen"},
	{26957 * kHz, 27283 * kHz, 26965 * kHz, 10 * kHz, 8 * kHz, [2]int{3, 8}, [2]float64{-100, -60}, [2]float64{.1, .4}, 30, "am"},
	{87.5 * MHz, 108 * MHz, 87.6 * MHz, 100 * kHz, 180 * kHz, [2]int{14, 28}, [2]float64{-78, -25}, [2]float64{1, 1}, 0, "fm"},
	{108 * MHz, 117.975 * MHz, 108.1 * MHz, 50 * kHz, 20 * kHz, [2]int{3, 7}, [2]float64{-100, -65}, [2]float64{1, 1}, 0, "am"},
	{118 * MHz, 137 * MHz, 118.0125 * MHz, 25 * kHz, 8 * kHz, [2]int{8, 16}, [2]float64{-100, -55}, [2]float64{.05, .35}, 25, "am"},
	{144 * MHz, 146 * MHz, 0, 12.5 * kHz, 10.6 * kHz, [2]int{3, 8}, [2]float64{-105, -60}, [2]float64{.05, .4}, 30, "gen"},
	{156 * MHz, 162.05 * MHz, 156.025 * MHz, 25 * kHz, 16 * kHz, [2]int{4, 10}, [2]float64{-100, -55}, [2]float64{.05, .3}, 30, "gen"},
	{174 * MHz, 240 * MHz, 174.928 * MHz, 1.712 * MHz, 1.536 * MHz, [2]int{3, 6}, [2]float64{-88, -55}, [2]float64{1, 1}, 0, "flat"},
	{380 * MHz, 400 * MHz, 0, 25 * kHz, 25 * kHz, [2]int{4, 10}, [2]float64{-100, -60}, [2]float64{.4, .95}, 15, "gen"},
	{430 * MHz, 440 * MHz, 0, 12.5 * kHz, 10.6 * kHz, [2]int{3, 8}, [2]float64{-105, -60}, [2]float64{.05, .4}, 30, "gen"},
	{433.05 * MHz, 434.79 * MHz, 0, 25 * kHz, 20 * kHz, [2]int{3, 7}, [2]float64{-100, -60}, [2]float64{.01, .08}, 2, "gen"},
	{446 * MHz, 446.2 * MHz, 446.00625 * MHz, 12.5 * kHz, 11 * kHz, [2]int{1, 4}, [2]float64{-100, -60}, [2]float64{.05, .3}, 30, "gen"},
	{470 * MHz, 694 * MHz, 474 * MHz, 8 * MHz, 7.6 * MHz, [2]int{5, 8}, [2]float64{-85, -48}, [2]float64{1, 1}, 0, "flat"},
	{791 * MHz, 821 * MHz, 796 * MHz, 10 * MHz, 9 * MHz, [2]int{2, 3}, [2]float64{-80, -50}, [2]float64{1, 1}, 0, "flat"},
	{863 * MHz, 870 * MHz, 863.1 * MHz, 200 * kHz, 125 * kHz, [2]int{3, 6}, [2]float64{-110, -70}, [2]float64{.01, .05}, 3, "flat"},
	{925 * MHz, 960 * MHz, 925.2 * MHz, 200 * kHz, 200 * kHz, [2]int{10, 20}, [2]float64{-85, -45}, [2]float64{1, 1}, 0, "gen"},
	{1805 * MHz, 1880 * MHz, 1815 * MHz, 20 * MHz, 18 * MHz, [2]int{2, 3}, [2]float64{-82, -50}, [2]float64{1, 1}, 0, "flat"},
	{1880 * MHz, 1900 * MHz, 1881.792 * MHz, 1.728 * MHz, 1.152 * MHz, [2]int{2, 6}, [2]float64{-95, -60}, [2]float64{.1, .5}, 6, "gen"},
}

var simFixed = []simEmitter{
	{fc: 5 * MHz, bw: 2 * kHz, pwr: -80, duty: 1, shape: "am"},
	{fc: 10 * MHz, bw: 2 * kHz, pwr: -78, duty: 1, shape: "am"},
	{fc: 137.1 * MHz, bw: 34 * kHz, pwr: -98, duty: .15, burst: 600, shape: "gen"},
	{fc: 161.975 * MHz, bw: 25 * kHz, pwr: -70, duty: .25, burst: 2, shape: "gen"},
	{fc: 162.025 * MHz, bw: 25 * kHz, pwr: -72, duty: .25, burst: 2, shape: "gen"},
	{fc: 1090 * MHz, bw: 2.6 * MHz, pwr: -62, duty: .35, burst: 1, shape: "gen"},
}

func simEmitters(seed int64) []*simEmitter {
	rnd := rand.New(rand.NewSource(seed))
	R := func(a, b float64) float64 { return a + (b-a)*rnd.Float64() }
	var out []*simEmitter
	for _, e := range simFixed {
		e := e
		out = append(out, &e)
	}
	for _, t := range simTemplates {
		off := t.offset
		if off == 0 {
			off = t.lo + math.Max(t.bw/2, t.spacing/2)
		}
		nCh := int((t.hi-t.bw/2-off)/t.spacing) + 1
		n := t.n[0] + rnd.Intn(t.n[1]-t.n[0]+1)
		used := map[int]bool{}
		for i, tries := 0, 0; i < min(n, nCh) && tries < n*30; tries++ {
			ch := rnd.Intn(nCh)
			if used[ch] {
				continue
			}
			used[ch] = true
			i++
			duty := 1.0
			if t.duty[0] < 1 {
				duty = R(t.duty[0], t.duty[1])
			}
			out = append(out, &simEmitter{fc: off + float64(ch)*t.spacing, bw: t.bw, pwr: R(t.p[0], t.p[1]), duty: duty, burst: math.Max(t.burst, 2), shape: t.shape})
		}
	}
	// Emitters outside any channel plan: what the observatory is for.
	widths := []float64{500, 3e3, 12.5e3, 25e3, 200e3, 1e6}
	for i := 0; i < 15; i++ {
		f := math.Exp(R(math.Log(600*kHz), math.Log(1990*MHz)))
		bw := math.Max(300, math.Min(widths[rnd.Intn(len(widths))], f*0.004))
		duty := 1.0
		if rnd.Float64() > 0.4 {
			duty = R(0.1, 0.7)
		}
		out = append(out, &simEmitter{fc: math.Round(f/100) * 100, bw: bw, pwr: R(-90, -45), duty: duty, burst: R(2, 30), shape: "gen"})
	}
	for _, e := range out {
		e.active = e.duty >= 1 || rnd.Float64() < e.duty
		e.cur = e.pwr
	}
	sort.Slice(out, func(i, j int) bool { return out[i].fc < out[j].fc })
	return out
}

func simNoise(f float64) float64 {
	x := math.Min(1, math.Max(0, (math.Log10(f)-5.7)/2))
	return -96 - 18*math.Pow(x, 0.8)
}

var simEdge = map[string]float64{"am": 15, "fm": 10, "cw": 30, "flat": 1.5, "gen": 5}

func (e *simEmitter) level(f float64) float64 {
	h := e.bw / 2
	d := math.Abs(f - e.fc)
	P := e.cur
	if d <= h {
		r := d / h
		switch e.shape {
		case "am":
			if d < h*0.06 {
				return P
			}
			return P - 9 - 6*r*r
		case "flat":
			return P - 1.5*math.Pow(r, 8)
		case "fm":
			return P - 10*r*r
		case "cw":
			return P - 30*r*r
		default:
			return P - 5*math.Pow(r, 4)
		}
	}
	sk := 0.25*h + 50
	if e.shape == "flat" {
		sk = 0.04*h + 50
	}
	return P - simEdge[e.shape] - 20*(d-h)/sk
}

func (e *simEmitter) tick(rnd *rand.Rand) {
	e.fade = e.fade*0.9 + (rnd.Float64()-0.5)*0.8
	if e.duty < 1 {
		pOff := 1 / e.burst
		pOn := pOff * e.duty / (1 - e.duty)
		if e.active {
			e.active = rnd.Float64() >= pOff
		} else {
			e.active = rnd.Float64() < pOn
		}
	}
	e.cur = e.pwr + e.fade
}

// runSimulator emits one sweep of the segment per second until ctx is done.
func runSimulator(ctx context.Context, name string, seg config.Segment, emit func(*Row)) {
	h := fnv.New64a()
	h.Write([]byte(name))
	emitters := simEmitters(int64(h.Sum64() >> 1))
	rnd := rand.New(rand.NewSource(time.Now().UnixNano()))

	const rowBins = 512
	rowSpan := rowBins * seg.BinHz
	nRows := int(math.Ceil((seg.Hi - seg.Lo) / rowSpan))
	pace := time.Second / time.Duration(max(1, nRows))
	tk := time.NewTicker(pace)
	defer tk.Stop()

	for {
		for _, e := range emitters {
			e.tick(rnd)
		}
		for i := 0; i < nRows; i++ {
			lo := seg.Lo + float64(i)*rowSpan
			n := int(math.Min(rowBins, math.Ceil((seg.Hi-lo)/seg.BinHz)))
			row := &Row{Time: time.Now(), Lo: lo, Step: seg.BinHz, Hi: lo + float64(n)*seg.BinHz, Samples: 1, DB: make([]float32, n)}
			for k := range row.DB {
				f := lo + (float64(k)+0.5)*seg.BinHz
				row.DB[k] = float32(simNoise(f) + (rnd.Float64()+rnd.Float64()+rnd.Float64()-1.5)*1.6)
			}
			// Emitters that reach into this row (generous skirt allowance).
			for _, e := range emitters {
				reach := e.bw*4 + 2e3
				if !e.active || e.fc+reach < lo || e.fc-reach > row.Hi {
					continue
				}
				for k := range row.DB {
					b0 := lo + float64(k)*seg.BinHz
					f := math.Min(math.Max(e.fc, b0), b0+seg.BinHz) // peak detector: closest point in the bin
					if v := float32(e.level(f)); v > row.DB[k] {
						row.DB[k] = v
					}
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
			emit(row)
		}
	}
}
