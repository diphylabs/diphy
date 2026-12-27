// SPDX-License-Identifier: AGPL-3.0-or-later

// Command observatory runs the Observatory, a Diphy Labs tool, as its own service.
// It checks in with Labs, sweeps the radios Labs assigns to it (over SoapyRemote)
// and serves its page and API: a spectrum analyser of the whole range. With
// OBSERVATORY_SIGNALS=on it also tracks, identifies and stores the signals it
// detects and logs them to the Labs record.
//
//	observatory                        run the service
//	observatory agent                  run scanners on this machine and stream them to an Observatory
//	observatory prune-noise [-apply]   report (or delete) stored signals that are only noise
//	observatory score [-truth F]       check stored signals against known emitters and spurs
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/service"
	"diphy/tools/observatory/api"
	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
	"diphy/tools/observatory/recordings"
	"diphy/tools/observatory/scan"
	"diphy/tools/observatory/spectrum"
)

func main() {
	service.Main(func(ctx context.Context) error {
		if len(os.Args) > 1 {
			switch os.Args[1] {
			case "agent":
				return runAgent(ctx, os.Args[2:])
			case "prune-noise":
				return pruneNoise(ctx, os.Args[2:])
			case "score":
				return score(ctx, os.Args[2:])
			}
		}
		return runServer(ctx)
	})
}

