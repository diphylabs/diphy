// SPDX-License-Identifier: AGPL-3.0-or-later

package actions

import (
	"fmt"
	"net/url"
	"strings"
)

// Entry is a Logbook entry a command names, as the station found it.
type Entry struct {
	ID     uint64
	Name   string
	Listen string // the Receiver tuned to it, "" when it cannot be listened to
}

// Resolve finds the Logbook entry a name means.
type Resolve func(name string) (Entry, bool)

// Command is a slash command: what to type, and what it does.
type Command struct {
	Name  string `json:"name"`
	Usage string `json:"usage"`
	Help  string `json:"help"`
}

// Commands are the slash commands, in the order /help lists them.
var Commands = []Command{
	{"listen", "/listen 145.5 [am|fm|usb|lsb|cw] or /listen <name>", "The Receiver tuned to a frequency, or to something in the Logbook"},
	{"decode", "/decode ft8 [14.074]", "The Receiver with a decoder, on its usual frequency unless you give one"},
	{"task", "/task 433.92 or /task <name>", "A new task on a frequency or a Logbook entry, for you to check and save"},
	{"find", "/find PI3UTR or /find 433.92", "The Logbook searched for a name, a callsign or a frequency"},
	{"band", "/band 145.5", "The Handbook's page of the band holding a frequency"},
	{"open", "/open aircraft", "A tool or page"},
	{"help", "/help", "These commands"},
}

// IsCommand reports whether the text is a slash command.
func IsCommand(q string) bool { return strings.HasPrefix(strings.TrimSpace(q), "/") }

