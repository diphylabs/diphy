// SPDX-License-Identifier: AGPL-3.0-or-later

// Package labs is the Diphy Labs platform API: the tool registry (tools run as
// their own services and check in with a heartbeat), radio hosts and the
// assignment of their radios to tools, leases, the entity/event record, platform
// health, and the proxy that serves each tool's page under /tools/<id>/.
package labs

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/bandplan"
	"diphy/internal/core/booking"
	"diphy/internal/core/broker"
	"diphy/internal/core/events"
	"diphy/internal/core/sdr"
)

// Tool is an instrument in the launcher.
type Tool struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Group       string   `json:"group"` // System | Observe | Decode | Analyse | Monitor | Record
	Status      string   `json:"status"`
	Path        string   `json:"path,omitempty"`
	Summary     string   `json:"summary"`
	Range       string   `json:"range,omitempty"`  // frequencies it works on
	Uses        []string `json:"uses,omitempty"`   // what it builds on (projects, data)
	Covers      string   `json:"covers,omitempty"` // the band its radios listen on, e.g. 1089M-1091M (tools without a "ranges" setting)
	Icon        string   `json:"icon"`
	Description string   `json:"description,omitempty"`
	// Under is the tool whose page shows this one (Drones on the Aircraft map): it keeps
	// its own service and radios but gets no card or menu entry of its own.
	Under string `json:"under,omitempty"`
	// Experimental tools are not yet tested on real signals, or not yet measured against
	// known ones (the Observatory); their card and page say so until they are.
	Experimental bool `json:"experimental,omitempty"`
	// Builtin tools are pages of Labs itself (served from the shell), so always available.
	Builtin bool `json:"-"`
	// Radioless tools never use a radio (they read other tools' data): no radio status,
	// so their card never asks for one.
	Radioless bool `json:"radioless,omitempty"`
	// Radios is how a running tool's radios are doing, from its last check-in (nil for
	// tools that use none, and for tools that are not running).
	Radios *RadioUse `json:"radios,omitempty"`
	// Links is how a running connector's links are doing, from its last check-in (nil for
	// tools that are not connectors, and for connectors that are not running).
	Links *LinkUse `json:"links,omitempty"`
	// RadioSettings describe what the tool needs to know about a radio assigned to it;
	// Labs shows them as a form on the radio.
	RadioSettings []Field `json:"radio_settings,omitempty"`
	// Hears is the kinds of Logbook entries that come from its radios.
	Hears []string `json:"hears,omitempty"`
}

// RadioUse summarises the radios a tool drives: how many, how many are working
// (scanning, decoding, measuring, streaming, capturing, recording, or standing by for
// the next satellite pass), and the first problem reported.
type RadioUse struct {
	Total   int    `json:"total"`
	Working int    `json:"working"`
	Problem string `json:"problem,omitempty"`
}

func radioUse(rs []sdr.Status) *RadioUse {
	u := &RadioUse{Total: len(rs)}
	for _, r := range rs {
		if r.Working() {
			u.Working++
		} else if u.Problem == "" && r.Error != "" {
			u.Problem = r.Name + ": " + r.Error
		}
	}
	return u
}

// LinkUse summarises what a connector links the station to (the networks it feeds, the
// displays it sends to, the model server it asks): how many are turned on, how many
// work now, and the first problem reported. Total 0: nothing is set up yet.
type LinkUse struct {
	Total   int    `json:"total"`
	Working int    `json:"working"`
	Problem string `json:"problem,omitempty"`
}

// Fail notes a link that is not working: the first problem is the one shown.
func (u *LinkUse) Fail(problem string) {
	if u.Problem == "" {
		u.Problem = problem
	}
}

// Field is one radio setting a tool asks for.
type Field struct {
	Key      string            `json:"key"`
	Label    string            `json:"label"`
	Type     string            `json:"type"` // text | number | bool | choice
	Help     string            `json:"help,omitempty"`
	Options  []Option          `json:"options,omitempty"`  // for a choice
	When     string            `json:"when,omitempty"`     // only while another setting has a value: "measurement=hydrogen"
	Kinds    []string          `json:"kinds,omitempty"`    // only for these radio kinds (empty: all)
	Defaults map[string]string `json:"defaults,omitempty"` // per radio kind; "*" for any
}

