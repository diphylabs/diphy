// SPDX-License-Identifier: AGPL-3.0-or-later

package acdb

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRoute(t *testing.T) {
	const head = "\ufeffCode,Name,ICAO,IATA,Location,CountryISO2,Latitude,Longitude,AltitudeFeet\n"
	d := Open(write(t, map[string]string{
		"airlines.csv": "Code,Name,ICAO,IATA\nKL,KLM,KLM,KL\n",
		// Two files joined, as the image build leaves them, and an airport without a city or IATA code.
		"airports.csv":   head + "EHAM,Schiphol,EHAM,AMS,Amsterdam,NL,52.31,4.76,-11\n" + head + "LPPT,\"Humberto Delgado, Lisbon\",LPPT,LIS,Lisbon,PT,38.77,-9.13,374\nEDXX,Small Field,EDXX,,,DE,50,8,1\n",
		"routes/KLM.csv": "KLM16,EHAM-EDXX\nKLM1695,EHAM-LPPT\nKLM7,EHAM-ZZZZ\nKLM0A,LPPT-EHAM\n",
	}))
	r := d.Route("KLM1695 ")
	if len(r) != 2 || r[0].Code != "AMS" || r[1].Code != "LIS" || r[1].City != "Lisbon" || r[1].Lat != 38.77 {
		t.Errorf("KLM1695: %+v", r)
	}
	if r := d.Route("KLM016"); len(r) != 2 || r[1].Code != "EDXX" || r[1].City != "Small Field" {
		t.Errorf("leading zero, no IATA code: %+v", r)
	}
	if r := d.Route("KLM00A"); len(r) != 2 || r[0].Code != "LIS" {
		t.Errorf("only zeros before a letter: %+v", r)
	}
	for _, cs := range []string{"KLM169", "KLM7", "PHABC", "", "../1", "XYZ12"} {
		if r := d.Route(cs); r != nil {
			t.Errorf("%q: %+v, want none", cs, r)
		}
	}
	if r := Open("").Route("KLM1695"); r != nil {
		t.Errorf("no database: %+v", r)
	}
}

func TestMilitary(t *testing.T) {
	d := Open(write(t, map[string]string{
		"code-blocks.csv": "\ufeffStart,Finish,Count,Bitmask,SignificantBitmask,IsMilitary,CountryISO2\n" +
			"480000,487FFF,32768,480000,FF8000,0,NL\n480000,480FFF,4096,480000,FFF000,1,NL\n",
	}))
	for hex, want := range map[string]bool{"480123": true, "484123": false, "000001": false, "~48012": false, "": false} {
		if got := d.Military(hex); got != want {
			t.Errorf("%q: %v, want %v", hex, got, want)
		}
	}
}
