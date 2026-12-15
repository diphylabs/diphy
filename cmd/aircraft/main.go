// SPDX-License-Identifier: AGPL-3.0-or-later

// Command aircraft runs the Aircraft tool, a Diphy Labs tool, as its own service.
// It checks in with Labs, runs dump1090-fa on each radio Labs assigns to it (over
// SoapyRemote), shows the aircraft on a live map, and keeps every flight.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"diphy/internal/core/auth"
	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/tools/aircraft/acdb"
	"diphy/tools/aircraft/api"
	"diphy/tools/aircraft/decoder"
	"diphy/tools/aircraft/model"
	"diphy/tools/aircraft/receivers"
	"diphy/tools/aircraft/track"
)

// tool is how the Aircraft tool appears in Labs.
var tool = labs.Tool{
	ID: receivers.Holder, Name: "Aircraft", Group: "Decode", Path: "/tools/aircraft/", Icon: "plane",
	Summary: "ADS-B and Mode S positions on a live map, with every flight kept.", Range: "1090 MHz",
	Uses: []string{"dump1090-fa", "RTL-SDR", "HackRF"}, Covers: "1089M-1091M",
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
	webDir := envOr("WEB_DIR", "tools/aircraft/web")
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

	aircraftDB := acdb.Open(os.Getenv("AIRCRAFT_DB"))
	// ICAO's type designators are fetched by the station, not shipped (AIRCRAFT_TYPES_URL="": never).
	if u, set := os.LookupEnv("AIRCRAFT_TYPES_URL"); !set || u != "" {
		if set {
			acdb.TypesURL = u
		}
		go acdb.KeepTypes(ctx, aircraftDB, envOr("AIRCRAFT_TYPES", filepath.Join(os.TempDir(), "diphy-aircraft", "doc8643.json")))
	}
	tracker := track.New(gdb, aircraftDB)
	tracker.Emit = lc.Emit
	if err := tracker.Load(); err != nil {
		return err
	}
	trackCtx, stopTracker := context.WithCancel(context.Background())
	defer stopTracker()
	trackDone := make(chan struct{})
	go func() { tracker.Run(trackCtx); close(trackDone) }()

	mgr := receivers.New(ctx, lc, envOr("DUMP1090", "dump1090-fa"), tracker.Ingest, tracker.DropRadio)
	mgr.DefaultLat, mgr.DefaultLon = lat, lon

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
