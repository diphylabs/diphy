// SPDX-License-Identifier: AGPL-3.0-or-later

// Command vesselfeeds runs the Vessel trackers connector, a Diphy Labs connector, as
// its own service. It uses no radio: it forwards the AIS sentences the Vessels
// tool hears to vessel tracking networks (MarineTraffic, VesselFinder, AISHub) over
// UDP. Each network is the operator's choice and is off until it is turned on in
// the page with the host and port that network gave the station.
package main

import (
	"context"
	"net/http"
	"strings"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/service"
	"diphy/tools/vesselfeeds/api"
	"diphy/tools/vesselfeeds/model"
	"diphy/tools/vesselfeeds/relay"
)

const holder = "vessel-feeds"

// tool is how the connector appears in Labs.
var tool = labs.Tool{
	ID: holder, Name: "Vessel trackers", Group: "Connectors", Path: "/tools/vessel-feeds/", Icon: "ship",
	Summary: "Vessels heard here sent to MarineTraffic, VesselFinder and AISHub.",
	Uses:    []string{"Vessels", "NMEA over UDP"}, Radioless: true,
}

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/vesselfeeds/web")
	if err != nil {
		return err
	}
	// Vessels, through Labs' proxy unless set: wherever it runs, Labs knows it.
	vessels := config.Env("VESSELS_URL", env.LabsURL+"/tools/vessels/")
	if !strings.HasSuffix(vessels, "/") {
		vessels += "/"
	}

	gdb, err := db.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(env.LabsURL, holder)

	rl := &relay.Relay{Vessels: vessels}
	srv := &api.Server{DB: gdb, Relay: rl, Vessels: vessels, Apply: func(st api.Settings) {
		rl.Apply(st.Radio, st.Networks)
	}}
	srv.Start(api.LoadSettings(gdb))
	stopRelay := service.Start(rl.Run)

	go service.CheckIn{Labs: lc, Tool: tool, URL: env.SelfURL, Links: srv.Links}.Run(ctx) // no radios

	mux := http.NewServeMux()
	srv.Register(mux)
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL, "vessels", vessels); err != nil {
		return err
	}
	stopRelay()
	return nil
}
