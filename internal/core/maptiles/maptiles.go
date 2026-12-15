// SPDX-License-Identifier: AGPL-3.0-or-later

// Package maptiles tells the map tools' pages which base map to draw.
package maptiles

import "os"

// Tiles is the base map a tool's page draws under its map.
type Tiles struct {
	Style       string `json:"style,omitempty"` // MapLibre GL style URL
	URL         string `json:"url"`             // {z}/{x}/{y} template
	Attribution string `json:"attribution"`     // HTML
	DarkFilter  bool   `json:"dark_filter"`     // darken light tiles in the dark theme
}

// FromEnv is the base map Labs keeps (a world map, and street detail where a
// regional extract is installed), so the map works without internet, unless
// MAP_STYLE_URL names another MapLibre style, or a raster tile server is set
// with MAP_TILES_URL and no MAP_STYLE_URL. MAP_TILES_DARK=1 marks a dark tile
// set, which is drawn without the dark-theme filter.
func FromEnv() Tiles {
	style := os.Getenv("MAP_STYLE_URL")
	if style == "" && os.Getenv("MAP_TILES_URL") == "" {
		style = "/map/style.json"
	}
	return Tiles{
		Style:       style,
		URL:         os.Getenv("MAP_TILES_URL"),
		Attribution: os.Getenv("MAP_TILES_ATTRIBUTION"),
		DarkFilter:  os.Getenv("MAP_TILES_DARK") == "",
	}
}
