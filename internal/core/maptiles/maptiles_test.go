// SPDX-License-Identifier: AGPL-3.0-or-later

package maptiles

import "testing"

func TestFromEnv(t *testing.T) {
	for _, c := range []struct {
		style, tiles, want string
	}{
		{"", "", "/map/style.json"},                          // Labs' own base map
		{"", "https://t/{z}/{x}/{y}.png", ""},                // raster tiles only
		{"https://s/style.json", "", "https://s/style.json"}, // another style
		{"https://s/style.json", "https://t/{z}/{x}/{y}.png", "https://s/style.json"},
	} {
		t.Setenv("MAP_STYLE_URL", c.style)
		t.Setenv("MAP_TILES_URL", c.tiles)
		if got := FromEnv().Style; got != c.want {
			t.Errorf("style %q, tiles %q: got %q, want %q", c.style, c.tiles, got, c.want)
		}
	}
}
