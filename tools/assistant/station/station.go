// SPDX-License-Identifier: AGPL-3.0-or-later

// Package station gives the Assistant what the station is doing now, for questions
// about it: the Planner's tasks and their alerts, what was heard in the last 24 hours,
// which tools are running and how the radios are. The Assistant reads a fixed set
// of Labs' read-only endpoints when such a question is asked, and writes what they
// say as a section of plain sentences the model answers from, like a Handbook
// section. The model never chooses what is read, and nothing is ever changed.
// Only counts and names are given, never what a message said.
package station

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"diphy/internal/core/auth"
	"diphy/tools/assistant/actions"
)

// Topic is a part of the station a question can be about.
type Topic string

const (
	Watches Topic = "watches"
	Alerts  Topic = "alerts"
	Heard   Topic = "heard"
	Tools   Topic = "tools"
	Radios  Topic = "radios"
	OnAir   Topic = "on_air" // what is on the air right now: OnAir+":vessel,aircraft" for some kinds
)

// OnAirOf is the on-air topic for these kinds (by Logbook kind: aircraft, vessel, drone, sensor).
func OnAirOf(kinds ...string) Topic { return OnAir + ":" + Topic(strings.Join(kinds, ",")) }

var topicRe = map[Topic]*regexp.Regexp{
	Watches: regexp.MustCompile(`\b(tasks?|planner|watch(es|ed|ing|list)?)\b`),
	Alerts:  regexp.MustCompile(`\b(alerts?|alarms?|notifications?|triggered|fired|bell)\b`),
	Heard:   regexp.MustCompile(`\b(heard|logbook|logged|records?|seen|detected|aircraft|planes?|flights?|vessels?|ships?|boats?|signals?|drones?|bands?|entries)\b`),
	Tools:   regexp.MustCompile(`\b(tools?|services?|running|offline|started|stopped)\b|` + healthWords),
	Radios:  regexp.MustCompile(`\b(radios?|dongles?|sdrs?|rtl|hackrf|hosts?|connected|antennas?|in use)\b|` + healthWords),
}

// healthWords: a question on whether the station is well is answered with its tools and radios.
const healthWords = `\b(wrong|problems?|broken|errors?|issues?|healthy|health|working|fine|ok|okay|down)\b`

// A question on what is on the air now, rather than what was heard: onAirKinds says of which kinds.
var (
	onAirRe    = regexp.MustCompile(`\b(on the air|on air|right now|currently|live|in range|overhead|flying|nearby|around|now)\b`)
	onAirKinds = []struct {
		re               *regexp.Regexp
		kind, many, tool string
	}{
		{regexp.MustCompile(`\b(aircraft|planes?|flights?|airplanes?)\b`), "aircraft", "aircraft", "Aircraft"},
		{regexp.MustCompile(`\b(vessels?|ships?|boats?)\b`), "vessel", "vessels", "Vessels"},
		{regexp.MustCompile(`\b(drones?)\b`), "drone", "drones", "Drones"},
		{regexp.MustCompile(`\b(sensors?)\b`), "sensor", "sensors", "Sensors"},
	}
)

// A question about the state, not about how to do something.
var (
	stateRe = regexp.MustCompile(`\b(how many|how much|number of|count|which|what|are|is|any|now|currently|right now|today|tonight|yesterday|last|past|recent(ly)?|status|state|24 ?h(ours)?|this (morning|week)|so far)\b`)
	howToRe = regexp.MustCompile(`\bhow (do|can|should|to|would)\b|\b(set up|setup|configure|add|create|make|change|assign|give)\b`)
	manyRe  = regexp.MustCompile(`\b(how many|how much|number of)\b`)
)

