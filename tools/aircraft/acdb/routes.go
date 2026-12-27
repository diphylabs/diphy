// SPDX-License-Identifier: AGPL-3.0-or-later

package acdb

import (
	"bufio"
	"encoding/csv"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// From Virtual Radar Server's standing data, next to the airlines: where a callsign
// usually flies, the airports on the way, and the address blocks militaries use.
const (
	routesDir      = "routes" // one file per airline (KLM.csv), lines of callsign,ICAO-ICAO[-ICAO...]
	airportsFile   = "airports.csv"
	codeBlocksFile = "code-blocks.csv"
)

// Airport is one end or stop of a route.
type Airport struct {
	Code string  `json:"code"` // IATA when it has one, else ICAO
	Name string  `json:"name"`
	City string  `json:"city"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
}

type codeBlock struct{ start, end uint32 }

// reference holds the airports and military blocks, read once when first needed.
type reference struct {
	airports map[string]Airport
	blocks   []struct {
		codeBlock
		military bool
	}
}

func (d *DB) reference() *reference {
	if d.ref != nil {
		return d.ref
	}
	d.ref = &reference{airports: map[string]Airport{}}
	d.eachRow(airportsFile, func(get func(string) string) {
		lat, err1 := strconv.ParseFloat(get("Latitude"), 64)
		lon, err2 := strconv.ParseFloat(get("Longitude"), 64)
		if err1 != nil || err2 != nil {
			return
		}
		a := Airport{Code: get("IATA"), Name: get("Name"), City: get("Location"), Lat: lat, Lon: lon}
		if a.Code == "" {
			a.Code = get("Code")
		}
		if a.City == "" {
			a.City = a.Name
		}
		for _, k := range []string{get("Code"), get("ICAO")} {
			if k != "" {
				d.ref.airports[k] = a
			}
		}
	})
	d.eachRow(codeBlocksFile, func(get func(string) string) {
		start, err1 := strconv.ParseUint(get("Start"), 16, 32)
		end, err2 := strconv.ParseUint(get("Finish"), 16, 32)
		if err1 != nil || err2 != nil || end < start {
			return
		}
		d.ref.blocks = append(d.ref.blocks, struct {
			codeBlock
			military bool
		}{codeBlock{uint32(start), uint32(end)}, get("IsMilitary") == "1"})
	})
	return d.ref
}

// eachRow reads a CSV file of the database by its headings. Files joined together
// repeat them: such rows are left out. A missing file has no rows.
func (d *DB) eachRow(name string, row func(get func(string) string)) {
	f, err := os.Open(filepath.Join(d.dir, name))
	if err != nil {
		return
	}
	defer f.Close()
	r := csv.NewReader(bufio.NewReader(f))
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	head, err := r.Read()
	if err != nil {
		return
	}
	col := map[string]int{}
	for i, h := range head {
		head[i] = strings.TrimPrefix(h, "\ufeff")
		col[head[i]] = i
	}
	for {
		rec, err := r.Read()
		if err == io.EOF {
			return
		}
		if err != nil || len(rec) == 0 || strings.TrimPrefix(rec[0], "\ufeff") == head[0] {
			continue
		}
		row(func(k string) string {
			if i, ok := col[k]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		})
	}
}

// Military tells whether an ICAO address is in a block its country gives to its
// military. Blocks overlap: the smallest one that holds the address decides.
func (d *DB) Military(hex string) bool {
	n, err := strconv.ParseUint(hex, 16, 32)
	if d == nil || d.dir == "" || err != nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	mil, size := false, uint32(1<<31)
	for _, b := range d.reference().blocks {
		if uint32(n) >= b.start && uint32(n) <= b.end && b.end-b.start < size {
			mil, size = b.military, b.end-b.start
		}
	}
	return mil
}

// Route returns the airports a callsign usually flies between, in order, or nil.
// People submit these routes: they can be old or wrong, and a callsign can stop
// on the way, so callers should check them against where the aircraft is.
func (d *DB) Route(callsign string) []Airport {
	if _, ok := d.Operator(callsign); !ok {
		return nil // not an airline's callsign, and only a checked one names a file
	}
	cs := strings.ToUpper(strings.TrimSpace(callsign))
	num := strings.TrimLeft(cs[3:], "0")
	if num == "" || num[0] < '0' || num[0] > '9' {
		num = "0" + num
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := os.Open(filepath.Join(d.dir, routesDir, cs[:3]+".csv"))
	if err != nil {
		return nil
	}
	defer f.Close()
	want := cs[:3] + num + ","
	for sc := bufio.NewScanner(f); sc.Scan(); {
		stops, ok := strings.CutPrefix(sc.Text(), want)
		if !ok {
			continue
		}
		var out []Airport
		for _, code := range strings.Split(stops, "-") {
			a, known := d.reference().airports[strings.TrimSpace(code)]
			if !known {
				return nil
			}
			out = append(out, a)
		}
		if len(out) < 2 {
			return nil
		}
		return out
	}
	return nil
}
