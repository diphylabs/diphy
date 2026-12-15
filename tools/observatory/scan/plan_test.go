// SPDX-License-Identifier: AGPL-3.0-or-later

package scan

import (
	"strings"
	"testing"
	"time"

	"diphy/internal/core/sdr"
)

func TestScannerForSurveyOnly(t *testing.T) {
	sc, err := ScannerFor(AssignedRadio{Name: "h", Kind: "hackrf", Args: "driver=remote",
		Settings: map[string]string{"ranges": "24M-2000M"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Segments) != 1 || sc.Segments[0].BinHz != 100e3 || len(sc.Segments[0].Mask) != 0 {
		t.Fatalf("want the survey alone, got %+v", sc.Segments)
	}
}

func TestScannerForExplicitLayer(t *testing.T) {
	sc, err := ScannerFor(AssignedRadio{Name: "r", Kind: "rtlsdr", Args: "driver=remote",
		Settings: map[string]string{"ranges": "500k-24M, 10M-10.2M:200:10s"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Segments) != 2 || sc.Segments[1].BinHz != 200 || sc.Segments[1].RevisitDur != 10*time.Second ||
		len(sc.Segments[0].Mask) != 1 {
		t.Fatalf("segments %+v", sc.Segments)
	}
	if _, err := ScannerFor(AssignedRadio{Name: "r", Kind: "rtlsdr", Args: "driver=remote",
		Settings: map[string]string{"ranges": "10M-9M:1k"}}); err == nil {
		t.Error("empty range accepted")
	}
}

func TestScannerForSettle(t *testing.T) {
	sc, err := ScannerFor(AssignedRadio{Name: "h", Kind: "hackrf", Args: "driver=remote",
		Settings: map[string]string{"ranges": "24M-2000M", "settle_ms": "4.5"}})
	if err != nil {
		t.Fatal(err)
	}
	if cmd := strings.Join(sdr.SoapyPlanArgs(sc), " "); !strings.Contains(cmd, "--settle 0.0045") {
		t.Fatalf("settle not passed on: %s", cmd)
	}
	sc, _ = ScannerFor(AssignedRadio{Name: "h", Kind: "hackrf", Args: "driver=remote", Settings: map[string]string{"ranges": "24M-2000M"}})
	if strings.Contains(strings.Join(sdr.SoapyPlanArgs(sc), " "), "--settle") {
		t.Error("--settle without a setting: the radio type's default should apply")
	}
	if _, err := ScannerFor(AssignedRadio{Name: "h", Kind: "hackrf", Args: "driver=remote",
		Settings: map[string]string{"ranges": "24M-2000M", "settle_ms": "soon"}}); err == nil {
		t.Error("bad settle time accepted")
	}
}
