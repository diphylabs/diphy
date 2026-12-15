// SPDX-License-Identifier: AGPL-3.0-or-later

// Command relay runs the Relay, a Diphy Labs tool, as its own service. It reads
// what Labs knows (radios, tools, alerts, what was heard, the Watchlist and the
// Logbook's favorites) and sends it over Bluetooth LE to the displays linked to
// it, Seeed XIAO ESP32 boards (firmware/relay) that show it as a web page on their
// own Wi-Fi. No internet and no network path to Labs needed. It uses no radio.
//
// It needs a Bluetooth adapter: BlueZ over D-Bus on Linux (the container mounts
// the host's system bus), CoreBluetooth when run natively on macOS.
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
	"diphy/tools/relay/api"
	"diphy/tools/relay/feed"
	"diphy/tools/relay/link"
	"diphy/tools/relay/model"
)

const holder = "relay"

// tool is how the Relay appears in Labs: with the Logbook and the Watchlist under System.
var tool = labs.Tool{
	ID: holder, Name: "Relay", Group: "Connectors", Path: "/tools/relay/", Icon: "display",
	Summary: "Status, activity and alerts sent over Bluetooth to displays in the shack, no network needed.",
	Uses:    []string{"Bluetooth LE", "Seeed XIAO ESP32"}, Radioless: true,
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
	webDir := envOr("WEB_DIR", "tools/relay/web")
	// The displays' firmware, built by firmware/relay (RELAY_DIST); the image carries it.
	fwDir := envOr("FIRMWARE_DIR", "firmware/relay/dist")

	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}

	fd := feed.New(labsURL, holder)
	// RELAY_ALERTS adds event kinds to the alerts, "kind=level,...", or leaves one out with "-kind".
	for _, kv := range strings.Split(os.Getenv("RELAY_ALERTS"), ",") {
		kv = strings.TrimSpace(kv)
		switch k, lv, ok := strings.Cut(kv, "="); {
		case strings.HasPrefix(kv, "-"):
			delete(fd.Alerts, kv[1:])
		case ok && k != "":
			fd.Alerts[k] = lv
		}
	}
	store := api.Store{DB: gdb}
	lc := labsclient.New(labsURL, holder)
	go fd.Run(ctx)

	mgr := link.NewManager(adapter(), fd, store)
	go mgr.Run(ctx)

	rs := &api.Server{DB: gdb, Feed: fd, Manager: mgr, Firmware: fwDir}
	go func() {
		tk := time.NewTicker(3 * time.Second)
		defer tk.Stop()
		registered, warned := false, false
		for {
			_, err := lc.Heartbeat(ctx, labs.Heartbeat{Tool: tool, URL: selfURL, Links: rs.Links()})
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
	rs.Register(mux)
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
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
