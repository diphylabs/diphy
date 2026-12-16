// SPDX-License-Identifier: AGPL-3.0-or-later

// Command aircraftfeeds runs the Aircraft trackers connector, a Diphy Labs connector,
// as its own service. It uses no radio: it forwards the aircraft the Aircraft tool
// hears to aircraft tracking networks, so far Flightradar24 (with fr24feed). Each
// network is the operator's choice and is off until it is turned on in the page.
//
// "aircraft-feeds fr24feed ARGS" runs fr24feed itself with ARGS, downloading it first if the
// station has not yet: how the station signs up with Flightradar24 (--signup).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/service"
	"diphy/tools/aircraftfeeds/api"
	"diphy/tools/aircraftfeeds/bridge"
	"diphy/tools/aircraftfeeds/fr24"
	"diphy/tools/aircraftfeeds/model"
)

const holder = "aircraft-feeds"

// tool is how the connector appears in Labs.
var tool = labs.Tool{
	ID: holder, Name: "Aircraft trackers", Group: "Connectors", Path: "/tools/aircraft-feeds/", Icon: "plane",
	Summary: "Aircraft heard here sent to Flightradar24. FlightAware, ADSBexchange, OpenSky and airplanes.live come next.",
	Uses:    []string{"Aircraft", "fr24feed"}, Radioless: true,
}

func main() {
	// "aircraftfeeds fr24feed ..." is how the connector starts the feeder: this
	// process becomes fr24feed.
	if len(os.Args) > 1 && os.Args[1] == "fr24feed" {
		service.SetupLogging()
		if err := execFR24feed(os.Args[2:]); err != nil {
			slog.Error("fr24feed", "err", err)
			os.Exit(1)
		}
		return
	}
	service.Main(run)
}

func run(ctx context.Context) error {
	env, err := service.Load("tools/aircraftfeeds/web")
	if err != nil {
		return err
	}
	// Aircraft, through Labs' proxy unless set: wherever it runs, Labs knows it.
	aircraft := config.Env("AIRCRAFT_URL", env.LabsURL+"/tools/aircraft/")
	if !strings.HasSuffix(aircraft, "/") {
		aircraft += "/"
	}
	beastAddr := config.Env("BEAST_LISTEN", "127.0.0.1:30005")

	gdb, err := db.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(env.LabsURL, holder)

	br := &bridge.Bridge{Aircraft: aircraft}
	l, err := net.Listen("tcp", beastAddr)
	if err != nil {
		return err
	}
	go func() {
		if err := br.Serve(ctx, l); err != nil {
			slog.Error("bridge stopped", "err", err)
		}
	}()
	feeder := &fr24.Feeder{
		Bin:     os.Getenv("FR24FEED"),
		Dir:     fr24Dir(),
		Monitor: config.Env("FR24_MONITOR", "/dev/shm/decoder.txt"),
		Host:    beastAddr,
	}
	srv := &api.Server{DB: gdb, Bridge: br, FR24: feeder, Aircraft: aircraft, Apply: func(st api.Settings) {
		br.SetRadio(st.Radio)
		feeder.Apply(ctx, st.FR24)
	}}
	srv.Start(api.LoadSettings(gdb))

	go service.CheckIn{Labs: lc, Tool: tool, URL: env.SelfURL, Links: srv.Links}.Run(ctx) // no radios

	mux := http.NewServeMux()
	srv.Register(mux)
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL, "aircraft", aircraft, "beast", beastAddr); err != nil {
		return err
	}
	feeder.Stop()
	return nil
}

func fr24Dir() string { return config.Env("FR24_DIR", os.TempDir()+"/fr24feed") }

// execFR24feed replaces this process with fr24feed (FR24FEED, or the one the connector
// downloads), in the GMT it expects.
func execFR24feed(args []string) error {
	bin := os.Getenv("FR24FEED")
	if bin == "" {
		fmt.Fprintf(os.Stderr, "Fetching fr24feed %s from Flightradar24 if this station does not have it yet...\n", fr24.Version)
		var err error
		if bin, err = fr24.Install(context.Background(), fr24Dir()); err != nil {
			return err
		}
	}
	return syscall.Exec(bin, append([]string{bin}, args...), append(os.Environ(), "TZ=GMT"))
}
