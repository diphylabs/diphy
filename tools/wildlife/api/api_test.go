// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"strings"
	"testing"

	"diphy/tools/wildlife/model"
)

func TestParseCSV(t *testing.T) {
	in := `tagID,projectID,mfgID,type,codeSet,nomFreq,offsetFreq,period,param1,param2,param3,speciesEN
10695,47,123,ID,Lotek4,150.1,0.3505,19.9942,22.04,19.65,24.44,Swainson's Thrush
16357,47,0,ID,Lotek4,150.1,NA,12.3077,21.28,19.47,24.26,
22001,51,,BEEPER,,150.15,0,1.5,,,,Red fox
,,,ID,,150.1,,9.7,1,2,3,
`
	tags, skipped, err := ParseCSV(strings.NewReader(in))
	if err != nil || len(tags) != 3 || len(skipped) != 1 {
		t.Fatalf("%d tags, skipped %v, %v", len(tags), skipped, err)
	}
	a := tags[0]
	if a.Kind != model.KindCoded || a.MotusID != 10695 || a.FreqHz != 150.1e6 || *a.OffsetKHz != 0.3505 || a.Gap2 != 19.65 || a.BI != 19.9942 ||
		a.Species != "Swainson's Thrush" || a.Key() != "motus/10695" {
		t.Errorf("first %+v", a)
	}
	if tags[1].OffsetKHz != nil {
		t.Error("NA offset read as a number")
	}
	if b := tags[2]; b.Kind != model.KindBeacon || b.PPM != 40 || b.MotusID != 22001 || b.FreqHz != 150.15e6 {
		t.Errorf("beeper %+v", b)
	}
}
