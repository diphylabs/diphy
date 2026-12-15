// SPDX-License-Identifier: AGPL-3.0-or-later

// Command drones runs the Drones tool, a Diphy Labs tool, as its own service.
// It checks in with Labs, receives Bluetooth LE advertising on each radio Labs
// assigns to it (over SoapySDR: a HackRF or another radio that reaches 2.4 GHz),
// decodes the drone Remote ID broadcasts (ASTM F3411) in it, shows the drones and
// their pilots on a live map, and keeps every flight with its track.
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
	"diphy/tools/drones/api"
	"diphy/tools/drones/decoder"
	"diphy/tools/drones/model"
	"diphy/tools/drones/receivers"
	"diphy/tools/drones/track"
)

// tool is how the Drones tool appears in Labs.
var tool = labs.Tool{
	ID: receivers.Holder, Name: "Drones", Group: "Decode", Path: "/tools/drones/", Icon: "drone",
	Summary: "Drone Remote ID broadcasts on a live map: drone, pilot position and every flight kept.", Range: "2402 / 2426 / 2480 MHz",
	Uses: []string{"Remote ID (ASTM F3411)", "opendroneid", "HackRF"}, Covers: "2401M-2403M",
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
	webDir := envOr("WEB_DIR", "tools/drones/web")
	retention, _ := strconv.Atoi(envOr("POSITIONS_RETENTION_DAYS", "14"))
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
	// The base map: the one Labs keeps (a world map, and street detail where a
	// regional extract is installed), so the map works without internet, unless
	// MAP_STYLE_URL names another MapLibre style, or a raster tile server is set
	// with MAP_TILES_URL and no MAP_STYLE_URL.
	style := envOr("MAP_STYLE_URL", "/map/style.json")
	if os.Getenv("MAP_TILES_URL") != "" && os.Getenv("MAP_STYLE_URL") == "" {
		style = ""
	}
	tiles := api.Tiles{
		Style:       style,
		URL:         os.Getenv("MAP_TILES_URL"),
		Attribution: os.Getenv("MAP_TILES_ATTRIBUTION"),
		DarkFilter:  os.Getenv("MAP_TILES_DARK") == "", // a dark tile set: MAP_TILES_DARK=1 (no filter)
	}
	(&api.Server{DB: gdb, Tracker: tracker, Radios: mgr, Tiles: tiles}).Register(mux)
	mux.Handle("/", http.FileServer(http.Dir(webDir)))
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: auth.Service(mux), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.HTTPAddr, "labs", labsURL, "receiver", mgrLocation(lat, lon))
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

func mgrLocation(lat, lon *float64) string {
	if lat == nil {
		return "not set"
	}
	return strconv.FormatFloat(*lat, 'f', 4, 64) + "," + strconv.FormatFloat(*lon, 'f', 4, 64)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
