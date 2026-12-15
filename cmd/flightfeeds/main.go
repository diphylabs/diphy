// SPDX-License-Identifier: AGPL-3.0-or-later

// Command flightfeeds runs the Flight trackers connector, a Diphy Labs connector,
// as its own service. It uses no radio: it forwards the aircraft the Aircraft tool
// hears to flight tracking networks, so far Flightradar24 (with fr24feed). Each
// network is the operator's choice and is off until it is turned on in the page.
//
// "flight-feeds fr24feed ARGS" runs fr24feed itself with ARGS, downloading it first if the
// station has not yet: how the station signs up with Flightradar24 (--signup).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"diphy/internal/core/auth"
	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/tools/flightfeeds/api"
	"diphy/tools/flightfeeds/bridge"
	"diphy/tools/flightfeeds/fr24"
	"diphy/tools/flightfeeds/model"
)

const holder = "flight-feeds"

// tool is how the connector appears in Labs.
var tool = labs.Tool{
	ID: holder, Name: "Flight trackers", Group: "Connectors", Path: "/tools/flight-feeds/", Icon: "plane",
	Summary: "Aircraft heard here sent to Flightradar24. FlightAware, ADSBexchange, OpenSky and airplanes.live come next.",
	Uses:    []string{"Aircraft", "fr24feed"}, Radioless: true,
}

func main() {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	if len(os.Args) > 1 && os.Args[1] == "fr24feed" {
		if err := execFR24feed(os.Args[2:]); err != nil {
			slog.Error("fr24feed", "err", err)
			os.Exit(1)
		}
		return
	}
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
	webDir := envOr("WEB_DIR", "tools/flightfeeds/web")
	// Aircraft, through Labs' proxy unless set: wherever it runs, Labs knows it.
	aircraft := envOr("AIRCRAFT_URL", labsURL+"/tools/aircraft/")
	if !strings.HasSuffix(aircraft, "/") {
		aircraft += "/"
	}
	beastAddr := envOr("BEAST_LISTEN", "127.0.0.1:30005")

	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(labsURL, holder)

	br := &bridge.Bridge{Aircraft: aircraft}
	l, err := net.Listen("tcp", beastAddr)
	if err != nil {
		return err
	}
	go func() {
		if err := br.Serve(ctx, l); err != nil {
			slog.Error("bridge stopped", "err", err)
		}
	}()
	feeder := &fr24.Feeder{
		Bin:     os.Getenv("FR24FEED"),
		Dir:     fr24Dir(),
		Monitor: envOr("FR24_MONITOR", "/dev/shm/decoder.txt"),
		Host:    beastAddr,
	}
	srv := &api.Server{DB: gdb, Bridge: br, FR24: feeder, Aircraft: aircraft, Apply: func(st api.Settings) {
		br.SetRadio(st.Radio)
		feeder.Apply(ctx, st.FR24)
	}}
	srv.Start(api.LoadSettings(gdb))

	// Check in with Labs: it lists the connector as running, with how its links are doing, and proxies its page. No radios.
	go func() {
		tk := time.NewTicker(3 * time.Second)
		defer tk.Stop()
		registered, warned := false, false
		for {
			_, err := lc.Heartbeat(ctx, labs.Heartbeat{Tool: tool, URL: selfURL, Links: srv.Links()})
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
					slog.Info("checked in with Labs", "labs", labsURL)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
		}
	}()

	mux := http.NewServeMux()
	srv.Register(mux)
	mux.Handle("/", http.FileServer(http.Dir(webDir)))
	hs := &http.Server{Addr: cfg.HTTPAddr, Handler: auth.Service(mux), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.HTTPAddr, "labs", labsURL, "aircraft", aircraft, "beast", beastAddr)
		errc <- hs.ListenAndServe()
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
	_ = hs.Shutdown(shCtx)
	feeder.Stop()
	return nil
}

func fr24Dir() string { return envOr("FR24_DIR", os.TempDir()+"/fr24feed") }

// execFR24feed replaces this process with fr24feed (FR24FEED, or the one the connector
// downloads), in the GMT it expects.
func execFR24feed(args []string) error {
	bin := os.Getenv("FR24FEED")
	if bin == "" {
		fmt.Fprintf(os.Stderr, "Fetching fr24feed %s from Flightradar24 if this station does not have it yet...\n", fr24.Version)
		var err error
		if bin, err = fr24.Install(context.Background(), fr24Dir()); err != nil {
			return err
		}
	}
	return syscall.Exec(bin, append([]string{bin}, args...), append(os.Environ(), "TZ=GMT"))
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
