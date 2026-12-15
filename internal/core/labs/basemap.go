// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"cmp"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Basemap serves the map tools' base map from files Labs keeps, so the maps work
// without internet: a world map to zoom 6 and a default region that ship with the
// image, the regional extracts put in the regions folder for street detail, and
// the fonts and icons the style needs. The tools' pages get its MapLibre GL style
// at /map/style.json and read the PMTiles archives by range requests.
type Basemap struct {
	Dir     string // world.pmtiles, layers.json, fonts/, sprites/, builtin/
	Regions string // one PMTiles archive per region, any name
}

// builtinDir holds the regions that ship with the image, under Dir: a region of
// the same name in Regions replaces one of them.
const builtinDir = "builtin"

// regionMinZoom is where the regions take over from the world map, whose
// detail ends at zoom 6.
const regionMinZoom = 6

const basemapAttribution = `<a href="https://protomaps.com">Protomaps</a> &copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a>`

func (b *Basemap) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /map/style.json", b.style)
	mux.Handle("/map/regions/", http.StripPrefix("/map/regions/", http.FileServer(http.Dir(b.Regions))))
	mux.Handle("/map/", http.StripPrefix("/map/", http.FileServer(http.Dir(b.Dir))))
}

// region is a regional extract: its name (the file name without .pmtiles) and
// where /map/ serves it.
type region struct {
	name, path string
	maxZoom    int
	area       float64
}

// regions lists the regional extracts, the built-in ones and those in Regions,
// the least detailed first so a more detailed one draws over it where they
// overlap: a country to zoom 13 under a city to zoom 15.
func (b *Basemap) regions() []region {
	byName := map[string]region{}
	scan := func(dir, prefix string) {
		ms, _ := filepath.Glob(filepath.Join(dir, "*.pmtiles"))
		for _, m := range ms {
			name := strings.TrimSuffix(filepath.Base(m), ".pmtiles")
			z, area := pmtilesExtent(m)
			byName[name] = region{name, prefix + url.PathEscape(name) + ".pmtiles", z, area}
		}
	}
	if b.Dir != "" {
		scan(filepath.Join(b.Dir, builtinDir), builtinDir+"/")
	}
	scan(b.Regions, "regions/") // after: the station's own replace the built-in
	rs := make([]region, 0, len(byName))
	for _, r := range byName {
		rs = append(rs, r)
	}
	slices.SortFunc(rs, func(a, b region) int {
		if a.maxZoom != b.maxZoom {
			return a.maxZoom - b.maxZoom
		}
		if a.area != b.area {
			return -cmp.Compare(a.area, b.area)
		}
		return strings.Compare(a.name, b.name)
	})
	return rs
}

// pmtilesExtent reads a PMTiles v3 archive's maximum zoom and the area of its
// bounds in square degrees from its header; zero for a file it cannot read.
func pmtilesExtent(path string) (maxZoom int, area float64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	h := make([]byte, 127)
	if _, err := io.ReadFull(f, h); err != nil || string(h[:7]) != "PMTiles" || h[7] != 3 {
		return 0, 0
	}
	e7 := func(o int) float64 { return float64(int32(binary.LittleEndian.Uint32(h[o:]))) / 1e7 }
	return int(h[101]), (e7(110) - e7(102)) * (e7(114) - e7(106))
}

// style draws the world map first and each region over it, all with the same
// layers. Inside a region its own tiles cover the world's from zoom 6 on;
// outside, only the world map has tiles.
func (b *Basemap) style(w http.ResponseWriter, r *http.Request) {
	raw, err := os.ReadFile(filepath.Join(b.Dir, "layers.json"))
	if err != nil {
		http.Error(w, "no base map style (layers.json)", http.StatusNotFound)
		return
	}
	var layers []map[string]any
	if err := json.Unmarshal(raw, &layers); err != nil {
		http.Error(w, "layers.json: "+err.Error(), http.StatusInternalServerError)
		return
	}
	waterways(layers)
	base := requestOrigin(r) + "/map/"
	sources := map[string]any{}
	var out []map[string]any
	add := func(id, file string, minZoom int) {
		src := map[string]any{"type": "vector", "url": "pmtiles://" + base + file}
		if len(sources) == 0 {
			src["attribution"] = basemapAttribution // once: the regions are the same data
		}
		sources[id] = src
		for _, l := range layers {
			if l["type"] == "background" {
				if len(sources) == 1 {
					out = append(out, l)
				}
				continue
			}
			c := make(map[string]any, len(l))
			for k, v := range l {
				c[k] = v
			}
			c["id"], c["source"] = id+":"+l["id"].(string), id
			if z, _ := l["minzoom"].(float64); z < float64(minZoom) {
				c["minzoom"] = minZoom
			}
			out = append(out, c)
		}
	}
	regionsFrom := 0
	if _, err := os.Stat(filepath.Join(b.Dir, "world.pmtiles")); err == nil {
		add("world", "world.pmtiles", 0)
		regionsFrom = regionMinZoom
	}
	for _, r := range b.regions() {
		add("region-"+r.name, r.path, regionsFrom)
	}
	if len(sources) == 0 {
		http.Error(w, "no base map: world.pmtiles is missing and no region is installed", http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // a region may be added at any time
	writeJSON(w, http.StatusOK, map[string]any{
		"version": 8,
		"glyphs":  base + "fonts/{fontstack}/{range}.pbf",
		"sprite":  base + "sprites/light",
		"sources": sources,
		"layers":  out,
	})
}

// waterways makes rivers and canals show. Protomaps' light style draws rivers
// from 0 px wide at zoom 9, so they appear only past zoom 10, and has no layer
// for canals, which the tiles carry from zoom 9 like rivers.
func waterways(layers []map[string]any) {
	for _, l := range layers {
		switch l["id"] {
		case "water_river":
			l["filter"] = []any{"in", "kind", "river", "canal"}
			l["paint"] = map[string]any{
				"line-color": paintColor(l, "#80deea"),
				"line-width": []any{"interpolate", []any{"exponential", 1.6}, []any{"zoom"}, 9, 1, 12, 2, 18, 12},
			}
		case "water_waterway_label":
			l["filter"] = []any{"in", "kind", "river", "canal", "stream"}
		}
	}
}

func paintColor(l map[string]any, fallback string) any {
	if p, ok := l["paint"].(map[string]any); ok && p["line-color"] != nil {
		return p["line-color"]
	}
	return fallback
}

// requestOrigin is the scheme and host the browser used, for the style's
// absolute URLs (MapLibre GL resolves none against the page).
func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p == "http" || p == "https" {
		scheme = p
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	return scheme + "://" + host
}
