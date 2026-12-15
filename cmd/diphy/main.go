// SPDX-License-Identifier: AGPL-3.0-or-later

// Command diphy runs Diphy Labs: the shell, the tool registry (tools run as their
// own services and check in), radio hosts and the assignment of their radios to
// tools, leases, and the entity/event record. Tool pages are proxied under
// /tools/<id>/. Every path needs someone signed in, or the station's token
// (LABS_TOKEN) for the station's own services. The installer is setup.sh, next
// to docker-compose.yml.
//
//	diphy                         run Labs
//	diphy user set NAME           add a user, or give one a new password (read from the input)
//	diphy user remove NAME        delete a user and sign them out
//	diphy user list               list the users
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"diphy/internal/core/auth"
	"diphy/internal/core/broker"
	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/events"
	"diphy/internal/core/labs"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

func main() {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "user" {
		if err := runUser(ctx, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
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
	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	if err := auth.Migrate(gdb); err != nil {
		return err
	}
	users := &auth.Store{DB: gdb}
	if n, err := users.Count(); err == nil && n == 0 {
		slog.Warn("no one can sign in yet: add a user with ./setup.sh or docker compose exec labs diphy user set NAME")
	}
	evStatus, err := events.Migrate(gdb, cfg.EventsRetentionDays)
	if err != nil {
		return err
	}
	evlog := events.NewLog(gdb, evStatus)
	logCtx, stopLog := context.WithCancel(context.Background())
	defer stopLog()
	logDone := make(chan struct{})
	go func() { evlog.Run(logCtx); close(logDone) }()

	brk := broker.New(gdb)
	if err := brk.Load(); err != nil {
		return err
	}
	lab := &labs.Server{DB: gdb, Broker: brk, Events: evlog, Version: version, Started: time.Now(), Users: users, Installed: labs.InstalledTools(os.Getenv("DIPHY_TOOLS")), Mode: os.Getenv("DIPHY_MODE")}
	mux := http.NewServeMux()
	lab.Register(mux)
	pages(mux, cfg.WebRoot)

	// Radio hosts: the ones listed in RADIO_HOSTS are added once; more can be added in the UI.
	lab.SeedHosts(os.Getenv("RADIO_HOSTS"))
	interval, err := time.ParseDuration(envOr("DISCOVERY_INTERVAL", "20s"))
	if err != nil {
		return err
	}
	go lab.RunDiscovery(ctx, interval)
	go lab.RunWatch(ctx)
	go func() {
		tk := time.NewTicker(time.Hour)
		defer tk.Stop()
		for {
			users.Purge()
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
		}
	}()

	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: labs.Gzip(lab.Guard(mux)), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		slog.Info("Diphy Labs listening", "addr", cfg.HTTPAddr)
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
	stopLog()
	<-logDone
	return nil
}

// pages serves the Labs shell at /, the shared UI kit at /ui/ and the map tools'
// base map at /map/ (tool pages are proxied from the tools' own services under
// /tools/<id>/).
func pages(mux *http.ServeMux, root string) {
	// no-cache: the browser asks again on every load (a 304 when nothing changed), so a page
	// never runs an updated shell against an older UI kit it kept from before.
	dir := func(p string) http.Handler {
		fs := http.FileServer(http.Dir(filepath.Join(root, p)))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			fs.ServeHTTP(w, r)
		})
	}
	mux.Handle("/", dir("shell"))
	mux.Handle("/ui/", http.StripPrefix("/ui/", dir("ui")))
	maps := filepath.Join(root, "map")
	(&labs.Basemap{Dir: maps, Regions: envOr("MAP_REGIONS_DIR", filepath.Join(maps, "regions"))}).Register(mux)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
