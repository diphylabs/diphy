// SPDX-License-Identifier: AGPL-3.0-or-later

// Command satellites runs the Satellites tool, a Diphy Labs tool, as its own
// service. It predicts the passes of weather and amateur satellites over the
// antenna (SGP4 on their orbital elements), plans which radio records which pass,
// records each one with the Doppler shift taken out (diphy-soapy satrec), and
// decodes it afterwards: pictures with SatDump, or a recording to listen to.
package main

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/maptiles"
	"diphy/internal/core/service"
	"diphy/tools/satellites/api"
	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/elements"
	"diphy/tools/satellites/model"
	"diphy/tools/satellites/receivers"
	"diphy/tools/satellites/record"
)

// tool is how the Satellites tool appears in Labs.
var tool = labs.Tool{
	ID: receivers.Holder, Name: "Satellites", Group: "Decode", Path: "/tools/satellites/", Icon: "satellite",
	Summary: "Weather pictures and recordings from passing satellites, recorded on each predicted pass.", Range: "137 MHz – 1.7 GHz",
	Uses: []string{"SatDump", "SGP4", "RTL-SDR", "HackRF"}, RadioSettings: receivers.Settings,
}

// The element sets fetched by default: CelesTrak's weather, amateur and space
// station groups, then any satellite of the catalogue they lack, by number.
const defaultTLEURLs = "https://celestrak.org/NORAD/elements/gp.php?GROUP=weather&FORMAT=tle," +
	"https://celestrak.org/NORAD/elements/gp.php?GROUP=amateur&FORMAT=tle," +
	"https://celestrak.org/NORAD/elements/gp.php?GROUP=stations&FORMAT=tle," +
	"https://celestrak.org/NORAD/elements/gp.php?CATNR={NORAD}&FORMAT=tle"

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/satellites/web")
	if err != nil {
		return err
	}
	dataDir := config.Env("SATELLITES_DIR", "/var/lib/diphy-satellites")
	retention := config.EnvInt("SATELLITES_RETENTION_DAYS", 365)
	maxGB := config.EnvFloat("SATELLITES_MAX_GB", 50)

	gdb, err := db.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(env.LabsURL, receivers.Holder)
	stopEvents := service.Start(lc.RunEvents)

	book := &catalog.Book{DB: gdb}
	if err := book.Load(); err != nil {
		return err
	}
	els := elements.New(gdb)
	if v, ok := os.LookupEnv("SATELLITES_TLE_URLS"); ok {
		els.URLs = splitList(v) // empty: never fetch (paste or upload instead)
	} else {
		els.URLs = splitList(defaultTLEURLs)
	}
	els.Wanted = func() []int {
		var out []int
		for _, s := range book.All() {
			if !s.Sim() {
				out = append(out, s.Norad)
			}
		}
		return out
	}
	if err := els.Load(config.Env("SATELLITES_BUNDLED_TLE", "/app/elements.tle"), catalog.SimTLEs()); err != nil {
		return err
	}

	store := record.New(gdb, dataDir, config.Env("SATDUMP", "satdump"))
	store.TLEs = els.Text
	store.Emit = lc.Emit
	if err := store.Load(); err != nil {
		return err
	}
	mgr := receivers.New(ctx, lc, config.Env("DIPHY_SOAPY", "diphy-soapy"), store, book, els)
	els.Changed = mgr.Replan
	store.Changed = mgr.Replan

	// Decoding and fetching are not waited for at shutdown: a SatDump run can
	// take minutes, and an unfinished one is decoded again on the next start.
	runCtx, stopRun := context.WithCancel(context.Background())
	defer stopRun()
	go store.Run(runCtx, retention, int64(maxGB*1e9))
	go els.Run(runCtx)
	go mgr.Run(ctx)

	go service.CheckIn{Labs: lc, Tool: tool, URL: env.SelfURL, Radios: mgr.RadioStatuses,
		Assigned: func(radios []labs.AssignedRadio) {
			rs := make([]receivers.Radio, 0, len(radios))
			for _, r := range radios {
				rs = append(rs, receivers.Radio{ID: r.ID, Name: r.Name, Kind: r.Kind, Args: r.Args, Settings: r.Settings})
			}
			mgr.Sync(rs)
		}}.Run(ctx)
	go service.KeepLeases(ctx, lc, mgr.Drop)

	mux := http.NewServeMux()
	srvAPI := &api.Server{DB: gdb, Store: store, Radios: mgr, Catalog: book, Elements: els, Tiles: maptiles.FromEnv()}
	if lat, lon := os.Getenv("RECEIVER_LAT"), os.Getenv("RECEIVER_LON"); lat != "" && lon != "" {
		if st, err := receivers.ParseLocation(lat + "," + lon); err == nil {
			srvAPI.Station = &st
		}
	}
	srvAPI.Register(mux)
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL, "data", dataDir, "fetch", len(els.URLs) > 0); err != nil {
		return err
	}
	mgr.StopAll() // releases every lease, so the radios are free at once
	stopRun()
	stopEvents()
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
