// SPDX-License-Identifier: AGPL-3.0-or-later

// Package acdb looks aircraft up by ICAO address in the aircraft database that
// ships with dump1090-fa (public_html/db): JSON files sharded by address prefix,
// "A.json" holding the addresses under A (keyed by the rest of the address) and
// naming its children ("A0" ... "AF") split into files of their own.
//
// Virtual Radar Server's standing data (CC0) is added next to it at build time: its
// airlines, for the operator behind a callsign, and its routes, airports and military
// address blocks (routes.go). ICAO's aircraft type designators
// (Doc 8643, as doc8643.icao.int serves them), for the type's full name, are not
// shipped: the station fetches them itself (types.go). The country comes from
// ICAO's address blocks (country.go).
package acdb

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
)

const (
	typesFile    = "doc8643.json"
	airlinesFile = "airlines.csv"
)

// Info is what the database knows about an aircraft.
type Info struct {
	Registration string `json:"registration,omitempty"`
	TypeCode     string `json:"type_code,omitempty"` // ICAO type designator, e.g. A320
	TypeDesc     string `json:"type_desc,omitempty"` // ICAO description, e.g. L2J
	WTC          string `json:"wtc,omitempty"`       // wake turbulence category
	TypeName     string `json:"type_name,omitempty"` // manufacturer and model, e.g. Airbus A-320
	Country      string `json:"country,omitempty"`   // State of registry, from the address block
}

// Operator is the airline behind a callsign.
type Operator struct {
	Name string `json:"name"`
	ICAO string `json:"icao"`
	IATA string `json:"iata,omitempty"`
}

type entry struct {
	R string `json:"r"`
	T string `json:"t"`
}

type shard struct {
	entries  map[string]entry
	children map[string]bool
}

type typeInfo struct {
	Desc string `json:"desc"`
	WTC  string `json:"wtc"`
}

// DB reads shards on demand and keeps them.
type DB struct {
	dir       string
	typesPath string // Doc 8643's file

	mu        sync.Mutex
	shards    map[string]*shard // nil entry: file missing or unreadable
	types     map[string]typeInfo
	typeNames map[string]string // designator -> manufacturer and model
	airlines  map[string]Operator
	cache     map[string]Info
	ref       *reference
}

// Open uses the database in dir; an empty or missing dir gives an empty database.
func Open(dir string) *DB {
	return &DB{dir: dir, typesPath: filepath.Join(dir, typesFile), shards: map[string]*shard{}, cache: map[string]Info{}}
}

// UseTypes reads the type designators (Doc 8643) from path from now on, as FetchTypes saved them.
func (d *DB) UseTypes(path string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.typesPath, d.typeNames, d.cache = path, nil, map[string]Info{}
}

func (d *DB) load(prefix string) *shard {
	if s, ok := d.shards[prefix]; ok {
		return s
	}
	var s *shard
	if raw, err := os.ReadFile(filepath.Join(d.dir, prefix+".json")); err == nil {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) == nil {
			s = &shard{entries: make(map[string]entry, len(m)), children: map[string]bool{}}
			for k, v := range m {
				if k == "children" {
					var ch []string
					_ = json.Unmarshal(v, &ch)
					for _, c := range ch {
						s.children[c] = true
					}
					continue
				}
				var e entry
				if json.Unmarshal(v, &e) == nil {
					s.entries[k] = e
				}
			}
		}
	}
	d.shards[prefix] = s
	return s
}

func (d *DB) loadTypes() {
	if d.types != nil {
		return
	}
	d.types = map[string]typeInfo{}
	if raw, err := os.ReadFile(filepath.Join(d.dir, "aircraft_types", "icao_aircraft_types.json")); err == nil {
		_ = json.Unmarshal(raw, &d.types)
	}
}

// loadTypeNames reads Doc 8643, which lists a designator once per model it
// covers (A320: "A-320" and "A-320 Prestige"; C172: Cessna's and licence
// builds, B789: "787-9 Dreamliner" and "787-9 BBJ"). The name kept is the most
// common manufacturer's model that matches the designator best, leaving out VIP
// fits, the shortest on a tie: Airbus A-320, Cessna 172, Boeing 787-9 Dreamliner.
func (d *DB) loadTypeNames() {
	if d.typeNames != nil {
		return
	}
	d.typeNames = map[string]string{}
	raw, err := os.ReadFile(d.typesPath)
	if err != nil {
		return
	}
	var rows []struct {
		Designator       string
		ManufacturerCode string
		ModelFullName    string
	}
	if json.Unmarshal(raw, &rows) != nil {
		return
	}
	makers := map[string]map[string]int{} // designator -> manufacturer -> models
	for _, r := range rows {
		if r.Designator == "" || r.ManufacturerCode == "" {
			continue
		}
		if makers[r.Designator] == nil {
			makers[r.Designator] = map[string]int{}
		}
		makers[r.Designator][r.ManufacturerCode]++
	}
	best := map[string]struct {
		maker, model string
		score        int
	}{}
	for _, r := range rows {
		m := makers[r.Designator]
		if m == nil || r.ModelFullName == "" {
			continue
		}
		b, seen := best[r.Designator]
		score := common(r.Designator, r.ModelFullName)
		if vip(r.ModelFullName) {
			score = -1
		}
		switch {
		case !seen:
		case m[r.ManufacturerCode] != m[b.maker]:
			if m[r.ManufacturerCode] < m[b.maker] {
				continue
			}
		case r.ManufacturerCode != b.maker:
			if r.ManufacturerCode > b.maker { // a tie between manufacturers: any fixed choice
				continue
			}
		case score < b.score || score == b.score && len(r.ModelFullName) >= len(b.model):
			continue
		}
		b.maker, b.model, b.score = r.ManufacturerCode, r.ModelFullName, score
		best[r.Designator] = b
	}
	for des, b := range best {
		if hasWord(b.model, strings.Fields(b.maker)[0]) {
			d.typeNames[des] = b.model // ATR-72-600, not ATR ATR-72-600
		} else {
			d.typeNames[des] = makerName(b.maker) + " " + b.model
		}
	}
}

