// SPDX-License-Identifier: AGPL-3.0-or-later

// Command sensors runs the Sensors tool, a Diphy Labs tool, as its own service.
// It checks in with Labs, runs rtl_433 on each radio Labs assigns to it (over
// SoapySDR, so any radio with a SoapySDR module), shows the weather stations,
// tyre sensors, meters and remotes it hears, and keeps their readings.
package main

import (
	"context"
	"net/http"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/service"
	"diphy/tools/sensors/api"
	"diphy/tools/sensors/model"
	"diphy/tools/sensors/receivers"
	"diphy/tools/sensors/track"
)

// tool is how the Sensors tool appears in Labs.
var tool = labs.Tool{
	ID: receivers.Holder, Name: "Sensors", Group: "Decode", Path: "/tools/sensors/", Icon: "sensor",
	Summary: "Weather stations, tyre sensors, meters and remotes, with their readings kept.", Range: "315 / 433 / 868 / 915 MHz",
	Uses: []string{"rtl_433", "RTL-SDR", "HackRF"}, Covers: "433.05M-434.79M",
	RadioSettings: receivers.Settings,
}

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/sensors/web")
	if err != nil {
		return err
	}
	retention := config.EnvInt("READINGS_RETENTION_DAYS", 90)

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

	tracker := track.New(gdb)
	tracker.Emit = lc.Emit
	if err := tracker.Load(); err != nil {
		return err
	}
	stopTracker := service.Start(tracker.Run)

	mgr := receivers.New(ctx, lc, config.Env("RTL_433", "rtl_433"), tracker.Ingest, tracker.DropRadio)
	tracker.Radios = mgr.Decoding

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
	(&api.Server{DB: gdb, Tracker: tracker, Radios: mgr}).Register(mux)
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL); err != nil {
		return err
	}
	mgr.StopAll() // releases every lease, so the radios are free at once
	stopTracker()
	stopEvents()
	return nil
}
