// SPDX-License-Identifier: AGPL-3.0-or-later

// Command wildlife runs the Wildlife tool, a Diphy Labs tool, as its own service.
// It checks in with Labs and watches the frequencies of animal radio tags on
// each radio Labs assigns to it (over SoapySDR, so any radio with a SoapySDR
// module): the coded tags of the Motus network on birds, bats and insects, and
// the beacons of tracking collars. It works out which tag each pulse came from
// and keeps every detection.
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
	"diphy/tools/wildlife/api"
	"diphy/tools/wildlife/model"
	"diphy/tools/wildlife/receivers"
	"diphy/tools/wildlife/track"
)

// tool is how the Wildlife tool appears in Labs.
var tool = labs.Tool{
	ID: receivers.Holder, Name: "Wildlife", Group: "Decode", Path: "/tools/wildlife/", Icon: "paw",
	Summary: "Radio tags on birds, bats and animals: Motus coded tags and collar beacons, every detection kept.", Range: "150.1 / 166.38 / 151.5 MHz",
	Uses: []string{"Motus", "RTL-SDR", "HackRF"}, Covers: "150.09M-150.11M",
	RadioSettings: receivers.Settings,
}

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/wildlife/web")
	if err != nil {
		return err
	}
	retention := config.EnvInt("WILDLIFE_RETENTION_DAYS", 365)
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

	mgr := receivers.New(ctx, lc, config.Env("DIPHY_SOAPY", "diphy-soapy"), tracker.Ingest, tracker.DropRadio)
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
