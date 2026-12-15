// SPDX-License-Identifier: AGPL-3.0-or-later

package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"tinygo.org/x/bluetooth"

	"diphy/tools/relay/feed"
	"diphy/tools/relay/model"
)

const (
	scanFor     = 6 * time.Second  // each look for displays
	scanEvery   = 20 * time.Second // between looks
	nearbyFor   = 2 * time.Minute  // a display not seen for this long is no longer nearby
	statusEvery = 2 * time.Second  // a changed status goes out at most this often
	infoEvery   = 30 * time.Second // the display's Info is read again (its address on the LAN, Wi-Fi)
	backlog     = 40               // items sent to a display that has none
	perFrame    = 10               // items in one frame (a display takes frames of up to 12 kB)
	badCodeWait = time.Minute      // a display that refused our code is tried again after this
)

// Store keeps the linked displays.
type Store interface {
	Links() ([]model.Link, error)
	Connected(address string, info Info) // a session started, with what the display said
}

// Nearby is a display heard advertising.
type Nearby struct {
	Address string    `json:"address"`
	Name    string    `json:"name"`
	RSSI    int16     `json:"rssi"`
	Seen    time.Time `json:"seen"`

	addr bluetooth.Address
}

// Session is how sending to one linked display is going.
type Session struct {
	Address string    `json:"address"`
	State   string    `json:"state"` // connecting | sending | wrong code | lost
	Error   string    `json:"error,omitempty"`
	Since   time.Time `json:"since"`
	Info    *Info     `json:"info,omitempty"`
	Frames  int       `json:"frames"`
	Items   int       `json:"items"`
	LastAt  time.Time `json:"last_at,omitzero"`
}

// Manager finds the displays nearby and keeps a connection to each linked one.
type Manager struct {
	Adapter *bluetooth.Adapter
	Feed    *feed.Feed
	Store   Store

	mu       sync.Mutex
	state    string // starting | ready | unavailable
	problem  string
	nearby   map[string]*Nearby
	sessions map[string]*Session
	ended    map[string]Session // how the last session with each display ended
	retryAt  map[string]time.Time
	kick     chan struct{}
}

func NewManager(a *bluetooth.Adapter, f *feed.Feed, s Store) *Manager {
	return &Manager{Adapter: a, Feed: f, Store: s, state: "starting", nearby: map[string]*Nearby{},
		sessions: map[string]*Session{}, ended: map[string]Session{}, retryAt: map[string]time.Time{}, kick: make(chan struct{}, 1)}
}

// Kick looks for displays now (after a link is added).
func (m *Manager) Kick() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// Forget ends the session with a display that was unlinked.
func (m *Manager) Forget(address string) {
	m.mu.Lock()
	delete(m.retryAt, address)
	delete(m.ended, address)
	m.mu.Unlock()
	m.Kick()
}

// State is the adapter's state and its problem, if any.
func (m *Manager) State() (string, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state, m.problem
}

// Nearby lists the displays heard lately, strongest first.
func (m *Manager) Nearby() []Nearby {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Nearby, 0, len(m.nearby))
	for _, n := range m.nearby {
		if time.Since(n.Seen) < nearbyFor {
			out = append(out, *n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RSSI > out[j].RSSI })
	return out
}

// Sessions lists the sessions by address: the running ones, else how the last ended.
func (m *Manager) Sessions() map[string]Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]Session, len(m.sessions)+len(m.ended))
	for a, s := range m.ended {
		out[a] = s
	}
	for a, s := range m.sessions {
		c := *s
		if s.Info != nil {
			i := *s.Info
			c.Info = &i
		}
		out[a] = c
	}
	return out
}

func (m *Manager) setState(state, problem string) {
	m.mu.Lock()
	if m.state != state || m.problem != problem {
		if problem != "" {
			slog.Warn("relay: Bluetooth", "state", state, "err", problem)
		} else {
			slog.Info("relay: Bluetooth", "state", state)
		}
	}
	m.state, m.problem = state, problem
	m.mu.Unlock()
}

// Run looks for displays and connects to the linked ones until ctx is done.
func (m *Manager) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := m.Adapter.Enable(); err != nil {
			m.setState("unavailable", err.Error())
			if !wait(ctx, 30*time.Second, nil) {
				return
			}
			continue
		}
		m.setState("ready", "")
		break
	}
	for ctx.Err() == nil {
		if err := m.scan(ctx); err != nil {
			m.setState("unavailable", err.Error())
		} else {
			m.setState("ready", "")
			m.connectLinked(ctx)
		}
		if !wait(ctx, scanEvery, m.kick) {
			return
		}
	}
}