// Option is one value a choice offers.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

const (
	Available = "available" // running: checked in recently
	Offline   = "offline"   // known and built, but its service is not running
	Planned   = "planned"
)

// Groups lists the launcher groups in order. System holds Labs itself (Logbook,
// Planner, the radios); the home page shows it above the tools. Connectors link
// the station to something outside it (the community networks, messaging,
// the Assistant's model server) and use no radio; the
// home page shows them below the tools.
var Groups = []string{"System", "Observe", "Decode", "Analyse", "Monitor", "Connectors"}

// Catalog lists the tools Labs knows about. A tool is available while its
// service checks in; a planned tool would show in the launcher as what comes next.
var Catalog = []Tool{
	{ID: "observatory", Name: "Observatory", Group: "Observe", Status: Offline, Path: "/tools/observatory/", Icon: "spiral", Experimental: true,
		Summary: "Sweeps 500 kHz – 2 GHz, tracks every emitter and fingerprints it.",
		Range:   "500 kHz – 2 GHz", Uses: []string{"RTL-SDR", "HackRF"}, Hears: []string{"rf.signal", "band"}},
	{ID: "aircraft", Name: "Aircraft", Group: "Decode", Status: Offline, Path: "/tools/aircraft/", Icon: "plane",
		Summary: "ADS-B and Mode S positions on a live map, with every flight kept.", Range: "1090 MHz",
		Uses: []string{"dump1090-fa", "RTL-SDR", "HackRF"}, Covers: "1089M-1091M", Hears: []string{"aircraft"}},
	{ID: "vessels", Name: "Vessels", Group: "Decode", Status: Offline, Path: "/tools/vessels/", Icon: "ship",
		Summary: "AIS ship positions and voyage data on a live map, with every passage kept.", Range: "161.975 / 162.025 MHz",
		Uses: []string{"AIS-catcher", "RTL-SDR", "HackRF"}, Covers: "161.9M-162.1M", Hears: []string{"vessel"}},
	{ID: "sensors", Name: "Sensors", Group: "Decode", Status: Offline, Path: "/tools/sensors/", Icon: "sensor",
		Summary: "Weather stations, tyre sensors, meters and remotes, with their readings kept.", Range: "315 / 433 / 868 / 915 MHz",
		Uses: []string{"rtl_433", "RTL-SDR", "HackRF"}, Covers: "433.05M-434.79M", Hears: []string{"sensor"}},
	{ID: "receiver", Name: "Receiver", Group: "Decode", Status: Offline, Path: "/tools/receiver/", Icon: "headphones",
		Summary: "Tune, listen and decode: voice, FT8, APRS, pagers, sensors and more.", Range: "any frequency",
		Uses: []string{"OpenWebRX+", "RTL-SDR", "HackRF"}, Hears: []string{"channel", "station", "pager"}},
	{ID: "drones", Name: "Drones", Group: "Decode", Status: Offline, Path: "/tools/drones/", Icon: "drone", Under: "aircraft", Experimental: true,
		Summary: "Drone Remote ID broadcasts on a live map: drone, pilot position and every flight kept.", Range: "2402 / 2426 / 2480 MHz",
		Uses: []string{"Remote ID (ASTM F3411)", "opendroneid", "HackRF"}, Covers: "2401M-2403M", Hears: []string{"drone"}},
	{ID: "satellites", Name: "Satellites", Group: "Decode", Status: Offline, Path: "/tools/satellites/", Icon: "satellite", Experimental: true,
		Summary: "Weather pictures and recordings from passing satellites, recorded on each predicted pass.", Range: "137 MHz – 1.7 GHz",
		Uses: []string{"SatDump", "SGP4", "RTL-SDR", "HackRF"}, Hears: []string{"satellite"}},
	{ID: "wildlife", Name: "Wildlife", Group: "Decode", Status: Offline, Path: "/tools/wildlife/", Icon: "paw", Experimental: true,
		Summary: "Radio tags on birds, bats and animals: Motus coded tags and collar beacons, every detection kept.", Range: "150.1 / 166.38 / 151.5 MHz",
		Uses: []string{"Motus", "RTL-SDR", "HackRF"}, Covers: "150.09M-150.11M", Hears: []string{"wildlife"}},
	{ID: "science", Name: "Science", Group: "Analyse", Status: Offline, Path: "/tools/science/", Icon: "dish", Experimental: true,
		Summary: "Hydrogen line, meteor echoes and the ionosphere, measured over time.", Range: "HF – 1420 MHz",
		Uses: []string{"astropy", "RTL-SDR", "HackRF"}},
	{ID: "exposure", Name: "Exposure", Group: "Monitor", Status: Offline, Path: "/tools/exposure/", Icon: "gauge",
		Summary: "Estimated cellular field around the antenna, against the EU, US and Chinese limits.", Range: "700 – 2000 MHz",
		Uses: []string{"Observatory sweeps"}, Radioless: true},
	{ID: "logbook", Name: "Logbook", Group: "System", Status: Offline, Path: "/logbook/", Icon: "book", Builtin: true, Radioless: true,
		Summary: "Everything heard, by every tool: search it, see when it was on the air.", Range: "90 days",
		Uses: []string{"every tool"}},
	{ID: "watch", Name: "Planner", Group: "System", Status: Offline, Path: "/planner/", Icon: "calendar", Builtin: true, Radioless: true,
		Summary: "What each radio does and when, and alerts when something you chose appears, changes or goes quiet.", Uses: []string{"Logbook filters"}},
	{ID: "aircraft-feeds", Name: "Aircraft trackers", Group: "Connectors", Status: Offline, Path: "/tools/aircraft-feeds/", Icon: "plane",
		Summary: "Aircraft heard here sent to Flightradar24. FlightAware, ADSBexchange, OpenSky and airplanes.live come next.",
		Uses:    []string{"Aircraft", "fr24feed"}, Radioless: true},
	{ID: "vessel-feeds", Name: "Vessel trackers", Group: "Connectors", Status: Offline, Path: "/tools/vessel-feeds/", Icon: "ship",
		Summary: "Vessels heard here sent to MarineTraffic, VesselFinder and AISHub.",
		Uses:    []string{"Vessels", "NMEA over UDP"}, Radioless: true},
	{ID: "assistant", Name: "Assistant", Group: "Connectors", Status: Offline, Path: "/tools/assistant/", Icon: "chat",
		Summary: "Ask how to use the station or what it is doing. It answers from the Handbook and Labs, and links the pages it used.",
		Uses:    []string{"Handbook", "Logbook", "a model server"}, Radioless: true},
	{ID: mcpID, Name: "MCP", Group: "Connectors", Status: Offline, Path: "/connectors/mcp/", Icon: "plug", Builtin: true, Radioless: true,
		Summary: "Lets an AI app of your own, such as Claude, read the Logbook and the Planner and answer questions about them. It cannot change anything.",
		Uses:    []string{"Logbook", "Planner", "OAuth"}},
	{ID: "ham-feeds", Name: "Amateur networks", Group: "Connectors", Status: Planned, Icon: "antenna",
		Summary: "FT8 and other digital modes to PSKReporter, WSPR to WSPRnet, APRS to APRS-IS."},
	{ID: "weather-feeds", Name: "Weather networks", Group: "Connectors", Status: Planned, Icon: "sensor",
		Summary: "Readings from nearby weather stations sent to CWOP, Weather Underground and openSenseMap."},
	{ID: "science-feeds", Name: "Science networks", Group: "Connectors", Status: Planned, Icon: "dish",
		Summary: "Satellite passes to SatNOGS, tag detections to Motus, meteor counts to RMOB, ionosphere readings to HamSCI."},
	{ID: "messaging", Name: "Messaging", Group: "Connectors", Status: Planned, Icon: "bell",
		Summary: "Planner alerts sent to Slack, Telegram, ntfy or email, and events to MQTT for Home Assistant and Node-RED."},
}

