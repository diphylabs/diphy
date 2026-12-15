// SPDX-License-Identifier: AGPL-3.0-or-later

package scan

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"diphy/internal/core/config"
)

// Scan plan: a radio's survey ranges are swept at one bin width. Band layers,
// given in a radio's ranges with their own bin width ("169M-170M:5k"), are
// swept at that width every few seconds between the survey's hops
// (diphy-soapy schedules them); the survey's bins inside a band layer are
// masked, so every frequency has one owner.

const (
	mergeGap      = 2e6             // band layers closer than this are swept as one
	burstyRevisit = 3 * time.Second // default revisit time of a band layer
)

type layerSpec struct {
	lo, hi, bin float64
	revisit     time.Duration
	names       []string
}

// bandLayers returns the band layers given (ranges with their own bin width), merged.
func bandLayers(explicit []layerSpec) []layerSpec {
	specs := append([]layerSpec(nil), explicit...)
	sort.Slice(specs, func(i, j int) bool { return specs[i].lo < specs[j].lo })
	var out []layerSpec
	for _, s := range specs {
		if n := len(out); n > 0 && s.lo <= out[n-1].hi+mergeGap {
			m := &out[n-1]
			m.hi = math.Max(m.hi, s.hi)
			m.bin = math.Min(m.bin, s.bin)
			m.revisit = min(m.revisit, s.revisit)
			for _, nm := range s.names {
				if !contains(m.names, nm) {
					m.names = append(m.names, nm)
				}
			}
			continue
		}
		out = append(out, s)
	}
	return out
}

func contains(v []string, s string) bool {
	for _, x := range v {
		if x == s {
			return true
		}
	}
	return false
}

// withBandLayers appends the band layers to a scanner's survey segments and
// masks the survey where they take over. Segments must be normalized.
func withBandLayers(sc *config.Scanner, explicit []layerSpec) error {
	base := sc.Segments
	layers := bandLayers(explicit)
	if len(layers) == 0 {
		return nil
	}
	direct := len(base) > 0 && base[0].DirectSampling
	for i := range base {
		for _, l := range layers {
			if l.lo < base[i].Hi && l.hi > base[i].Lo {
				base[i].Mask = append(base[i].Mask, [2]float64{l.lo, l.hi})
			}
		}
	}
	for _, l := range layers {
		name := strings.Join(l.names, ", ")
		if len(l.names) > 3 {
			name = strings.Join(l.names[:3], ", ") + fmt.Sprintf(" +%d", len(l.names)-3)
		}
		sc.Segments = append(sc.Segments, config.Segment{
			Range: fmt.Sprintf("%.0f-%.0f", l.lo, l.hi), Bin: fmt.Sprintf("%.0f", l.bin),
			Revisit: l.revisit.String(), Band: name, DirectSampling: direct,
		})
	}
	return sc.Normalize()
}