func wait(ctx context.Context, d time.Duration, kick <-chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	case <-kick:
	}
	return true
}

// scan listens for advertising displays for a few seconds.
func (m *Manager) scan(ctx context.Context) error {
	stop := time.AfterFunc(scanFor, func() { _ = m.Adapter.StopScan() })
	defer stop.Stop()
	done := context.AfterFunc(ctx, func() { _ = m.Adapter.StopScan() })
	defer done()
	return m.Adapter.Scan(func(_ *bluetooth.Adapter, r bluetooth.ScanResult) {
		name := r.LocalName()
		if !r.HasServiceUUID(ServiceUUID) && !strings.HasPrefix(name, NamePrefix) {
			return
		}
		a := r.Address.String()
		m.mu.Lock()
		n := m.nearby[a]
		if n == nil {
			n = &Nearby{Address: a}
			m.nearby[a] = n
		}
		if name != "" {
			n.Name = name
		}
		n.RSSI, n.Seen, n.addr = r.RSSI, time.Now(), r.Address
		m.mu.Unlock()
	})
}

// connectLinked starts a session with each linked display that is nearby and has none.
func (m *Manager) connectLinked(ctx context.Context) {
	links, err := m.Store.Links()
	if err != nil {
		slog.Error("relay: links", "err", err)
		return
	}
	for _, l := range links {
		m.mu.Lock()
		n := m.nearby[l.Address]
		_, busy := m.sessions[l.Address]
		later := time.Now().Before(m.retryAt[l.Address])
		var addr bluetooth.Address
		if n != nil && time.Since(n.Seen) < nearbyFor {
			addr = n.addr
		}
		if busy || later || n == nil || time.Since(n.Seen) >= nearbyFor {
			m.mu.Unlock()
			continue
		}
		s := &Session{Address: l.Address, State: "connecting", Since: time.Now()}
		m.sessions[l.Address] = s
		m.mu.Unlock()
		go m.session(ctx, l, addr, s)
	}
}

func (m *Manager) update(s *Session, f func(*Session)) {
	m.mu.Lock()
	f(s)
	m.mu.Unlock()
}

// session connects to one display and keeps sending to it until the connection
// fails, the display refuses our code, or it is unlinked.
func (m *Manager) session(ctx context.Context, l model.Link, addr bluetooth.Address, s *Session) {
	err := m.send(ctx, l, addr, s)
	m.mu.Lock()
	delete(m.sessions, l.Address)
	if errors.Is(err, errUnlinked) {
		delete(m.ended, l.Address)
	} else {
		m.ended[l.Address] = *s
	}
	if errors.Is(err, errBadCode) {
		m.retryAt[l.Address] = time.Now().Add(badCodeWait)
	}
	m.mu.Unlock()
	if err != nil && ctx.Err() == nil {
		slog.Info("relay: display session ended", "address", l.Address, "name", l.Name, "err", err)
	}
}

var (
	errBadCode  = errors.New("the display did not accept the link code")
	errUnlinked = errors.New("unlinked")
)

