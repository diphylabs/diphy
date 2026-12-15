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
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	"diphy/internal/core/auth"
	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/events"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/sdr"
	"diphy/tools/observatory/api"
	"diphy/tools/observatory/detect"
	"diphy/tools/observatory/model"
	"diphy/tools/observatory/recordings"
	"diphy/tools/observatory/scan"
	"diphy/tools/observatory/spectrum"
)

func main() {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch {
	case len(os.Args) > 1 && os.Args[1] == "agent":
		err = runAgent(ctx, os.Args[2:])
	case len(os.Args) > 1 && os.Args[1] == "prune-noise":
		err = pruneNoise(ctx, os.Args[2:])
	case len(os.Args) > 1 && os.Args[1] == "score":
		err = score(ctx, os.Args[2:])
	default:
		err = runServer(ctx)
	}
	if err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func runServer(ctx context.Context) error {
	if err := auth.Configured(); err != nil {
		return err
	}
	cfg := config.Load()
	labsURL := envOr("LABS_URL", "http://localhost:8080")
	selfURL := envOr("TOOL_URL", "http://localhost"+cfg.HTTPAddr)
	webDir := envOr("WEB_DIR", "tools/observatory/web")

	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(labsURL, scan.Holder)
	evCtx, stopEvents := context.WithCancel(context.Background())
	defer stopEvents()
	evDone := make(chan struct{})
	go func() { lc.RunEvents(evCtx); close(evDone) }()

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
		// IQ kept goes on the signal's entry, and on the band's when a watch on a band asked for it.
		identifier.Recorded = func(s model.Signal, in recordings.Info, band *[2]float64) {
			if s.Logged {
				lc.Emit(recordingEvent(s, in))
			}
			if band != nil {
				if ev, ok := bands.recording(s, in, *band); ok {
					lc.Emit(ev)
				}
			}
		}
		var rec *watchRecorder
		if identifier.Recordings.Enabled() {
			rec = newWatchRecorder(lc.RecordRules, identifier.Record)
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

	// Check in with Labs: it lists the Observatory as running, proxies its page,
	// and hands it the radios assigned to it. Labs may start after us; keep trying.
	go func() {
		tk := time.NewTicker(3 * time.Second)
		defer tk.Stop()
		registered, warned := false, false
		for {
			hb := labs.Heartbeat{Tool: tool, URL: selfURL, Radios: mgr.RadioStatuses()}
			radios, err := lc.Heartbeat(ctx, hb)
			switch {
			case err != nil && ctx.Err() == nil:
				if !warned {
					slog.Warn("Labs not reachable, retrying", "labs", labsURL, "err", err)
					warned = true
				}
			case err == nil:
				warned = false
				if !registered {
					registered = true
					slog.Info("checked in with Labs", "labs", labsURL, "radios", len(radios))
					// Local scanners (simulator) need Labs for their device ids.
					if err := addLocalScanners(mgr, cfg); err != nil {
						slog.Error("local scanners", "err", err)
					}
				}
				ar := make([]scan.AssignedRadio, 0, len(radios))
				for _, r := range radios {
					ar = append(ar, scan.AssignedRadio{ID: r.ID, Name: r.Name, Kind: r.Kind, Args: r.Args, Settings: r.Settings})
				}
				mgr.SyncAssigned(ar)
			}
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
		}
	}()
	go lc.RenewLeases(ctx, 5*time.Second, func(device string, err error) {
		slog.Warn("lease lost", "radio", device, "err", err)
		mgr.DropRadio(device)
	})

	go func() {
		tk := time.NewTicker(time.Minute)
		defer tk.Stop()
		model.Purge(gdb, cfg.RetentionDays)
		for i := 1; ; i++ {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
			if i%60 == 0 {
				model.Purge(gdb, cfg.RetentionDays)
			}
		}
	}()

	if cfg.Signals {
		go identifier.Run(ctx)
	}

	mux := http.NewServeMux()
	obs := (&api.Server{DB: gdb, Cfg: cfg, Store: store, Tracker: tracker, Scan: mgr, Ident: identifier,
		Recordings: identifier.Recordings, Emit: lc.Emit, BandUnlogged: bandUnlogged}).Handler()
	mux.Handle("/api/", obs)
	mux.Handle("GET /ws", obs)
	mux.Handle("/", http.FileServer(http.Dir(webDir))) // the page (and a copy of the UI kit for standalone use)
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           auth.Service(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.HTTPAddr, "labs", labsURL)
		errc <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	slog.Info("shutting down")
	shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	mgr.StopAll() // releases every lease, so the radios are free at once
	stopTracker()
	<-trackDone
	stopEvents()
	<-evDone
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

// signalEvent turns an Observatory signal's lifecycle change into a Labs event
// about the signal's entity. signal.logged (someone picking it for the Logbook) and
// signal.named (someone naming it) are not times it was heard.
func signalEvent(kind string, s model.Signal, at time.Time) events.Event {
	name := s.Label
	if name == "" {
		name = s.Band
	}
	summary := map[string]string{
		"signal.new":        "New signal",
		"signal.active":     "Back on air",
		"signal.idle":       "Went quiet",
		"signal.identified": "Identified",
		"signal.logged":     "Logged",
		"signal.unlogged":   "Unlogged",
		"signal.named":      "Named",
	}[kind]
	if name != "" {
		summary += ": " + name
	}
	if kind == "signal.identified" && s.IQSummary != "" {
		summary += " (" + s.IQSummary + ")"
	}
	// identity is what it was identified as, by its sweep spectrum, an IQ capture or
	// someone in the Observatory; empty while only its allocation is known.
	identity := ""
	if s.LabelLocked || (s.IdentSource != "band" && s.IdentSource != "") {
		identity = s.Label
	}
	attrs := events.JSON(map[string]any{"service": s.Service, "band": s.Band, "modulation": s.Modulation,
		"bandwidth_hz": s.BandwidthHz, "signal_id": s.ID, "label_locked": s.LabelLocked, "identity": identity})
	seen := at
	if kind == "signal.logged" || kind == "signal.unlogged" || kind == "signal.named" {
		seen = s.LastSeen
	}
	return events.Event{
		Time: at, Kind: kind, Source: "observatory", FreqHz: s.CenterHz, LevelDb: s.SNRDb,
		Summary: truncate(summary, 255),
		Data: events.JSON(map[string]any{"signal_id": s.ID, "snr_db": s.SNRDb, "avg_dbm": s.AvgDbm, "duty": s.Duty,
			"device_id": s.DeviceID, "score": s.IdentScore, "source": s.IdentSource}),
		Entity: &events.Entity{Kind: "rf.signal", Key: fmt.Sprintf("observatory/signal/%d", s.ID), Name: truncate(name, 128),
			Source: "observatory", FreqHz: s.CenterHz, Attrs: attrs, FirstSeen: s.FirstSeen, LastSeen: seen},
	}
}

// newRecordings is where the IQ of signals in the Logbook is kept: RECORDINGS_DIR,
// the oldest going first beyond RECORDINGS_MAX_MB. None is kept when the folder
// cannot be made.
func newRecordings() *recordings.Store {
	rs := &recordings.Store{Dir: envOr("RECORDINGS_DIR", "/var/lib/diphy-observatory/recordings"), Recorder: "Diphy Labs Observatory " + version}
	if mb, err := strconv.Atoi(envOr("RECORDINGS_MAX_MB", "2000")); err == nil {
		rs.MaxBytes = int64(mb) << 20
	}
	if err := os.MkdirAll(rs.Dir, 0o755); err != nil {
		slog.Warn("IQ recordings not kept", "dir", rs.Dir, "err", err)
		rs.Dir = ""
	}
	return rs
}

// recordingEvent puts an IQ recording kept of a signal on its Logbook entry, with
// the link the Logbook downloads it from (through Labs).
func recordingEvent(s model.Signal, in recordings.Info) events.Event {
	ev := signalEvent("signal.recording", s, in.Start)
	ev.Summary = fmt.Sprintf("IQ recording, %.1f s at %.0f kS/s", in.Seconds, in.RateHz/1e3)
	ev.Data = events.JSON(map[string]any{"file": in.Name + ".sigmf", "url": tool.Path + "api/recordings/" + in.Name + ".sigmf",
		"seconds": math.Round(in.Seconds*10) / 10, "bytes": in.Bytes, "rate_hz": in.RateHz, "datatype": in.Datatype, "signal_id": s.ID})
	return ev
}

// truncate shortens s to at most n bytes without splitting a character.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// ---------------------------------------------------------------- agent

func runAgent(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	server := fs.String("server", envOr("OBSERVATORY_URL", "http://localhost:8080/tools/observatory"), "Observatory URL (through Labs: http://host:8080/tools/observatory)")
	token := fs.String("token", auth.Token(), "the station's token (LABS_TOKEN in the station's .env)")
	file := fs.String("config", envOr("SCANNERS_FILE", "config/scanners.yaml"), "scanner definitions")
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
					f, rec, err := r.Capture(cctx, m.Fc, m.Bw)
					cancel()
					if err != nil {
						res.Error = err.Error()
					} else {
						res.Features = &f
						if m.Keep {
							res.Recording = rec
						}
					}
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

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// ---------------------------------------------------------------- maintenance

// pruneNoise removes signals whose average level never stood clear of the floor:
// the false emitters stored before the slice-ripple and minimum-SNR fixes.
// Signals the analyst labelled or annotated are kept.
func pruneNoise(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("prune-noise", flag.ExitOnError)
	apply := fs.Bool("apply", false, "delete (default: only report)")
	minSNR := fs.Float64("min-snr", 15, "keep signals whose average SNR is at least this (dB)")
	_ = fs.Parse(args)

	gdb, err := db.Open(ctx, config.Load().DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	where := "avg_dbm - noise_dbm < ? AND NOT coalesce(label_locked, false) AND coalesce(notes, '') = ''"
	type row struct {
		Device string
		N      int64
		Obs    int64
	}
	var rows []row
	err = gdb.Raw(`SELECT coalesce(d.name, 'unknown') AS device, count(*) AS n,
		(SELECT count(*) FROM observations o WHERE o.signal_id IN (SELECT id FROM signals s2 WHERE s2.device_id = s.device_id AND `+
		strings.ReplaceAll(where, "avg_dbm", "s2.avg_dbm")+`)) AS obs
		FROM signals s LEFT JOIN devices d ON d.id = s.device_id WHERE `+where+` GROUP BY d.name, s.device_id`, *minSNR, *minSNR).Scan(&rows).Error
	if err != nil {
		return err
	}
	var total, kept int64
	gdb.Model(&model.Signal{}).Count(&total)
	var n, obs int64
	for _, r := range rows {
		fmt.Printf("  %-12s %7d signals, %9d observations below %.0f dB average SNR\n", r.Device, r.N, r.Obs, *minSNR)
		n += r.N
		obs += r.Obs
	}
	kept = total - n
	fmt.Printf("%d of %d signals (%d observations) would be removed, %d kept.\n", n, total, obs, kept)
	if !*apply {
		fmt.Println("Nothing deleted. Run again with -apply to delete.")
		return nil
	}
	res := gdb.Where(where, *minSNR).Delete(&model.Signal{})
	if res.Error != nil {
		return res.Error
	}
	fmt.Printf("Deleted %d signals and their observations.\n", res.RowsAffected)
	gdb.Exec("VACUUM (ANALYZE) observations")
	return nil
}
