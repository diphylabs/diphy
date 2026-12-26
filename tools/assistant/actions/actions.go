// SPDX-License-Identifier: AGPL-3.0-or-later

// Package actions turns the Assistant's instructions into links on the platform:
// "listen on 145.5", "tune to 90.4 MHz FM", "decode FT8 on 14.074", "open Aircraft",
// "find PI3UTR in the Logbook". Each instruction is read by plain rules, and Labs
// builds its link from the band plan and the pages' own parameters, so a link always
// leads somewhere real. An instruction on its own is answered straight away, without
// the model.
package actions

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"diphy/internal/core/bandplan"
)

// Action is an instruction understood: what it does, in a sentence, and its links.
type Action struct {
	Kind  string      `json:"kind"` // "instruction", for the page
	Title string      `json:"title"`
	Text  string      `json:"text"`
	Page  string      `json:"page"`
	Links [][2]string `json:"links"`
}

// Tool is a page Labs lists, as the "open" instruction finds it.
type Tool struct {
	ID, Name, Path string
}

// Receiver modes, by the words people use for them.
var modeWords = map[string]string{
	"am": "am", "fm": "fm", "nfm": "nfm", "nbfm": "nfm", "wfm": "wfm", "wbfm": "wfm",
	"usb": "usb", "lsb": "lsb", "ssb": "ssb", "cw": "cw", "morse": "cw",
}

var modeNames = map[string]string{"am": "AM", "nfm": "narrow FM", "wfm": "wide FM", "usb": "USB", "lsb": "LSB", "cw": "CW"}

// The Receiver's decoders, by the words people use, with where each is usually heard
// (the first frequency of the Receiver's own list, DECODER_WHERE in its page).
var decoders = map[string]struct {
	id, name string
	mhz      float64
}{
	"ft8": {"ft8", "FT8", 14.074}, "ft4": {"ft4", "FT4", 14.080}, "wspr": {"wspr", "WSPR", 14.0956}, "js8": {"js8", "JS8", 14.078},
	"aprs": {"packet", "APRS", 144.800}, "packet": {"packet", "APRS and packet", 144.800},
	"ais": {"ais", "AIS", 161.975}, "adsb": {"adsb", "ADS-B", 1090}, "ads-b": {"adsb", "ADS-B", 1090},
	"acars": {"acars", "ACARS", 131.725}, "vdl2": {"vdl2", "VDL2", 136.975}, "navtex": {"navtex", "NAVTEX", 0.518},
	"sstv": {"sstv", "SSTV", 14.230}, "fax": {"fax", "weather fax", 7.880}, "weatherfax": {"fax", "weather fax", 7.880},
	"pager": {"page", "pagers", 0}, "pagers": {"page", "pagers", 0}, "pocsag": {"page", "pagers", 0}, "flex": {"page", "pagers", 0},
	"ism": {"ism", "sensors", 433.92}, "wmbus": {"wmbus", "utility meters", 868.95}, "rtty": {"rtty170", "RTTY", 0},
}

var (
	listenRe   = regexp.MustCompile(`^(?:please\s+)?(?:can you\s+|could you\s+)?(?:listen(?:ing)?|tune|play|hear|receive|go|switch|put|open the receiver|decode|demodulate)\b`)
	openRe     = regexp.MustCompile(`^(?:please\s+)?(?:open|show|go to|take me to|bring up|launch|start)\s+(?:me\s+)?(?:the\s+)?(.+?)(?:\s+(?:page|tool|app))?[?.!]*$`)
	findRe     = regexp.MustCompile(`^(?:please\s+)?(?:find|search(?:\s+(?:in\s+)?(?:the\s+)?logbook)?(?:\s+for)?|look up|look for|lookup)\s+(.+?)(?:\s+in the logbook)?[?.!]*$`)
	bandNameRe = regexp.MustCompile(`^\s*(?:m|cm|metres?|meters?)\b`) // "2 m", "70 cm": a band's name, not a frequency
	heardOnRe  = regexp.MustCompile(`\b(?:what|who|anything|something)\b.*\b(?:heard|logged|seen)\b.*\bon\b`)
	freqRe     = regexp.MustCompile(`\b(\d+(?:[.,]\d+)?)\s*(ghz|mhz|khz|hz)?\b`) // not the 8 of FT8, nor the 2 of "2 m"
)

