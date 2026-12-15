// SPDX-License-Identifier: AGPL-3.0-or-later

// Package feed is what the Relay sends to its displays, read from Labs over its
// API every few seconds: items (alerts and changes, each sent once) and a status
// (radios, tools, watches, favorites on the air, the day's numbers and what was
// heard last), sent again whenever it changes.
package feed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"diphy/internal/core/auth"
)

// Item is one alert or change. Displays keep the last ones and drop repeats by Key.
type Item struct {
	ID    int64   `json:"id"`  // grows with every item (Unix milliseconds when it was made)
	Key   string  `json:"k"`   // what it is about, e.g. "e:4211" for a Labs event
	Time  int64   `json:"t"`   // when it happened (Unix seconds)
	Level string  `json:"lv"`  // alert | watch | warn | ok | info
	Src   string  `json:"src"` // the tool, or Watchlist, Radios, Tools, Favorites
	Title string  `json:"title"`
	Text  string  `json:"text"`
	Freq  float64 `json:"f,omitempty"`
}

// Status is how the station stands now.
type Status struct {
	Radios   []Radio     `json:"radios"`
	Tools    []ToolState `json:"tools"`
	Watches  []Watch     `json:"watches"`
	Favs     []Fav       `json:"favs"`
	Metrics  Metrics     `json:"metrics"`
	Activity []Activity  `json:"activity"`
}

type Radio struct {
	Name  string `json:"name"`
	Tool  string `json:"tool,omitempty"`
	State string `json:"state"` // working | waiting | problem | offline | free
	Note  string `json:"note,omitempty"`
}

type ToolState struct {
	Name string `json:"name"`
	On   bool   `json:"on"`
}

type Watch struct {
	Name   string `json:"name"`
	OnAir  int64  `json:"on_air"`
	Today  int64  `json:"today"`
	Paused bool   `json:"paused,omitempty"`
}

// Fav is a favorite of the Logbook heard in the last quarter of an hour.
type Fav struct {
	Name string  `json:"name"`
	Freq float64 `json:"f,omitempty"`
	Time int64   `json:"t"`
}

// Metrics are the day's numbers and the shape of the last six hours.
type Metrics struct {
	Heard  int64       `json:"heard"`  // entries heard in the last 24 h
	New    int64       `json:"new"`    // heard for the first time in the last 24 h
	Events int64       `json:"events"` // events in the last 24 h
	Alerts int64       `json:"alerts"` // of which alerts
	Hour   []ToolCount `json:"hour"`   // events per tool in the last hour
	Hist   []int       `json:"hist"`   // events per 10 minutes, the last six hours, oldest first
}

type ToolCount struct {
	Name string `json:"name"`
	N    int    `json:"n"`
}

// Activity is something just heard.
type Activity struct {
	Time int64   `json:"t"`
	Tool string  `json:"tool"`
	Text string  `json:"text"`
	Freq float64 `json:"f,omitempty"`
}

// DefaultAlerts are the Labs events that become items, with their level.
var DefaultAlerts = map[string]string{
	"watch.appeared": "watch", "watch.identified": "watch", "watch.changed": "watch", "watch.still": "watch", "watch.quiet": "watch",
	"aircraft.emergency": "alert", "vessel.distress": "alert", "drone.emergency": "alert",
	"station.emergency": "alert", "wildlife.mortality": "alert", "exposure.high": "alert",
	"exposure.overload": "warn", "sensor.battery": "warn", "wildlife.rate": "warn",
	"exposure.normal":    "ok",
	"satellite.pictures": "info", "station.message": "info",
}

// kindTitles name the alerts that are not the Watchlist's.
var kindTitles = map[string]string{
	"aircraft.emergency": "Emergency", "vessel.distress": "Distress", "drone.emergency": "Emergency",
	"station.emergency": "Emergency", "wildlife.mortality": "Mortality signal", "wildlife.rate": "Beacon rate changed",
	"exposure.high": "Exposure high", "exposure.normal": "Exposure normal again", "exposure.overload": "Radio overloaded",
	"sensor.battery": "Battery low", "satellite.pictures": "Pictures decoded", "station.message": "Message",
}

// quietKinds are events too frequent or too dull to show as activity.
var quietKinds = map[string]bool{
	"signal.active": true, "signal.idle": true, "signal.logged": true, "signal.named": true, "band.logged": true, "band.active": true, "band.signal": true,
	"channel.removed": true, "band.removed": true, "entry.removed": true, "sensor.reading": true, "station.weather": true,
	"hydrogen.spectrum": true, "meteor.count": true, "carrier.lost": true,
}

