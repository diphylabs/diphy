// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"diphy/internal/core/config"
	"diphy/internal/core/iq"
	"diphy/internal/core/sdr"
	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/spectrum"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:    1 << 16,
	WriteBufferSize:   1 << 16,
	EnableCompression: true,
	CheckOrigin:       func(*http.Request) bool { return true },
}

// ---------------------------------------------------------------- live feed for the UI
//
// Client → server (JSON):
//   {"type":"view","id":"spiral","ver":3,"edges":[f0,f1,...,fn]}   subscribe display bins
//   {"type":"view","id":"spiral","ver":3,"lo":f,"hi":f,"log":true,"parts":[[u0,u1,n],...]}
//     the same, described: parts of the 0..1 axis from lo to hi (log or linear), each cut into
//     n equal bins; a few hundred bytes instead of a number per bin
//   {"type":"unview","id":"study"}
//   {"type":"pause"} / {"type":"resume"}   freeze the spectrum: view changes are answered from a snapshot
// Server → client:
//   binary spectrum frame per view, at most once a second (view changes at once, at most
//   every minViewGap; the next push answers the rest):
//     u8 kind(=2) | u8 idLen | id | u32 ver | u32 n | f32 base | u8 live[n] | u8 noise[n] | u8 occ[n]   (little endian)
//     levels are base + v/2 dB and occupancy v/254; 255 is no data
//   {"type":"signals","full":true,"signals":[...]}   tracked signals seen within LIVE_WINDOW
//   {"type":"signals","signals":[...],"upd":[[id,fc,bw,pwr,cur,peak,snr,duty,active,last]...],"gone":[id...]}
//     then only changes: whole signals whose identification changed, rows of
//     those whose levels changed (detect.LiveSignal.Row), and the ids dropped
//   {"type":"devices","devices":[...],"coverage":[...]}
//
// The feed is kept small: a radio host behind a slow uplink (a few tens of KB/s)
// must still be usable from a browser elsewhere.

type view struct {
	edges []float64
	ver   uint32
	dirty bool
}

type liveClient struct {
	mu     sync.Mutex
	views  map[string]*view
	frozen *spectrum.Snapshot // set while the display is paused
	kick   chan struct{}
}

const (
	pushInterval = 200 * time.Millisecond
	specInterval = time.Second     // fresh spectrum frames at most this often
	devInterval  = 5 * time.Second // radio status
	minViewGap   = 200 * time.Millisecond
	maxViewBins  = 20000
)

// viewPart is [u0, u1, n]: the part u0..u1 of a view's axis, cut into n equal bins.
type viewPart [3]float64