// Freq reads a frequency from text, in Hz: 145.5, 90.4 MHz, 7074 kHz, 1.09 GHz. A bare number
// is MHz up to 2000 (14.074, 433), kHz above (7074). 0 when there is none in the receivable range.
func Freq(text string) float64 {
	text = strings.ToLower(text)
	for _, ix := range freqRe.FindAllStringSubmatchIndex(text, -1) {
		m := []string{text[ix[0]:ix[1]], text[ix[2]:ix[3]], ""}
		if ix[4] >= 0 {
			m[2] = text[ix[4]:ix[5]]
		} else if bandNameRe.MatchString(text[ix[1]:]) {
			continue
		}
		v, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
		if err != nil || v <= 0 {
			continue
		}
		var hz float64
		switch m[2] {
		case "ghz":
			hz = v * 1e9
		case "mhz":
			hz = v * 1e6
		case "khz":
			hz = v * 1e3
		case "hz":
			hz = v
		default:
			if v <= 2000 {
				hz = v * 1e6
			} else {
				hz = v * 1e3
			}
		}
		if hz >= 100e3 && hz <= 2e9 {
			return hz
		}
	}
	return 0
}

// Band is the band plan's band for a frequency, the narrowest when several share it.
func Band(hz float64) (bandplan.Band, bool) {
	var best bandplan.Band
	found := false
	for _, b := range bandplan.Bands {
		if hz >= b.Lo && hz <= b.Hi && (!found || b.Hi-b.Lo < best.Hi-best.Lo) {
			best, found = b, true
		}
	}
	return best, found
}

// modeFor is the Receiver mode for a frequency: the one asked for, else the band's typical one.
func modeFor(hz float64, asked string) string {
	b, ok := Band(hz)
	if asked == "ssb" {
		if hz < 10e6 {
			return "lsb"
		}
		return "usb"
	}
	if asked == "fm" { // FM broadcast is wide, everything else narrow
		if ok && b.Mod == "WFM" {
			return "wfm"
		}
		return "nfm"
	}
	if asked != "" {
		return asked
	}
	if !ok {
		return "nfm"
	}
	switch b.Mod {
	case "AM", "OOK", "ASK":
		return "am"
	case "WFM":
		return "wfm"
	case "USB":
		return "usb"
	case "CW":
		return "cw"
	case "SSB":
		return modeFor(hz, "ssb")
	}
	return "nfm"
}

func mhz(hz float64) string { return strconv.FormatFloat(math.Round(hz/10)/1e5, 'f', -1, 64) }

// Words of a text, lower case.
var wordRe = regexp.MustCompile(`[a-z0-9][a-z0-9-]*`)

// Parse reads the instructions in a question; tools are the pages Labs lists now.
func Parse(question string, tools []Tool) []Action {
	q := strings.ToLower(strings.TrimSpace(question))
	words := wordRe.FindAllString(q, -1)
	var mode string
	var dec string
	for _, w := range words {
		if m, ok := modeWords[w]; ok && mode == "" {
			mode = m
		}
		if _, ok := decoders[w]; ok && dec == "" {
			dec = w
		}
	}
	hz := Freq(q)
	var out []Action
	switch {
	case listenRe.MatchString(q) && (hz > 0 || dec != ""):
		out = append(out, listen(hz, mode, dec))
	case hz > 0 && heardOnRe.MatchString(q):
		out = append(out, heardOn(hz))
	case findRe.MatchString(q):
		if m := findRe.FindStringSubmatch(q); m != nil && hz == 0 {
			if t := strings.TrimSpace(strings.TrimPrefix(m[1], "the ")); t != "" && len(t) <= 60 {
				out = append(out, find(t))
			}
		}
	case openRe.MatchString(q):
		if t, ok := tool(openRe.FindStringSubmatch(q)[1], tools); ok {
			out = append(out, open(t))
		}
	}
	return out
}