const (
	keepItems    = 120
	keepActivity = 12
	bucket       = 10 * time.Minute
	histBuckets  = 36 // six hours
	favWindow    = 15 * time.Minute
	slowEvery    = time.Minute     // summary and watches
	lookBack     = 2 * time.Minute // events reach Labs a little late, so each look goes back this far
)

// Feed reads Labs and keeps what the displays are sent.
type Feed struct {
	Labs   string            // Labs URL, e.g. http://labs:8080
	Self   string            // this tool's id, left out of the tools
	Alerts map[string]string // event kind → level
	Every  time.Duration

	http *http.Client
	now  func() time.Time

	mu        sync.Mutex
	base      Status // the status from the last look at Labs
	items     []Item
	lastID    int64
	status    Status
	statusRaw []byte
	statusVer uint64
	wake      chan struct{}
	err       string // the last poll's problem, for the page

	// The poll loop's own state.
	primed    bool
	seen      map[uint64]time.Time
	cursor    time.Time
	radios    map[string]string // name → state
	tools     map[string]bool   // id → running
	toolNames map[string]string
	favs      map[uint]Fav
	buckets   map[int64]map[string]int // 10-minute bucket → tool → events
	activity  []Activity
	slowAt    time.Time
	metrics   Metrics
	watches   []Watch
}

func New(labs, self string) *Feed {
	return &Feed{Labs: strings.TrimRight(labs, "/"), Self: self, Alerts: DefaultAlerts, Every: 5 * time.Second,
		http: &http.Client{Timeout: 15 * time.Second}, now: time.Now, wake: make(chan struct{}),
		seen: map[uint64]time.Time{}, radios: map[string]string{}, tools: map[string]bool{}, toolNames: map[string]string{},
		favs: map[uint]Fav{}, buckets: map[int64]map[string]int{}}
}

// Run reads Labs until ctx is done.
func (f *Feed) Run(ctx context.Context) {
	tk := time.NewTicker(f.Every)
	defer tk.Stop()
	for {
		err := f.Poll(ctx)
		f.mu.Lock()
		if err != nil {
			if f.err == "" {
				slog.Warn("relay: cannot read Labs", "labs", f.Labs, "err", err)
			}
			f.err = err.Error()
		} else {
			f.err = ""
		}
		f.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// Wait returns a channel closed at the next change.
func (f *Feed) Wait() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.wake
}

// Since returns the items after id, oldest first, at most n of the newest.
func (f *Feed) Since(id int64, n int) []Item {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := sort.Search(len(f.items), func(i int) bool { return f.items[i].ID > id })
	out := f.items[i:]
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return append([]Item(nil), out...)
}

// Last returns the newest item's id.
func (f *Feed) Last() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastID
}

// Status returns the status and its version (it grows when the status changes).
func (f *Feed) Status() (Status, uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, f.statusVer
}

// Problem is why Labs could not be read last time, or "".
func (f *Feed) Problem() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

// Poll takes one look at Labs. The first only takes in where things stand (and
// the alerts of the last day); after that, what changes becomes items.
func (f *Feed) Poll(ctx context.Context) error {
	now := f.now()
	var add []Item
	item := func(key string, t time.Time, level, src, title, text string, freq float64) {
		add = append(add, Item{Key: key, Time: t.Unix(), Level: level, Src: src, Title: clip(title, 48), Text: clip(text, 200), Freq: freq})
	}
	if err := f.pollTools(ctx, item); err != nil {
		return err
	}
	radios, err := f.pollRadios(ctx, item)
	if err != nil {
		return err
	}
	if err := f.pollEvents(ctx, now, item); err != nil {
		return err
	}
	favs, err := f.pollFavs(ctx, now, item)
	if err != nil {
		return err
	}
	if !f.primed || now.Sub(f.slowAt) >= slowEvery {
		if err := f.pollSlow(ctx); err != nil {
			return err
		}
		f.slowAt = now
	}
	f.primed = true

	st := Status{Radios: radios, Tools: f.toolStates(), Watches: f.watches, Favs: favs, Metrics: f.metricsAt(now), Activity: f.activityNewest()}

	f.mu.Lock()
	f.base = st
	for _, it := range add {
		it.ID = max(now.UnixMilli(), f.lastID+1)
		f.lastID = it.ID
		f.items = append(f.items, it)
	}
	if n := len(f.items) - keepItems; n > 0 {
		f.items = append([]Item(nil), f.items[n:]...)
	}
	f.mu.Unlock()
	f.publish(len(add) > 0)
	return nil
}