// toolTTL: a tool that has not checked in for this long is offline.
const toolTTL = 15 * time.Second

type registration struct {
	tool   Tool
	url    string // where Labs reaches the service (proxied under tool.Path)
	beat   time.Time
	radios []sdr.Status // as reported in its last check-in
	links  *LinkUse     // a connector's, as reported in its last check-in
}

// Server serves /api/labs/* and the tool pages.
type Server struct {
	DB      *gorm.DB
	Broker  *broker.Broker
	Events  *events.Log
	Version string
	Started time.Time
	// Find lists the radios on a radio host (diphy-soapy find); replaceable in tests.
	Find FindFunc
	// Users is who may sign in (Guard keeps everyone else out).
	Users Users
	// Installed is the tools set up on this station (DIPHY_TOOLS, which setup.sh
	// writes); the others are left out of the launcher. Nil: all of them.
	Installed map[string]bool

	// Apps is the apps people connected over MCP (nil: no MCP).
	Apps Apps

	mcpOn atomic.Bool // MCP is turned on (its page under Connectors)
	tries tries       // wrong passwords, by address

	mu    sync.Mutex
	tools map[string]*registration
	// watchMu: one look at the record at a time (the Planner's loop, or a watch just made).
	watchMu sync.Mutex
	bookMu  sync.Mutex // one change to the bookings at a time
	// runsSwept: when the old runs were last forgotten. Under bookMu.
	runsSwept time.Time
	heard     heard     // what the runs that are over heard
	scan      chan uint // radio hosts to discover now
}

