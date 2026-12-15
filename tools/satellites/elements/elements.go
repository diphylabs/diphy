// SPDX-License-Identifier: AGPL-3.0-or-later

// Package elements keeps the orbital elements the Satellites tool predicts with:
// the newest element set of each satellite, from CelesTrak when the server can
// reach it, from a file someone pastes or uploads when it cannot (a station is
// often offline), and from the set bundled into the image when it was built.
// Elements age: a week is fine, a month puts a pass several seconds off.
package elements

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/tools/satellites/model"
	"diphy/tools/satellites/orbit"
)

// Sources of element sets.
const (
	CelesTrak = "celestrak"
	Upload    = "upload"
	Bundled   = "bundled"
	Simulated = "simulator"
)

// Old is when elements are too old to rely on for a pass's timing.
const Old = 14 * 24 * time.Hour

// Store holds the elements.
type Store struct {
	DB   *gorm.DB
	URLs []string // fetched in turn; {NORAD} in one is filled in for each satellite still missing
	// Wanted lists the satellites the catalogue has, so missing ones are fetched by number.
	Wanted func() []int
	// Changed is called after new elements arrive.
	Changed func()

	mu      sync.RWMutex
	sats    map[int]*orbit.Satellite
	sources map[int]string
	fetched time.Time // last successful fetch
	tried   time.Time
	problem string
}

// New makes a store over gdb.
func New(gdb *gorm.DB) *Store {
	return &Store{DB: gdb, sats: map[int]*orbit.Satellite{}, sources: map[int]string{}}
}

// Load reads what is stored, then the bundled file (if newer) and the simulated satellites.
func (s *Store) Load(bundled string, sims []orbit.TLE) error {
	var rows []model.Elements
	if err := s.DB.Find(&rows).Error; err != nil {
		return fmt.Errorf("load elements: %w", err)
	}
	s.mu.Lock()
	for _, r := range rows {
		if sat, err := orbit.Parse(r.Name, r.Line1, r.Line2); err == nil {
			s.sats[r.Norad], s.sources[r.Norad] = sat, r.Source
			if r.Source == CelesTrak && r.UpdatedAt.After(s.fetched) {
				s.fetched = r.UpdatedAt
			}
		}
	}
	s.mu.Unlock()
	if bundled != "" {
		if b, err := os.ReadFile(bundled); err == nil {
			sats, _ := orbit.ParseAll(string(b))
			n := s.put(sats, Bundled)
			slog.Info("bundled elements", "file", bundled, "sets", len(sats), "newer", n)
		}
	}
	var simSats []*orbit.Satellite
	for _, t := range sims {
		if sat, err := orbit.Parse(t.Name, t.Line1, t.Line2); err == nil {
			simSats = append(simSats, sat)
		}
	}
	s.put(simSats, Simulated)
	return nil
}

// put keeps the element sets newer than those held; it returns how many.
func (s *Store) put(sats []*orbit.Satellite, source string) int {
	var rows []model.Elements
	s.mu.Lock()
	for _, sat := range sats {
		if old := s.sats[sat.Norad]; old != nil && !sat.Epoch.After(old.Epoch) && !(source == Simulated && old.Line1 != sat.Line1) {
			continue
		}
		s.sats[sat.Norad], s.sources[sat.Norad] = sat, source
		rows = append(rows, model.Elements{Norad: sat.Norad, Name: sat.Name, Line1: sat.Line1, Line2: sat.Line2,
			Epoch: sat.Epoch, Source: source, UpdatedAt: time.Now()})
	}
	s.mu.Unlock()
	if len(rows) > 0 && s.DB != nil {
		if err := s.DB.Clauses(clause.OnConflict{UpdateAll: true}).CreateInBatches(rows, 200).Error; err != nil {
			slog.Error("store elements", "err", err)
		}
	}
	if len(rows) > 0 && s.Changed != nil {
		s.Changed()
	}
	return len(rows)
}

