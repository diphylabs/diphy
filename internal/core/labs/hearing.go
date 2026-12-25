// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"diphy/internal/core/antenna"
	"diphy/internal/core/booking"
	"diphy/internal/core/broker"
	"diphy/internal/core/events"
)

// Hearing is what can hear a watch that looks all the time: the radios whose tool
// listens there as long as nothing is booked on them, and the bookings that do at their
// times. With neither, the watch stays silent, and Tool and the range say what to book.
type Hearing struct {
	Radios   []string `json:"radios"`
	Bookings []uint   `json:"bookings"`
	Tool     string   `json:"tool,omitempty"` // the tool that would hear it ("": any on that range)
	Lo       float64  `json:"lo,omitempty"`   // Hz; 0 when the watch is on no range
	Hi       float64  `json:"hi,omitempty"`
}

// want is something a watch waits for: from a tool ("": any), on a range (0, 0: anywhere).
type want struct {
	tool   string
	lo, hi float64
}

// kindTool is the tool that hears each kind of entry. The Receiver decodes some of
// them too, while someone has it do so.
var kindTool = map[string]string{"aircraft": "aircraft", "vessel": "vessels", "sensor": "sensors", "drone": "drones", "satellite": "satellites",
	"wildlife": "wildlife", "rf.signal": "observatory", "band": "observatory", "channel": booking.Receiver, "station": booking.Receiver, "pager": booking.Receiver}

