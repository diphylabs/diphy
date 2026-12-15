// SPDX-License-Identifier: AGPL-3.0-or-later

package record

import (
	"testing"

	"diphy/tools/satellites/model"
)

func TestNamesAndOrder(t *testing.T) {
	for in, want := range map[string]string{
		"avhrr_3_APT_channel_A_corrected.png": "AVHRR APT channel A, corrected",
		"AVHRR-4.png":                         "AVHRR-4 (infrared)",
		"msu_mr_rgb_221.png":                  "MSU-MR RGB 221",
	} {
		if got := prettyName("/x/" + in); got != want {
			t.Errorf("prettyName(%s) = %q, want %q", in, got, want)
		}
	}
	vis := model.Product{File: "products/avhrr_3_APT_channel_A_corrected.png", W: 909, H: 400}
	ir := model.Product{File: "products/avhrr_3_APT_channel_B_corrected.png", W: 909, H: 400}
	rgb := model.Product{File: "products/MSU-MR/msu_mr_rgb_221.png", W: 1568, H: 1000}
	if score(vis, true) <= score(ir, true) {
		t.Error("by day the visible channel should come first")
	}
	if score(ir, false) <= score(vis, false) {
		t.Error("by night the infrared channel should come first")
	}
	if score(rgb, true) <= score(vis, true) {
		t.Error("a colour composite should come first by day")
	}
}
