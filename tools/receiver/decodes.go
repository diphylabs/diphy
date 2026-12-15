// SPDX-License-Identifier: AGPL-3.0-or-later

package receiver

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"diphy/internal/core/events"
	"diphy/internal/core/ism"
)

// Decodes turns what the Receiver's decoders produce (OpenWebRX+ secondary_demod
// messages) into events for the Labs record, so the Logbook has the stations,
// ships, pagers and sensors the Receiver hears. The same thing heard again within a
// minute (by this page or another one decoding the same channel) is not repeated.
type Decodes struct {
	Emit func(events.Event)
	Now  func() time.Time // for tests

	mu   sync.Mutex
	last map[string]time.Time
}

const repeatAfter = time.Minute

// Add records one decoder message heard on dialHz (the tuned frequency).
func (d *Decodes) Add(v map[string]any, dialHz float64) {
	if d == nil || d.Emit == nil {
		return
	}
	ev, key, ok := Decode(v, dialHz)
	if !ok {
		return
	}
	now := time.Now()
	if d.Now != nil {
		now = d.Now()
	}
	d.mu.Lock()
	if d.last == nil {
		d.last = map[string]time.Time{}
	}
	if t, seen := d.last[key]; seen && now.Sub(t) < repeatAfter {
		d.mu.Unlock()
		return
	}
	d.last[key] = now
	if len(d.last) > 5000 { // forget old keys
		for k, t := range d.last {
			if now.Sub(t) >= repeatAfter {
				delete(d.last, k)
			}
		}
	}
	d.mu.Unlock()
	ev.Time = now
	ev.Entity.LastSeen = now
	d.Emit(ev)
}

var wsjtModes = map[string]bool{"FT8": true, "FT4": true, "JT65": true, "JT9": true, "FST4": true, "Q65": true, "MSK144": true, "JS8": true}

// A callsign: a prefix with a digit, e.g. K1ABC, PA3XYZ, 2E0ABC, VK2/G4ABC.
var callsign = regexp.MustCompile(`^([A-Z0-9]{1,4}/)?[A-Z0-9]{0,3}[0-9][A-Z0-9]{0,3}[A-Z](/[A-Z0-9]{1,4})?$`)

