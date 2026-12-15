// SPDX-License-Identifier: AGPL-3.0-or-later

// Command exposure runs the Exposure tool, a Diphy Labs tool, as its own service.
// It uses no radio of its own: it reads the cellular bands from the Observatory's
// sweeps, estimates the field around the antenna, compares it with the exposure
// limits (EU, United States, China), keeps the history and raises alerts.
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

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/exposure/web")
	if err != nil {
		return err
	}
	// The Observatory, through Labs' proxy unless set: wherever it runs, Labs knows it.
	source := config.Env("OBSERVATORY_URL", env.LabsURL+"/tools/observatory/")
	retention := config.EnvInt("EXPOSURE_RETENTION_DAYS", 90)

	gdb, err := db.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	hyper, err := model.Migrate(gdb, retention)
	if err != nil {
		return err
	}
	lc := labsclient.New(env.LabsURL, holder)
	stopEvents := service.Start(lc.RunEvents)

	m := meter.New(gdb, source, api.LoadSettings(gdb))
	m.Emit = lc.Emit
	stopMeter := service.Start(m.Run)

	go service.CheckIn{Labs: lc, Tool: tool, URL: env.SelfURL}.Run(ctx) // no radios
	if !hyper {                                                         // TimescaleDB drops old chunks itself; plain PostgreSQL needs a purge
		go service.Every(ctx, time.Hour, func() { model.Purge(gdb, retention) })
	}

	mux := http.NewServeMux()
	(&api.Server{DB: gdb, Meter: m}).Register(mux)
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL, "observatory", source); err != nil {
		return err
	}
	stopMeter()
	stopEvents()
	return nil
}
