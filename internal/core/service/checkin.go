// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"log/slog"
	"time"

	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/sdr"
)

// checkInEvery is how often a tool checks in with Labs.
const checkInEvery = 3 * time.Second

// CheckIn keeps a tool checked in with Labs: Labs lists it as running, proxies
// its page, and hands it the radios assigned to it.
type CheckIn struct {
	Labs *labsclient.Client
	Tool labs.Tool
	URL  string // where Labs reaches the tool

	// Radios reports how the tool's radios are doing; nil for a tool without radios.
	Radios func() []sdr.Status
	// Links reports how a connector's links are doing; nil for a tool that is not a connector.
	Links func() *labs.LinkUse
	// Assigned is told, after every check-in, which radios Labs assigns to the tool.
	Assigned func([]labs.AssignedRadio)
	// FirstCheckIn is called once, after the first check-in that reached Labs.
	FirstCheckIn func()
}

// Run checks in now and every few seconds until ctx is done. Labs may start
// after the tool, or restart: Run keeps trying, and logs once while it cannot
// reach Labs.
func (c CheckIn) Run(ctx context.Context) {
	tk := time.NewTicker(checkInEvery)
	defer tk.Stop()
	checkedIn, warned := false, false
	for {
		hb := labs.Heartbeat{Tool: c.Tool, URL: c.URL}
		if c.Radios != nil {
			hb.Radios = c.Radios()
		}
		if c.Links != nil {
			hb.Links = c.Links()
		}
		radios, err := c.Labs.Heartbeat(ctx, hb)
		switch {
		case err != nil && ctx.Err() == nil:
			if !warned {
				slog.Warn("Labs not reachable, retrying", "labs", c.Labs.Base, "err", err)
				warned = true
			}
		case err == nil:
			warned = false
			if !checkedIn {
				checkedIn = true
				c.logFirst(len(radios))
				if c.FirstCheckIn != nil {
					c.FirstCheckIn()
				}
			}
			if c.Assigned != nil {
				c.Assigned(radios)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// leaseRenewEvery is how often a tool renews the leases on its radios.
const leaseRenewEvery = 5 * time.Second

// KeepLeases renews the tool's radio leases until ctx is done. When a lease is
// lost (Labs gave the radio to another tool, or forgot it), drop is told to stop
// using that radio.
func KeepLeases(ctx context.Context, lc *labsclient.Client, drop func(radio string)) {
	lc.RenewLeases(ctx, leaseRenewEvery, func(radio string, err error) {
		slog.Warn("lease lost", "radio", radio, "err", err)
		drop(radio)
	})
}

func (c CheckIn) logFirst(radios int) {
	if c.Radios == nil {
		slog.Info("checked in with Labs", "labs", c.Labs.Base)
		return
	}
	slog.Info("checked in with Labs", "labs", c.Labs.Base, "radios", radios)
}
