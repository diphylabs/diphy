// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"diphy/tools/assistant/station"
)

// Direct is the answer without a language model: the instant one, shown while a model writes
// its own, and the answer itself when there is none, it is off or it cannot be reached. What the
// station said comes as its summary sentence, word for word; the figures show beside it as
// tiles and the details are a link away. Otherwise the best Handbook section is quoted, the
// lines of it that share most words with the question, in their order.
func Direct(question string, book []Section, now []station.Section) string {
	if len(now) > 0 {
		var parts []string
		for i, n := range now {
			for _, l := range strings.Split(strings.TrimSpace(n.Text), "\n") {
				if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "Read from the station at") {
					parts = append(parts, fmt.Sprintf("%s [%d]", l, len(book)+i+1))
					break
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	if len(book) == 0 {
		return Unknown
	}
	i := best(question, book)
	return excerpt(question, book[i].Text, 4) + fmt.Sprintf(" [%d]", i+1)
}

var troubleRe = regexp.MustCompile(`(?i)\b(why|not|no|nothing|doesn'?t|don'?t|can'?t|won'?t|isn'?t|wrong|error|fails?|broken|empty|missing)\b`)

// best is the section that shares most words with the question; the search's order breaks ties.
// A question about something not working leans to the guides' "if something is wrong".
func best(question string, book []Section) int {
	q := words(question)
	top, at := -1, 0
	for i, s := range book {
		sc := 0
		for w := range words(s.Title + " " + s.Text) {
			if q[w] {
				sc += 2
			}
		}
		if troubleRe.MatchString(question) && strings.Contains(s.Title, "if something is wrong") {
			sc += 3
		}
		if sc > top {
			top, at = sc, i
		}
	}
	return at
}

var (
	wordRe   = regexp.MustCompile(`[\p{L}\p{N}]+`)
	headedRe = regexp.MustCompile(`^([^:.]{2,60}): (.+)$`)
	stepRe   = regexp.MustCompile(`^\d+\. `)
)

var stop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the a an and or of on in at to for from with by is are was be it this that what which who where when how why
		can could do does did i me my you your we our please there here its into than then them they these those about any some all just also`) {
		stop[w] = true
	}
}

func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(s), -1) {
		if len(w) > 2 && !stop[w] {
			out[strings.TrimSuffix(w, "s")] = true
		}
	}
	return out
}

// excerpt keeps at most n lines of a section, the ones nearest the question, as a list.
func excerpt(question, text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	q := words(question)
	type scored struct{ i, score int }
	var ss []scored
	for i, l := range lines {
		sc := 0
		for w := range words(l) {
			if q[w] {
				sc++
			}
		}
		ss = append(ss, scored{i, sc})
	}
	keep := map[int]bool{}
	if len(lines) > n {
		sort.SliceStable(ss, func(a, b int) bool { return ss[a].score > ss[b].score })
		if ss[0].score == 0 { // nothing in common: the section's start
			for i := 0; i < n; i++ {
				keep[i] = true
			}
		} else {
			for _, s := range ss[:n] {
				if s.score > 0 {
					keep[s.i] = true
				}
			}
		}
	}
	var out []string
	for i, l := range lines {
		if len(lines) > n && !keep[i] {
			continue
		}
		l = strings.TrimSpace(l)
		switch {
		case stepRe.MatchString(l):
		case headedRe.MatchString(l):
			m := headedRe.FindStringSubmatch(l)
			l = "- **" + m[1] + "**: " + m[2]
		default:
			l = "- " + l
		}
		out = append(out, l)
	}
	if len(out) == 1 { // one line reads better as a sentence than as a list
		return strings.TrimPrefix(out[0], "- ")
	}
	return strings.Join(out, "\n")
}
