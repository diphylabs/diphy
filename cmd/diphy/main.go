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
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata" // the clocks bookings repeat by, whatever the image has

	"diphy/internal/core/auth"
	"diphy/internal/core/broker"
	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/events"
	"diphy/internal/core/labs"
	"diphy/internal/core/service"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "user" {
		// Run by hand, so errors are printed plainly rather than logged.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := runUser(ctx, os.Args[2:])
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	service.Main(run)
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
	stopLog := service.Start(evlog.Run)

	if err := labs.MigrateBookings(gdb); err != nil {
		return err
	}
	brk := broker.New(gdb)
	if err := brk.Load(); err != nil {
		return err
	}
	lab := &labs.Server{DB: gdb, Broker: brk, Events: evlog, Version: version, Started: time.Now(), Users: users, Apps: users, Installed: labs.InstalledTools(os.Getenv("DIPHY_TOOLS"))}
	if err := lab.LoadMCP(); err != nil {
		return err
	}
	mux := http.NewServeMux()
	lab.Register(mux)
	pages(mux, cfg.WebRoot)

	// Radio hosts: the ones listed in RADIO_HOSTS are added once; more can be added in the UI.
	lab.SeedHosts(os.Getenv("RADIO_HOSTS"))
	interval, err := time.ParseDuration(config.Env("DISCOVERY_INTERVAL", "20s"))
	if err != nil {
		return err
	}
	go lab.RunDiscovery(ctx, interval)
	go lab.RunWatch(ctx)
	go lab.RunBookings(ctx)
	go service.Every(ctx, time.Hour, users.Purge) // expired sessions and app tokens

	if err := service.Serve(ctx, cfg.HTTPAddr, labs.Gzip(lab.Guard(mux)), 10*time.Second); err != nil {
		return err
	}
	stopLog()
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
	(&labs.Basemap{Dir: maps, Regions: config.Env("MAP_REGIONS_DIR", filepath.Join(maps, "regions"))}).Register(mux)
}
