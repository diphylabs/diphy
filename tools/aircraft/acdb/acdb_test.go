// SPDX-License-Identifier: AGPL-3.0-or-later

package acdb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookup(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 4 holds one address itself and splits 4C into a file of its own.
	write("4.json", `{"0621D":{"r":"PH-BXA","t":"B738"},"children":["4C"]}`)
	write("4C.json", `{"A2D1":{"r":"EI-DCL","t":"B738"}}`)
	write("aircraft_types/icao_aircraft_types.json", `{"B738":{"desc":"L2J","wtc":"M"}}`)
	write("doc8643.json", `[
		{"Designator":"B738","ManufacturerCode":"BOEING","ModelFullName":"737-800 BBJ2"},
		{"Designator":"B738","ManufacturerCode":"BOEING","ModelFullName":"737-800"},
		{"Designator":"B738","ManufacturerCode":"BOEING","ModelFullName":"BBJ-2"}]`)
	db := Open(dir)
	if in, ok := db.Lookup("40621d"); !ok || in.Registration != "PH-BXA" || in.TypeDesc != "L2J" || in.WTC != "M" ||
		in.TypeName != "Boeing 737-800" || in.Country != "United Kingdom" {
		t.Errorf("40621D: %+v %v", in, ok)
	}
	if in, ok := db.Lookup("4CA2D1"); !ok || in.Registration != "EI-DCL" {
		t.Errorf("4CA2D1 (child shard): %+v %v", in, ok)
	}
	if in, ok := db.Lookup("4CFFFF"); ok || in.Country != "" {
		t.Errorf("4CFFFF (not in the database): %+v %v", in, ok)
	}
	for _, hex := range []string{"F0D101", "~4CA2D1", "4CA"} {
		if in, ok := db.Lookup(hex); ok {
			t.Errorf("%s: unexpected %+v", hex, in)
		}
	}
	if _, ok := Open("").Lookup("40621D"); ok {
		t.Error("empty database found something")
	}
}

func TestTypeNames(t *testing.T) {
	dir := t.TempDir()
	rows := `[
		{"Designator":"C172","ManufacturerCode":"AVIONES COLOMBIA","ModelFullName":"172"},
		{"Designator":"C172","ManufacturerCode":"CESSNA","ModelFullName":"172 Skyhawk"},
		{"Designator":"C172","ManufacturerCode":"CESSNA","ModelFullName":"172"},
		{"Designator":"A359","ManufacturerCode":"AIRBUS","ModelFullName":"ACJ-350-900"},
		{"Designator":"A359","ManufacturerCode":"AIRBUS","ModelFullName":"A-350-900 XWB"},
		{"Designator":"EC35","ManufacturerCode":"AIRBUS HELICOPTERS","ModelFullName":"HE-26"},
		{"Designator":"EC35","ManufacturerCode":"AIRBUS HELICOPTERS","ModelFullName":"EC-135"},
		{"Designator":"AT76","ManufacturerCode":"ATR","ModelFullName":"ATR-72-600"}]`
	if err := os.WriteFile(filepath.Join(dir, "doc8643.json"), []byte(rows), 0o644); err != nil {
		t.Fatal(err)
	}
	db := Open(dir)
	db.loadTypeNames()
	for des, want := range map[string]string{
		"C172": "Cessna 172", "A359": "Airbus A-350-900 XWB", "EC35": "Airbus Helicopters EC-135", "AT76": "ATR-72-600",
	} {
		if got := db.typeNames[des]; got != want {
			t.Errorf("%s: %q, want %q", des, got, want)
		}
	}
}

func TestOperator(t *testing.T) {
	dir := t.TempDir()
	csv := "\ufeffCode,Name,ICAO,IATA,PositioningFlightPattern,CharterFlightPattern\n" +
		"BA,British Airways,BAW,BA,9\\d\\d\\d,\n" +
		"U2,easyJet,EZY,U2,,\n" +
		"1B,Abacus International,,1B,,\n"
	if err := os.WriteFile(filepath.Join(dir, "airlines.csv"), []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	db := Open(dir)
	if op, ok := db.Operator("baw123 "); !ok || op != (Operator{Name: "British Airways", ICAO: "BAW", IATA: "BA"}) {
		t.Errorf("BAW123: %+v %v", op, ok)
	}
	if op, ok := db.Operator("EZY12AB"); !ok || op.Name != "easyJet" {
		t.Errorf("EZY12AB: %+v %v", op, ok)
	}
	for _, cs := range []string{"", "BAW", "BAWX12", "N123AB", "GABCD", "QQQ123"} {
		if op, ok := db.Operator(cs); ok {
			t.Errorf("%q: unexpected %+v", cs, op)
		}
	}
}

func TestCountry(t *testing.T) {
	for hex, want := range map[string]string{
		"A00000": "United States", "AFFFFF": "United States", "4CA2D1": "Ireland", "3C6444": "Germany",
		"000000": "", "B00000": "", "4CA": "", "ZZZZZZ": "",
	} {
		if got := Country(hex); got != want {
			t.Errorf("%s: %q, want %q", hex, got, want)
		}
	}
	for i := 1; i < len(countries); i++ {
		if countries[i].start <= countries[i-1].end {
			t.Fatalf("blocks %s and %s overlap or are out of order", countries[i-1].name, countries[i].name)
		}
	}
}
