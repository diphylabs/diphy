// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"fmt"
	"regexp"
	"strings"

	"diphy/tools/assistant/llm"
)

// Section is a part of the Handbook the page found for the question: a guide's part
// or a band's page. The page searches the Handbook as the Handbook's own search does
// and sends what it found; the links are the page's to build, never the model's.
type Section struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// Turn is an earlier question or answer of the conversation.
type Turn struct {
	Role    string `json:"role"` // user | assistant
	Content string `json:"content"`
}

// Limits on what the page sends, so a prompt always fits the model's context.
const (
	maxSections = 5    // from the page; the station's come on top
	maxSection  = 1800 // characters
	maxQuestion = 600
	maxTurns    = 4 // earlier messages kept
	maxTurn     = 1200
)

// Unknown is the answer when the Handbook does not cover the question. The page
// recognises it, and the question is kept as one the Handbook missed.
const Unknown = "I don't know. The Handbook does not cover this yet."

const system = `You are the Assistant of Diphy Labs, a radio station of RF tools that share radios and one record (the Logbook) of what was heard.
You answer questions about using the station and about what it is doing. The page shows the key figures and the links beside your answer,
so write the answer itself: first the direct answer in one or two sentences, with the exact numbers and names from the sections; then,
when the sections allow, what it means for the person and what to check or do next.

Rules:
- Use only the numbered sections: the Handbook's, and those read from the station just now ("Station now", "Logbook"). Never use anything else you know about radio, software or this station.
- Cite the sections you use as [1], [2] and so on, only the numbers given.
- Never invent numbers, names, frequencies, settings or pages. Give the station's numbers exactly as written, never added up, rounded or guessed.
- If the sections do not answer the question, reply exactly: ` + Unknown + `
- Never change or decide settings or radios. Say where the person can do it themselves.
- Never write links or web addresses. Name the tool or the page; the links are beside the answer.
- Plain, short sentences, in the language of the question. A short numbered list for steps. At most 120 words.` + Unknown + `
- Say what the station is doing only from a "Station now" section. Give its numbers exactly as written: never add them up, round or guess them. Without such a section you do not know the station's state, so point to the page that shows it.
- Never change or decide settings or radios. Say where the person can do it themselves.
- Never write links or web addresses. Name the tool or the page and cite its section; the page adds the links.
- To open, listen to or find something named in a "Logbook:" section, say in one sentence what it is and where it opens, and cite that section. Its link appears under the answer.
- Answer the question itself, in your own words, and stop when it is answered. Do not copy the sections out, repeat yourself, or mention the sections or their titles.
- Answer in plain, short sentences, in the language of the question. Use a short numbered list for steps. At most 120 words.`

var citeRe = regexp.MustCompile(`\s*\[\d+\]`)

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Prompt builds the conversation the model gets: the rules with the sections, the last
// turns, then the question.
func Prompt(question string, sections []Section, history []Turn) []llm.Message {
	var b strings.Builder
	b.WriteString(system)
	b.WriteString("\n\nSections:\n")
	for i, s := range sections {
		fmt.Fprintf(&b, "\n[%d] %s\n%s\n", i+1, clip(s.Title, 120), clip(s.Text, maxSection))
	}
	msgs := []llm.Message{{Role: "system", Content: b.String()}}
	if len(history) > maxTurns {
		history = history[len(history)-maxTurns:]
	}
	for _, t := range history {
		// An earlier answer's [n] were other sections: they would point at the wrong ones now.
		c := strings.TrimSpace(citeRe.ReplaceAllString(t.Content, ""))
		if (t.Role == "user" || t.Role == "assistant") && c != "" {
			msgs = append(msgs, llm.Message{Role: t.Role, Content: clip(c, maxTurn)})
		}
	}
	return append(msgs, llm.Message{Role: "user", Content: clip(question, maxQuestion)})
}