// viewEdges turns a described view into bin edges: lo..hi mapped from 0..1 on a log or
// linear axis, each part cut into equal bins. nil if the description makes no sense.
func viewEdges(lo, hi float64, logScale bool, parts []viewPart) []float64 {
	if !(lo < hi) || (logScale && lo <= 0) || len(parts) == 0 || len(parts) > 256 {
		return nil
	}
	at := func(u float64) float64 {
		if logScale {
			return math.Exp(math.Log(lo) + u*(math.Log(hi)-math.Log(lo)))
		}
		return lo + u*(hi-lo)
	}
	var edges []float64
	for _, p := range parts {
		u0, u1, n := p[0], p[1], int(p[2])
		if !(u0 >= 0 && u0 < u1 && u1 <= 1) || n < 1 || float64(n) != p[2] || len(edges)+n > maxViewBins {
			return nil
		}
		if len(edges) > 0 && math.Abs(at(u0)-edges[len(edges)-1]) > 1e-9*hi { // parts must follow on
			return nil
		}
		if len(edges) == 0 {
			edges = append(edges, at(u0))
		}
		for j := 1; j <= n; j++ {
			edges = append(edges, at(u0+(u1-u0)*float64(j)/float64(n)))
		}
	}
	return edges
}

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	c := &liveClient{views: map[string]*view{}, kick: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn.SetReadLimit(4 << 20)
		for {
			var msg struct {
				Type  string     `json:"type"`
				ID    string     `json:"id"`
				Ver   uint32     `json:"ver"`
				Edges []float64  `json:"edges"`
				Lo    float64    `json:"lo"`
				Hi    float64    `json:"hi"`
				Log   bool       `json:"log"`
				Parts []viewPart `json:"parts"`
			}
			if err := conn.ReadJSON(&msg); err != nil {
				return
			}
			if (msg.Type == "view" || msg.Type == "unview") && (len(msg.ID) == 0 || len(msg.ID) > 32) {
				continue
			}
			c.mu.Lock()
			switch msg.Type {
			case "pause":
				c.frozen = s.Store.Snapshot()
			case "resume":
				c.frozen = nil
				for _, v := range c.views {
					v.dirty = true
				}
			case "view":
				if msg.Edges == nil && msg.Parts != nil {
					msg.Edges = viewEdges(msg.Lo, msg.Hi, msg.Log, msg.Parts)
				}
				if len(msg.Edges) >= 2 && len(msg.Edges) <= maxViewBins+1 {
					c.views[msg.ID] = &view{edges: msg.Edges, ver: msg.Ver, dirty: true}
				}
			case "unview":
				delete(c.views, msg.ID)
			}
			c.mu.Unlock()
			select {
			case c.kick <- struct{}{}:
			default:
			}
		}
	}()

	tk := time.NewTicker(pushInterval)
	defer tk.Stop()
	var lastData, lastSig uint64
	var lastSpec, lastSigSent, lastDevSent, lastView time.Time
	sent := map[uint]sentSig{} // what each signal was last sent as
	buf := &bytes.Buffer{}
	for {
		forced := false
		select {
		case <-done:
			return
		case <-r.Context().Done():
			return
		case <-tk.C:
		case <-c.kick:
			if time.Since(lastView) < minViewGap {
				continue // a view changing fast (zoom, pan): the next push answers it
			}
			forced, lastView = true, time.Now()
		}
		ver := s.Store.Version()
		fresh := ver != lastData && time.Since(lastSpec) >= specInterval
		if fresh {
			lastData, lastSpec = ver, time.Now()
		}

		c.mu.Lock()
		frozen := c.frozen
		if frozen != nil {
			fresh = false // paused: only view changes are answered, from the snapshot
		}
		type job struct {
			id    string
			edges []float64
			ver   uint32
		}
		var jobs []job
		for id, v := range c.views {
			if fresh || v.dirty {
				jobs = append(jobs, job{id, v.edges, v.ver})
				v.dirty = false
			}
		}
		c.mu.Unlock()

		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		for _, j := range jobs {
			var live, noise, occ []float32
			if frozen != nil {
				live, noise, occ = frozen.Pool(j.edges)
			} else {
				live, noise, occ = s.Store.Pool(j.edges)
			}
			encodeFrame(buf, j.id, j.ver, live, noise, occ)
			if err := conn.WriteMessage(websocket.BinaryMessage, buf.Bytes()); err != nil {
				return
			}
		}
		if forced {
			continue
		}
		now := time.Now()
		if sv := s.Tracker.Version(); sv != lastSig && now.Sub(lastSigSent) >= time.Second || now.Sub(lastSigSent) >= 5*time.Second {
			sigs, sv := s.Tracker.Live()
			full := lastSigSent.IsZero()
			lastSig, lastSigSent = sv, now
			changed, rows, gone := diffSignals(sent, sigs)
			if full || len(changed) > 0 || len(rows) > 0 || len(gone) > 0 {
				msg := map[string]any{"type": "signals", "signals": changed}
				if full {
					msg["full"] = true
				}
				if len(rows) > 0 {
					msg["upd"] = rows
				}
				if len(gone) > 0 {
					msg["gone"] = gone
				}
				if err := conn.WriteJSON(msg); err != nil {
					return
				}
			}
		}
		if now.Sub(lastDevSent) >= devInterval {
			lastDevSent = now
			if err := conn.WriteJSON(map[string]any{"type": "devices", "devices": s.Scan.Statuses(), "coverage": s.Store.Coverage()}); err != nil {
				return
			}
		}
	}
}

type sentSig struct{ ident, levels string }

