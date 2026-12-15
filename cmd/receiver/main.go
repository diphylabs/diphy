// SPDX-License-Identifier: AGPL-3.0-or-later

// Command receiver runs the Receiver tool, a Diphy Labs tool, as its own service:
// OpenWebRX+ receives and decodes on the radios Labs assigns to it (over
// SoapyRemote), and the tool serves its own page, bridged to OpenWebRX+.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"diphy/internal/core/auth"
	"diphy/internal/core/config"
	"diphy/internal/core/events"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/tools/receiver"
	"diphy/tools/receiver/api"
	"diphy/tools/receiver/owrx"
)

// tool is how the Receiver appears in Labs.
var tool = labs.Tool{
	ID: receiver.Holder, Name: "Receiver", Group: "Decode", Path: "/tools/receiver/", Icon: "headphones",
	Summary: "Tune, listen and decode: voice, FT8, APRS, pagers, sensors and more. Save channels to the Logbook, with their decodes and recordings.",
	Range:   "any frequency", Uses: []string{"OpenWebRX+", "RTL-SDR", "HackRF"},
	RadioSettings: owrx.Fields,
}

func main() {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if err := auth.Configured(); err != nil {
		return err
	}
	cfg := config.Load()
	labsURL := envOr("LABS_URL", "http://localhost:8080")
	selfURL := envOr("TOOL_URL", "http://localhost"+cfg.HTTPAddr)
	webDir := envOr("WEB_DIR", "tools/receiver/web")
	port, _ := strconv.Atoi(envOr("OWRX_PORT", "8073"))
	proc := &owrx.Process{Bin: envOr("OPENWEBRX", "openwebrx"), DataDir: envOr("OWRX_DATA", "/var/lib/openwebrx"),
		EtcDir: envOr("OWRX_ETC", "/etc/openwebrx"), InitDir: "/owrx-init", Port: port}
	if err := proc.Prepare(); err != nil {
		return err
	}
	lat, lon, err := owrx.ParseLocation(joinLocation(os.Getenv("RECEIVER_LAT"), os.Getenv("RECEIVER_LON")))
	if err != nil {
		return err
	}
	lc := labsclient.New(labsURL, receiver.Holder)
	mgr := &receiver.Manager{Leases: lc, Proc: proc, DefaultLat: lat, DefaultLon: lon}

	procCtx, stopProc := context.WithCancel(context.Background())
	defer stopProc()
	procDone := make(chan struct{})
	go func() { proc.Run(procCtx); close(procDone) }()
	go mgr.Watch(ctx)

	// Check in with Labs: it lists the tool as running, proxies its page, and hands
	// it the radios assigned to it. Labs may start after us; keep trying.
	go func() {
		tk := time.NewTicker(3 * time.Second)
		defer tk.Stop()
		registered, warned := false, false
		for {
			radios, err := lc.Heartbeat(ctx, labs.Heartbeat{Tool: tool, URL: selfURL, Radios: mgr.RadioStatuses()})
			switch {
			case err != nil && ctx.Err() == nil:
				if !warned {
					slog.Warn("Labs not reachable, retrying", "labs", labsURL, "err", err)
					warned = true
				}
			case err == nil:
				warned = false
				if !registered {
					registered = true
					slog.Info("checked in with Labs", "labs", labsURL, "radios", len(radios))
				}
				rs := make([]owrx.Radio, 0, len(radios))
				for _, r := range radios {
					rs = append(rs, owrx.Radio{Name: r.Name, Kind: r.Kind, Label: r.Label, Args: r.Args, Settings: r.Settings})
				}
				mgr.Sync(rs)
			}
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
		}
	}()
	go lc.RenewLeases(ctx, 5*time.Second, func(device string, err error) {
		slog.Warn("lease lost", "radio", device, "err", err)
		mgr.Drop(device)
	})

	mux := http.NewServeMux()
	go lc.RunEvents(ctx) // decodes go to the Labs record (the Logbook)
	chans := &receiver.Channels{Emit: lc.Emit, Dir: envOr("RECORDINGS_DIR", "/var/lib/diphy-receiver/recordings"),
		Fetch: func(ctx context.Context) ([]events.Entity, error) {
			return lc.Entities(ctx, url.Values{"kind": {"channel"}, "source": {"receiver"}, "limit": {"1000"}})
		}}
	if mb, err := strconv.Atoi(envOr("RECORDINGS_MAX_MB", "2000")); err == nil {
		chans.MaxBytes = int64(mb) << 20
	}
	if err := os.MkdirAll(chans.Dir, 0o755); err != nil {
		slog.Warn("recordings not kept", "dir", chans.Dir, "err", err)
		chans.Dir = ""
	}
	go chans.Run(ctx)
	(&api.Server{Radios: mgr, Proc: proc, Decodes: &receiver.Decodes{Emit: lc.Emit}, Channels: chans}).Register(mux)
	mux.Handle("/", http.FileServer(http.Dir(webDir)))
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: auth.Service(mux), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.HTTPAddr, "labs", labsURL)
		errc <- srv.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	slog.Info("shutting down")
	shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	stopProc() // OpenWebRX+ closes the radios first...
	<-procDone
	mgr.ReleaseAll() // ...then they go back to Labs
	return nil
}

func joinLocation(lat, lon string) string {
	if lat == "" && lon == "" {
		return ""
	}
	return lat + "," + lon
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
