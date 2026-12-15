// SPDX-License-Identifier: AGPL-3.0-or-later

package events

import "testing"

func TestMergeAttrs(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{`{"mode":"NFM","bw":100}`, `{}`, `{"bw":100,"mode":"NFM"}`},
		{`{"mode":"NFM","bw":100}`, `{"bw":200}`, `{"bw":200,"mode":"NFM"}`},
		{`{}`, `{"x":1}`, `{"x":1}`},
		{`not json`, `{"x":1}`, `{"x":1}`},
	} {
		if got := mergeAttrs(c.a, c.b); got != c.want {
			t.Errorf("mergeAttrs(%s, %s) = %s, want %s", c.a, c.b, got, c.want)
		}
	}
}