// Run carries out a slash command. It always answers: a command it does not know, or one
// missing what it needs, gets how to use it.
func Run(q string, tools []Tool, resolve Resolve) Action {
	f := strings.Fields(strings.TrimSpace(q))
	name := strings.ToLower(strings.TrimPrefix(f[0], "/"))
	arg := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(q), f[0]))
	var cmd Command
	for _, c := range Commands {
		if c.Name == name || (name == "logbook" && c.Name == "find") || (name == "tune" && c.Name == "listen") || (name == "watch" && c.Name == "task") {
			cmd = c
		}
	}
	usage := func(why string) Action {
		return Action{Kind: "help", Title: "/" + cmd.Name, Text: fmt.Sprintf("%s Type %s.", why, cmd.Usage)}
	}
	hz := Freq(arg)
	switch cmd.Name {
	case "":
		return help(fmt.Sprintf("There is no /%s.", name))
	case "help":
		return help("")
	case "listen":
		if hz > 0 {
			mode := ""
			for _, w := range wordRe.FindAllString(strings.ToLower(arg), -1) {
				if m, ok := modeWords[w]; ok {
					mode = m
				}
			}
			return listen(hz, mode, "")
		}
		if arg == "" {
			return usage("Say what to listen to.")
		}
		e, ok := resolve(arg)
		switch {
		case !ok:
			return notFound(arg)
		case e.Listen == "":
			page := fmt.Sprintf("/logbook/?id=%d", e.ID)
			return Action{Kind: "instruction", Title: "Logbook: " + e.Name, Page: page,
				Text:  fmt.Sprintf("%q is in the Logbook, but the Receiver cannot be tuned to it.", e.Name),
				Links: [][2]string{{"Open in the Logbook", page}}}
		}
		return Action{Kind: "instruction", Title: "Listen to " + e.Name, Page: e.Listen,
			Text:  fmt.Sprintf("Open the Receiver tuned to %q.", e.Name),
			Links: [][2]string{{"Listen to " + e.Name, e.Listen}, {"Open in the Logbook", fmt.Sprintf("/logbook/?id=%d", e.ID)}}}
	case "decode":
		for _, w := range wordRe.FindAllString(strings.ToLower(arg), -1) {
			if _, ok := decoders[w]; ok {
				return listen(hz, "", w)
			}
		}
		return usage("Say which decoder: ft8, ft4, wspr, js8, aprs, ais, adsb, acars, vdl2, navtex, sstv, fax, pagers, ism, wmbus or rtty.")
	case "task":
		switch {
		case hz > 0:
			half := channel(hz)
			v := url.Values{"new": {fmt.Sprintf("lo=%.0f&hi=%.0f", hz-half, hz+half)}, "name": {mhz(hz) + " MHz"}}
			return task(mhz(hz)+" MHz", "/planner/?"+v.Encode())
		case arg == "":
			return usage("Say what to look for.")
		}
		if e, ok := resolve(arg); ok {
			v := url.Values{"new": {fmt.Sprintf("entity=%d", e.ID)}, "name": {e.Name}}
			return task(e.Name, "/planner/?"+v.Encode())
		}
		v := url.Values{"new": {"q=" + url.QueryEscape(arg)}, "name": {arg}}
		return task(fmt.Sprintf("anything named %q", arg), "/planner/?"+v.Encode())
	case "find":
		switch {
		case hz > 0:
			return heardOn(hz)
		case arg == "":
			return usage("Say what to find.")
		}
		return find(arg)
	case "band":
		if hz == 0 {
			return usage("Give a frequency.")
		}
		b, ok := Band(hz)
		href := "/handbook/#/f/" + mhz(hz)
		if !ok {
			return Action{Kind: "instruction", Title: "The bands", Page: "/handbook/#/bands",
				Text: fmt.Sprintf("%s MHz is in no band of the band plan.", mhz(hz)), Links: [][2]string{{"All bands", "/handbook/#/bands"}}}
		}
		return Action{Kind: "instruction", Title: "The " + b.Name + " band", Page: href,
			Text:  fmt.Sprintf("%s MHz is in the %s band.", mhz(hz), b.Name),
			Links: [][2]string{{"About the " + b.Name + " band", href}, {fmt.Sprintf("Listen on %s MHz", mhz(hz)), "/tools/receiver/?" + url.Values{"f": {mhz(hz)}, "mode": {modeFor(hz, "")}}.Encode()}}}
	case "open":
		if arg == "" {
			return usage("Say which tool.")
		}
		if t, ok := tool(strings.ToLower(arg), tools); ok {
			return open(t)
		}
		var names []string
		for _, t := range tools {
			names = append(names, strings.ToLower(t.Name))
		}
		return Action{Kind: "help", Title: "/open", Text: fmt.Sprintf("There is no %q. The tools are: %s.", arg, strings.Join(names, ", "))}
	}
	return help("")
}

// channel is half a channel's width around a frequency: wide in FM broadcast, narrow elsewhere.
func channel(hz float64) float64 {
	if b, ok := Band(hz); ok && b.Mod == "WFM" {
		return 100e3
	}
	return 12.5e3
}

func task(what, href string) Action {
	return Action{Kind: "instruction", Title: "Plan a task on " + what, Page: href,
		Text:  fmt.Sprintf("The Planner opens a new task on %s. Say there what it should do: alert you, or have a radio record or watch it at set times.", what),
		Links: [][2]string{{"New task on " + what, href}}}
}

func notFound(name string) Action {
	href := "/logbook/?" + url.Values{"q": {name}}.Encode()
	return Action{Kind: "instruction", Title: "Find " + name, Page: href,
		Text:  fmt.Sprintf("Nothing called %q is in the Logbook. Give a frequency instead, such as /listen 145.5.", name),
		Links: [][2]string{{fmt.Sprintf("Search the Logbook for %q", name), href}}}
}

func help(first string) Action {
	var b strings.Builder
	if first != "" {
		b.WriteString(first + " These are the commands:\n")
	}
	for _, c := range Commands {
		fmt.Fprintf(&b, "- **%s**: %s.\n", c.Usage, c.Help)
	}
	return Action{Kind: "help", Title: "Commands", Text: strings.TrimSpace(b.String())}
}
