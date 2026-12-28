// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Receiver tool's API (under /tools/receiver/ in Labs) and
// bridges its page to OpenWebRX+'s receiver WebSocket. Only the receiver
// protocol passes: the page's commands are checked against a list (no chat, no
// transmit, only the radios Labs assigned), and OpenWebRX+'s own pages and
// settings are never reachable.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"diphy/internal/core/httpx"
	"diphy/internal/core/labs"
	"diphy/tools/receiver"
	"diphy/tools/receiver/owrx"
)

type Server struct {
	Radios   *receiver.Manager
	Proc     *owrx.Process
	Decodes  *receiver.Decodes  // what the pages' decoders produce goes to the Labs record (nil: not kept)
	Channels *receiver.Channels // channels saved to the Logbook, with their decodes and recordings
	Bookings *receiver.Bookings // what runs on the radios lent for bookings
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/radios", s.radios)
	mux.HandleFunc("GET /api/spacings", s.spacings)
	mux.HandleFunc("GET /api/ws", s.ws)
	mux.HandleFunc("GET /api/channels", s.channels)
	mux.HandleFunc("POST /api/channels", s.saveChannel)
	mux.HandleFunc("POST /api/channels/recording", s.recording)
	mux.HandleFunc("POST /api/channels/refresh", s.refreshChannels)
	mux.HandleFunc("GET /api/recordings/{name}", s.serveRecording)
}

// spacings is how far apart channels are in each band (the page's tuning steps), and where
// each band preset starts.
func (s *Server) spacings(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, map[string]any{"bands": owrx.Spacings, "presets": owrx.Bands})
}

// channels lists the channels saved to the Logbook, and whether recordings are kept.
func (s *Server) channels(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, map[string]any{"channels": s.Channels.List(), "recordings": s.Channels.Dir != ""})
}

// saveChannel saves the channel the page is tuned to (or changes a saved one):
// {"freq_hz", "lo_hz", "hi_hz", "mode", "decoder", "name", "log_decodes", "log_recordings"}.
func (s *Server) saveChannel(w http.ResponseWriter, r *http.Request) {
	if !labs.SameOrigin(r) {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("channels are saved from the Receiver"))
		return
	}
	var ch receiver.Channel
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&ch); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	ch, err := s.Channels.Save(ch)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, 200, ch)
}

// refreshChannels reads the saved channels from Labs now, not at the next refresh:
// the Logbook asks after removing one, so nothing more is logged on it.
func (s *Server) refreshChannels(w http.ResponseWriter, r *http.Request) {
	if !labs.SameOrigin(r) {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("channels are refreshed from Labs"))
		return
	}
	if err := s.Channels.Refresh(r.Context()); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// recording keeps a WAV recording made on a saved channel:
// ?key=<channel>&freq=<Hz>&start=<Unix ms>, the WAV file as the body.
func (s *Server) recording(w http.ResponseWriter, r *http.Request) {
	if !labs.SameOrigin(r) {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("recordings are added from the Receiver"))
		return
	}
	q := r.URL.Query()
	f, _ := strconv.ParseFloat(q.Get("freq"), 64)
	start := time.Now()
	if ms, err := strconv.ParseInt(q.Get("start"), 10, 64); err == nil && ms > 0 {
		start = time.UnixMilli(ms)
	}
	base := r.Header.Get("X-Forwarded-Prefix") // Labs serves the tool under /tools/receiver
	if base == "" {
		base = "/tools/" + receiver.Holder
	}
	name, err := s.Channels.Recording(q.Get("key"), f, start, r.Body, base)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]string{"file": name})
}

// serveRecording gives a kept recording or picture (the Logbook links to it).
func (s *Server) serveRecording(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if s.Channels.Dir == "" || !receiver.RecordingName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	kind := "audio/wav"
	if strings.HasSuffix(name, ".png") {
		kind = "image/png"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("Content-Disposition", `inline; filename="receiver-`+name+`"`)
	http.ServeFile(w, r, filepath.Join(s.Channels.Dir, name))
}

func (s *Server) radios(w http.ResponseWriter, _ *http.Request) {
	up, lastErr := s.Proc.Up()
	httpx.WriteJSON(w, 200, map[string]any{"radios": s.Radios.Radios(), "engine_up": up, "engine_error": lastErr,
		"bookings": s.Bookings.Going()})
}

var upgrader = websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 1 << 16, CheckOrigin: labs.SameOrigin}