// Decode maps a decoder message to an event about the thing heard, and the key
// under which repeats are suppressed. ok is false for messages that name nothing
// worth keeping (text streams, ADS-B, which the Aircraft tool records).
func Decode(v map[string]any, dialHz float64) (ev events.Event, key string, ok bool) {
	mode := strings.ToUpper(str(v, "mode"))
	at := fmt.Sprintf(" on %.4f MHz", dialHz/1e6)
	switch {
	case mode == "WSPR" || mode == "FST4W" || strings.HasPrefix(mode, "WSPR") && str(v, "callsign") != "": // WSPR-style spots
		call := strings.ToUpper(str(v, "callsign"))
		if !callsign.MatchString(call) {
			return ev, "", false
		}
		f := dialHz
		if hz, ok := num(v, "freq"); ok && hz > 1e5 {
			f = hz
		}
		grid := str(v, "locator")
		name := "WSPR"
		if mode == "FST4W" {
			name = mode
		}
		return station(call, name, f, grid, numOr(v, "db"),
			fmt.Sprintf("%s: %s%s%s", name, call, paren(grid), at), map[string]any{"grid": grid, "dbm": v["dbm"]})
	case wsjtModes[mode] || str(v, "msg") != "" && v["dt"] != nil:
		call, grid := wsjtSender(str(v, "msg"))
		if call == "" {
			return ev, "", false
		}
		f := dialHz
		if hz, ok := num(v, "freq"); ok && hz > 0 && hz < 5000 { // audio offset in the passband (USB)
			f += hz
		}
		name := mode
		if name == "" {
			name = "FT8"
		}
		return station(call, name, f, grid, numOr(v, "db"), fmt.Sprintf("%s: %s%s%s", name, call, paren(grid), at),
			map[string]any{"msg": str(v, "msg")})
	case str(v, "source") != "" && (v["destination"] != nil || v["path"] != nil || v["comment"] != nil):
		src := strings.ToUpper(str(v, "source"))
		comment := firstOf(str(v, "comment"), str(v, "message"))
		attrs := map[string]any{"heard_by": "receiver", "service": "aprs", "mode": "APRS", "comment": comment}
		data := map[string]any{"destination": v["destination"], "path": v["path"], "comment": comment}
		if lat, ok := num(v, "lat"); ok {
			lon, _ := num(v, "lon")
			attrs["lat"], attrs["lon"], data["lat"], data["lon"] = lat, lon, lat, lon
		}
		summary := "APRS: " + src
		if comment != "" {
			summary += " · " + comment
		}
		return events.Event{Kind: "station.heard", Source: "receiver", FreqHz: dialHz, Summary: trunc(summary, 255), Data: events.JSON(data),
			Entity: &events.Entity{Kind: "station", Key: "aprs/" + src, Name: trunc(src, 128), Source: "receiver", FreqHz: dialHz, Attrs: events.JSON(attrs)}}, "aprs/" + src, true
	case v["mmsi"] != nil:
		mmsi := fmt.Sprint(v["mmsi"])
		if f, ok := v["mmsi"].(float64); ok {
			mmsi = fmt.Sprintf("%.0f", f)
		}
		name := firstOf(strings.TrimSpace(str(v, "shipname")), strings.TrimSpace(str(v, "name")), "MMSI "+mmsi)
		attrs := map[string]any{"heard_by": "receiver", "service": "maritime", "mode": "AIS", "mmsi": mmsi}
		if lat, ok := num(v, "lat"); ok {
			lon, _ := num(v, "lon")
			attrs["lat"], attrs["lon"] = lat, lon
		}
		return events.Event{Kind: "vessel.heard", Source: "receiver", FreqHz: dialHz, Summary: trunc("AIS: "+name, 255), Data: events.JSON(v),
			Entity: &events.Entity{Kind: "vessel", Key: "ais/mmsi/" + mmsi, Name: trunc(name, 128), Source: "receiver", FreqHz: dialHz, Attrs: events.JSON(attrs)}}, "ais/" + mmsi, true
	case v["address"] != nil && v["message"] != nil:
		addr := fmt.Sprint(v["address"])
		if f, ok := v["address"].(float64); ok {
			addr = fmt.Sprintf("%.0f", f)
		}
		proto := firstOf(mode, "Pager")
		msg := strings.TrimSpace(str(v, "message"))
		k := fmt.Sprintf("pager/%.0f/%s", math.Round(dialHz/1e3), addr) // an address is per network (frequency)
		return events.Event{Kind: "pager.message", Source: "receiver", FreqHz: dialHz, Summary: trunc(fmt.Sprintf("%s %s: %s", proto, addr, msg), 255),
				Data: events.JSON(map[string]any{"message": msg, "protocol": proto}),
				Entity: &events.Entity{Kind: "pager", Key: k, Name: trunc(proto+" "+addr, 128), Source: "receiver", FreqHz: dialHz,
					Attrs: events.JSON(map[string]any{"heard_by": "receiver", "service": "pager", "mode": proto, "address": addr})}},
			k + "/" + msg, true
	case str(v, "model") != "":
		model := str(v, "model")
		name := ism.Name(model, v["id"])
		readings := map[string]any{}
		var parts []string
		skip := map[string]bool{"mode": true, "model": true, "id": true, "time": true, "timestamp": true, "freq": true, "mic": true,
			"rssi": true, "snr": true, "noise": true, "freq1": true, "freq2": true}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if skip[k] {
				continue
			}
			switch x := v[k].(type) {
			case string, float64, bool:
				readings[k] = x
				parts = append(parts, fmt.Sprintf("%s %v", strings.ReplaceAll(k, "_", " "), x))
			}
		}
		k := ism.Key(model, v["id"]) // the Sensors tool's key too: both add to one entry
		summary := "Sensor " + name
		if len(parts) > 0 {
			summary += ": " + strings.Join(parts, " · ")
		}
		return events.Event{Kind: "sensor.reading", Source: "receiver", FreqHz: dialHz, Summary: trunc(summary, 255), Data: events.JSON(readings),
			Entity: &events.Entity{Kind: "sensor", Key: trunc(k, 128), Name: trunc(name, 128), Source: "receiver", FreqHz: dialHz,
				Attrs: events.JSON(map[string]any{"heard_by": "receiver", "service": "ism", "mode": firstOf(mode, "ISM"), "model": model})}}, k, true
	}
	return ev, "", false
}

func station(call, mode string, f float64, grid string, db float64, summary string, data map[string]any) (events.Event, string, bool) {
	attrs := map[string]any{"heard_by": "receiver", "service": "amateur", "mode": mode}
	if grid != "" {
		attrs["grid"] = grid
	}
	return events.Event{Kind: "station.heard", Source: "receiver", FreqHz: f, LevelDb: db, Summary: trunc(summary, 255), Data: events.JSON(data),
		Entity: &events.Entity{Kind: "station", Key: "station/" + call, Name: call, Source: "receiver", FreqHz: f, Attrs: events.JSON(attrs)}}, "station/" + call, true
}

var gridSquare = regexp.MustCompile(`^[A-R]{2}[0-9]{2}([a-x]{2})?$`)

// wsjtSender finds who sent an FT8-style message ("CQ K1ABC FN42", "CQ DX K1ABC FN42",
// "W9XYZ K1ABC -10": the second call sends), and their grid square if given.
func wsjtSender(msg string) (call, grid string) {
	f := strings.Fields(strings.ToUpper(msg))
	clean := func(s string) string { return strings.Trim(s, "<>") }
	if len(f) == 0 {
		return "", ""
	}
	i := 1
	if f[0] == "CQ" {
		for i < len(f) && !callsign.MatchString(clean(f[i])) {
			i++
		}
	}
	if i >= len(f) || !callsign.MatchString(clean(f[i])) {
		return "", ""
	}
	call = clean(f[i])
	if i+1 < len(f) {
		if g := f[i+1]; (len(g) == 4 || len(g) == 6) && g != "RR73" && gridSquare.MatchString(g[:4]+strings.ToLower(g[4:])) {
			grid = g
		}
	}
	return call, grid
}

func str(v map[string]any, k string) string {
	if s, ok := v[k].(string); ok {
		return s
	}
	return ""
}

func num(v map[string]any, k string) (float64, bool) {
	f, ok := v[k].(float64)
	return f, ok
}

func numOr(v map[string]any, k string) float64 { f, _ := num(v, k); return f }

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

func paren(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
