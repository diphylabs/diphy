// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"slices"
	"testing"
	"time"

	"diphy/internal/core/sdr"
)

func TestRadioUse(t *testing.T) {
	u := radioUse([]sdr.Status{{Name: "a", State: "decoding"}, {Name: "b", State: "backoff", Error: "no device"}, {Name: "c", State: "streaming"}})
	if u.Total != 3 || u.Working != 2 || u.Problem != "b: no device" {
		t.Errorf("got %+v", u)
	}
	if u := radioUse(nil); u.Total != 0 || u.Working != 0 {
		t.Errorf("no radios: %+v", u)
	}
}

func TestRadiolessToolHasNoRadioStatus(t *testing.T) {
	s := &Server{tools: map[string]*registration{
		"exposure": {tool: Tool{ID: "exposure", Radioless: true}, beat: time.Now()},
		"aircraft": {tool: Tool{ID: "aircraft"}, beat: time.Now()},
	}}
	for _, tl := range s.Tools() {
		switch tl.ID {
		case "exposure":
			if tl.Status != Available || tl.Radios != nil {
				t.Errorf("exposure: %s, radios %+v", tl.Status, tl.Radios)
			}
		case "aircraft":
			if tl.Radios == nil || tl.Radios.Total != 0 {
				t.Errorf("aircraft must still report its (missing) radios: %+v", tl.Radios)
			}
		}
	}
}

func TestToolsLeavesOutWhatIsNotInstalled(t *testing.T) {
	saved := Catalog
	Catalog = append(slices.Clone(Catalog), Tool{ID: "future", Name: "Future", Group: "Decode", Status: Planned})
	defer func() { Catalog = saved }()
	s := &Server{Installed: InstalledTools(" aircraft, vessels "), tools: map[string]*registration{
		"wildlife": {tool: Tool{ID: "wildlife"}, beat: time.Now()}, // checks in although not chosen
		"science":  {tool: Tool{ID: "science"}},                    // checked in once, stopped since
	}}
	shown := map[string]string{}
	for _, tl := range s.Tools() {
		shown[tl.ID] = tl.Status
	}
	for id, want := range map[string]string{"aircraft": Offline, "vessels": Offline, "wildlife": Available, "logbook": Available, "future": Planned} {
		if shown[id] != want {
			t.Errorf("%s: got %q, want %q", id, shown[id], want)
		}
	}
	for _, id := range []string{"observatory", "drones", "science", "relay"} {
		if _, ok := shown[id]; ok {
			t.Errorf("%s is shown, but it is not installed", id)
		}
	}
	offer := map[string]bool{}
	for _, tl := range s.Installable() {
		offer[tl.ID] = true
	}
	for _, id := range []string{"observatory", "drones", "science", "relay"} {
		if !offer[id] {
			t.Errorf("%s is not offered to install", id)
		}
	}
	for _, id := range []string{"aircraft", "wildlife", "logbook", "future"} {
		if offer[id] {
			t.Errorf("%s is offered to install, but it is installed, running, built in or planned", id)
		}
	}
	s.Mode = "macos"
	for _, tl := range s.Installable() {
		if tl.ID == "relay" {
			t.Error("the Relay is offered on a Mac, where it does not install")
		}
	}
	if n := len((&Server{}).Installable()); n != 0 {
		t.Errorf("without DIPHY_TOOLS everything is installed, yet %d tools are offered", n)
	}
	if InstalledTools(" , ") != nil {
		t.Error("an empty DIPHY_TOOLS must show every tool")
	}
	if n := len((&Server{}).Tools()); n != len(Catalog) {
		t.Errorf("without DIPHY_TOOLS: %d tools, want %d", n, len(Catalog))
	}
}
