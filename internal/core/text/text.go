// SPDX-License-Identifier: AGPL-3.0-or-later

// Package text formats values for event summaries and other text people read.
package text

import (
	"fmt"
	"time"
	"unicode/utf8"
)

// Truncate cuts s to at most n bytes without splitting a UTF-8 character.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Duration says how long something lasted: "less than a minute", "12 min",
// "2 h 05 min".
func Duration(d time.Duration) string {
	if d < time.Minute {
		return "less than a minute"
	}
	h, m := int(d.Hours()), int(d.Minutes())%60
	if h == 0 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", h, m)
}
