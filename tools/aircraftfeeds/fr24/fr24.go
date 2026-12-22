// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fr24 feeds Flightradar24 with fr24feed, Flightradar24's own feeder
// (closed source, downloaded by the station when Flightradar24 is turned on:
// install.go). fr24feed reads the aircraft
// in the Beast format from the connector's bridge, sends them to Flightradar24
// with the station's sharing key, and writes how the feed is doing into a status
// file the connector reads. It is restarted with backoff when it exits, and
// restarted at once when the settings change.
package fr24

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Settings are the operator's choices for Flightradar24.
type Settings struct {
	Enabled bool   `json:"enabled"`
	Key     string `json:"key"`  // the sharing key Flightradar24 gave this station
	MLAT    bool   `json:"mlat"` // take part in multilateration (needs the location given at sign-up to be exact)
}

func DefaultSettings() Settings { return Settings{MLAT: true} }

var keyRe = regexp.MustCompile(`^[A-Za-z0-9]{8,64}$`)

// Normalize checks the settings: on needs a sharing key.
func (s *Settings) Normalize() error {
	s.Key = strings.TrimSpace(s.Key)
	if s.Key != "" && !keyRe.MatchString(s.Key) {
		return errors.New("the sharing key is letters and digits only, as Flightradar24 sent it")
	}
	if s.Enabled && s.Key == "" {
		return errors.New("Flightradar24 needs the station's sharing key")
	}
	return nil
}

// Masked shows the sharing key's ends only, for the page.
func (s Settings) Masked() Settings {
	if len(s.Key) > 6 {
		s.Key = s.Key[:2] + strings.Repeat("•", len(s.Key)-4) + s.Key[len(s.Key)-2:]
	}
	return s
}

// INI is fr24feed's configuration: Beast over TCP from host ("127.0.0.1:30005"),
// none of its own outputs, its log in logDir.
func (s Settings) INI(host, logDir string) string {
	yn := map[bool]string{true: "yes", false: "no"}[s.MLAT]
	return strings.Join([]string{
		`receiver="beast-tcp"`,
		`fr24key="` + s.Key + `"`,
		`host="` + host + `"`,
		`bs="no"`,
		`raw="no"`,
		`logmode="1"`,
		`logpath="` + logDir + `"`,
		`mlat="` + yn + `"`,
		`mlat-without-gps="` + yn + `"`,
	}, "\n") + "\n"
}

// Feed is how the feed is doing, from fr24feed's status file.
type Feed struct {
	Status    string    `json:"status"`          // connected, connecting, ...
	Mode      string    `json:"mode,omitempty"`  // UDP or TCP
	Alias     string    `json:"alias,omitempty"` // the station's radar id, T-EHAM123
	Tracked   int       `json:"tracked"`         // aircraft sent now
	Receiver  bool      `json:"receiver"`        // reading the Beast stream
	Messages  int64     `json:"messages"`        // read from the stream since start
	MLAT      bool      `json:"mlat"`            // multilateration working
	MLATSeen  int       `json:"mlat_seen"`       // aircraft seen for multilateration
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

// ParseStatus reads fr24feed's status file (key=value lines).
func ParseStatus(raw string) Feed {
	kv := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			kv[k] = strings.TrimSpace(v)
		}
	}
	num := func(k string) int64 { n, _ := strconv.ParseInt(kv[k], 10, 64); return n }
	count := func(k string) int { n, _ := strconv.Atoi(kv[k]); return n }
	f := Feed{Status: kv["feed_status"], Mode: kv["feed_current_mode"], Alias: kv["feed_alias"],
		Tracked: count("feed_num_ac_tracked"), Receiver: kv["rx_connected"] == "1", Messages: num("num_messages"),
		MLAT: strings.EqualFold(kv["mlat-ok"], "yes"), MLATSeen: count("mlat-number-seen")}
	if t := num("time_update_utc_s"); t > 0 {
		f.UpdatedAt = time.Unix(t, 0).UTC()
	}
	return f
}

// Status is fr24feed as the connector runs it.
type Status struct {
	State    string   `json:"state"` // off | installing | starting | running | backoff | error
	Error    string   `json:"error,omitempty"`
	Restarts int      `json:"restarts"`
	Log      []string `json:"log,omitempty"` // its last lines
	Feed     *Feed    `json:"feed,omitempty"`
}

