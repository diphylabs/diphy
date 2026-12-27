// SPDX-License-Identifier: AGPL-3.0-or-later

// Command aircraft runs the Aircraft tool, a Diphy Labs tool, as its own service.
// It checks in with Labs, runs dump1090-fa on each radio Labs assigns to it (over
// SoapyRemote), shows the aircraft on a live map, and keeps every flight.
package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/geo"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/maptiles"
	"diphy/internal/core/service"
	"diphy/tools/aircraft/acdb"
	"diphy/tools/aircraft/api"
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

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/aircraft/web")
	if err != nil {
		return err
	}
	retention := config.EnvInt("POSITIONS_RETENTION_DAYS", 14)
	lat, lon, err := service.ReceiverLocation()
	if err != nil {
		return err
	}

	gdb, err := db.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	hyper, err := model.Migrate(gdb, retention)
	if err != nil {
		return err
	}
	lc := labsclient.New(env.LabsURL, receivers.Holder)
	stopEvents := service.Start(lc.RunEvents)

	aircraftDB := acdb.Open(os.Getenv("AIRCRAFT_DB"))
	// ICAO's type designators are fetched by the station, not shipped (AIRCRAFT_TYPES_URL="": never).
	if u, set := os.LookupEnv("AIRCRAFT_TYPES_URL"); !set || u != "" {
		if set {
			acdb.TypesURL = u
		}
		go acdb.KeepTypes(ctx, aircraftDB, config.Env("AIRCRAFT_TYPES", filepath.Join(os.TempDir(), "diphy-aircraft", "doc8643.json")))
	}
	tracker := track.New(gdb, aircraftDB)
	tracker.Emit = lc.Emit
	if err := tracker.Load(); err != nil {
		return err
	}
	stopTracker := service.Start(tracker.Run)

	mgr := receivers.New(ctx, lc, config.Env("DUMP1090", "dump1090-fa"), tracker.Ingest, tracker.DropRadio)
	mgr.DefaultLat, mgr.DefaultLon = lat, lon

	go service.CheckIn{Labs: lc, Tool: tool, URL: env.SelfURL, Radios: mgr.RadioStatuses,
		Assigned: func(radios []labs.AssignedRadio) {
			rs := make([]receivers.Radio, 0, len(radios))
			for _, r := range radios {
				rs = append(rs, receivers.Radio{ID: r.ID, Name: r.Name, Kind: r.Kind, Args: r.Args, Settings: r.Settings})
			}
			mgr.Sync(rs)
		}}.Run(ctx)
	go service.KeepLeases(ctx, lc, mgr.Drop)
	if !hyper { // TimescaleDB drops old chunks itself; plain PostgreSQL needs a purge
		go service.Every(ctx, time.Hour, func() { model.Purge(gdb, retention) })
	}

	mux := http.NewServeMux()
	(&api.Server{DB: gdb, Tracker: tracker, Radios: mgr, Tiles: maptiles.FromEnv(), PositionDays: retention}).Register(mux)
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL, "receiver", geo.FormatLocation(lat, lon)); err != nil {
		return err
	}
	mgr.StopAll() // releases every lease, so the radios are free at once
	stopTracker()
	stopEvents()
	return nil
}