func (s *Server) Register(mux *http.ServeMux) {
	s.init()
	mux.HandleFunc("GET /login", s.signInForm)
	mux.HandleFunc("POST /login", s.signIn)
	mux.HandleFunc("POST /logout", s.signOut)
	mux.HandleFunc("GET /api/labs/session", s.whoami)
	mux.HandleFunc("GET /api/labs/tools", s.listTools)
	mux.HandleFunc("POST /api/labs/tools/{id}/heartbeat", s.heartbeat)
	mux.HandleFunc("GET /api/labs/devices", s.devices)
	mux.HandleFunc("POST /api/labs/devices/register", s.registerDevice)
	mux.HandleFunc("PATCH /api/labs/radios/{name}", s.configureRadio)
	mux.HandleFunc("DELETE /api/labs/radios/{name}", s.forgetRadio)
	mux.HandleFunc("GET /api/labs/hosts", s.listHosts)
	mux.HandleFunc("POST /api/labs/hosts", s.addHost)
	mux.HandleFunc("DELETE /api/labs/hosts/{id}", s.removeHost)
	mux.HandleFunc("POST /api/labs/hosts/{id}/scan", s.scanHost)
	mux.HandleFunc("POST /api/labs/leases", s.acquire)
	mux.HandleFunc("DELETE /api/labs/leases/{device}", s.release)
	mux.HandleFunc("GET /api/labs/entities", s.entities)
	mux.HandleFunc("GET /api/labs/entities/facets", s.facets)
	mux.HandleFunc("POST /api/labs/entities/tags", s.setTags)
	mux.HandleFunc("POST /api/labs/entities/notes", s.setNotes)
	mux.HandleFunc("GET /api/labs/entities.csv", s.entitiesCSV)
	mux.HandleFunc("GET /api/labs/entities.sigmf", s.entitiesSigMF)
	mux.HandleFunc("GET /api/labs/entities/{id}", s.entity)
	mux.HandleFunc("DELETE /api/labs/entities/{id}", s.deleteEntity)
	mux.HandleFunc("GET /api/labs/entities/{id}/suggest", s.suggest)
	mux.HandleFunc("GET /api/labs/entities/{id}/band", s.bandHistory)
	mux.HandleFunc("POST /api/labs/tags/rename", s.renameTag)
	mux.HandleFunc("POST /api/labs/tags/delete", s.deleteTag)
	mux.HandleFunc("GET /api/labs/views", s.views)
	mux.HandleFunc("POST /api/labs/views", s.saveView)
	mux.HandleFunc("DELETE /api/labs/views/{id}", s.deleteView)
	mux.HandleFunc("GET /api/labs/watches", s.watches)
	mux.HandleFunc("POST /api/labs/watches", s.addWatch)
	mux.HandleFunc("PATCH /api/labs/watches/{id}", s.changeWatch)
	mux.HandleFunc("DELETE /api/labs/watches/{id}", s.deleteWatch)
	mux.HandleFunc("GET /api/labs/recording-rules", s.recordRules)
	mux.HandleFunc("GET /api/labs/events", s.events)
	mux.HandleFunc("POST /api/labs/events", s.ingestEvents)
	mux.HandleFunc("GET /api/labs/summary", s.summary)
	mux.HandleFunc("GET /api/labs/health", s.health)
	mux.HandleFunc("GET /api/labs/bands", bands)
	mux.HandleFunc("GET /api/labs/antennas", antennas)
	mux.HandleFunc("GET /api/labs/bookings", s.bookings)
	mux.HandleFunc("POST /api/labs/bookings", s.addBooking)
	mux.HandleFunc("POST /api/labs/bookings/plan", s.planBooking)
	mux.HandleFunc("PUT /api/labs/bookings/{id}", s.changeBooking)
	mux.HandleFunc("PATCH /api/labs/bookings/{id}", s.pauseBooking)
	mux.HandleFunc("DELETE /api/labs/bookings/{id}", s.deleteBooking)
	mux.HandleFunc("POST /api/labs/bookings/{id}/skip", s.skipBooking)
	mux.HandleFunc("POST /api/labs/runs/{id}", s.reportRun)
	mux.HandleFunc("GET /api/labs/activity", s.activity)
	s.registerMCP(mux)
	mux.HandleFunc("/tools/{id}/", s.proxy)
	renamed(mux, "/tools/listen/", "/tools/receiver/") // Listen is the Receiver now,
	renamed(mux, "/watch/", "/planner/")               // and the Watchlist the Planner
}