// Topics says what of the station a question asks about, nothing for how-to questions.
// A follow-up without a topic of its own ("and the paused ones?") takes the earlier question's.
func Topics(question, earlier string) []Topic {
	q := strings.ToLower(question)
	if howToRe.MatchString(q) && !manyRe.MatchString(q) {
		return nil
	}
	var out []Topic
	for _, t := range []Topic{Watches, Alerts, Heard, Tools, Radios} {
		if topicRe[t].MatchString(q) {
			out = append(out, t)
		}
	}
	if onAirRe.MatchString(q) && !regexp.MustCompile(`\b(today|yesterday|24 ?h|hours|week|seen|heard|logbook)\b`).MatchString(q) {
		var kinds []string
		for _, k := range onAirKinds {
			if k.re.MatchString(q) {
				kinds = append(kinds, k.kind)
			}
		}
		if len(kinds) > 0 { // "which ships are around?": the live picture of ships, not the day's record
			out = append(slices.DeleteFunc(out, func(t Topic) bool { return t == Heard }), OnAirOf(kinds...))
		}
	}
	if len(out) == 0 && earlier != "" && len(strings.Fields(q)) <= 8 {
		return Topics(earlier, "")
	}
	if !stateRe.MatchString(q) {
		return nil
	}
	// Alerts mostly come from watches: a question on one is answered with both.
	if has(out, Alerts) && !has(out, Watches) {
		out = append(out, Watches)
	}
	return out
}

func has(ts []Topic, t Topic) bool {
	for _, x := range ts {
		if x == t {
			return true
		}
	}
	return false
}

// Section is what the station says on a topic, with the page that shows it. Facts are its
// key figures, for the page to show at once as tiles beside the answer.
type Section struct {
	Title string      `json:"title"`
	Text  string      `json:"text"`
	Page  string      `json:"page"`
	Links [][2]string `json:"links"`
	Facts []Fact      `json:"facts,omitempty"`
}

// Fact is one figure: 232, alerts in 24 h.
type Fact struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

func num(n int64) string { return strconv.FormatInt(n, 10) }

// Client reads Labs.
type Client struct {
	Labs string // Labs' base URL
	HTTP *http.Client
	Now  func() time.Time
}

func (c *Client) get(ctx context.Context, path string, v any) error {
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(c.Labs, "/")+path, nil)
	if err != nil {
		return err
	}
	auth.Authorize(req)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Sections reads Labs for these topics, one section each. A topic Labs does not
// answer for gets a section that says so, so the model does not guess.
func (c *Client) Sections(ctx context.Context, topics []Topic) []Section {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out := make([]Section, len(topics))
	var wg sync.WaitGroup
	for i, t := range topics {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = c.section(ctx, t)
		}()
	}
	wg.Wait()
	return out
}

