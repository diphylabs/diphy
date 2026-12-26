// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
)

// What an app connected over MCP may read. Everything here is a list of what is let
// through: a kind of entry, an attribute or an event that a tool starts writing one day
// stays on the station until it is added. Positions, received messages (pagers, APRS, text
// decoded on a channel) and the station's own location are on none of the lists, and there
// is no scope for them.

// Scopes an app can be given. scopeLogbook is the least one can have; the others are ticked
// (or not) by whoever lets the app in.
const (
	scopeLogbook  = "logbook"
	scopePlanner  = "planner"
	scopeNotes    = "logbook:notes"
	scopeSensors  = "logbook:sensors"
	scopeStations = "logbook:stations"
	scopeDrones   = "logbook:drones"
	scopePrivate  = "logbook:private"
)

// Share is one choice of the page where someone lets an app in.
type Share struct {
	Scope  string `json:"scope"`
	Name   string `json:"name"`
	About  string `json:"about"`
	Always bool   `json:"always"` // part of every connection
	On     bool   `json:"on"`     // ticked at first
}

// Shares are the choices, in order.
var Shares = []Share{
	{Scope: scopeLogbook, Name: "The Logbook", Always: true, On: true,
		About: "Signals, bands, channels, satellites, measurements, wildlife tags, airline flights and commercial vessels: names, tags, frequencies and when each was heard. Also which tools and radios are working."},
	{Scope: scopePlanner, Name: "The Planner", On: true,
		About: "Your tasks: their names, frequencies and times, and how they went."},
	{Scope: scopeNotes, Name: "Your notes", About: "What you wrote about entries in the Logbook."},
	{Scope: scopeSensors, Name: "Sensors", About: "Weather stations, tyre sensors, meters and remotes, with their readings. Many belong to neighbours."},
	{Scope: scopeStations, Name: "Amateur and APRS stations", About: "Callsigns, which name a person."},
	{Scope: scopeDrones, Name: "Drones", About: "Remote ID names and types. Never where the drone or its pilot is."},
	{Scope: scopePrivate, Name: "Private aircraft and boats", About: "Aircraft with no airline, and pleasure craft and other small or state vessels."},
}

// defaultScopes are the scopes ticked at first: what an app is told to ask for.
func defaultScopes() []string {
	var out []string
	for _, s := range Shares {
		if s.On {
			out = append(out, s.Scope)
		}
	}
	return out
}

func allScopes() []string {
	out := make([]string, len(Shares))
	for i, s := range Shares {
		out[i] = s.Scope
	}
	return out
}

// cleanScopes keeps the scopes that exist, in order, always with those every connection has.
func cleanScopes(in []string) []string {
	var out []string
	for _, s := range Shares {
		if s.Always || slices.Contains(in, s.Scope) {
			out = append(out, s.Scope)
		}
	}
	return out
}

const (
	airlineSQL = `(coalesce(e.attrs->>'operator', '') <> '')`
	// Class A transponders are compulsory on commercial vessels. One whose type is not
	// known yet, or that is a yacht or a state's, counts as private.
	commercialSQL = `(e.attrs->>'class' IN ('aton', 'base') OR (e.attrs->>'class' = 'A' AND coalesce(e.attrs->>'ship_type', '') <> ''
		AND e.attrs->>'ship_type' NOT IN ('Sailing', 'Pleasure craft', 'Military', 'Law enforcement', 'Other')))`
)

// shared limits a query to the entries scopes let an app see. The entities table is "e" in
// it. It is part of every query that reads entries, so totals and pages leave the rest out too.
func shared(tx *gorm.DB, scopes []string) *gorm.DB {
	or := []string{"e.kind IN ('rf.signal', 'band', 'channel', 'satellite', 'measurement', 'wildlife')"}
	if slices.Contains(scopes, scopePrivate) {
		or = append(or, "e.kind IN ('aircraft', 'vessel')")
	} else {
		or = append(or, "(e.kind = 'aircraft' AND "+airlineSQL+")", "(e.kind = 'vessel' AND "+commercialSQL+")")
	}
	for scope, kind := range map[string]string{scopeSensors: "sensor", scopeStations: "station", scopeDrones: "drone"} {
		if slices.Contains(scopes, scope) {
			or = append(or, "e.kind = '"+kind+"'")
		}
	}
	return tx.Where("(" + strings.Join(or, " OR ") + ")")
}

// sharedAttrs are the attributes an app sees of each kind of entry.
var sharedAttrs = map[string][]string{
	"rf.signal":   {"band", "identity"},
	"channel":     {"mode"},
	"satellite":   {"norad", "downlink"},
	"measurement": {"measurement", "transmitter", "station"},
	"wildlife":    {"species", "project", "mode", "pulses_per_min"},
	"aircraft":    {"callsign", "registration", "type_code", "type_name", "operator", "country"},
	"vessel":      {"ship_type", "callsign", "country", "length_m", "destination", "imo", "mmsi"},
	"sensor":      {"model", "category", "channel"},
	"station":     {"mode"},
	"drone":       {"ua_type", "class_eu"},
}

// details picks an entry's shared attributes out of its attrs.
func details(kind, attrs string) map[string]any {
	var all map[string]any
	if json.Unmarshal([]byte(attrs), &all) != nil {
		return nil
	}
	out := map[string]any{}
	for _, k := range sharedAttrs[kind] {
		switch v := all[k].(type) {
		case string:
			if v = plain(v, 128); v != "" {
				out[k] = v
			}
		case float64, bool:
			out[k] = v
		}
	}
	return out
}

// toldKinds are the events whose text an app sees. Of the others it learns only that they
// happened: a channel.decoded has the message in it, a satellite.pass how high and in which
// direction it rises over the station, an aircraft.gone how far away it got.
var toldKinds = []string{
	"signal.new", "signal.identified", "signal.active", "signal.idle", "signal.heard", "signal.logged", "signal.named",
	"band.logged", "band.active", "band.signal", "satellite.pictures", "satellite.recording", "satellite.nosignal",
	"hydrogen.spectrum", "meteor.long", "meteor.count", "carrier.heard", "carrier.lost",
	"wildlife.seen", "wildlife.gone", "wildlife.rate", "wildlife.mortality",
	"sensor.seen", "sensor.reading", "sensor.battery", "sensor.gone",
	"exposure.high", "exposure.normal", "exposure.overload",
}

// loneKinds are the events with no entry in the Logbook that an app sees. An event also
// loses its entry when that is deleted, so no other kind is let through on its own.
var loneKinds = []string{"exposure.high", "exposure.normal", "exposure.overload"}

// plain makes text that may come off the air (a vessel's name, a callsign) fit to hand to a
// model: one line, no control or invisible characters, at most n characters.
func plain(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case r == utf8.RuneError, !unicode.IsPrint(r):
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > n {
		s = string([]rune(s)[:n-1]) + "…"
	}
	return s
}