func runServer(ctx context.Context) error {
	env, err := service.Load("tools/observatory/web")
	if err != nil {
		return err
	}
	cfg := env.Config

	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(env.LabsURL, scan.Holder)
	stopEvents := service.Start(lc.RunEvents)

	store := spectrum.NewStore()
	tracker := detect.NewTracker(gdb, cfg)
	mgr := scan.NewManager(ctx, lc, store, cfg)
	store.Threshold = mgr.Threshold
	store.PFA = cfg.PFA

	// Signals: tracked and stored here, unless switched off (then the Observatory
	// only shows the spectrum). Only the ones someone picked go to the Logbook.
	trackCtx, stopTracker := context.WithCancel(context.Background())
	defer stopTracker()
	trackDone := make(chan struct{})
	identifier := scan.NewIdentifier(mgr, tracker, cfg.IdentifyInterval)
	identifier.Recordings = newRecordings()
	bandUnlogged := func(string) {} // the band activity, told when a band leaves the Logbook
	if cfg.Signals {
		if err := tracker.Load(); err != nil {
			return fmt.Errorf("load signals: %w", err)
		}
		// Signals are followed inside the locked bands, and in the bands, channels and signals in the Logbook.
		if err := api.SyncLocks(gdb, tracker); err != nil {
			return fmt.Errorf("load the locked bands: %w", err)
		}
		tracker.DeviceID = mgr.DeviceID
		bands := newBandActivity(loggedBands(lc.Entities), tracker, lc.Emit)
		bandUnlogged = bands.unlogged
		go bands.run(trackCtx)
		// Channels saved from the Receiver are heard here too, when a signal is on the air in them.
		go (&channelActivity{fetch: savedChannels(lc.Entities), tr: tracker, emit: lc.Emit}).run(trackCtx)
		// Signals in the Logbook are reported while they stay on the air.
		go heardLogged(trackCtx, tracker, lc.Emit)
		// IQ kept goes on the signal's entry, and on the band's when a watch on a band asked for it.
		identifier.Recorded = func(s model.Signal, in recordings.Info, what scan.Ask) {
			if s.Logged {
				lc.Emit(recordingEvent(s, in, what.Watch))
			}
			if what.Band != nil {
				if ev, ok := bands.recording(s, in, what.Watch, *what.Band); ok {
					lc.Emit(ev)
				}
			}
		}
		identifier.RecordedBand = func(band [2]float64, name string, in recordings.Info, watch uint) {
			if ev, ok := bands.whole(band, name, in, watch); ok {
				lc.Emit(ev)
			}
		}
		var rec *watchRecorder
		if identifier.Recordings.Enabled() {
			rec = newWatchRecorder(lc.RecordRules, identifier.Record, func() []detect.LiveSignal { l, _ := tracker.Live(); return l })
			rec.whole = func(watch uint, band [2]float64) error {
				_, err := identifier.RecordBand(trackCtx, band, bands.name(band), watch)
				return err
			}
			go rec.run(trackCtx)
		}
		tracker.Emit = func(kind string, s model.Signal, at time.Time) {
			if s.Logged || kind == "signal.unlogged" {
				lc.Emit(signalEvent(kind, s, at))
			}
			if kind == "signal.new" || kind == "signal.active" {
				bands.signal(kind, s, at) // reported on the logged bands it is in, whatever it is
				if rec != nil {
					rec.signal(kind, s, at) // recorded for the watches that record it
				}
			}
		}
		tracker.Revisit = mgr.Revisit
		store.OnFrame = tracker.HandleFrame
		go func() { tracker.Run(trackCtx); close(trackDone) }()
	} else {
		close(trackDone)
		slog.Info("signals off: the Observatory shows the spectrum only (OBSERVATORY_SIGNALS=on to track signals and pick some for the Logbook)")
	}

	go service.CheckIn{Labs: lc, Tool: tool, URL: env.SelfURL, Radios: mgr.RadioStatuses,
		// Local scanners (the simulator) need Labs for their device ids.
		FirstCheckIn: func() {
			if err := addLocalScanners(mgr, cfg); err != nil {
				slog.Error("local scanners", "err", err)
			}
		},
		Assigned: func(radios []labs.AssignedRadio) {
			ar := make([]scan.AssignedRadio, 0, len(radios))
			for _, r := range radios {
				ar = append(ar, scan.AssignedRadio{ID: r.ID, Name: r.Name, Kind: r.Kind, Args: r.Args, Settings: r.Settings})
			}
			mgr.SyncAssigned(ar)
		}}.Run(ctx)
	go service.KeepLeases(ctx, lc, mgr.DropRadio)
	go service.Every(ctx, time.Hour, func() { model.Purge(gdb, cfg.RetentionDays) })

	if cfg.Signals {
		go identifier.Run(ctx)
	}

	mux := http.NewServeMux()
	obs := (&api.Server{DB: gdb, Cfg: cfg, Store: store, Tracker: tracker, Scan: mgr, Ident: identifier,
		Recordings: identifier.Recordings, Emit: lc.Emit, BandUnlogged: bandUnlogged}).Handler()
	mux.Handle("/api/", obs)
	mux.Handle("GET /ws", obs)
	// The page, with a copy of the UI kit for standalone use.
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL); err != nil {
		return err
	}
	mgr.StopAll() // releases every lease, so the radios are free at once
	stopTracker()
	<-trackDone
	stopEvents()
	return nil
}

// addLocalScanners starts the scanners from the config file (normally only the
// simulator: real radios come from Labs).
func addLocalScanners(mgr *scan.Manager, cfg config.Config) error {
	scanners, err := config.LoadScanners(cfg.ScannersFile)
	if err != nil {
		slog.Info("no local scanners", "file", cfg.ScannersFile, "err", err)
		return nil
	}
	for _, sc := range scanners {
		if !sc.Enabled {
			continue
		}
		if err := mgr.AddLocal(sc); err != nil {
			return err
		}
		slog.Info("local scanner registered", "name", sc.Name, "driver", sc.Driver)
	}
	return nil
}

// tool is how the Observatory appears in Labs.
var tool = labs.Tool{
	ID: scan.Holder, Name: "Observatory", Group: "Observe", Path: "/tools/observatory/", Icon: "spiral",
	Summary:       "Sweeps the spectrum its radios are set to and shows how it looks over time.",
	Uses:          []string{"RTL-SDR", "HackRF"},
	RadioSettings: scan.RadioSettings,
}

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"