// vip tells business and VIP fits of airliners (737-800 BBJ2, ACJ-350-900).
func vip(model string) bool {
	for _, w := range []string{"BBJ", "BBJ2", "BBJ3", "ACJ", "PRESTIGE", "VIP"} {
		if hasWord(model, w) {
			return true
		}
	}
	return false
}

// hasWord tells whether s has w as one of its words, ignoring case; words are
// split at anything but letters, so ACJ-350-900 has ACJ.
func hasWord(s, w string) bool {
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if strings.EqualFold(f, w) {
			return true
		}
	}
	return false
}

// common is the length of the longest common subsequence of a designator and a
// model name, ignoring case and punctuation: A20N and "A-320neo" share A, 2, 0, N.
func common(des, model string) int {
	a := []rune(strings.ToUpper(des))
	var b []rune
	for _, r := range strings.ToUpper(model) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b = append(b, r)
		}
	}
	prev, cur := make([]int, len(b)+1), make([]int, len(b)+1)
	for i := range a {
		for j := range b {
			switch {
			case a[i] == b[j]:
				cur[j+1] = prev[j] + 1
			case cur[j] > prev[j+1]:
				cur[j+1] = cur[j]
			default:
				cur[j+1] = prev[j+1]
			}
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// makerName softens Doc 8643's capitals: AIRBUS HELICOPTERS becomes Airbus
// Helicopters. Words of three letters or fewer are mostly acronyms (ATR, PZL)
// and stay as they are.
func makerName(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if len([]rune(w)) > 3 {
			r := []rune(strings.ToLower(w))
			r[0] = unicode.ToUpper(r[0])
			words[i] = string(r)
		}
	}
	return strings.Join(words, " ")
}

func (d *DB) loadAirlines() {
	if d.airlines != nil {
		return
	}
	d.airlines = map[string]Operator{}
	f, err := os.Open(filepath.Join(d.dir, airlinesFile))
	if err != nil {
		return
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	head, err := r.Read()
	if err != nil {
		return
	}
	col := map[string]int{}
	for i, h := range head {
		col[strings.TrimPrefix(h, "\ufeff")] = i
	}
	name, hasName := col["Name"]
	icao, hasICAO := col["ICAO"]
	iata, hasIATA := col["IATA"]
	if !hasName || !hasICAO {
		return
	}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(rec) <= max(name, icao) {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(rec[icao]))
		if len(code) != 3 || strings.TrimSpace(rec[name]) == "" {
			continue
		}
		op := Operator{Name: strings.TrimSpace(rec[name]), ICAO: code}
		if hasIATA && iata < len(rec) {
			op.IATA = strings.TrimSpace(rec[iata])
		}
		d.airlines[code] = op
	}
}

// Operator returns the airline a callsign belongs to. An airline callsign is
// the operator's three-letter ICAO designator and a flight number that starts
// with a digit (BAW123, EZY12AB); anything else (a registration such as N123AB
// or GABCD) has no operator.
func (d *DB) Operator(callsign string) (Operator, bool) {
	cs := strings.ToUpper(strings.TrimSpace(callsign))
	if d == nil || d.dir == "" || len(cs) < 4 || cs[3] < '0' || cs[3] > '9' {
		return Operator{}, false
	}
	for _, c := range cs[:3] {
		if c < 'A' || c > 'Z' {
			return Operator{}, false
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.loadAirlines()
	op, ok := d.airlines[cs[:3]]
	return op, ok
}

// Lookup returns what the database knows about an ICAO address (hex), and
// whether it knows anything.
func (d *DB) Lookup(hex string) (Info, bool) {
	hex = strings.ToUpper(hex)
	if d == nil || d.dir == "" || len(hex) != 6 { // also "~..." (non-ICAO TIS-B addresses), not in the database
		return Info{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if in, ok := d.cache[hex]; ok {
		return in, in != Info{}
	}
	in := Info{Country: Country(hex)}
	for level := 1; level < len(hex); level++ {
		s := d.load(hex[:level])
		if s == nil {
			break
		}
		if e, ok := s.entries[hex[level:]]; ok {
			in.Registration, in.TypeCode = e.R, e.T
			if e.T != "" {
				d.loadTypes()
				d.loadTypeNames()
				t := d.types[e.T]
				in.TypeDesc, in.WTC, in.TypeName = t.Desc, t.WTC, d.typeNames[e.T]
			}
			break
		}
		if !s.children[hex[:level+1]] {
			break
		}
	}
	if len(d.cache) > 50000 {
		d.cache = map[string]Info{}
	}
	d.cache[hex] = in
	return in, in != Info{}
}