// renamed sends the old address of a page to its new one: old links and bookmarks still arrive.
func renamed(mux *http.ServeMux, from, to string) {
	mux.HandleFunc("GET "+from, func(w http.ResponseWriter, r *http.Request) {
		u := *r.URL
		u.Path = to + strings.TrimPrefix(r.URL.Path, from)
		http.Redirect(w, r, u.RequestURI(), http.StatusMovedPermanently)
	})
}

func (s *Server) init() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tools == nil {
		s.tools = map[string]*registration{}
		s.scan = make(chan uint, 16)
	}
	if s.Find == nil {
		s.Find = SoapyFind
	}
}

// bands serves the band plan the Observatory uses, for the Handbook's band pages.
func bands(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"bands": bandplan.Bands})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	if errors.As(err, &syn) || errors.As(err, &typ) {
		err = errors.New("the request is not in the form this call takes")
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

// errBadID: a path's {id} that is not a record's number.
var errBadID = errors.New("there is no such record: its id is a number")

// pathID reads a path's {id}. Only a number goes on to a query, never the text itself.
func pathID(r *http.Request) (uint64, error) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 0)
	if err != nil || id == 0 {
		return 0, errBadID
	}
	return id, nil
}

// ---------------------------------------------------------------- tools

// InstalledTools reads DIPHY_TOOLS, "observatory,aircraft,...": nil when it is empty.
func InstalledTools(list string) map[string]bool {
	var ids map[string]bool
	for _, id := range strings.Split(list, ",") {
		if id = strings.TrimSpace(id); id != "" {
			if ids == nil {
				ids = map[string]bool{}
			}
			ids[id] = true
		}
	}
	return ids
}

