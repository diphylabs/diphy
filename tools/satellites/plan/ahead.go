// SPDX-License-Identifier: AGPL-3.0-or-later

package plan

import (
	"slices"
	"time"

	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/orbit"
)

const (
	overheadEl = 80.0 // degrees: from here on a pass goes "almost straight overhead"
	goodEl     = 40.0 // degrees: lower than this no pass is called the best
	samePass   = 2 * time.Minute
)

// Link is one downlink of a pass to come, and what the plan does with it.
type Link struct {
	Key      string           `json:"key"`
	Downlink catalog.Downlink `json:"downlink"`
	State    string           `json:"state"`
	Radio    string           `json:"radio,omitempty"`
	Why      string           `json:"why,omitempty"`
	Chosen   string           `json:"chosen,omitempty"`
}

// Notable is why a pass is worth a look.
type Notable struct {
	Kind string `json:"kind"` // visible | first | best | overhead
	Text string `json:"text"`
}

// Ahead is a pass to come over the station, whether a radio records it or not. State,
// Radio and Why are those of its best downlink; State is "" when no radio may record it.
type Ahead struct {
	Norad int    `json:"norad"`
	Name  string `json:"name"`
	Group string `json:"group"`
	orbit.Pass
	State   string       `json:"state,omitempty"`
	Radio   string       `json:"radio,omitempty"`
	Why     string       `json:"why,omitempty"`
	Links   []Link       `json:"links"`
	Seen    *orbit.Sight `json:"seen,omitempty"` // when it can be seen with the naked eye
	Notable *Notable     `json:"notable,omitempty"`
}

// Recorded says whether a radio will record it, or is recording it.
func (a Ahead) Recorded() bool { return a.State == Record || a.State == Recording }

// pictures says whether the pass will give pictures, not a recording to listen to.
func (a Ahead) pictures() bool {
	return slices.ContainsFunc(a.Links, func(l Link) bool {
		return (l.State == Record || l.State == Recording) && l.Downlink.Decoder == catalog.SatDump
	})
}

// add puts a downlink's place in the plan on a pass.
func (a *Ahead) add(it Item) {
	a.Links = append(a.Links, Link{Key: it.Key, Downlink: it.Downlink, State: it.State, Radio: it.Radio, Why: it.Why, Chosen: it.Chosen})
	if a.State == "" || !a.Recorded() && (it.State == Record || it.State == Recording) {
		a.State, a.Radio, a.Why = it.State, it.Radio, it.Why
	}
}

// LookAhead lists every pass of the satellites over st from from to to that rises at least
// Listed degrees, each with what the plan (items) does with it, in the order they rise.
func LookAhead(st orbit.Station, sats []catalog.Satellite, get func(norad int) *orbit.Satellite, items []Item, from, to time.Time) []Ahead {
	out, used := []Ahead{}, make([]bool, len(items))
	for _, sat := range sats {
		el := get(sat.Norad)
		if el == nil {
			continue
		}
		for _, p := range el.Passes(st, from, to, Listed) {
			a := Ahead{Norad: sat.Norad, Name: sat.Name, Group: sat.Group, Pass: p, Links: []Link{}}
			for i, it := range items {
				if d := it.AOS.Sub(p.AOS); it.Norad == sat.Norad && d.Abs() < samePass {
					a.add(it)
					used[i] = true
				}
			}
			if sat.Bright() {
				a.Seen = el.Visible(st, p)
			}
			out = append(out, a)
		}
	}
	// What a radio elsewhere records is part of the plan too, although it does not pass here.
	for i, it := range items {
		if !used[i] && (it.State == Record || it.State == Recording) && it.LOS.After(from) {
			a := Ahead{Norad: it.Norad, Name: it.Name, Group: it.Group, Pass: it.Pass}
			a.add(it)
			out = append(out, a)
		}
	}
	slices.SortStableFunc(out, func(a, b Ahead) int { return a.AOS.Compare(b.AOS) })
	return out
}

// Point marks the passes worth a look, in the order they rise. received is how often the
// station has received each satellite: a first is only one when others came before it.
func Point(passes []Ahead, received map[int]int, now time.Time) {
	best := -1
	for i, a := range passes {
		if a.Recorded() && a.pictures() && a.Daylight && a.MaxEl >= goodEl && a.AOS.Before(now.Add(24*time.Hour)) && (best < 0 || a.MaxEl > passes[best].MaxEl) {
			best = i
		}
	}
	first := map[int]bool{}
	for i := range passes {
		a := &passes[i]
		switch {
		case a.Seen != nil:
			a.Notable = &Notable{"visible", "You can see it with the naked eye"}
		case a.Recorded() && len(received) > 0 && received[a.Norad] == 0 && !first[a.Norad]:
			a.Notable = &Notable{"first", "Not received here yet"}
		case i == best:
			a.Notable = &Notable{"best", "The best daylight pass of the next 24 hours"}
		case a.Recorded() && a.MaxEl >= overheadEl:
			a.Notable = &Notable{"overhead", "Almost straight overhead"}
		}
		if a.Recorded() {
			first[a.Norad] = true
		}
	}
}