// wants reads what a watch waits for from its filters; ents are the entries it names.
// Nil when they do not say (a name, a tag).
func wants(q url.Values, ents map[uint64]events.Entity) []want {
	lo, _ := strconv.ParseFloat(q.Get("lo"), 64)
	hi, _ := strconv.ParseFloat(q.Get("hi"), 64)
	if lo > 0 && hi == 0 {
		hi = 10e9
	}
	var out []want
	add := func(w want) {
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	if ids := list(q.Get("entity")); len(ids) > 0 {
		for _, id := range ids {
			n, _ := strconv.ParseUint(id, 10, 64)
			e, ok := ents[n]
			if !ok {
				continue
			}
			w := want{tool: e.Source, lo: e.FreqHz, hi: e.FreqHz}
			var a struct {
				Lo float64 `json:"lo_hz"`
				Hi float64 `json:"hi_hz"`
			}
			if e.Kind == "band" && json.Unmarshal([]byte(e.Attrs), &a) == nil && a.Hi > a.Lo {
				w.lo, w.hi = a.Lo, a.Hi
			}
			add(w)
		}
		return out
	}
	named := false
	for _, t := range list(q.Get("source")) {
		if !strings.HasPrefix(t, "!") {
			named = true
			add(want{t, lo, hi})
		}
	}
	if !named {
		for _, k := range list(q.Get("kind")) {
			if strings.HasPrefix(k, "!") {
				continue
			}
			if kindTool[k] == "" {
				return nil
			}
			named = true
			add(want{kindTool[k], lo, hi})
		}
	}
	if !named && hi > 0 {
		add(want{"", lo, hi})
	}
	return out
}

// on says whether a tool that listens on these bands could hear w.
func (w want) on(bands []antenna.Range) bool {
	const near = 10e3 // a channel's width: the dial beside a signal hears it
	return slices.ContainsFunc(bands, func(b antenna.Range) bool { return b.Lo-near <= w.hi && w.lo <= b.Hi+near })
}

// hearing finds what hears ws. Nil when that cannot be told: a tool that is not here,
// uses no radio, or has radios Labs does not lend.
func hearing(ws []want, tools []Tool, devs []broker.Device, bs []booking.Booking, now time.Time) *Hearing {
	if len(ws) == 0 {
		return nil
	}
	byID, own := map[string]Tool{}, map[string]int{}
	for _, t := range tools {
		byID[t.ID] = t
	}
	for _, d := range devs {
		if d.Loan != nil {
			own[d.Loan.Tool]++
		} else {
			own[d.AssignedTo]++
		}
	}
	h := &Hearing{Radios: []string{}, Bookings: []uint{}, Tool: ws[0].tool, Lo: ws[0].lo, Hi: ws[0].hi}
	for _, w := range ws {
		if w.tool != "" {
			t, ok := byID[w.tool]
			if !ok || t.Radioless || t.Radios != nil && t.Radios.Total > own[t.ID] {
				return nil
			}
		}
		for _, d := range devs {
			t, ok := byID[d.AssignedTo]
			// The Receiver hears nothing by itself: someone tunes it, or books it.
			if !ok || !d.Online || t.Status != Available || t.ID == booking.Receiver || w.tool != "" && w.tool != t.ID || slices.Contains(h.Radios, d.Name) {
				continue
			}
			bands, known := bandsOf(t, d)
			if w.hi > 0 && known && !w.on(bands) || w.tool == "" && !known {
				continue
			}
			h.Radios = append(h.Radios, d.Name)
		}
		for _, b := range bs {
			if _, ok := b.Next(now); !ok || b.Paused || w.tool != "" && w.tool != b.Tool || slices.Contains(h.Bookings, b.ID) {
				continue
			}
			known := b.HiHz > 0 && (b.Tool == "observatory" || b.Tool == booking.Receiver)
			if w.hi > 0 && known && !w.on([]antenna.Range{{Lo: b.LoHz, Hi: b.HiHz}}) || w.tool == "" && b.HiHz == 0 {
				continue
			}
			h.Bookings = append(h.Bookings, b.ID)
		}
	}
	return h
}

// bandsOf is where a tool's radio listens: its ranges setting, or the tool's own band.
// known is false when nothing says.
func bandsOf(t Tool, d broker.Device) (bands []antenna.Range, known bool) {
	text := t.Covers
	for _, f := range t.RadioSettings {
		if f.Key != "ranges" {
			continue
		}
		set := map[string]string{}
		if d.Settings != "" {
			_ = json.Unmarshal([]byte(d.Settings), &set)
		}
		if text = set["ranges"]; text == "" {
			if text = f.Defaults[d.Driver]; text == "" {
				text = f.Defaults["*"]
			}
		}
	}
	for _, part := range strings.Split(text, ",") {
		band, _, _ := strings.Cut(part, ":") // 169M-170M:5k:10s has its own bin width and pace
		if rs, err := antenna.Parse(band); err == nil {
			bands = append(bands, rs...)
		}
	}
	return bands, len(bands) > 0
}

// hearings is hearing for each watch that looks all the time, by id.
func (s *Server) hearings(ws []events.Watch) (map[uint]*Hearing, error) {
	out := map[uint]*Hearing{}
	if s.Broker == nil {
		return out, nil
	}
	queries, ids := map[uint]url.Values{}, []uint64{}
	for _, w := range ws {
		if w.Booking != 0 {
			continue
		}
		q, _ := url.ParseQuery(w.Query)
		queries[w.ID] = q
		for _, id := range list(q.Get("entity")) {
			if n, err := strconv.ParseUint(id, 10, 64); err == nil {
				ids = append(ids, n)
			}
		}
	}
	ents := map[uint64]events.Entity{}
	if len(ids) > 0 {
		var es []events.Entity
		if err := s.DB.Select("id, kind, source, freq_hz, attrs").Where("id IN ?", ids).Find(&es).Error; err != nil {
			return nil, err
		}
		for _, e := range es {
			ents[uint64(e.ID)] = e
		}
	}
	var bs []booking.Booking
	if err := s.DB.Order("id").Find(&bs).Error; err != nil {
		return nil, err
	}
	tools, devs, now := s.Tools(), s.Broker.Devices(), time.Now()
	for id, q := range queries {
		out[id] = hearing(wants(q, ents), tools, devs, bs, now)
	}
	return out, nil
}
