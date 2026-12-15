// SPDX-License-Identifier: AGPL-3.0-or-later

package orbit

import (
	"bufio"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestVerification propagates every element set of the reference's verification
// run (testdata/SGP4-VER.TLE) and compares with its published output
// (testdata/tcppver.out): near-Earth, deep-space, resonant and decaying orbits.
func TestVerification(t *testing.T) {
	tles, err := os.ReadFile("testdata/SGP4-VER.TLE")
	if err != nil {
		t.Fatal(err)
	}
	sats := map[int]*Satellite{}
	var lines []string
	for _, l := range strings.Split(string(tles), "\n") {
		if strings.HasPrefix(l, "1 ") || strings.HasPrefix(l, "2 ") {
			lines = append(lines, l)
		}
	}
	for i := 0; i+1 < len(lines); i += 2 {
		s, err := Parse("", lines[i][:68], lines[i+1][:68]) // without check digits: the error cases have wrong ones
		if err != nil {
			t.Fatalf("parse %q: %v", lines[i][:7], err)
		}
		if _, dup := sats[s.Norad]; !dup { // 20413 is listed twice; the output follows the first
			sats[s.Norad] = s
		}
	}
	f, err := os.Open("testdata/tcppver.out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var cur *Satellite
	seen := map[int]bool{}
	points, worstR, worstV := 0, 0.0, 0.0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) == 2 && fs[1] == "xx" {
			n, _ := strconv.Atoi(fs[0])
			cur = sats[n]
			if seen[n] { // the second 20413 run uses the other element set
				cur = nil
			}
			seen[n] = true
			continue
		}
		if cur == nil || len(fs) < 7 {
			continue
		}
		var want [7]float64
		for k := range want {
			want[k], _ = strconv.ParseFloat(fs[k], 64)
		}
		r, v, err := cur.sat.Propagate(want[0])
		if err != nil { // the cases written to fail (33333, 33334) end in an error
			if cur.Norad < 33333 {
				t.Errorf("%d at %g min: %v", cur.Norad, want[0], err)
			}
			continue
		}
		for k := 0; k < 3; k++ {
			worstR = math.Max(worstR, math.Abs(r[k]-want[1+k]))
			worstV = math.Max(worstV, math.Abs(v[k]-want[4+k]))
		}
		if dr := math.Hypot(math.Hypot(r[0]-want[1], r[1]-want[2]), r[2]-want[3]); dr > 1e-3 {
			t.Errorf("%d at %g min: %.6f km off (got %.5f %.5f %.5f)", cur.Norad, want[0], dr, r[0], r[1], r[2])
		}
		points++
	}
	if points < 500 {
		t.Fatalf("only %d points compared", points)
	}
	t.Logf("%d points, %d satellites: worst %.2g km, %.2g km/s", points, len(seen), worstR, worstV)
}

func TestChecksumAndAlpha5(t *testing.T) {
	l1 := "1 00005U 58002B   00179.78495062  .00000023  00000-0  28098-4 0  4753"
	if checksum(l1) != 3 {
		t.Errorf("checksum %d, want 3", checksum(l1))
	}
	for s, want := range map[string]int{"25544": 25544, "A0001": 100001, "J1234": 181234, "P0000": 230000, "Z9999": 339999} {
		if got, _ := catalogNumber(s); got != want {
			t.Errorf("catalogNumber(%s) = %d, want %d", s, got, want)
		}
	}
}

func TestFormatTLE(t *testing.T) {
	epoch := time.Date(2026, 1, 1, 6, 0, 0, 0, time.UTC)
	l1, l2 := FormatTLE(99901, epoch, 98.7, 120, 0.0001, 0, 240, 14.25)
	if len(l1) != 69 || len(l2) != 69 {
		t.Fatalf("lengths %d %d:\n%s\n%s", len(l1), len(l2), l1, l2)
	}
	s, err := Parse("SIM", l1, l2)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Epoch.Equal(epoch) || s.Norad != 99901 || math.Abs(s.MeanMotion()-14.25) > 1e-9 {
		t.Errorf("read back %v %d %v", s.Epoch, s.Norad, s.MeanMotion())
	}
}