// The page may send these (OpenWebRX+ receiver protocol).
var allowed = map[string]bool{"connectionproperties": true, "dspcontrol": true, "setsdr": true, "selectprofile": true, "setfrequency": true}

// ws bridges the page to OpenWebRX+.
func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	page, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer page.Close()
	var engine *websocket.Conn
	for i := 0; ; i++ { // OpenWebRX+ may be restarting
		engine, _, err = websocket.DefaultDialer.Dial("ws://"+s.Proc.URL()+"/ws/", nil)
		if err == nil {
			break
		}
		if i == 20 {
			_ = page.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "receiver not running"))
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	defer engine.Close()

	sdrID, lo, hi := "", 0.0, 0.0
	registered := ""
	// The tuned frequency (the radio's centre plus the page's offset), for logging decodes.
	var tune struct {
		sync.Mutex
		centre, offset float64
	}
	var text receiver.Text // a text decoder's lines, for a saved channel
	defer func() {
		if registered != "" {
			s.Radios.Viewer(registered, 0, 0, -1)
		}
		s.Channels.EndText(&text)
	}()
	track := func(cfg map[string]any) {
		if v, ok := cfg["sdr_id"].(string); ok && v != "" {
			sdrID = v
		}
		cf, ok1 := cfg["center_freq"].(float64)
		sr, ok2 := cfg["samp_rate"].(float64)
		if ok1 {
			tune.Lock()
			tune.centre = cf
			tune.Unlock()
		}
		if ok1 && ok2 {
			lo, hi = cf-sr/2, cf+sr/2
		} else if ok1 && hi > lo {
			w := hi - lo
			lo, hi = cf-w/2, cf+w/2
		}
		if sdrID == "" {
			return
		}
		if registered != sdrID {
			if registered != "" {
				s.Radios.Viewer(registered, 0, 0, -1)
			}
			s.Radios.Viewer(sdrID, lo, hi, 1)
			registered = sdrID
		} else {
			s.Radios.Viewer(sdrID, lo, hi, 0)
		}
	}

	// Page -> OpenWebRX+: the handshake, then only allowed commands.
	go func() {
		defer engine.Close()
		for {
			kind, msg, err := page.ReadMessage()
			if err != nil {
				return
			}
			if kind != websocket.TextMessage {
				continue
			}
			if strings.HasPrefix(string(msg), "SERVER DE CLIENT") {
				msg = []byte("SERVER DE CLIENT client=diphy-receiver type=receiver")
			} else {
				var m struct {
					Type   string         `json:"type"`
					Params map[string]any `json:"params"`
				}
				if json.Unmarshal(msg, &m) != nil || !allowed[m.Type] {
					continue
				}
				if !s.permitted(m.Type, m.Params) {
					continue
				}
				if off, ok := m.Params["offset_freq"].(float64); ok && m.Type == "dspcontrol" {
					tune.Lock()
					tune.offset = off
					tune.Unlock()
				}
			}
			if err := engine.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		}
	}()

	// OpenWebRX+ -> page, noting which radio the page is on.
	for {
		kind, msg, err := engine.ReadMessage()
		if err != nil {
			_ = page.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4002, "receiver restarted"))
			return
		}
		if kind == websocket.TextMessage && len(msg) > 0 && msg[0] == '{' {
			var m struct {
				Type  string          `json:"type"`
				Value json.RawMessage `json:"value"`
			}
			if json.Unmarshal(msg, &m) == nil && (m.Type == "config" || m.Type == "secondary_demod") {
				tune.Lock()
				dial := tune.centre + tune.offset
				tune.Unlock()
				var v map[string]any
				var line string
				switch {
				case json.Unmarshal(m.Value, &v) == nil && v != nil:
					if m.Type == "config" {
						track(v)
					} else {
						s.Decodes.Add(v, dial)
						s.Channels.Decoded(v, dial)
					}
				case m.Type == "secondary_demod" && json.Unmarshal(m.Value, &line) == nil: // a text decoder's output
					s.Channels.Text(&text, line, dial)
				}
			}
		}
		_ = page.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := page.WriteMessage(kind, msg); err != nil {
			return
		}
	}
}

// permitted checks that a command only names radios Labs assigned to the tool.
func (s *Server) permitted(kind string, p map[string]any) bool {
	switch kind {
	case "setsdr":
		id, _ := p["sdr"].(string)
		return s.Radios.Has(id)
	case "selectprofile":
		v, _ := p["profile"].(string)
		id, _, _ := strings.Cut(v, "|")
		return s.Radios.Has(id)
	}
	return true
}
