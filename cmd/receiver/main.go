// SPDX-License-Identifier: AGPL-3.0-or-later

// Command receiver runs the Receiver tool, a Diphy Labs tool, as its own service:
// OpenWebRX+ receives and decodes on the radios Labs assigns to it (over
// SoapyRemote), and the tool serves its own page, bridged to OpenWebRX+.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/events"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/sdr"
	"diphy/internal/core/service"
	"diphy/tools/receiver"
	"diphy/tools/receiver/api"
	"diphy/tools/receiver/owrx"
)

// tool is how the Receiver appears in Labs.
var tool = labs.Tool{
	ID: receiver.Holder, Name: "Receiver", Group: "Decode", Path: "/tools/receiver/", Icon: "headphones",
	Summary: "Tune, listen and decode: voice, FT8, APRS, pagers, sensors and more. Save channels to the Logbook, with their decodes and recordings.",
	Range:   "any frequency", Uses: []string{"OpenWebRX+", "RTL-SDR", "HackRF"},
	RadioSettings: owrx.Fields,
}

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/receiver/web")
	if err != nil {
		return err
	}
	proc := &owrx.Process{Bin: config.Env("OPENWEBRX", "openwebrx"), DataDir: config.Env("OWRX_DATA", "/var/lib/openwebrx"),
		EtcDir: config.Env("OWRX_ETC", "/etc/openwebrx"), InitDir: "/owrx-init", Port: config.EnvInt("OWRX_PORT", 8073)}
	if err := proc.Prepare(); err != nil {
		return err
	}
	lat, lon, err := service.ReceiverLocation()
	if err != nil {
		return err
	}
	lc := labsclient.New(env.LabsURL, receiver.Holder)
	mgr := &receiver.Manager{Leases: lc, Proc: proc, DefaultLat: lat, DefaultLon: lon}

	stopEvents := service.Start(lc.RunEvents) // decodes go to the Labs record (the Logbook)
	chans := &receiver.Channels{Emit: lc.Emit, Dir: config.Env("RECORDINGS_DIR", "/var/lib/diphy-receiver/recordings"),
		Fetch: func(ctx context.Context) ([]events.Entity, error) {
			return lc.Entities(ctx, url.Values{"kind": {"channel"}, "source": {"receiver"}, "limit": {"1000"}})
		}}
	chans.MaxBytes = int64(config.EnvInt("RECORDINGS_MAX_MB", 2000)) << 20
	if err := os.MkdirAll(chans.Dir, 0o755); err != nil {
		slog.Warn("recordings not kept", "dir", chans.Dir, "err", err)
		chans.Dir = ""
	} else {
		chans.Clean()
	}
	go chans.Run(ctx)

	decodes := &receiver.Decodes{Emit: lc.Emit}
	books := &receiver.Bookings{Leases: lc, Radios: mgr, Channels: chans, Decodes: decodes, Report: lc.ReportRun,
		Engine: func() receiver.Engine { return &receiver.OwnEngine{Proc: proc, Lat: lat, Lon: lon} }}
	mgr.Busy = books.Busy

	stopProc := service.Start(proc.Run)
	go mgr.Watch(ctx)
	go service.CheckIn{Labs: lc, Tool: tool, URL: env.SelfURL,
		Radios: func() []sdr.Status { return append(mgr.RadioStatuses(), books.RadioStatuses()...) },
		Assigned: func(radios []labs.AssignedRadio) {
			rs, lent := []owrx.Radio{}, []receiver.Lent{}
			for _, r := range radios {
				radio := owrx.Radio{Name: r.Name, Kind: r.Kind, Label: r.Label, Args: r.Args, Settings: r.Settings}
				if r.Booking != nil {
					lent = append(lent, receiver.Lent{Radio: radio, Job: *r.Booking})
				} else {
					rs = append(rs, radio)
				}
			}
			mgr.Sync(rs) // first: it lets go of a radio of the pages that is booked now
			books.Sync(lent)
		}}.Run(ctx)
	go service.KeepLeases(ctx, lc, func(radio string) {
		mgr.Drop(radio)
		books.Drop(radio)
	})

	mux := http.NewServeMux()
	(&api.Server{Radios: mgr, Proc: proc, Decodes: decodes, Channels: chans, Bookings: books}).Register(mux)
	// A short grace: OpenWebRX+ and the radios still have to be stopped and released
	// before the container's stop timeout.
	if err := service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 5*time.Second,
		"labs", env.LabsURL); err != nil {
		return err
	}
	books.Stop()     // what was recorded so far is kept
	stopEvents()     // and reaches the Logbook
	stopProc()       // OpenWebRX+ closes the radios first...
	mgr.ReleaseAll() // ...then they go back to Labs
	return nil
}