// Add reads element sets from text (a file pasted or uploaded) and keeps the newer ones.
func (s *Store) Add(text, source string) (read, newer int, problems []string) {
	sats, problems := orbit.ParseAll(text)
	if len(sats) > 5000 {
		sats = sats[:5000]
	}
	return len(sats), s.put(sats, source), problems
}

// Get returns a satellite's elements.
func (s *Store) Get(norad int) (*orbit.Satellite, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sats[norad], s.sources[norad]
}

// Text is every element set held, in the three-line form (for SatDump).
func (s *Store) Text() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ns := make([]int, 0, len(s.sats))
	for n := range s.sats {
		ns = append(ns, n)
	}
	sort.Ints(ns)
	var b strings.Builder
	for _, n := range ns {
		sat := s.sats[n]
		name := sat.Name
		if name == "" {
			name = fmt.Sprint(n)
		}
		fmt.Fprintf(&b, "%s\n%s\n%s\n", name, sat.Line1, sat.Line2)
	}
	return b.String()
}

// Status is how fresh the elements are.
type Status struct {
	Sets    int       `json:"sets"`
	Fetched time.Time `json:"fetched,omitzero"` // last update from the internet
	Tried   time.Time `json:"tried,omitzero"`
	Problem string    `json:"problem,omitempty"` // why the last fetch failed
	Online  bool      `json:"online"`            // fetching is configured
}

func (s *Store) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Status{Sets: len(s.sats), Fetched: s.fetched, Tried: s.tried, Problem: s.problem, Online: len(s.URLs) > 0}
}

// Run fetches new elements twice a day (hourly while that fails), until ctx ends.
func (s *Store) Run(ctx context.Context) {
	if len(s.URLs) == 0 {
		return
	}
	for {
		wait := 12 * time.Hour
		s.mu.RLock()
		due := time.Since(s.fetched) > 11*time.Hour
		s.mu.RUnlock()
		if due {
			if err := s.Fetch(ctx); err != nil {
				wait = time.Hour
			}
		} else {
			s.mu.RLock()
			wait = max(time.Minute, 12*time.Hour-time.Since(s.fetched))
			s.mu.RUnlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Fetch gets the element sets from the configured URLs now.
func (s *Store) Fetch(ctx context.Context) error {
	cl := &http.Client{Timeout: 30 * time.Second}
	get := func(url string) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "DiphyLabs-Satellites/1")
		resp, err := cl.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return "", fmt.Errorf("%s: %s", url, resp.Status)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		return string(b), err
	}
	var errs []string
	got, newer := 0, 0
	var perSat []string
	for _, u := range s.URLs {
		if strings.Contains(u, "{NORAD}") {
			perSat = append(perSat, u)
			continue
		}
		text, err := get(u)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		r, n, _ := s.Add(text, CelesTrak)
		got, newer = got+r, newer+n
	}
	// Satellites of the catalogue that no group file had, one by one; not when
	// every group failed (no internet: each would wait out its timeout).
	if groups := len(s.URLs) - len(perSat); s.Wanted != nil && (groups == 0 || len(errs) < groups) {
		for _, n := range s.Wanted() {
			if sat, src := s.Get(n); (sat != nil && src == CelesTrak && time.Since(sat.Epoch) < 3*24*time.Hour) || src == Simulated {
				continue
			}
			for _, u := range perSat {
				text, err := get(strings.ReplaceAll(u, "{NORAD}", fmt.Sprint(n)))
				if err != nil {
					errs = append(errs, err.Error())
					continue
				}
				r, k, _ := s.Add(text, CelesTrak)
				got, newer = got+r, newer+k
				break
			}
		}
	}
	s.mu.Lock()
	s.tried = time.Now()
	if got > 0 {
		s.fetched, s.problem = time.Now(), ""
	} else if len(errs) > 0 {
		s.problem = errs[0]
	}
	s.mu.Unlock()
	if got == 0 {
		slog.Warn("could not fetch orbital elements", "err", strings.Join(errs, "; "))
		return fmt.Errorf("no elements fetched: %s", strings.Join(errs, "; "))
	}
	slog.Info("orbital elements fetched", "sets", got, "newer", newer)
	return nil
}