func (m *Manager) send(ctx context.Context, l model.Link, addr bluetooth.Address, s *Session) error {
	fail := func(state string, err error) error {
		m.update(s, func(s *Session) { s.State, s.Error = state, err.Error() })
		return err
	}
	key, err := Key(l.Code)
	if err != nil {
		return fail("wrong code", err)
	}
	dev, err := m.Adapter.Connect(addr, bluetooth.ConnectionParams{ConnectionTimeout: bluetooth.NewDuration(10 * time.Second)})
	if err != nil {
		return fail("lost", err)
	}
	defer dev.Disconnect()
	svcs, err := dev.DiscoverServices([]bluetooth.UUID{ServiceUUID})
	if err != nil || len(svcs) == 0 {
		return fail("lost", fmt.Errorf("no Relay service on the display: %v", err))
	}
	chars, err := svcs[0].DiscoverCharacteristics(nil)
	if err != nil {
		return fail("lost", err)
	}
	var info, inbox *bluetooth.DeviceCharacteristic
	for i := range chars {
		switch chars[i].UUID() {
		case InfoUUID:
			info = &chars[i]
		case InboxUUID:
			inbox = &chars[i]
		}
	}
	if info == nil || inbox == nil {
		return fail("lost", errors.New("the display lacks the Relay characteristics"))
	}
	readInfo := func() (Info, error) {
		buf := make([]byte, 512)
		n, err := info.Read(buf)
		if err != nil {
			return Info{}, err
		}
		var in Info
		if err := json.Unmarshal(buf[:min(n, len(buf))], &in); err != nil {
			return Info{}, fmt.Errorf("the display's info: %w", err)
		}
		return in, nil
	}
	in, err := readInfo()
	if err != nil {
		return fail("lost", err)
	}
	chunk := 20
	if mtu, err := inbox.GetMTU(); err == nil && mtu > 23 {
		chunk = min(int(mtu)-3, 500)
	}
	m.Store.Connected(l.Address, in)
	m.update(s, func(s *Session) { s.State, s.Info, s.Error = "sending", &in, "" })
	slog.Info("relay: display connected", "address", l.Address, "name", in.Name, "ip", in.IP, "chunk", chunk)

	seq := time.Now().UnixMilli()
	// frame writes one frame; write cuts a long list of items into several.
	frame := func(st *feed.Status, items []feed.Item) error {
		seq++
		fr := Frame{Nonce: in.Nonce, Seq: seq, Now: time.Now().Unix()}
		if st != nil {
			fr.Status = st
		}
		if len(items) > 0 {
			fr.Items = items
		}
		sealed, err := Seal(key, fr)
		if err != nil {
			return err
		}
		for _, c := range Chunks(sealed, chunk) {
			if _, err := inbox.Write(c); err != nil {
				return err
			}
		}
		m.update(s, func(s *Session) { s.Frames++; s.Items += len(items); s.LastAt = time.Now() })
		return nil
	}

	write := func(st *feed.Status, items []feed.Item) error {
		for len(items) > perFrame {
			if err := frame(nil, items[:perFrame]); err != nil {
				return err
			}
			items = items[perFrame:]
		}
		return frame(st, items)
	}
	// First the status and what the display does not have yet; then check it took our code.
	st, stVer := m.Feed.Status()
	last := in.Last
	if in.Items == 0 {
		last = 0
	}
	items := m.Feed.Since(last, backlog)
	if err := write(&st, items); err != nil {
		return fail("lost", err)
	}
	sentID := m.Feed.Last()
	if len(items) > 0 {
		sentID = max(sentID, items[len(items)-1].ID)
	}
	if in, err = readInfo(); err != nil {
		return fail("lost", err)
	}
	m.update(s, func(s *Session) { s.Info = &in })
	if in.Auth == "bad" {
		return fail("wrong code", errBadCode)
	}

	stAt, infoAt := time.Now(), time.Now()
	tk := time.NewTicker(statusEvery)
	defer tk.Stop()
	for {
		wake := m.Feed.Wait()
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		case <-tk.C:
		}
		if !m.linked(l) {
			return fail("lost", errUnlinked)
		}
		items := m.Feed.Since(sentID, backlog)
		var stp *feed.Status
		if st, v := m.Feed.Status(); v != stVer && (time.Since(stAt) >= statusEvery || len(items) > 0) {
			stp, stVer, stAt = &st, v, time.Now()
		}
		if stp != nil || len(items) > 0 {
			if err := write(stp, items); err != nil {
				return fail("lost", err)
			}
			if len(items) > 0 {
				sentID = items[len(items)-1].ID
			}
		}
		if time.Since(infoAt) >= infoEvery {
			infoAt = time.Now()
			in, err := readInfo()
			if err != nil {
				return fail("lost", err)
			}
			m.Store.Connected(l.Address, in)
			m.update(s, func(s *Session) { s.Info = &in })
			if in.Auth == "bad" {
				return fail("wrong code", errBadCode)
			}
		}
	}
}

// linked says whether the display is still linked with the same code.
func (m *Manager) linked(link model.Link) bool {
	links, err := m.Store.Links()
	if err != nil {
		return true
	}
	for _, l := range links {
		if l.Address == link.Address {
			return NormalizeCode(l.Code) == NormalizeCode(link.Code)
		}
	}
	return false
}