// publish takes the last status and wakes the senders when it changed, or when
// there are new items.
func (f *Feed) publish(items bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.base
	raw, _ := json.Marshal(st)
	changed := items
	if !bytes.Equal(raw, f.statusRaw) {
		f.status, f.statusRaw = st, raw
		f.statusVer++
		changed = true
	}
	if changed {
		close(f.wake)
		f.wake = make(chan struct{})
	}
}

func (f *Feed) get(ctx context.Context, path string, q url.Values, out any) error {
	u := f.Labs + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	auth.Authorize(req)
	resp, err := f.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: %s", path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type itemFunc func(key string, t time.Time, level, src, title, text string, freq float64)

// ---------------------------------------------------------------- tools

func (f *Feed) pollTools(ctx context.Context, item itemFunc) error {
	var out struct {
		Tools []struct {
			ID, Name, Status, Path string
		}
	}
	if err := f.get(ctx, "/api/labs/tools", nil, &out); err != nil {
		return err
	}
	now := f.now()
	for _, t := range out.Tools {
		f.toolNames[t.ID] = t.Name
		// Only the tools that run as services: not the planned ones, nor the pages of Labs itself.
		if t.Status == "planned" || !strings.HasPrefix(t.Path, "/tools/") || t.ID == f.Self {
			continue
		}
		on := t.Status == "available"
		was, known := f.tools[t.ID]
		f.tools[t.ID] = on
		if !f.primed || !known || was == on {
			continue
		}
		key := "tool:" + t.ID + ":" + strconv.FormatInt(now.Unix(), 10)
		if on {
			item(key, now, "ok", "Tools", "Tool started", t.Name+" is running", 0)
		} else {
			item(key, now, "warn", "Tools", "Tool stopped", t.Name+" stopped checking in with Labs", 0)
		}
	}
	return nil
}

func (f *Feed) toolStates() []ToolState {
	out := make([]ToolState, 0, len(f.tools))
	for id, on := range f.tools {
		out = append(out, ToolState{Name: f.toolName(id), On: on})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (f *Feed) toolName(id string) string {
	if n := f.toolNames[id]; n != "" {
		return n
	}
	if id == "" {
		return ""
	}
	return strings.ToUpper(id[:1]) + id[1:]
}

// ---------------------------------------------------------------- radios

type labsRadio struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	AssignedTo string `json:"assigned_to"`
	Online     bool   `json:"online"`
	Connected  bool   `json:"connected"`
	Host       string `json:"host"`
	Status     *struct {
		State string `json:"state"`
		Error string `json:"error"`
	} `json:"status"`
}

// radioState says how a radio is doing, in the words of the displays.
func radioState(d labsRadio) (state, note string) {
	switch {
	case !d.Online:
		return "offline", "not found on its radio host"
	case d.Connected:
		return "working", ""
	case d.Status != nil && (d.Status.Error != "" || d.Status.State == "backoff"):
		return "problem", d.Status.Error
	case d.AssignedTo == "":
		return "free", "left to other apps"
	}
	return "waiting", "waiting for its tool"
}

func (f *Feed) pollRadios(ctx context.Context, item itemFunc) ([]Radio, error) {
	var out struct{ Devices []labsRadio }
	if err := f.get(ctx, "/api/labs/devices", nil, &out); err != nil {
		return nil, err
	}
	now := f.now()
	ts := strconv.FormatInt(now.Unix(), 10)
	radios := make([]Radio, 0, len(out.Devices))
	present := map[string]bool{}
	for _, d := range out.Devices {
		name := d.Label
		if name == "" {
			name = d.Name
		}
		state, note := radioState(d)
		tool := f.toolName(d.AssignedTo)
		radios = append(radios, Radio{Name: name, Tool: tool, State: state, Note: clip(note, 80)})
		present[d.Name] = true
		was, known := f.radios[d.Name]
		f.radios[d.Name] = state
		if !f.primed || was == state {
			continue
		}
		key := "radio:" + d.Name + ":" + state + ":" + ts
		switch {
		case !known && d.Online:
			where := ""
			if d.Host != "" {
				where = " on " + d.Host
			}
			item(key, now, "info", "Radios", "New radio", name+" was found"+where, 0)
		case state == "working":
			who := ""
			if tool != "" {
				who = " for " + tool
			}
			item(key, now, "ok", "Radios", "Radio up", name+" is working"+who, 0)
		case state == "offline":
			item(key, now, "alert", "Radios", "Radio offline", name+" went offline", 0)
		case state == "problem":
			text := name + " has a problem"
			if note != "" {
				text += ": " + note
			}
			item(key, now, "warn", "Radios", "Radio problem", text, 0)
		}
	}
	for n := range f.radios {
		if !present[n] {
			delete(f.radios, n)
		}
	}
	sort.SliceStable(radios, func(i, j int) bool { return radios[i].Name < radios[j].Name })
	if len(radios) > 16 {
		radios = radios[:16]
	}
	return radios, nil
}

// ---------------------------------------------------------------- events

type labsEvent struct {
	ID      uint64    `json:"id"`
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"`
	Source  string    `json:"source"`
	FreqHz  float64   `json:"freq_hz"`
	Summary string    `json:"summary"`
	Data    string    `json:"data"`
	Entity  *struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	} `json:"entity"`
}

func (f *Feed) pollEvents(ctx context.Context, now time.Time, item itemFunc) error {
	since := f.cursor.Add(-lookBack)
	if !f.primed {
		since = now.Add(-histBuckets * bucket)
	}
	var out struct{ Events []labsEvent }
	q := url.Values{"since": {since.UTC().Format(time.RFC3339)}, "limit": {"1000"}}
	if err := f.get(ctx, "/api/labs/events", q, &out); err != nil {
		return err
	}
	for i := len(out.Events) - 1; i >= 0; i-- { // oldest first
		e := out.Events[i]
		if _, ok := f.seen[e.ID]; ok {
			continue
		}
		f.seen[e.ID] = e.Time
		if e.Time.After(f.cursor) {
			f.cursor = e.Time
		}
		text := e.Summary
		if text == "" && e.Entity != nil {
			text = e.Entity.Name
		}
		if level, ok := f.Alerts[e.Kind]; ok {
			src, title := f.toolName(e.Source), kindTitles[e.Kind]
			if e.Source == "watch" {
				var d struct {
					Name string `json:"watch_name"`
				}
				_ = json.Unmarshal([]byte(e.Data), &d)
				src, title = "Watchlist", d.Name
			}
			if title == "" {
				title = e.Kind
			}
			item("e:"+strconv.FormatUint(e.ID, 10), e.Time, level, src, title, text, e.FreqHz)
			continue
		}
		if e.Source == "watch" {
			continue
		}
		b := e.Time.Truncate(bucket).Unix()
		if f.buckets[b] == nil {
			f.buckets[b] = map[string]int{}
		}
		f.buckets[b][f.toolName(e.Source)]++
		if !quietKinds[e.Kind] && !strings.HasSuffix(e.Kind, ".gone") && text != "" {
			f.activity = append(f.activity, Activity{Time: e.Time.Unix(), Tool: f.toolName(e.Source), Text: clip(text, 90), Freq: e.FreqHz})
		}
	}
	if n := len(f.activity) - keepActivity; n > 0 {
		f.activity = append([]Activity(nil), f.activity[n:]...)
	}
	for id, t := range f.seen { // what the next look still asks for stays known
		if t.Before(f.cursor.Add(-2 * lookBack)) {
			delete(f.seen, id)
		}
	}
	oldest := now.Add(-histBuckets * bucket).Truncate(bucket).Unix()
	for b := range f.buckets {
		if b < oldest {
			delete(f.buckets, b)
		}
	}
	return nil
}

func (f *Feed) activityNewest() []Activity {
	out := make([]Activity, len(f.activity))
	for i, a := range f.activity {
		out[len(out)-1-i] = a
	}
	return out
}

func (f *Feed) metricsAt(now time.Time) Metrics {
	m := f.metrics
	m.Hist, m.Hour = make([]int, histBuckets), []ToolCount{}
	cur := now.Truncate(bucket)
	hour := map[string]int{}
	for i := range histBuckets {
		b := cur.Add(-time.Duration(histBuckets-1-i) * bucket).Unix()
		for tool, n := range f.buckets[b] {
			m.Hist[i] += n
			if i >= histBuckets-6 {
				hour[tool] += n
			}
		}
	}
	for tool, n := range hour {
		m.Hour = append(m.Hour, ToolCount{tool, n})
	}
	sort.Slice(m.Hour, func(i, j int) bool {
		if m.Hour[i].N != m.Hour[j].N {
			return m.Hour[i].N > m.Hour[j].N
		}
		return m.Hour[i].Name < m.Hour[j].Name
	})
	if len(m.Hour) > 8 {
		m.Hour = m.Hour[:8]
	}
	return m
}

// ---------------------------------------------------------------- favorites

func (f *Feed) pollFavs(ctx context.Context, now time.Time, item itemFunc) ([]Fav, error) {
	var out struct {
		Entities []struct {
			ID       uint      `json:"id"`
			Key      string    `json:"key"`
			Name     string    `json:"name"`
			FreqHz   float64   `json:"freq_hz"`
			LastSeen time.Time `json:"last_seen"`
		}
		Notes map[string]struct {
			Label string `json:"label"`
		}
	}
	q := url.Values{"tag": {"favorite"}, "since": {now.Add(-favWindow).UTC().Format(time.RFC3339)}, "limit": {"100"}}
	if err := f.get(ctx, "/api/labs/entities", q, &out); err != nil {
		return nil, err
	}
	on := map[uint]Fav{}
	list := []Fav{}
	for _, e := range out.Entities {
		name := out.Notes[strconv.FormatUint(uint64(e.ID), 10)].Label
		if name == "" {
			name = e.Name
		}
		if name == "" {
			name = e.Key
		}
		fv := Fav{Name: clip(name, 60), Freq: e.FreqHz, Time: e.LastSeen.Unix()}
		on[e.ID] = fv
		list = append(list, fv)
		if _, was := f.favs[e.ID]; was || !f.primed {
			continue
		}
		text := fv.Name + " is on the air"
		if e.FreqHz > 0 {
			text += " on " + FmtHz(e.FreqHz)
		}
		item("fav:"+strconv.FormatUint(uint64(e.ID), 10)+":"+strconv.FormatInt(now.Unix(), 10), e.LastSeen, "info", "Favorites", "Favorite heard", text, e.FreqHz)
	}
	f.favs = on
	if len(list) > 12 {
		list = list[:12]
	}
	return list, nil
}

// ---------------------------------------------------------------- the day's numbers and the watches

func (f *Feed) pollSlow(ctx context.Context) error {
	var sum struct {
		Events     map[string]int64 `json:"events"`
		Heard      int64            `json:"heard"`
		FirstHeard int64            `json:"first_heard"`
	}
	if err := f.get(ctx, "/api/labs/summary", nil, &sum); err != nil {
		return err
	}
	m := Metrics{Heard: sum.Heard, New: sum.FirstHeard}
	for kind, n := range sum.Events {
		m.Events += n
		if _, ok := f.Alerts[kind]; ok {
			m.Alerts += n
		}
	}
	f.metrics = m

	var ws struct {
		Watches []struct {
			Name      string `json:"name"`
			Paused    bool   `json:"paused"`
			OnAir     int64  `json:"on_air"`
			Alerts24h int64  `json:"alerts_24h"`
		}
	}
	if err := f.get(ctx, "/api/labs/watches", nil, &ws); err != nil {
		return err
	}
	f.watches = []Watch{}
	for _, w := range ws.Watches {
		f.watches = append(f.watches, Watch{Name: clip(w.Name, 40), OnAir: w.OnAir, Today: w.Alerts24h, Paused: w.Paused})
	}
	if len(f.watches) > 12 {
		f.watches = f.watches[:12]
	}
	return nil
}

// ---------------------------------------------------------------- words

// FmtHz writes a frequency the way the Labs pages do: 145.575 MHz, 612 kHz.
func FmtHz(hz float64) string {
	unit, div := "Hz", 1.0
	switch {
	case hz >= 1e9:
		unit, div = "GHz", 1e9
	case hz >= 1e6:
		unit, div = "MHz", 1e6
	case hz >= 1e3:
		unit, div = "kHz", 1e3
	}
	return strconv.FormatFloat(math.Round(hz/div*1e4)/1e4, 'f', -1, 64) + " " + unit
}

// clip shortens s to n characters, with an ellipsis when it cut.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:n-1]), " ") + "…"
}
