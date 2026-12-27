// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"diphy/internal/core/auth"
	"diphy/internal/core/config"
	"diphy/internal/core/sdr"
	"diphy/tools/observatory/api"
)

// runAgent runs the scanners of this machine and streams their sweeps to an
// Observatory (observatory agent).
func runAgent(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	server := fs.String("server", config.Env("OBSERVATORY_URL", "http://localhost:8080/tools/observatory"), "Observatory URL (through Labs: http://host:8080/tools/observatory)")
	token := fs.String("token", auth.Token(), "the station's token (LABS_TOKEN in the station's .env)")
	file := fs.String("config", config.Env("SCANNERS_FILE", "config/scanners.yaml"), "scanner definitions")
	only := fs.String("scanners", "", "comma-separated scanner names to run (default: all enabled)")
	_ = fs.Parse(args)

	all, err := config.LoadScanners(*file)
	if err != nil {
		return err
	}
	pick := map[string]bool{}
	for _, n := range strings.Split(*only, ",") {
		if n = strings.TrimSpace(n); n != "" {
			pick[n] = true
		}
	}
	var scanners []config.Scanner
	for _, sc := range all {
		if (len(pick) == 0 && sc.Enabled) || pick[sc.Name] {
			scanners = append(scanners, sc)
		}
	}
	if len(scanners) == 0 {
		return errors.New("no scanners selected (enable some in the config or use -scanners)")
	}

	if *token == "" {
		return errors.New("the agent needs the station's token: set LABS_TOKEN, or give -token")
	}
	u, err := url.Parse(*server)
	if err != nil {
		return err
	}
	u.Scheme = map[string]string{"https": "wss", "wss": "wss"}[u.Scheme]
	if u.Scheme == "" {
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/ingest"

	events := make(chan api.IngestMessage, 4096)
	var runners []*sdr.Runner
	byName := map[string]*sdr.Runner{}
	for _, sc := range scanners {
		r := sdr.NewRunner(sc, func(ev sdr.Event) {
			m := api.IngestMessage{Type: "row", Scanner: ev.Scanner, Segment: ev.Segment, Row: ev.Row}
			if ev.End {
				m.Type, m.Row = "end", nil
			} else {
				api.EncodeRowForWire(ev.Row)
			}
			select {
			case events <- m:
			default: // server unreachable or slow: drop rather than stall the SDR tool
			}
		})
		r.Start(ctx)
		runners = append(runners, r)
		byName[sc.Name] = r
		slog.Info("agent scanner started", "name", sc.Name, "driver", sc.Driver)
	}
	defer func() {
		for _, r := range runners {
			r.Stop()
		}
	}()

	for ctx.Err() == nil {
		if err := agentSession(ctx, u.String(), *token, scanners, runners, byName, events); err != nil && ctx.Err() == nil {
			slog.Warn("agent connection lost", "server", u.String(), "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
	}
	return nil
}

func agentSession(ctx context.Context, wsURL, token string, scanners []config.Scanner, runners []*sdr.Runner,
	byName map[string]*sdr.Runner, events chan api.IngestMessage) error {
	hdr := http.Header{}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second, EnableCompression: true}
	conn, _, err := dialer.DialContext(ctx, wsURL, hdr)
	if err != nil {
		return err
	}
	defer conn.Close()
	slog.Info("agent connected", "server", wsURL)
	if err := conn.WriteJSON(api.IngestMessage{Type: "hello", Scanners: scanners}); err != nil {
		return err
	}
	// Drain anything queued while disconnected: it is stale.
	for len(events) > 0 {
		<-events
	}
	// Capture requests from the server: record and analyse here, where the radio is.
	results := make(chan api.IngestMessage, 16)
	readErr := make(chan error, 1)
	go func() {
		for {
			var m api.IngestMessage
			if err := conn.ReadJSON(&m); err != nil {
				readErr <- err
				return
			}
			if m.Type != "capture" {
				continue
			}
			go func() {
				res := api.IngestMessage{Type: "iqresult", ID: m.ID}
				r := byName[m.Scanner]
				if r == nil {
					res.Error = "agent has no scanner " + m.Scanner
				} else {
					cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
					if m.Whole {
						rec, err := r.CaptureBand(cctx, m.Fc-m.Bw/2, m.Fc+m.Bw/2)
						if err != nil {
							res.Error = err.Error()
						}
						res.Recording = rec
					} else if f, rec, err := r.Capture(cctx, m.Fc, m.Bw); err != nil {
						res.Error = err.Error()
					} else {
						res.Features = &f
						if m.Keep {
							res.Recording = rec
						}
					}
					cancel()
				}
				slog.Info("capture for server", "scanner", m.Scanner, "fc_hz", int64(m.Fc), "error", res.Error)
				select {
				case results <- res:
				case <-ctx.Done():
				}
			}()
		}
	}()

	tk := time.NewTicker(2 * time.Second)
	defer tk.Stop()
	for {
		select {
		case err := <-readErr:
			return err
		case m := <-results:
			conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
			if err := conn.WriteJSON(m); err != nil {
				return err
			}
		case <-ctx.Done():
			_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
			return nil
		case m := <-events:
			conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
			if err := conn.WriteJSON(m); err != nil {
				return err
			}
		case <-tk.C:
			for _, r := range runners {
				st := r.Status()
				conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
				if err := conn.WriteJSON(api.IngestMessage{Type: "status", Status: &st}); err != nil {
					return err
				}
			}
		}
	}
}