// Tools returns the catalog with each tool's live status, plus any registered
// tool the catalog does not know. A tool not installed here is left out, unless
// it checks in anyway.
func (s *Server) Tools() []Tool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	out := make([]Tool, 0, len(Catalog))
	known := map[string]bool{}
	for _, t := range Catalog {
		known[t.ID] = true
		if t.Builtin {
			t.Status = Available
		}
		if t.ID == mcpID {
			t.Links = &LinkUse{}
			if s.mcpOn.Load() {
				t.Links = &LinkUse{Total: 1, Working: 1}
			}
		}
		if r := s.tools[t.ID]; r != nil {
			t.RadioSettings = r.tool.RadioSettings
			if now.Sub(r.beat) < toolTTL {
				t.Status = Available
				t.Links = r.links
				if !t.Radioless {
					t.Radios = radioUse(r.radios)
				}
			}
		}
		if t.Status == Offline && s.Installed != nil && !s.Installed[t.ID] {
			continue
		}
		out = append(out, t)
	}
	for id, r := range s.tools {
		if !known[id] {
			t := r.tool
			t.Status, t.Radios, t.Links = Offline, nil, nil
			if now.Sub(r.beat) < toolTTL {
				t.Status, t.Links = Available, r.links
				if !t.Radioless {
					t.Radios = radioUse(r.radios)
				}
			}
			out = append(out, t)
		}
	}
	return out
}

// Installable lists the tools setup.sh could still install here: in the catalog,
// built, and left out of Tools because they are not installed.
func (s *Server) Installable() []Tool {
	out := []Tool{}
	if s.Installed == nil {
		return out
	}
	shown := map[string]bool{}
	for _, t := range s.Tools() {
		shown[t.ID] = true
	}
	for _, t := range Catalog {
		if !shown[t.ID] {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) listTools(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"groups": Groups, "tools": s.Tools(), "installable": s.Installable()})
}

// Heartbeat is what a tool sends every few seconds.
type Heartbeat struct {
	Tool   Tool           `json:"tool"`
	URL    string         `json:"url"`             // base URL Labs proxies /tools/<id>/ to
	Radios []sdr.Status   `json:"radios"`          // its view of the radios it drives
	Links  *LinkUse       `json:"links,omitempty"` // a connector's links
	Extra  map[string]any `json:"extra,omitempty"`
}

// AssignedRadio is a radio a tool may use, as handed to it in the heartbeat reply.
type AssignedRadio struct {
	ID       uint              `json:"id"`
	Name     string            `json:"name"`
	Kind     string            `json:"kind"`
	Label    string            `json:"label"`
	Args     string            `json:"args"` // SoapySDR device args
	Settings map[string]string `json:"settings"`
	// Booking is what the radio is booked for now (Settings has the booking's settings); nil when it is not.
	Booking *booking.Job `json:"booking,omitempty"`
}

// heartbeat registers or refreshes a tool, records its radio reports and returns
// the radios assigned to it.
func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var hb Heartbeat
	if err := json.NewDecoder(r.Body).Decode(&hb); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	hb.Tool.ID = id
	if hb.Tool.Path == "" {
		hb.Tool.Path = "/tools/" + id + "/"
	}
	s.mu.Lock()
	s.tools[id] = &registration{tool: hb.Tool, url: strings.TrimRight(hb.URL, "/"), beat: time.Now(), radios: hb.Radios, links: hb.Links}
	s.mu.Unlock()
	s.Broker.Report(id, hb.Radios)
	writeJSON(w, 200, map[string]any{"radios": s.assigned(id)})
}

func (s *Server) assigned(tool string) []AssignedRadio {
	out := []AssignedRadio{}
	for _, d := range s.Broker.AssignedTo(tool) {
		set := settingsOf(d, tool)
		a := AssignedRadio{ID: d.ID, Name: d.Name, Kind: d.Driver, Label: d.Label, Args: d.Args, Settings: set}
		if d.Loan != nil {
			job := d.Loan.Job
			a.Booking = &job
			for k, v := range d.Loan.Settings {
				set[k] = v
			}
		}
		out = append(out, a)
	}
	return out
}

// settingsOf are a radio's settings for a tool: they are for the one it is assigned to,
// not for one it is lent to.
func settingsOf(d broker.Device, tool string) map[string]string {
	set := map[string]string{}
	if d.Settings != "" && d.AssignedTo == tool {
		_ = json.Unmarshal([]byte(d.Settings), &set)
	}
	return set
}