func (c *Client) section(ctx context.Context, t Topic) Section {
	var s Section
	var err error
	switch t {
	case Watches:
		s, err = c.watches(ctx)
	case Alerts:
		s, err = c.alerts(ctx)
	case Heard:
		s, err = c.heard(ctx)
	case Tools:
		s, err = c.tools(ctx)
	case Radios:
		s, err = c.radios(ctx)
	default:
		if kinds, ok := strings.CutPrefix(string(t), string(OnAir)+":"); ok {
			s, err = c.onAir(ctx, strings.Split(kinds, ","))
		}
	}
	if err != nil {
		s.Text = "Labs did not answer when asked, so this is not known now."
	}
	s.Text = fmt.Sprintf("Read from the station at %s.\n%s", c.now().Format("15:04 MST"), s.Text)
	return s
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// ago is how long ago t was, in words.
func (c *Client) ago(t time.Time) string {
	d := c.now().Sub(t)
	switch {
	case d < time.Minute:
		return "less than a minute ago"
	case d < time.Hour:
		return plural(int64(d/time.Minute), "minute", "minutes") + " ago"
	case d < 48*time.Hour:
		return plural(int64(d/time.Hour), "hour", "hours") + " ago"
	}
	return plural(int64(d/(24*time.Hour)), "day", "days") + " ago"
}

func (c *Client) watches(ctx context.Context) (Section, error) {
	s := Section{Title: "Station now: the Planner", Page: "/planner/", Links: [][2]string{{"Open the Planner", "/planner/"}}}
	var j struct {
		Watches []struct {
			Name      string    `json:"name"`
			Paused    bool      `json:"paused"`
			OnAir     int       `json:"on_air"`
			Alerts24h int64     `json:"alerts_24h"`
			LastAlert time.Time `json:"last_alert"`
		} `json:"watches"`
	}
	if err := c.get(ctx, "/api/labs/watches", &j); err != nil {
		return s, err
	}
	ws := j.Watches
	// Those at set times that raise no alerts are not among the watches. Without an answer they are left out.
	var bk struct {
		Bookings []struct {
			Paused bool      `json:"paused"`
			Watch  uint      `json:"watch"`
			Next   *struct{} `json:"next"`
		} `json:"bookings"`
	}
	_ = c.get(ctx, "/api/labs/bookings", &bk)
	var silent, paused, alerts int64
	for _, b := range bk.Bookings {
		if b.Next != nil && b.Watch == 0 {
			silent++
			if b.Paused {
				paused++
			}
		}
	}
	if len(ws) == 0 && silent == 0 {
		s.Text = "The Planner has no tasks."
		return s, nil
	}
	for _, w := range ws {
		if w.Paused {
			paused++
		}
		alerts += w.Alerts24h
	}
	var b strings.Builder
	n := int64(len(ws)) + silent
	s.Facts = []Fact{{num(n), map[bool]string{true: "task", false: "tasks"}[n == 1]}, {num(alerts), "alerts in 24 h"}}
	if paused > 0 {
		s.Facts = append(s.Facts, Fact{num(paused), "paused"})
	}
	fmt.Fprintf(&b, "The Planner has %s. ", plural(n, "task", "tasks"))
	switch {
	case paused == 0:
		b.WriteString("None of them is paused. ")
	case paused == n:
		b.WriteString("All of them are paused. ")
	default:
		fmt.Fprintf(&b, "%d of them %s paused and %d active. ", paused, map[bool]string{true: "is", false: "are"}[paused == 1], n-paused)
	}
	fmt.Fprintf(&b, "Together they raised %s in the last 24 hours.\n", plural(alerts, "alert", "alerts"))
	sort.SliceStable(ws, func(a, b int) bool { return ws[a].Alerts24h > ws[b].Alerts24h })
	const shown = 10
	for i, w := range ws {
		if i == shown {
			fmt.Fprintf(&b, "And %s more.\n", plural(int64(len(ws)-shown), "task", "tasks"))
			break
		}
		state := "active"
		if w.Paused {
			state = "paused"
		}
		fmt.Fprintf(&b, "Task %q (%s): %s in the last 24 hours", w.Name, state, plural(w.Alerts24h, "alert", "alerts"))
		if !w.LastAlert.IsZero() {
			fmt.Fprintf(&b, ", the last %s", c.ago(w.LastAlert))
		}
		if w.OnAir > 0 {
			fmt.Fprintf(&b, ", %s on the air now", plural(int64(w.OnAir), "thing", "things"))
		}
		b.WriteString(".\n")
	}
	if silent > 0 {
		fmt.Fprintf(&b, "%s a radio at set times and %s no alerts.\n", plural(silent, "task takes", "tasks take"), map[bool]string{true: "raises", false: "raise"}[silent == 1])
	}
	s.Text = strings.TrimSpace(b.String())
	return s, nil
}

// The kinds the alerts bell shows (ui/diphy.js, ALERT_KINDS), in words.
var alertKinds = []struct{ kind, words string }{
	{"aircraft.emergency", "aircraft emergencies"},
	{"vessel.distress", "vessels in distress"},
	{"drone.emergency", "drone emergencies"},
	{"wildlife.mortality", "collars in mortality mode"},
	{"exposure.high", "exposure above the limits"},
	{"watch.appeared", "things a task looks for that came on the air"},
	{"watch.identified", "things a task looks for that were identified"},
	{"watch.changed", "things a task looks for that changed"},
	{"watch.still", "reminders of things a task looks for still on the air"},
	{"watch.quiet", "things a task looks for that went quiet"},
}

type summary struct {
	Events     map[string]int64 `json:"events"`
	Entities   int64            `json:"entities"`
	FirstHeard int64            `json:"first_heard"`
	Heard      int64            `json:"heard"`
}

func (c *Client) alerts(ctx context.Context) (Section, error) {
	s := Section{Title: "Station now: alerts in the last 24 hours", Page: "/planner/", Links: [][2]string{{"Open the Planner", "/planner/"}}}
	var j summary
	if err := c.get(ctx, "/api/labs/summary", &j); err != nil {
		return s, err
	}
	var total int64
	var parts []string
	for _, k := range alertKinds {
		if n := j.Events[k.kind]; n > 0 {
			total += n
			parts = append(parts, fmt.Sprintf("%d %s", n, k.words))
		}
	}
	if total == 0 {
		s.Text = "The alerts bell got no alerts in the last 24 hours."
		return s, nil
	}
	s.Text = fmt.Sprintf("The alerts bell (in the header of every page) got %s in the last 24 hours: %s.",
		plural(total, "alert", "alerts"), strings.Join(parts, ", "))
	s.Facts = []Fact{{num(total), "alerts in 24 h"}}
	for _, k := range alertKinds {
		if n := j.Events[k.kind]; n > 0 && len(s.Facts) < 3 {
			s.Facts = append(s.Facts, Fact{num(n), k.words})
		}
	}
	return s, nil
}

// The events counted for what was heard, in words.
var heardKinds = []struct{ kind, words string }{
	{"aircraft.seen", "aircraft seen"},
	{"vessel.seen", "vessels seen"},
	{"drone.seen", "drones seen"},
	{"sensor.seen", "sensors seen"},
	{"signal.logged", "signals put in the Logbook"},
	{"band.logged", "bands put in the Logbook"},
	{"band.signal", "signals that came on the air in logged bands"},
	{"satellite.pass", "satellite passes recorded"},
	{"wildlife.seen", "animal tags heard"},
	{"satellite.pictures", "satellite passes with pictures decoded"},
}

func (c *Client) heard(ctx context.Context) (Section, error) {
	s := Section{Title: "Station now: what was heard in the last 24 hours", Page: "/logbook/", Links: [][2]string{{"Open the Logbook", "/logbook/"}}}
	var j summary
	if err := c.get(ctx, "/api/labs/summary", &j); err != nil {
		return s, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The Logbook has %s on record. %s heard in the last 24 hours, and %d of them for the first time.",
		plural(j.Entities, "thing", "things"), plural(j.Heard, "thing was", "things were"), j.FirstHeard)
	s.Facts = []Fact{{num(j.Heard), "heard in 24 h"}, {num(j.FirstHeard), "heard for the first time"}, {num(j.Entities), "in the Logbook"}}
	var parts []string
	for _, k := range heardKinds {
		if n := j.Events[k.kind]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k.words))
			if len(s.Facts) < 5 {
				s.Facts = append(s.Facts, Fact{num(n), k.words})
			}
		}
	}
	if len(parts) > 0 {
		fmt.Fprintf(&b, "\nIn the last 24 hours: %s.", strings.Join(parts, ", "))
	}
	s.Text = b.String()
	return s, nil
}

