// SPDX-License-Identifier: AGPL-3.0-or-later

// Command wildlife runs the Wildlife tool, a Diphy Labs tool, as its own service.
// It checks in with Labs and watches the frequencies of animal radio tags on
// each radio Labs assigns to it (over SoapySDR, so any radio with a SoapySDR
// module): the coded tags of the Motus network on birds, bats and insects, and
// the beacons of tracking collars. It works out which tag each pulse came from
// and keeps every detection.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"diphy/internal/core/auth"
	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/tools/wildlife/api"
	"diphy/tools/wildlife/decoder"
	"diphy/tools/wildlife/model"
	"diphy/tools/wildlife/receivers"
	"diphy/tools/wildlife/track"
)

// tool is how the Wildlife tool appears in Labs.
var tool = labs.Tool{
	ID: receivers.Holder, Name: "Wildlife", Group: "Decode", Path: "/tools/wildlife/", Icon: "paw",
	Summary: "Radio tags on birds, bats and animals: Motus coded tags and collar beacons, every detection kept.", Range: "150.1 / 166.38 / 151.5 MHz",
	Uses: []string{"Motus", "RTL-SDR", "HackRF"}, Covers: "150.09M-150.11M",
	RadioSettings: receivers.Settings,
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
	webDir := envOr("WEB_DIR", "tools/wildlife/web")
	retention, _ := strconv.Atoi(envOr("WILDLIFE_RETENTION_DAYS", "365"))
	lat, lon, err := decoder.ParseLocation(joinLocation(os.Getenv("RECEIVER_LAT"), os.Getenv("RECEIVER_LON")))
	if err != nil {
		return err
	}

	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	hyper, err := model.Migrate(gdb, retention)
	if err != nil {
		return err
	}
	lc := labsclient.New(labsURL, receivers.Holder)
	evCtx, stopEvents := context.WithCancel(context.Background())
	defer stopEvents()
	evDone := make(chan struct{})
	go func() { lc.RunEvents(evCtx); close(evDone) }()

	tracker := track.New(gdb)
	tracker.Emit = lc.Emit
	if err := tracker.Load(); err != nil {
		return err
	}
	trackCtx, stopTracker := context.WithCancel(context.Background())
	defer stopTracker()
	trackDone := make(chan struct{})
	go func() { tracker.Run(trackCtx); close(trackDone) }()

	mgr := receivers.New(ctx, lc, envOr("DIPHY_SOAPY", "diphy-soapy"), tracker.Ingest, tracker.DropRadio)
	mgr.DefaultLat, mgr.DefaultLon = lat, lon
	tracker.Receivers = mgr.Receivers

	// Check in with Labs: it lists the tool as running, proxies its page, and
	// hands it the radios assigned to it. Labs may start after us; keep trying.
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
				rs := make([]receivers.Radio, 0, len(radios))
				for _, r := range radios {
					rs = append(rs, receivers.Radio{ID: r.ID, Name: r.Name, Kind: r.Kind, Args: r.Args, Settings: r.Settings})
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
	if !hyper {
		go func() {
			tk := time.NewTicker(time.Hour)
			defer tk.Stop()
			for {
				model.Purge(gdb, retention)
				select {
				case <-ctx.Done():
					return
				case <-tk.C:
				}
			}
		}()
	}

	mux := http.NewServeMux()
	(&api.Server{DB: gdb, Tracker: tracker, Radios: mgr}).Register(mux)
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
	shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	mgr.StopAll() // releases every lease, so the radios are free at once
	stopTracker()
	<-trackDone
	stopEvents()
	<-evDone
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