// ExpireTools takes tools that stopped checking in offline: their attached
// devices go offline and their leases end. Run it periodically.
func (s *Server) ExpireTools() {
	s.mu.Lock()
	var gone []string
	for id, r := range s.tools {
		if time.Since(r.beat) > toolTTL && !r.beat.IsZero() {
			gone = append(gone, id)
			r.beat = time.Time{} // report once
		}
	}
	s.mu.Unlock()
	for _, id := range gone {
		s.Broker.ToolGone(id)
	}
}

// toolURL returns where a running tool is served.
func (s *Server) toolURL(id string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.tools[id]
	if r == nil || r.url == "" || time.Since(r.beat) > toolTTL {
		return "", false
	}
	return r.url, true
}

// ---------------------------------------------------------------- devices and leases

func (s *Server) devices(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"devices": s.Broker.Devices()})
}

func (s *Server) registerDevice(w http.ResponseWriter, r *http.Request) {
	var spec broker.Spec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil || spec.Name == "" {
		writeErr(w, http.StatusBadRequest, errors.New("device needs a name"))
		return
	}
	d, err := s.Broker.Register(spec)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) acquire(w http.ResponseWriter, r *http.Request) {
	var req struct{ Device, Holder, Mode string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	l, err := s.Broker.Acquire(req.Device, req.Holder, req.Mode)
	switch {
	case errors.Is(err, broker.ErrBusy):
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "lease": l})
	case errors.Is(err, broker.ErrNotAssigned):
		writeErr(w, http.StatusConflict, err)
	case errors.Is(err, broker.ErrUnknown):
		writeErr(w, http.StatusNotFound, err)
	case err != nil:
		writeErr(w, http.StatusBadRequest, err)
	default:
		writeJSON(w, 200, l)
	}
}