// onAir: what each tool that tracks things hears now, as the Logbook has it (refreshed
// every half minute while something stays in range).
func (c *Client) onAir(ctx context.Context, kinds []string) (Section, error) {
	s := Section{Title: "Station now: on the air in the last 2 minutes", Page: "/logbook/?since=2m"}
	var b strings.Builder
	heard := false
	for _, k := range onAirKinds {
		if !slices.Contains(kinds, k.kind) {
			continue
		}
		var j struct {
			Entities []entity `json:"entities"`
			Total    int64    `json:"total"`
		}
		if err := c.get(ctx, "/api/labs/entities?since=2m&limit=12&kind="+k.kind, &j); err != nil {
			return s, err
		}
		if j.Total == 0 {
			continue
		}
		heard = true
		names := make([]string, 0, len(j.Entities))
		for _, e := range j.Entities {
			names = append(names, e.Name)
		}
		more := ""
		if j.Total > int64(len(names)) {
			more = fmt.Sprintf(" and %d more", j.Total-int64(len(names)))
		}
		fmt.Fprintf(&b, "%s: %s%s.\n", plural(j.Total, k.kind, k.many), strings.Join(names, ", "), more)
		s.Facts = append(s.Facts, Fact{num(j.Total), k.many + " on the air"})
		s.Links = append(s.Links, [2]string{"Open " + k.tool, "/tools/" + k.many + "/"})
	}
	if !heard {
		names := make([]string, 0, len(kinds))
		for _, k := range onAirKinds {
			if slices.Contains(kinds, k.kind) {
				names = append(names, k.many)
			}
		}
		fmt.Fprintf(&b, "No %s heard in the last 2 minutes.", strings.Join(names, " or "))
	}
	s.Text = strings.TrimSpace(b.String())
	return s, nil
}

