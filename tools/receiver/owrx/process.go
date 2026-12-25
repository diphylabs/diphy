// SPDX-License-Identifier: AGPL-3.0-or-later

package owrx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Process runs OpenWebRX+ with the settings it is given, restarting it when they
// change (it reads its settings at start) or when it dies.
type Process struct {
	Bin     string // openwebrx
	DataDir string // /var/lib/openwebrx (settings.json)
	EtcDir  string // /etc/openwebrx
	InitDir string // /owrx-init: the image's default bands and bookmarks
	Port    int    // 8073
	Conf    string // its core settings file ("": the image's own, in EtcDir)

	mu       sync.Mutex
	settings []byte
	changed  chan struct{}
	running  bool
	stopped  chan struct{} // closed when the process running the previous settings has exited
	up       bool
	lastErr  string
	restarts int
}

// Prepare sets up the directories as the image's own start script does.
func (p *Process) Prepare() error {
	for _, d := range []string{filepath.Join(p.EtcDir, "openwebrx.conf.d"), p.DataDir, "/tmp/openwebrx"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	// Bands and bookmarks that ship with the image, without overwriting edits.
	for src, dst := range map[string]string{filepath.Join(p.InitDir, "etc"): p.EtcDir, filepath.Join(p.InitDir, "var"): p.DataDir} {
		if _, err := os.Stat(src); err == nil {
			if out, err := exec.Command("cp", "-rn", src+"/.", dst+"/").CombinedOutput(); err != nil {
				slog.Warn("copy OpenWebRX+ defaults", "from", src, "err", err, "out", string(out))
			}
		}
	}
	conf := filepath.Join(p.EtcDir, "openwebrx.conf.d", "20-temporary-directory.conf")
	if _, err := os.Stat(conf); err != nil {
		return os.WriteFile(conf, []byte("[core]\ntemporary_directory = /tmp/openwebrx\n"), 0o644)
	}
	return nil
}

// Private returns a second OpenWebRX+ that shares nothing with p but the program:
// its settings, temporary files and port are its own, under dir. It is for one
// booking, so neither restarts the other.
func (p *Process) Private(dir string) (*Process, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0") // a port nobody has
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	q := &Process{Bin: p.Bin, DataDir: filepath.Join(dir, "data"), EtcDir: p.EtcDir, InitDir: p.InitDir, Port: port,
		Conf: filepath.Join(dir, "openwebrx.conf")}
	tmp := filepath.Join(dir, "tmp")
	for _, d := range []string{q.DataDir, tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	conf := fmt.Sprintf("[core]\ndata_directory = %s\ntemporary_directory = %s\n\n[web]\nport = %d\nipv6 = false\nbind_address = 127.0.0.1\n",
		q.DataDir, tmp, port)
	return q, os.WriteFile(q.Conf, []byte(conf), 0o644)
}

// Apply sets the settings; OpenWebRX+ restarts if they differ from the running
// ones. The channel closes once the old process has exited (at once if none
// runs), after which radios it no longer has can be handed on.
func (p *Process) Apply(settings []byte) <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	done := make(chan struct{})
	if bytes.Equal(settings, p.settings) {
		close(done)
		return done
	}
	p.settings = settings
	if !p.running {
		close(done)
	} else {
		if p.stopped == nil {
			p.stopped = make(chan struct{})
		}
		stopped := p.stopped
		go func() { <-stopped; close(done) }()
	}
	if p.changed != nil {
		select {
		case p.changed <- struct{}{}:
		default:
		}
	}
	return done
}

func (p *Process) setRunning(on bool) {
	p.mu.Lock()
	p.running = on
	if !on && p.stopped != nil {
		close(p.stopped)
		p.stopped = nil
	}
	p.mu.Unlock()
}

// Up reports whether OpenWebRX+ is serving, and its last error.
func (p *Process) Up() (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.up, p.lastErr
}

// Run keeps OpenWebRX+ running with the current settings until ctx ends.
func (p *Process) Run(ctx context.Context) {
	p.mu.Lock()
	p.changed = make(chan struct{}, 1)
	p.mu.Unlock()
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		p.mu.Lock()
		settings := p.settings
		p.mu.Unlock()
		if settings == nil { // wait for the first settings (after the first check-in with Labs)
			select {
			case <-ctx.Done():
				return
			case <-p.changed:
				continue
			}
		}
		started := time.Now()
		restart, err := p.runOnce(ctx, settings)
		if ctx.Err() != nil {
			return
		}
		if restart {
			backoff = 2 * time.Second
			continue
		}
		if time.Since(started) > time.Minute {
			backoff = 2 * time.Second
		}
		msg := "OpenWebRX+ exited"
		if err != nil {
			msg = err.Error()
		}
		slog.Warn("OpenWebRX+ stopped, restarting", "err", msg, "in", backoff)
		p.mu.Lock()
		p.lastErr, p.restarts = msg, p.restarts+1
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		case <-p.changed:
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// runOnce writes the settings, runs OpenWebRX+ and returns when it exits
// (restart = false) or the settings change (restart = true, it was stopped).
func (p *Process) runOnce(ctx context.Context, settings []byte) (restart bool, err error) {
	if err := os.WriteFile(filepath.Join(p.DataDir, "settings.json"), settings, 0o644); err != nil {
		return false, err
	}
	var args []string
	if p.Conf != "" {
		args = []string{"-c", p.Conf}
	}
	cmd := exec.Command(p.Bin, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // its own group, so a stuck one can be killed with its helpers
	if err := cmd.Start(); err != nil {
		return false, err
	}
	slog.Info("OpenWebRX+ started", "pid", cmd.Process.Pid)
	p.setRunning(true)
	defer p.setRunning(false)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	readyCtx, cancelReady := context.WithCancel(ctx)
	defer cancelReady()
	go p.watchReady(readyCtx)

	stop := func() error {
		p.setUp(false)
		// OpenWebRX+ shuts its radios down itself on SIGTERM (soapy_connector closes its
		// SoapyRemote stream) in under a second; signalling its helpers too cuts that short.
		// A signal that lands while it serves a request is swallowed by that request's
		// error handling, so it is repeated until OpenWebRX+ exits.
		for i := 0; i < 10; i++ {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case err := <-exited:
				return err
			case <-time.After(time.Second):
			}
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return <-exited
	}
	select {
	case <-ctx.Done():
		_ = stop()
		return false, nil
	case <-p.changed:
		slog.Info("radios changed, restarting OpenWebRX+")
		_ = stop()
		return true, nil
	case err := <-exited:
		p.setUp(false)
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) // helpers it left behind
		if err == nil {
			err = fmt.Errorf("OpenWebRX+ exited")
		}
		return false, err
	}
}

func (p *Process) setUp(up bool) {
	p.mu.Lock()
	p.up = up
	if up {
		p.lastErr = ""
	}
	p.mu.Unlock()
}

func (p *Process) watchReady(ctx context.Context) {
	for ctx.Err() == nil {
		if _, err := p.Sources(ctx); err == nil {
			p.setUp(true)
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// URL is where OpenWebRX+ listens (inside the container only).
func (p *Process) URL() string { return fmt.Sprintf("127.0.0.1:%d", p.Port) }

// Sources lists the radios OpenWebRX+ has working (it leaves out failed ones), by name.
func (p *Process) Sources(ctx context.Context) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+p.URL()+"/status.json", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var st struct {
		Sdrs []struct {
			Name string `json:"name"`
		} `json:"sdrs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, s := range st.Sdrs {
		out[s.Name] = true
	}
	return out, nil
}