// Feeder runs fr24feed while it is on.
type Feeder struct {
	Bin     string // fr24feed; "": the one Install puts in Dir
	Dir     string // where its configuration and log go
	Monitor string // its status file (/dev/shm/decoder.txt)
	Host    string // the bridge, host:port

	mu     sync.Mutex
	set    Settings
	st     Status
	cancel context.CancelFunc
	done   chan struct{}
}

// Apply runs fr24feed with these settings, restarting it if they changed, or stops it.
func (f *Feeder) Apply(ctx context.Context, s Settings) {
	f.mu.Lock()
	same := f.cancel != nil && f.set == s
	f.mu.Unlock()
	if same {
		return
	}
	f.Stop()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set = s
	if !s.Enabled || s.Key == "" {
		f.st = Status{State: "off"}
		return
	}
	ctx, f.cancel = context.WithCancel(ctx)
	f.done = make(chan struct{})
	go func() {
		defer close(f.done)
		f.loop(ctx, s)
	}()
}

// Stop ends fr24feed and waits for it.
func (f *Feeder) Stop() {
	f.mu.Lock()
	cancel, done := f.cancel, f.done
	f.cancel = nil
	f.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
	f.mu.Lock()
	f.st = Status{State: "off"}
	f.mu.Unlock()
}

// Status reports fr24feed and, while it runs, its feed.
func (f *Feeder) Status() Status {
	f.mu.Lock()
	st := f.st
	st.Log = append([]string(nil), st.Log...)
	f.mu.Unlock()
	if st.State == "" {
		st.State = "off"
	}
	if st.State == "running" {
		if raw, err := os.ReadFile(f.Monitor); err == nil {
			feed := ParseStatus(string(raw))
			st.Feed = &feed
		}
	}
	return st
}

func (f *Feeder) update(fn func(*Status)) {
	f.mu.Lock()
	fn(&f.st)
	f.mu.Unlock()
}

const maxBackoff = 2 * time.Minute

func (f *Feeder) loop(ctx context.Context, s Settings) {
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := f.runOnce(ctx, s)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > 5*time.Minute {
			backoff = 5 * time.Second
		}
		msg := "fr24feed exited"
		if err != nil {
			msg = err.Error()
		}
		slog.Warn("fr24feed stopped, restarting", "err", msg, "in", backoff)
		f.update(func(st *Status) { st.State, st.Error = "backoff", msg; st.Restarts++ })
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (f *Feeder) runOnce(ctx context.Context, s Settings) error {
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return err
	}
	ini := filepath.Join(f.Dir, "fr24feed.ini")
	if err := os.WriteFile(ini, []byte(s.INI(f.Host, f.Dir)), 0o600); err != nil {
		return err
	}
	bin := f.Bin
	if bin == "" {
		f.update(func(st *Status) { st.State, st.Error, st.Log = "installing", "", nil })
		var err error
		if bin, err = Install(ctx, f.Dir); err != nil {
			return err
		}
	}
	_ = os.Remove(f.Monitor) // what a previous run wrote is not this one's state
	cmd := exec.CommandContext(ctx, bin, "--config-file="+ini)
	// fr24feed wants the clock in GMT and complains about anything else.
	cmd.Env = append(os.Environ(), "TZ=GMT")
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	f.update(func(st *Status) { st.State, st.Error, st.Log = "starting", "", nil })
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("%s is not there (FR24FEED)", bin)
		}
		return err
	}
	slog.Info("fr24feed started", "beast", f.Host, "mlat", s.MLAT)
	f.update(func(st *Status) { st.State = "running" })
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		slog.Debug("fr24feed", "line", line)
		f.update(func(st *Status) {
			if st.Log = append(st.Log, line); len(st.Log) > 8 {
				st.Log = st.Log[1:]
			}
		})
	}
	err = cmd.Wait()
	f.mu.Lock()
	last := ""
	if n := len(f.st.Log); n > 0 {
		last = f.st.Log[n-1]
	}
	f.mu.Unlock()
	if last != "" {
		return errors.New(last)
	}
	return err
}