func (c *Client) tools(ctx context.Context) (Section, error) {
	s := Section{Title: "Station now: the tools", Page: "/", Links: [][2]string{{"Open the home page", "/"}}}
	var j struct {
		Tools []struct {
			Name   string `json:"name"`
			Group  string `json:"group"`
			Status string `json:"status"`
			Under  string `json:"under"`
			Radios *struct {
				Total   int    `json:"total"`
				Working int    `json:"working"`
				Problem string `json:"problem"`
			} `json:"radios"`
		} `json:"tools"`
	}
	if err := c.get(ctx, "/api/labs/tools", &j); err != nil {
		return s, err
	}
	var running, offline []string
	for _, t := range j.Tools {
		switch t.Status {
		case "available":
			line := t.Name
			if r := t.Radios; r != nil && r.Total == 0 {
				line += " (no radio given to it)"
			} else if r != nil {
				line += fmt.Sprintf(" (%d of %s working)", r.Working, plural(int64(r.Total), "radio", "radios"))
			}
			running = append(running, line)
		case "offline":
			offline = append(offline, t.Name)
		}
	}
	var b strings.Builder
	s.Facts = []Fact{{num(int64(len(running))), "running"}, {num(int64(len(offline))), "not running"}}
	fmt.Fprintf(&b, "%s running: %s.", plural(int64(len(running)), "tool or connector is", "tools and connectors are"), list(running))
	if len(offline) > 0 {
		fmt.Fprintf(&b, "\nNot running: %s.", list(offline))
	}
	s.Text = b.String()
	return s, nil
}

func list(xs []string) string {
	if len(xs) == 0 {
		return "none"
	}
	return strings.Join(xs, ", ")
}

func (c *Client) radios(ctx context.Context) (Section, error) {
	s := Section{Title: "Station now: the radios", Page: "/", Links: [][2]string{{"Open the radios menu (press R on the home page)", "/"}}}
	var d struct {
		Devices []struct {
			Name       string    `json:"name"`
			Label      string    `json:"label"`
			Driver     string    `json:"driver"`
			HostID     *int      `json:"host_id"`
			Online     bool      `json:"online"`
			Connected  bool      `json:"connected"`
			AssignedTo string    `json:"assigned_to"`
			Lease      *struct{} `json:"lease"`
		} `json:"devices"`
	}
	var h struct {
		Hosts []struct {
			Name string `json:"name"`
			OK   bool   `json:"ok"`
		} `json:"hosts"`
	}
	if err := c.get(ctx, "/api/labs/devices", &d); err != nil {
		return s, err
	}
	if err := c.get(ctx, "/api/labs/hosts", &h); err != nil {
		return s, err
	}
	var b strings.Builder
	var shown, conn, inUse int64
	var lines []string
	for _, r := range d.Devices {
		if r.HostID == nil && !r.Online { // the radios menu shows these only
			continue
		}
		shown++
		name := r.Label
		if name == "" {
			name = r.Name
		}
		state := "not connected"
		if r.Connected {
			conn++
			state = "connected"
		}
		if r.Lease != nil {
			inUse++
		}
		used := "no tool"
		if r.AssignedTo != "" {
			used = r.AssignedTo
		}
		lines = append(lines, fmt.Sprintf("Radio %s (%s): %s, used by %s.", name, r.Driver, state, used))
	}
	fmt.Fprintf(&b, "%s on the radio hosts, %d connected and %d in use by a tool now.\n", plural(shown, "radio", "radios"), conn, inUse)
	s.Facts = []Fact{{num(conn), "connected"}, {num(inUse), "in use"}, {num(shown), "radios"}}
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	var hosts []string
	for _, x := range h.Hosts {
		state := "answering"
		if !x.OK {
			state = "not answering"
		}
		hosts = append(hosts, fmt.Sprintf("%s (%s)", x.Name, state))
	}
	fmt.Fprintf(&b, "Radio hosts: %s.", list(hosts))
	s.Text = b.String()
	return s, nil
}

