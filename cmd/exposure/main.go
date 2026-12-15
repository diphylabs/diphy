// SPDX-License-Identifier: AGPL-3.0-or-later

// Command exposure runs the Exposure tool, a Diphy Labs tool, as its own service.
// It uses no radio of its own: it reads the cellular bands from the Observatory's
// sweeps, estimates the field around the antenna, compares it with the exposure
// limits (EU, United States, China), keeps the history and raises alerts.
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
	"diphy/tools/exposure/api"
	"diphy/tools/exposure/meter"
	"diphy/tools/exposure/model"
)

const holder = "exposure"

// tool is how the Exposure tool appears in Labs.
var tool = labs.Tool{
	ID: holder, Name: "Exposure", Group: "Monitor", Path: "/tools/exposure/", Icon: "gauge",
	Summary: "Estimated cellular field around the antenna, against the EU, US and Chinese limits.", Range: "700 – 2000 MHz",
	Uses: []string{"Observatory sweeps"}, Radioless: true,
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
	webDir := envOr("WEB_DIR", "tools/exposure/web")
	// The Observatory, through Labs' proxy unless set: wherever it runs, Labs knows it.
	source := envOr("OBSERVATORY_URL", labsURL+"/tools/observatory/")
	retention, _ := strconv.Atoi(envOr("EXPOSURE_RETENTION_DAYS", "90"))

	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	hyper, err := model.Migrate(gdb, retention)
	if err != nil {
		return err
	}
	lc := labsclient.New(labsURL, holder)
	evCtx, stopEvents := context.WithCancel(context.Background())
	defer stopEvents()
	evDone := make(chan struct{})
	go func() { lc.RunEvents(evCtx); close(evDone) }()

	m := meter.New(gdb, source, api.LoadSettings(gdb))
	m.Emit = lc.Emit
	meterCtx, stopMeter := context.WithCancel(ctx)
	defer stopMeter()
	go m.Run(meterCtx)

	// Check in with Labs: it lists the tool as running and proxies its page. No radios.
	go func() {
		tk := time.NewTicker(3 * time.Second)
		defer tk.Stop()
		registered, warned := false, false
		for {
			_, err := lc.Heartbeat(ctx, labs.Heartbeat{Tool: tool, URL: selfURL})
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
	(&api.Server{DB: gdb, Meter: m}).Register(mux)
	mux.Handle("/", http.FileServer(http.Dir(webDir)))
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: auth.Service(mux), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.HTTPAddr, "labs", labsURL, "observatory", source)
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
	stopMeter()
	stopEvents()
	<-evDone
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
