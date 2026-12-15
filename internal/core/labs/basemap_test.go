// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestBasemapStyle(t *testing.T) {
	dir, regions := t.TempDir(), t.TempDir()
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "layers.json"), `[
		{"id":"background","type":"background"},
		{"id":"water","type":"fill","source":"protomaps","source-layer":"water"},
		{"id":"roads","type":"line","source":"protomaps","source-layer":"roads","minzoom":12}]`)
	b := &Basemap{Dir: dir, Regions: regions}
	mux := http.NewServeMux()
	b.Register(mux)
	get := func() (int, map[string]any) {
		r := httptest.NewRequest("GET", "/map/style.json", nil)
		r.Host = "station:8080"
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var s map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &s)
		return w.Code, s
	}

	if code, _ := get(); code != 404 {
		t.Fatalf("no map at all: got %d, want 404", code)
	}

	// A region alone shows from zoom 0.
	write(filepath.Join(regions, "benelux.pmtiles"), "x")
	_, s := get()
	ls := s["layers"].([]any)
	if len(ls) != 3 || ls[1].(map[string]any)["minzoom"] != nil {
		t.Fatalf("region only: %v", ls)
	}
	src := s["sources"].(map[string]any)["region-benelux"].(map[string]any)
	if src["url"] != "pmtiles://http://station:8080/map/regions/benelux.pmtiles" {
		t.Errorf("region url: %v", src["url"])
	}

	// With the world map, the region draws over it from zoom 6.
	write(filepath.Join(dir, "world.pmtiles"), "x")
	_, s = get()
	ls = s["layers"].([]any)
	var ids []string
	for _, l := range ls {
		ids = append(ids, l.(map[string]any)["id"].(string))
	}
	want := []string{"background", "world:water", "world:roads", "region-benelux:water", "region-benelux:roads"}
	if len(ids) != len(want) {
		t.Fatalf("layers %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("layers %v, want %v", ids, want)
		}
	}
	if z := ls[3].(map[string]any)["minzoom"]; z != float64(regionMinZoom) {
		t.Errorf("region water minzoom %v, want %d", z, regionMinZoom)
	}
	if z := ls[4].(map[string]any)["minzoom"]; z != float64(12) {
		t.Errorf("region roads minzoom %v, want its own 12", z)
	}
	if s["glyphs"] != "http://station:8080/map/fonts/{fontstack}/{range}.pbf" {
		t.Errorf("glyphs: %v", s["glyphs"])
	}
}

func TestWaterways(t *testing.T) {
	layers := []map[string]any{
		{"id": "water_river", "type": "line", "minzoom": 9.0, "paint": map[string]any{"line-color": "#123456", "line-width": 0.0}},
		{"id": "water_waterway_label", "type": "symbol"},
	}
	waterways(layers)
	f, _ := json.Marshal(layers[0]["filter"])
	if string(f) != `["in","kind","river","canal"]` {
		t.Errorf("river filter %s", f)
	}
	p := layers[0]["paint"].(map[string]any)
	if p["line-color"] != "#123456" {
		t.Errorf("river color %v, want the style's own", p["line-color"])
	}
	if w := p["line-width"].([]any); w[3] != 9 || w[4] != 1 {
		t.Errorf("river width at zoom 9: %v", w)
	}
	if f, _ := json.Marshal(layers[1]["filter"]); string(f) != `["in","kind","river","canal","stream"]` {
		t.Errorf("label filter %s", f)
	}
}

func TestRegionOrder(t *testing.T) {
	dir := t.TempDir()
	header := func(name string, maxZoom byte, w, s, e, n float64) {
		h := make([]byte, 127)
		copy(h, "PMTiles")
		h[7], h[101] = 3, maxZoom
		for i, v := range []float64{w, s, e, n} {
			binary.LittleEndian.PutUint32(h[102+4*i:], uint32(int32(v*1e7)))
		}
		if err := os.WriteFile(filepath.Join(dir, name+".pmtiles"), h, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	header("amsterdam", 15, 4.7, 52.3, 5.0, 52.45)
	header("benelux", 13, 2.5, 49.4, 7.3, 53.6)
	header("belgium", 13, 2.5, 49.4, 6.4, 51.5)
	got := names((&Basemap{Regions: dir}).regions())
	want := []string{"benelux", "belgium", "amsterdam"}
	if !slices.Equal(got, want) {
		t.Errorf("regions %v, want %v", got, want)
	}
}

func names(rs []region) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.name
	}
	return out
}

func TestBuiltinRegions(t *testing.T) {
	dir, regions := t.TempDir(), t.TempDir()
	builtin := filepath.Join(dir, builtinDir)
	if err := os.Mkdir(builtin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(builtin, "oost-vlaanderen.pmtiles"),
		filepath.Join(builtin, "amsterdam.pmtiles"),
		filepath.Join(regions, "amsterdam.pmtiles"),
	} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	paths := map[string]string{}
	for _, r := range (&Basemap{Dir: dir, Regions: regions}).regions() {
		paths[r.name] = r.path
	}
	want := map[string]string{
		"oost-vlaanderen": "builtin/oost-vlaanderen.pmtiles",
		"amsterdam":       "regions/amsterdam.pmtiles", // the station's own replaces the built-in
	}
	if len(paths) != len(want) || paths["oost-vlaanderen"] != want["oost-vlaanderen"] || paths["amsterdam"] != want["amsterdam"] {
		t.Errorf("regions %v, want %v", paths, want)
	}
}
