// SPDX-License-Identifier: AGPL-3.0-or-later

// Command satellites runs the Satellites tool, a Diphy Labs tool, as its own
// service. It predicts the passes of weather and amateur satellites over the
// antenna (SGP4 on their orbital elements), plans which radio records which pass,
// records each one with the Doppler shift taken out (diphy-soapy satrec), and
// decodes it afterwards: pictures with SatDump, or a recording to listen to.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"diphy/internal/core/auth"
	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/tools/satellites/api"
	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/elements"
	"diphy/tools/satellites/model"
	"diphy/tools/satellites/receivers"
	"diphy/tools/satellites/record"
)

// tool is how the Satellites tool appears in Labs.
var tool = labs.Tool{
	ID: receivers.Holder, Name: "Satellites", Group: "Decode", Path: "/tools/satellites/", Icon: "satellite",
	Summary: "Weather pictures and recordings from passing satellites, recorded on each predicted pass.", Range: "137 MHz – 1.7 GHz",
	Uses: []string{"SatDump", "SGP4", "RTL-SDR", "HackRF"}, RadioSettings: receivers.Settings,
}

// The element sets fetched by default: CelesTrak's weather, amateur and space
// station groups, then any satellite of the catalogue they lack, by number.
const defaultTLEURLs = "https://celestrak.org/NORAD/elements/gp.php?GROUP=weather&FORMAT=tle," +
	"https://celestrak.org/NORAD/elements/gp.php?GROUP=amateur&FORMAT=tle," +
	"https://celestrak.org/NORAD/elements/gp.php?GROUP=stations&FORMAT=tle," +
	"https://celestrak.org/NORAD/elements/gp.php?CATNR={NORAD}&FORMAT=tle"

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
	webDir := envOr("WEB_DIR", "tools/satellites/web")
	dataDir := envOr("SATELLITES_DIR", "/var/lib/diphy-satellites")
	retention, _ := strconv.Atoi(envOr("SATELLITES_RETENTION_DAYS", "365"))
	maxGB, _ := strconv.ParseFloat(envOr("SATELLITES_MAX_GB", "50"), 64)

	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(labsURL, receivers.Holder)
	evCtx, stopEvents := context.WithCancel(context.Background())
	defer stopEvents()
	evDone := make(chan struct{})
	go func() { lc.RunEvents(evCtx); close(evDone) }()

	book := &catalog.Book{DB: gdb}
	if err := book.Load(); err != nil {
		return err
	}
	els := elements.New(gdb)
	if v, ok := os.LookupEnv("SATELLITES_TLE_URLS"); ok {
		els.URLs = splitList(v) // empty: never fetch (paste or upload instead)
	} else {
		els.URLs = splitList(defaultTLEURLs)
	}
	els.Wanted = func() []int {
		var out []int
		for _, s := range book.All() {
			if !s.Sim() {
				out = append(out, s.Norad)
			}
		}
		return out
	}
	if err := els.Load(envOr("SATELLITES_BUNDLED_TLE", "/app/elements.tle"), catalog.SimTLEs()); err != nil {
		return err
	}

	store := record.New(gdb, dataDir, envOr("SATDUMP", "satdump"))
	store.TLEs = els.Text
	store.Emit = lc.Emit
	if err := store.Load(); err != nil {
		return err
	}
	mgr := receivers.New(ctx, lc, envOr("DIPHY_SOAPY", "diphy-soapy"), store, book, els)
	els.Changed = mgr.Replan
	store.Changed = mgr.Replan

	runCtx, stopRun := context.WithCancel(context.Background())
	defer stopRun()
	go store.Run(runCtx, retention, int64(maxGB*1e9))
	go els.Run(runCtx)
	go mgr.Run(ctx)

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
		DarkFilter:  os.Getenv("MAP_TILES_DARK") == "",
	}
	srvAPI := &api.Server{DB: gdb, Store: store, Radios: mgr, Catalog: book, Elements: els, Tiles: tiles}
	if lat, lon := os.Getenv("RECEIVER_LAT"), os.Getenv("RECEIVER_LON"); lat != "" && lon != "" {
		if st, err := receivers.ParseLocation(lat + "," + lon); err == nil {
			srvAPI.Station = &st
		}
	}
	srvAPI.Register(mux)
	mux.Handle("/", http.FileServer(http.Dir(webDir)))
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: auth.Service(mux), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.HTTPAddr, "labs", labsURL, "data", dataDir, "fetch", len(els.URLs) > 0)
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
	stopRun()
	stopEvents()
	<-evDone
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
