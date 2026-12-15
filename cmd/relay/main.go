// SPDX-License-Identifier: AGPL-3.0-or-later

// Command relay runs the Relay, a Diphy Labs tool, as its own service. It reads
// what Labs knows (radios, tools, alerts, what was heard, the Watchlist and the
// Logbook's favorites) and sends it over Bluetooth LE to the displays linked to
// it, Seeed XIAO ESP32 boards (firmware/relay) that show it as a web page on their
// own Wi-Fi. No internet and no network path to Labs needed. It uses no radio.
//
// It needs a Bluetooth adapter: BlueZ over D-Bus on Linux (the container mounts
// the host's system bus), CoreBluetooth when run natively on macOS.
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
	"diphy/internal/core/service"
	"diphy/tools/relay/api"
	"diphy/tools/relay/feed"
	"diphy/tools/relay/link"
	"diphy/tools/relay/model"
)

const holder = "relay"

// tool is how the Relay appears in Labs: with the Logbook and the Watchlist under System.
var tool = labs.Tool{
	ID: holder, Name: "Relay", Group: "Connectors", Path: "/tools/relay/", Icon: "display",
	Summary: "Status, activity and alerts sent over Bluetooth to displays in the shack, no network needed.",
	Uses:    []string{"Bluetooth LE", "Seeed XIAO ESP32"}, Radioless: true,
}

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/relay/web")
	if err != nil {
		return err
	}
	// The displays' firmware, built by firmware/relay (RELAY_DIST); the image carries it.
	fwDir := config.Env("FIRMWARE_DIR", "firmware/relay/dist")

	gdb, err := db.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}

	fd := feed.New(env.LabsURL, holder)
	// RELAY_ALERTS adds event kinds to the alerts, "kind=level,...", or leaves one out with "-kind".
	for _, kv := range strings.Split(os.Getenv("RELAY_ALERTS"), ",") {
		kv = strings.TrimSpace(kv)
		switch k, lv, ok := strings.Cut(kv, "="); {
		case strings.HasPrefix(kv, "-"):
			delete(fd.Alerts, kv[1:])
		case ok && k != "":
			fd.Alerts[k] = lv
		}
	}
	store := api.Store{DB: gdb}
	lc := labsclient.New(env.LabsURL, holder)
	go fd.Run(ctx)

	mgr := link.NewManager(adapter(), fd, store)
	go mgr.Run(ctx)

	rs := &api.Server{DB: gdb, Feed: fd, Manager: mgr, Firmware: fwDir}
	go service.CheckIn{Labs: lc, Tool: tool, URL: env.SelfURL, Links: rs.Links}.Run(ctx) // no radios

	mux := http.NewServeMux()
	rs.Register(mux)
	return service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL)
}