// diffSignals compares the live signals with what was last sent: whole signals
// for those new or newly identified, rows for those whose levels changed, and
// the ids no longer live. It records what it returns in sent.
func diffSignals(sent map[uint]sentSig, sigs []detect.LiveSignal) (changed []detect.LiveSignal, rows [][10]float64, gone []uint) {
	changed = []detect.LiveSignal{}
	live := make(map[uint]bool, len(sigs))
	for _, l := range sigs {
		live[l.ID] = true
		was, ok := sent[l.ID]
		now := sentSig{l.Ident(), l.Levels()}
		switch {
		case !ok || was.ident != now.ident:
			changed = append(changed, l)
		case was.levels != now.levels:
			rows = append(rows, l.Row())
		default:
			continue
		}
		sent[l.ID] = now
	}
	for id := range sent {
		if !live[id] {
			delete(sent, id)
			gone = append(gone, id)
		}
	}
	return changed, rows, gone
}

// encodeFrame writes a spectrum frame (kind 2): levels in half-dB steps above
// the lowest one, occupancy in 1/254ths, 255 for bins without data.
func encodeFrame(buf *bytes.Buffer, id string, ver uint32, live, noise, occ []float32) {
	base := float32(math.Inf(1))
	for _, arr := range [][]float32{live, noise} {
		for _, v := range arr {
			if v < base { // false for NaN
				base = v
			}
		}
	}
	if math.IsInf(float64(base), 0) {
		base = 0
	}
	base = float32(math.Floor(float64(base)))
	buf.Reset()
	buf.WriteByte(2)
	buf.WriteByte(byte(len(id)))
	buf.WriteString(id)
	binary.Write(buf, binary.LittleEndian, ver)
	binary.Write(buf, binary.LittleEndian, uint32(len(live)))
	binary.Write(buf, binary.LittleEndian, base)
	q := func(v, off, scale float32) byte {
		if v != v {
			return 255
		}
		return byte(min(254, max(0, math.Round(float64((v-off)*scale)))))
	}
	for _, v := range live {
		buf.WriteByte(q(v, base, 2))
	}
	for _, v := range noise {
		buf.WriteByte(q(v, base, 2))
	}
	for _, v := range occ {
		buf.WriteByte(q(v, 0, 254))
	}
}

// ---------------------------------------------------------------- ingest from remote agents
//
// Agent → server (JSON, one per message):
//   {"type":"hello","scanners":[<config.Scanner>...]}
//   {"type":"row","scanner":"rtl-0","segment":0,"row":{"t":..,"lo":..,"hi":..,"step":..,"db":[...]}}
//   {"type":"end","scanner":"rtl-0","segment":0}
//   {"type":"status","status":<sdr.Status>}

// IngestMessage is the wire format shared with the agent.
type IngestMessage struct {
	Type     string           `json:"type"`
	Scanners []config.Scanner `json:"scanners,omitempty"`
	Scanner  string           `json:"scanner,omitempty"`
	Segment  int              `json:"segment,omitempty"`
	Row      *sdr.Row         `json:"row,omitempty"`
	Status   *sdr.Status      `json:"status,omitempty"`

	// IQ identification: server -> agent "capture", agent -> server "iqresult"
	// (with the recording when the capture asked to keep it)
	ID        uint64         `json:"id,omitempty"`
	Fc        float64        `json:"fc,omitempty"`
	Bw        float64        `json:"bw,omitempty"`
	Keep      bool           `json:"keep,omitempty"`
	Whole     bool           `json:"whole,omitempty"` // record all of bw around fc, and measure nothing
	Features  *iq.Features   `json:"features,omitempty"`
	Recording *sdr.Recording `json:"recording,omitempty"`
	Error     string         `json:"error,omitempty"`
}

// agentLink implements scan.RemoteLink over one agent connection.
type agentLink struct {
	conn    *websocket.Conn
	wmu     sync.Mutex
	mu      sync.Mutex
	nextID  uint64
	pending map[uint64]chan IngestMessage
	closed  bool
}

func (a *agentLink) Capture(ctx context.Context, scanner string, fc, bw float64, keep bool) (iq.Features, *sdr.Recording, error) {
	m, err := a.ask(ctx, IngestMessage{Type: "capture", Scanner: scanner, Fc: fc, Bw: bw, Keep: keep})
	if err != nil {
		return iq.Features{}, nil, err
	}
	if m.Features == nil {
		return iq.Features{}, nil, errors.New("agent sent no result")
	}
	return *m.Features, m.Recording, nil
}

