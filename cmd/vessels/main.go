// SPDX-License-Identifier: AGPL-3.0-or-later

// Command vessels runs the Vessels tool, a Diphy Labs tool, as its own service.
// It checks in with Labs, runs AIS-catcher on each radio Labs assigns to it (over
// SoapyRemote), shows ships on a live map, and keeps every passage.
package main

import (
	"context"
	"net/http"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/geo"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/maptiles"
	"diphy/internal/core/service"
	"diphy/tools/vessels/api"
	"diphy/tools/vessels/decoder"
	"diphy/tools/vessels/model"
	"diphy/tools/vessels/nmea"
	"diphy/tools/vessels/receivers"
	"diphy/tools/vessels/track"
)

// tool is how the Vessels tool appears in Labs.
var tool = labs.Tool{
	ID: receivers.Holder, Name: "Vessels", Group: "Decode", Path: "/tools/vessels/", Icon: "ship",
	Summary: "AIS ship positions and voyage data on a live map, with every passage kept.", Range: "161.975 / 162.025 MHz",
	Uses: []string{"AIS-catcher", "RTL-SDR", "HackRF"}, Covers: "161.9M-162.1M",
	RadioSettings: receivers.Settings,
}

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/vessels/web")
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

	tracker := track.New(gdb)
	tracker.Emit = lc.Emit
	if err := tracker.Load(); err != nil {
		return err
	}
	stopTracker := service.Start(tracker.Run)

	// Every message goes to the live picture, and its sentences to the vessel trackers' stream.
	hub := &nmea.Hub{}
	onMsg := func(c decoder.Config, m decoder.Message) {
		tracker.Ingest(c, m)
		if !decoder.Simulated(c.Kind) {
			hub.Publish(c.Name, m.NMEA)
		}
	}
	onDrop := func(name string) {
		tracker.DropRadio(name)
		hub.Close(name)
	}
	mgr := receivers.New(ctx, lc, config.Env("AIS_CATCHER", "AIS-catcher"), onMsg, onDrop)
	mgr.DefaultLat, mgr.DefaultLon = lat, lon
	tracker.Receivers = mgr.Receivers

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
	(&api.Server{DB: gdb, Tracker: tracker, Radios: mgr, NMEA: hub, Tiles: maptiles.FromEnv(), PositionDays: retention}).Register(mux)
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL, "receiver", geo.FormatLocation(lat, lon)); err != nil {
		return err
	}
	mgr.StopAll() // releases every lease, so the radios are free at once
	stopTracker()
	stopEvents()
	return nil
}
