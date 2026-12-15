// SPDX-License-Identifier: AGPL-3.0-or-later

package llm

import (
	"strings"
	"testing"
)

func TestReadStream(t *testing.T) {
	in := `data: {"choices":[{"delta":{"role":"assistant"}}]}

data: {"choices":[{"delta":{"content":"Open the "}}]}

: keep-alive
data: {"choices":[{"delta":{"content":"Receiver [1]."}}]}

data: [DONE]
`
	var got strings.Builder
	if err := ReadStream(strings.NewReader(in), func(s string) error { got.WriteString(s); return nil }); err != nil {
		t.Fatal(err)
	}
	if got.String() != "Open the Receiver [1]." {
		t.Fatalf("%q", got.String())
	}
	err := ReadStream(strings.NewReader(`data: {"error":{"message":"context full"}}`+"\n"), func(string) error { return nil })
	if err == nil || err.Error() != "context full" {
		t.Fatalf("error %v", err)
	}
}

func TestThinkFilter(t *testing.T) {
	for _, parts := range [][]string{
		{"<think>\nhmm, the radios", "</think>\n\nOpen the ", "Receiver."},
		{"<thi", "nk>secret</th", "ink>Open the Receiver."},
		{"Open the Receiver."},
		{"Open the ", "Receiver.<"},
	} {
		var f thinkFilter
		var got strings.Builder
		each := func(s string) error { got.WriteString(s); return nil }
		for _, p := range parts {
			_ = f.add(p, each)
		}
		_ = f.flush(each)
		want := "Open the Receiver."
		if parts[len(parts)-1] == "Receiver.<" {
			want = "Open the Receiver.<"
		}
		if got.String() != want {
			t.Errorf("%q: %q", parts, got.String())
		}
	}
}

func TestBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://host.docker.internal:11434": "http://host.docker.internal:11434/v1",
		"localhost:1234/":                   "http://localhost:1234/v1",
		"https://ai.club.example/v1":        "https://ai.club.example/v1",
		"":                                  "",
	} {
		if got, err := BaseURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if _, err := BaseURL("ftp://x"); err == nil {
		t.Error("ftp was taken")
	}
}
