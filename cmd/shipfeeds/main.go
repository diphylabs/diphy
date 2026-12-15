// SPDX-License-Identifier: AGPL-3.0-or-later

// Command shipfeeds runs the Vessel trackers connector, a Diphy Labs connector, as
// its own service. It uses no radio: it forwards the AIS sentences the Vessels
// tool hears to ship tracking networks (MarineTraffic, VesselFinder, AISHub) over
// UDP. Each network is the operator's choice and is off until it is turned on in
// the page with the host and port that network gave the station.
package main

import (
	"context"
	"errors"
	"log/slog"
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
	"diphy/tools/shipfeeds/api"
	"diphy/tools/shipfeeds/model"
	"diphy/tools/shipfeeds/relay"
)

const holder = "ship-feeds"

// tool is how the connector appears in Labs.
var tool = labs.Tool{
	ID: holder, Name: "Vessel trackers", Group: "Connectors", Path: "/tools/ship-feeds/", Icon: "ship",
	Summary: "Ships heard here sent to MarineTraffic, VesselFinder and AISHub.",
	Uses:    []string{"Vessels", "NMEA over UDP"}, Radioless: true,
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
	webDir := envOr("WEB_DIR", "tools/shipfeeds/web")
	// Vessels, through Labs' proxy unless set: wherever it runs, Labs knows it.
	vessels := envOr("VESSELS_URL", labsURL+"/tools/vessels/")
	if !strings.HasSuffix(vessels, "/") {
		vessels += "/"
	}

	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(labsURL, holder)

	rl := &relay.Relay{Vessels: vessels}
	srv := &api.Server{DB: gdb, Relay: rl, Vessels: vessels, Apply: func(st api.Settings) {
		rl.Apply(st.Radio, st.Networks)
	}}
	srv.Start(api.LoadSettings(gdb))
	relayDone := make(chan struct{})
	go func() { rl.Run(ctx); close(relayDone) }()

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
		slog.Info("listening", "addr", cfg.HTTPAddr, "labs", labsURL, "vessels", vessels)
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
	<-relayDone
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