func (a *agentLink) CaptureBand(ctx context.Context, scanner string, lo, hi float64) (*sdr.Recording, error) {
	m, err := a.ask(ctx, IngestMessage{Type: "capture", Scanner: scanner, Fc: (lo + hi) / 2, Bw: hi - lo, Keep: true, Whole: true})
	if err != nil {
		return nil, err
	}
	if m.Recording == nil {
		return nil, errors.New("agent sent no recording")
	}
	return m.Recording, nil
}

// ask sends the agent a request, and waits for its answer.
func (a *agentLink) ask(ctx context.Context, req IngestMessage) (IngestMessage, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return IngestMessage{}, errors.New("agent disconnected")
	}
	a.nextID++
	id := a.nextID
	req.ID = id
	ch := make(chan IngestMessage, 1)
	a.pending[id] = ch
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.pending, id); a.mu.Unlock() }()

	a.wmu.Lock()
	a.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err := a.conn.WriteJSON(req)
	a.wmu.Unlock()
	if err != nil {
		return IngestMessage{}, err
	}
	select {
	case m := <-ch:
		if m.Error != "" {
			return IngestMessage{}, errors.New(m.Error)
		}
		return m, nil
	case <-ctx.Done():
		return IngestMessage{}, ctx.Err()
	}
}

func (a *agentLink) resolve(m IngestMessage) {
	a.mu.Lock()
	ch := a.pending[m.ID]
	a.mu.Unlock()
	if ch != nil {
		select {
		case ch <- m:
		default:
		}
	}
}

func (a *agentLink) close() {
	a.mu.Lock()
	a.closed = true
	for id, ch := range a.pending {
		select {
		case ch <- IngestMessage{ID: id, Error: "agent disconnected"}:
		default:
		}
		delete(a.pending, id)
	}
	a.mu.Unlock()
}

func (s *Server) ingest(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(64 << 20)
	var names []string
	owned := map[string]bool{}
	link := &agentLink{conn: conn, pending: map[uint64]chan IngestMessage{}}
	defer func() { link.close(); s.Scan.RemoteGone(names) }()
	for {
		var m IngestMessage
		if err := conn.ReadJSON(&m); err != nil {
			slog.Info("agent disconnected", "remote", r.RemoteAddr, "err", err)
			return
		}
		switch m.Type {
		case "hello":
			for _, sc := range m.Scanners {
				if err := sc.Normalize(); err != nil {
					slog.Warn("agent scanner rejected", "scanner", sc.Name, "err", err)
					continue
				}
				if err := s.Scan.AddRemote(sc, link); err != nil {
					slog.Warn("agent scanner rejected", "scanner", sc.Name, "err", err)
					continue
				}
				names = append(names, sc.Name)
				owned[sc.Name] = true
			}
			slog.Info("agent connected", "remote", r.RemoteAddr, "scanners", names)
		case "row":
			if owned[m.Scanner] && m.Row != nil && len(m.Row.DB) > 0 {
				for i, v := range m.Row.DB {
					if v == agentNaN {
						m.Row.DB[i] = float32(math.NaN())
					}
				}
				s.Store.Ingest(sdr.Event{Scanner: m.Scanner, Segment: m.Segment, Row: m.Row})
			}
		case "end":
			if owned[m.Scanner] {
				s.Store.Ingest(sdr.Event{Scanner: m.Scanner, Segment: m.Segment, End: true})
			}
		case "status":
			if m.Status != nil && owned[m.Status.Name] {
				s.Scan.RemoteStatus(*m.Status)
			}
		case "iqresult":
			link.resolve(m)
		}
	}
}

// agentNaN stands in for NaN on the wire (JSON has no NaN).
const agentNaN = -9999

// EncodeRowForWire replaces NaN bins so the row can be JSON encoded.
func EncodeRowForWire(r *sdr.Row) {
	for i, v := range r.DB {
		if math.IsNaN(float64(v)) {
			r.DB[i] = agentNaN
		}
	}
}