// ---------------------------------------------------------------- the Logbook, by name
// "Listen to Klara Radio": a question that names something the station has heard (a channel
// someone saved, a signal, a band, an aircraft) gets that Logbook entry, with links Labs builds
// from it: the Receiver tuned to it, and the entry itself. The model only says which to open.

// Words too common to name anything.
var generic = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the a an and or of on in at to for from with by is are was be it this that what which who where when how why
		can could do does did i me my you your we our please show open find tell give get let want need see hear heard listen listening tune tuned
		play start go take put make about any some all now today last there here radio radios station stations channel channels signal signals band bands
		frequency frequencies freq mhz khz ghz hz logbook receiver tool tools page app thing things one entry entries name named called heard watch watches task tasks planner
		alert alerts aircraft plane planes vessel vessels ship ships sensor sensors many much number
		favorite favorites favourite favourites starred star stars tag tags tagged last latest recent recently seen`) {
		generic[w] = true
	}
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}'-]*`)

// names are the words of a question that may name a Logbook entry, longest first.
func names(q string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(q), -1) {
		if len([]rune(w)) < 3 || generic[w] || seen[w] {
			continue
		}
		if _, err := strconv.ParseFloat(w, 64); err == nil { // a frequency is the band plan's, not a name
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	sort.SliceStable(out, func(a, b int) bool { return len(out[a]) > len(out[b]) })
	if len(out) > 3 {
		out = out[:3]
	}
	return out
}

type entity struct {
	ID       uint64    `json:"id"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Source   string    `json:"source"`
	FreqHz   float64   `json:"freq_hz"`
	Attrs    string    `json:"attrs"`
	LastSeen time.Time `json:"last_seen"`
}

// Receiver modes by the names the tools give them.
var modes = map[string]string{"wfm": "wfm", "nfm": "nfm", "nbfm": "nfm", "fm": "nfm", "am": "am", "usb": "usb", "lsb": "lsb", "cw": "cw"}

// Logbook finds the entries a question names, best first, at most three.
func (c *Client) Logbook(ctx context.Context, question string) []Section {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	found := c.lookup(ctx, question)
	if len(found) == 0 {
		return nil
	}
	out := make([]Section, 0, len(found))
	for _, e := range found {
		out = append(out, c.entry(e))
	}
	return out
}

// lookup finds the entries whose names hold the question's distinctive words, best first, at most three.
func (c *Client) lookup(ctx context.Context, question string) []entity {
	ws := names(question)
	if len(ws) == 0 {
		return nil
	}
	score := map[uint64]int{}
	byID := map[uint64]entity{}
	for _, w := range ws {
		var j struct{ Entities []entity }
		if c.get(ctx, "/api/labs/entities?limit=10&q="+url.QueryEscape(w), &j) != nil {
			continue
		}
		for _, e := range j.Entities {
			byID[e.ID] = e
			score[e.ID]++
		}
	}
	ids := make([]uint64, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool {
		if score[ids[a]] != score[ids[b]] {
			return score[ids[a]] > score[ids[b]]
		}
		return byID[ids[a]].LastSeen.After(byID[ids[b]].LastSeen)
	})
	if len(ids) > 3 {
		ids = ids[:3]
	}
	out := make([]entity, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id])
	}
	return out
}

func mhz(hz float64) string { return strconv.FormatFloat(math.Round(hz/1e3)/1e3, 'f', -1, 64) }

// entry writes a Logbook entry as a section, with the Receiver tuned to it when it can be listened to.
func (c *Client) entry(e entity) Section {
	var at struct {
		Band         string  `json:"band"`
		Mode         string  `json:"mode"`
		Mod          string  `json:"mod"`
		ReceiverMode string  `json:"receiver_mode"`
		ReceiverDec  string  `json:"receiver_dec"`
		Bandwidth    float64 `json:"bandwidth_hz"`
	}
	_ = json.Unmarshal([]byte(e.Attrs), &at)
	page := fmt.Sprintf("/logbook/?id=%d", e.ID)
	s := Section{Title: "Logbook: " + e.Name, Page: page}
	var b strings.Builder
	kind := strings.ReplaceAll(e.Kind, "_", " ")
	article := "a"
	if strings.ContainsRune("aeiou", rune(kind[0])) {
		article = "an"
	}
	fmt.Fprintf(&b, "%q is in the Logbook, %s %s", e.Name, article, kind)
	if e.FreqHz > 0 {
		fmt.Fprintf(&b, " on %s MHz", mhz(e.FreqHz))
	}
	var about []string
	for _, x := range []string{at.Band, strings.ToUpper(firstOf(at.ReceiverMode, at.Mode, at.Mod))} {
		if x != "" {
			about = append(about, x)
		}
	}
	if len(about) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(about, ", "))
	}
	if e.Source != "" {
		fmt.Fprintf(&b, ", from %s", e.Source)
	}
	if !e.LastSeen.IsZero() {
		fmt.Fprintf(&b, ", last heard %s", c.ago(e.LastSeen))
	}
	b.WriteString(".")
	if e.FreqHz > 0 {
		s.Facts = append(s.Facts, Fact{mhz(e.FreqHz) + " MHz", kind})
	}
	if m := strings.ToUpper(firstOf(at.ReceiverMode, at.Mode, at.Mod)); m != "" {
		s.Facts = append(s.Facts, Fact{m, firstOf(at.Band, "mode")})
	}
	if !e.LastSeen.IsZero() {
		s.Facts = append(s.Facts, Fact{strings.TrimSuffix(c.ago(e.LastSeen), " ago"), "since last heard"})
	}
	// The Receiver covers what a radio tunes to, below 2 GHz; aircraft and the like have their own tools.
	mode := modes[strings.ToLower(firstOf(at.ReceiverMode, at.Mode, at.Mod))]
	if e.FreqHz > 0 && e.FreqHz < 2e9 && (mode != "" || e.Kind == "channel" || e.Kind == "signal") {
		q := url.Values{"f": {mhz(e.FreqHz)}}
		if mode != "" {
			q.Set("mode", mode)
		}
		if at.ReceiverDec != "" {
			q.Set("dec", at.ReceiverDec)
		}
		if at.Bandwidth > 0 && (mode == "nfm" || mode == "am") {
			q.Set("bw", strconv.Itoa(int(at.Bandwidth)))
		}
		s.Links = append(s.Links, [2]string{"Listen in the Receiver", "/tools/receiver/?" + q.Encode()})
		b.WriteString(" It can be listened to in the Receiver, which opens tuned to it.")
	}
	s.Links = append(s.Links, [2]string{"Open in the Logbook", page})
	s.Text = b.String()
	return s
}

func firstOf(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// Tools are the pages Labs lists now (running or not), for "open …".
func (c *Client) Tools(ctx context.Context) []actions.Tool {
	var j struct {
		Tools []struct{ ID, Name, Path, Status, Under string }
	}
	if c.get(ctx, "/api/labs/tools", &j) != nil {
		return nil
	}
	var out []actions.Tool
	for _, t := range j.Tools {
		if t.Path != "" && t.Status != "planned" {
			out = append(out, actions.Tool{ID: t.ID, Name: t.Name, Path: t.Path})
		}
	}
	return out
}

// Entry is the Logbook entry a name means, for /listen and /task: the whole name first
// ("klara radio"), then its words, the most recently heard winning.
func (c *Client) Entry(ctx context.Context, name string) (actions.Entry, bool) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var j struct{ Entities []entity }
	if c.get(ctx, "/api/labs/entities?limit=5&sort=last&q="+url.QueryEscape(strings.TrimSpace(name)), &j) != nil {
		return actions.Entry{}, false
	}
	var e entity
	switch {
	case len(j.Entities) > 0:
		e = j.Entities[0]
		for _, x := range j.Entities { // an exact name beats a longer one that holds it
			if strings.EqualFold(x.Name, strings.TrimSpace(name)) {
				e = x
				break
			}
		}
	default:
		found := c.lookup(ctx, name)
		if len(found) == 0 {
			return actions.Entry{}, false
		}
		e = found[0]
	}
	out := actions.Entry{ID: e.ID, Name: e.Name}
	for _, l := range c.entry(e).Links {
		if l[0] == "Listen in the Receiver" {
			out.Listen = l[1]
		}
	}
	return out, true
}

// ---------------------------------------------------------------- the Logbook, by tag
// "What are my favourite signals?", "which favourite was heard last?", "show the repeaters":
// the entries someone starred, or gave one of the station's own tags, newest first.

var favRe = regexp.MustCompile(`(?i)\b(favou?rites?|favou?red|starred|stars?)\b`)

// tagsIn finds the tags a question means: the favourites, and the station's own tags it names.
func (c *Client) tagsIn(ctx context.Context, question string) []string {
	var out []string
	if favRe.MatchString(question) {
		out = append(out, "favorite")
	}
	var f struct {
		AllTags []struct {
			Value string `json:"value"`
		} `json:"all_tags"`
	}
	if c.get(ctx, "/api/labs/entities/facets", &f) != nil {
		return out
	}
	q := " " + strings.ToLower(wordsOnly(question)) + " "
	for _, t := range f.AllTags {
		v := strings.ToLower(t.Value)
		if v == "favorite" || len(v) < 3 {
			continue
		}
		// "repeaters" also answers to "repeater", "#repeaters" and "tagged repeaters".
		if strings.Contains(q, " "+v+" ") || strings.Contains(q, " "+strings.TrimSuffix(v, "s")+" ") {
			out = append(out, t.Value)
		}
	}
	if len(out) > 2 {
		out = out[:2]
	}
	return out
}

func wordsOnly(s string) string {
	return strings.Join(wordRe.FindAllString(strings.ToLower(s), -1), " ")
}

// Tagged lists the entries of the tags a question means, the one heard last first.
func (c *Client) Tagged(ctx context.Context, question string) []Section {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var out []Section
	for _, tag := range c.tagsIn(ctx, question) {
		var j struct {
			Entities []entity `json:"entities"`
			Total    int64    `json:"total"`
		}
		page := "/logbook/?" + url.Values{"tag": {tag}}.Encode()
		if c.get(ctx, "/api/labs/entities?limit=8&sort=last&"+url.Values{"tag": {tag}}.Encode(), &j) != nil {
			continue
		}
		what, one, many := "tagged "+tag, "entry tagged "+tag, "entries tagged "+tag
		if tag == "favorite" {
			what, one, many = "favourites", "favourite", "favourites"
		}
		s := Section{Title: "Logbook: " + what, Page: page, Links: [][2]string{{"Open the " + what + " in the Logbook", page}}}
		if j.Total == 0 {
			s.Text = fmt.Sprintf("Nothing in the Logbook is %s yet.", map[bool]string{true: "a favourite. The star on a Logbook entry makes it one", false: "tagged " + tag}[tag == "favorite"])
			s.Facts = []Fact{{"0", many}}
			out = append(out, s)
			continue
		}
		var b strings.Builder
		fmt.Fprintf(&b, "The Logbook has %s.", plural(j.Total, one, many))
		latest := j.Entities[0]
		if !latest.LastSeen.IsZero() {
			fmt.Fprintf(&b, " The one heard last is %q, %s ago.", latest.Name, strings.TrimSuffix(c.ago(latest.LastSeen), " ago"))
		}
		b.WriteString("\nBy when they were last heard:")
		for _, e := range j.Entities {
			fmt.Fprintf(&b, "\n%q (%s%s)", e.Name, strings.ReplaceAll(e.Kind, "_", " "), map[bool]string{true: ", " + mhz(e.FreqHz) + " MHz", false: ""}[e.FreqHz > 0])
			if !e.LastSeen.IsZero() {
				b.WriteString(", " + c.ago(e.LastSeen))
			}
		}
		if int64(len(j.Entities)) < j.Total {
			fmt.Fprintf(&b, "\nAnd %d more.", j.Total-int64(len(j.Entities)))
		}
		s.Text = b.String()
		s.Facts = []Fact{{num(j.Total), map[bool]string{true: one, false: many}[j.Total == 1]}, {latest.Name, "heard last, " + c.ago(latest.LastSeen)}}
		// The one heard last can be opened straight away: tuned in the Receiver when it can be.
		for _, l := range c.entry(latest).Links {
			if l[0] == "Listen in the Receiver" {
				s.Links = append(s.Links, [2]string{"Listen to " + latest.Name, l[1]})
			}
		}
		out = append(out, s)
	}
	return out
}