// listen: the Receiver on a frequency, in a mode, with a decoder.
func listen(hz float64, mode, dec string) Action {
	d, hasDec := decoders[dec]
	if hz == 0 && hasDec {
		hz = d.mhz * 1e6
	}
	if hz == 0 { // a decoder whose channel differs by country (pagers): the Receiver with it, where the radio is
		v := url.Values{"dec": {d.id}}
		return Action{Kind: "instruction", Title: "Instruction: decode " + d.name, Page: "/tools/receiver/?" + v.Encode(),
			Text:  fmt.Sprintf("Open the Receiver with the %s decoder, then tune to a channel used where you are.", d.name),
			Links: [][2]string{{"Decode " + d.name + " in the Receiver", "/tools/receiver/?" + v.Encode()}}}
	}
	m := modeFor(hz, mode)
	v := url.Values{"f": {mhz(hz)}, "mode": {m}}
	if hasDec {
		v.Set("dec", d.id)
	}
	href := "/tools/receiver/?" + v.Encode()
	text := fmt.Sprintf("Open the Receiver on %s MHz in %s", mhz(hz), modeNames[m])
	label := fmt.Sprintf("Listen on %s MHz in %s", mhz(hz), strings.ToUpper(m))
	if hasDec {
		text += fmt.Sprintf(", decoding %s", d.name)
		label = fmt.Sprintf("Decode %s on %s MHz", d.name, mhz(hz))
	}
	links := [][2]string{{label, href}}
	if b, ok := Band(hz); ok {
		text += fmt.Sprintf(". It is in the %s band", b.Name)
		links = append(links, [2]string{"About the " + b.Name + " band", "/handbook/#/f/" + mhz(hz)})
	}
	return Action{Kind: "instruction", Title: "Instruction: " + label, Text: text + ".", Page: href, Links: links}
}

// heardOn: the Logbook on a frequency, give or take a channel.
func heardOn(hz float64) Action {
	half := 12.5e3
	if b, ok := Band(hz); ok && b.Mod == "WFM" {
		half = 100e3
	}
	v := url.Values{"f": {fmt.Sprintf("%.0f-%.0f", hz-half, hz+half)}}
	href := "/logbook/?" + v.Encode()
	return Action{Kind: "instruction", Title: fmt.Sprintf("Instruction: the Logbook on %s MHz", mhz(hz)), Page: href,
		Text:  fmt.Sprintf("The Logbook shows everything heard on %s MHz.", mhz(hz)),
		Links: [][2]string{{fmt.Sprintf("Open the Logbook on %s MHz", mhz(hz)), href}, {"Listen there", "/tools/receiver/?" + url.Values{"f": {mhz(hz)}, "mode": {modeFor(hz, "")}}.Encode()}}}
}

// find: the Logbook searched for a name, callsign or note.
func find(t string) Action {
	href := "/logbook/?" + url.Values{"q": {t}}.Encode()
	return Action{Kind: "instruction", Title: "Instruction: find " + t, Page: href,
		Text:  fmt.Sprintf("The Logbook shows what matches %q.", t),
		Links: [][2]string{{fmt.Sprintf("Search the Logbook for %q", t), href}}}
}

// Other words for the tools.
var toolWords = map[string]string{
	"planes": "aircraft", "plane": "aircraft", "flights": "aircraft", "adsb": "aircraft", "ads-b": "aircraft",
	"ships": "vessels", "ship": "vessels", "boats": "vessels", "ais": "vessels",
	"spectrum": "observatory", "waterfall": "receiver", "radio": "receiver", "sdr": "receiver",
	"alerts": "watch", "watchlist": "watch", "watches": "watch", "planner": "watch", "tasks": "watch", "log": "logbook", "home": "labs", "start": "labs",
	"weather": "satellites", "meteors": "science", "hydrogen": "science", "animals": "wildlife", "tags": "wildlife",
	"handbook": "handbook", "help": "handbook", "guide": "handbook", "assistant": "assistant", "drones": "drones",
}

// tool finds the page an "open …" names.
func tool(what string, tools []Tool) (Tool, bool) {
	what = strings.TrimSpace(what)
	all := append([]Tool{{ID: "labs", Name: "home page", Path: "/"}, {ID: "handbook", Name: "Handbook", Path: "/handbook/"}}, tools...)
	for _, w := range append([]string{what}, wordRe.FindAllString(what, -1)...) {
		id := w
		if x, ok := toolWords[w]; ok {
			id = x
		}
		for _, t := range all {
			if t.Path != "" && (t.ID == id || strings.EqualFold(t.Name, w)) {
				return t, true
			}
		}
	}
	return Tool{}, false
}

func open(t Tool) Action {
	return Action{Kind: "instruction", Title: "Instruction: open " + t.Name, Page: t.Path, Text: fmt.Sprintf("Open %s.", t.Name),
		Links: [][2]string{{"Open " + t.Name, t.Path}}}
}
