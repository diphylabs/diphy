// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"reflect"
	"testing"
)

func TestCleanTag(t *testing.T) {
	for in, want := range map[string]string{"Favorite": "favorite", "  Local   Repeaters ": "local repeaters", "a,b": "a b"} {
		if got, ok := cleanTag(in); !ok || got != want {
			t.Errorf("cleanTag(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "  ", ",", "123456789012345678901234567890123"} {
		if got, ok := cleanTag(in); ok {
			t.Errorf("cleanTag(%q) = %q, accepted", in, got)
		}
	}
}

func TestList(t *testing.T) {
	if got := list(" aero, ,broadcast,"); !reflect.DeepEqual(got, []string{"aero", "broadcast"}) {
		t.Errorf("list = %q", got)
	}
	if got := list(""); got != nil {
		t.Errorf("list(\"\") = %q", got)
	}
}

func TestCell(t *testing.T) {
	for in, want := range map[string]string{"=cmd()": "'=cmd()", "-12": "'-12", "PH1ABC": "PH1ABC", "": ""} {
		if got := cell(in); got != want {
			t.Errorf("cell(%q) = %q, want %q", in, got, want)
		}
	}
}
