// SPDX-License-Identifier: AGPL-3.0-or-later

// Command science runs the Science tool, a Diphy Labs tool, as its own service.
// It checks in with Labs and runs a measurement on each radio Labs assigns to
// it (over SoapySDR, so any radio with a SoapySDR module): the 21 cm hydrogen
// line, meteor echoes of a distant transmitter, or the Doppler shift of carriers
// heard over the ionosphere. Measurements are kept over time.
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
	"diphy/tools/science/api"
	"diphy/tools/science/measure"
	"diphy/tools/science/model"
	"diphy/tools/science/receivers"
	"diphy/tools/science/record"
)

// tool is how the Science tool appears in Labs.
var tool = labs.Tool{
	ID: receivers.Holder, Name: "Science", Group: "Analyse", Path: "/tools/science/", Icon: "dish",
	Summary: "Hydrogen line, meteor echoes and the ionosphere, measured over time.", Range: "HF – 1420 MHz",
	Uses: []string{"astropy", "RTL-SDR", "HackRF"}, RadioSettings: receivers.Settings,
}

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/science/web")
	if err != nil {
		return err
	}
	retention := config.EnvInt("SCIENCE_RETENTION_DAYS", 365)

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

	rec := record.New(gdb)
	rec.Emit = lc.Emit
	if err := rec.Load(); err != nil {
		return err
	}
	stopRec := service.Start(rec.Run)

	sink := measure.Sink{Spectrum: rec.Spectrum, Echo: rec.Echo, Carriers: rec.Carriers, Progress: rec.Progress}
	mgr := receivers.New(ctx, lc, config.Env("DIPHY_SOAPY", "diphy-soapy"), sink, rec.DropRadio)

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
	(&api.Server{DB: gdb, Recorder: rec, Radios: mgr}).Register(mux)
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL); err != nil {
		return err
	}
	mgr.StopAll() // releases every lease, so the radios are free at once
	stopRec()
	stopEvents()
	return nil
}