func (s *Server) release(w http.ResponseWriter, r *http.Request) {
	err := s.Broker.Release(r.PathValue("device"), r.URL.Query().Get("holder"))
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// configureRadio assigns a radio to a tool and/or sets its label, settings and antenna.
// Body: {"assigned_to": "observatory" | "", "label": "...", "settings": {...},
// "antenna": "loop" | "", "antenna_ranges": "100k-30M"}.
func (s *Server) configureRadio(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req struct {
		AssignedTo    *string            `json:"assigned_to"`
		Label         *string            `json:"label"`
		Settings      *map[string]string `json:"settings"`
		Antenna       *string            `json:"antenna"`
		AntennaRanges string             `json:"antenna_ranges"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var settings *string
	if req.Settings != nil {
		clean := map[string]string{}
		for k, v := range *req.Settings {
			if v = strings.TrimSpace(v); v != "" {
				clean[k] = v
			}
		}
		raw, _ := json.Marshal(clean)
		str := string(raw)
		settings = &str
	}
	if req.Label != nil || settings != nil {
		if _, err := s.Broker.Configure(name, req.Label, settings); err != nil {
			writeErr(w, statusFor(err), err)
			return
		}
	}
	if req.Antenna != nil {
		if _, err := s.Broker.Tag(name, *req.Antenna, req.AntennaRanges); err != nil {
			writeErr(w, statusFor(err), err)
			return
		}
	}
	if req.AssignedTo != nil {
		if _, err := s.Broker.Assign(name, *req.AssignedTo); err != nil {
			writeErr(w, statusFor(err), err)
			return
		}
	}
	writeJSON(w, 200, map[string]any{"devices": s.Broker.Devices()})
}

// forgetRadio removes a radio that is offline and held by no tool from the inventory.
func (s *Server) forgetRadio(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		writeErr(w, http.StatusForbidden, errors.New("radios are forgotten from Labs"))
		return
	}
	if err := s.Broker.Forget(r.PathValue("name")); err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	writeJSON(w, 200, map[string]any{"devices": s.Broker.Devices()})
}

func statusFor(err error) int {
	switch {
	case errors.Is(err, broker.ErrUnknown):
		return http.StatusNotFound
	case errors.Is(err, broker.ErrInUse):
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

// ---------------------------------------------------------------- events

func qInt(r *http.Request, k string, def int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(k)); err == nil && v > 0 {
		return v
	}
	return def
}

// qTime reads an RFC3339 time or a duration back from now ("24h").
func qTime(r *http.Request, k string) time.Time {
	v := r.URL.Query().Get(k)
	if v == "" {
		return time.Time{}
	}
	if d, err := time.ParseDuration(v); err == nil {
		return time.Now().Add(-d)
	}
	t, _ := time.Parse(time.RFC3339, v)
	return t
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	eq := events.Query{Since: qTime(r, "since"), Until: qTime(r, "until"), Source: q.Get("source"), Limit: qInt(r, "limit", 200)}
	for _, k := range list(q.Get("kinds")) { // "!kind" leaves one out
		if strings.HasPrefix(k, "!") {
			eq.Skip = append(eq.Skip, k[1:])
		} else {
			eq.Kinds = append(eq.Kinds, k)
		}
	}
	if v, err := strconv.ParseUint(q.Get("entity"), 10, 0); err == nil {
		eq.EntityID = uint(v)
	}
	if v, err := strconv.ParseUint(q.Get("watch"), 10, 0); err == nil {
		eq.Watch = uint(v)
	}
	eq.Lo, _ = strconv.ParseFloat(q.Get("lo"), 64)
	eq.Hi, _ = strconv.ParseFloat(q.Get("hi"), 64)
	rows, err := events.Find(s.DB, eq)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"events": rows})
}

// ingestEvents takes a batch of events (with their entities) from a tool.
func (s *Server) ingestEvents(w http.ResponseWriter, r *http.Request) {
	var batch []events.Event
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&batch); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	for _, ev := range batch {
		ev.ID, ev.EntityID = 0, nil
		if ev.Entity != nil && (ev.Kind == "band.unlogged" && ev.Entity.Kind == "band" || ev.Kind == "signal.unlogged" && ev.Entity.Kind == "rf.signal") {
			s.unlogged(ev.Entity.Kind, ev.Entity.Key, ev.Source)
			continue
		}
		s.Events.Emit(ev)
	}
	w.WriteHeader(http.StatusAccepted)
}

// summary: event counts by kind over the last day, and the size of the record.
func (s *Server) summary(w http.ResponseWriter, r *http.Request) {
	since := qTime(r, "since")
	if since.IsZero() {
		since = time.Now().Add(-24 * time.Hour)
	}
	counts, err := events.Count(s.DB, since)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	var entities, first, heard int64
	s.DB.Model(&events.Entity{}).Count(&entities)
	s.DB.Model(&events.Entity{}).Where("first_seen >= ?", since).Count(&first)
	s.DB.Model(&events.Entity{}).Where("last_seen >= ?", since).Count(&heard)
	writeJSON(w, 200, map[string]any{"since": since, "events": counts, "entities": entities, "first_heard": first, "heard": heard})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"version": s.Version, "started": s.Started, "uptime_s": int(time.Since(s.Started).Seconds()),
		"storage": s.Events.Status()}
	sqlDB, err := s.DB.DB()
	if err == nil {
		err = sqlDB.PingContext(r.Context())
	}
	if err != nil {
		out["database"] = map[string]any{"ok": false, "error": err.Error()}
		writeJSON(w, http.StatusServiceUnavailable, out)
		return
	}
	var version string
	s.DB.Raw("SHOW server_version").Scan(&version)
	out["database"] = map[string]any{"ok": true, "postgres": version}
	writeJSON(w, 200, out)
}

// unlogged removes a band or a signal a tool stopped logging, with the watches on it. What
// the tool sent on it before is written first, so that a late report cannot bring the entry back.
func (s *Server) unlogged(kind, key, source string) {
	s.Events.Flush()
	var e events.Entity
	if err := s.DB.Where("key = ? AND kind = ?", key, kind).First(&e).Error; err != nil {
		return // already gone
	}
	by := source // "Observatory": the tool, as the summary names who removed it
	if by != "" {
		by = strings.ToUpper(by[:1]) + by[1:]
	}
	if err := s.removeEntity(e, by); err != nil {
		slog.Error("unlog", "kind", kind, "key", key, "err", err)
	}
}
