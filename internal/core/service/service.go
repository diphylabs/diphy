// SPDX-License-Identifier: AGPL-3.0-or-later

// Package service is what every Diphy Labs service does the same way: logging,
// signals, the settings each one reads, checking in with Labs, background
// work, and serving HTTP until it is told to stop.
//
// A tool's main reads, top to bottom: load its Env, open what it needs, start
// its background work, keep a CheckIn running, Serve, then stop its work in
// the order the tool needs.
package service

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"diphy/internal/core/auth"
	"diphy/internal/core/config"
	"diphy/internal/core/geo"
)

// SetupLogging logs text to stderr, at debug level when LOG_LEVEL=debug.
func SetupLogging() {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
}

// Main sets up logging, runs run until SIGINT or SIGTERM cancels its context,
// and exits with status 1 if it fails.
func Main(run func(ctx context.Context) error) {
	SetupLogging()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// Env is the settings every tool service reads.
type Env struct {
	config.Config
	LabsURL string // where Labs is (LABS_URL)
	SelfURL string // where Labs reaches this service (TOOL_URL)
	WebDir  string // the tool's page (WEB_DIR)
}

// Load reads a tool service's settings. webDir is where its page is when
// WEB_DIR is not set. It fails when the service has no key to talk to Labs.
func Load(webDir string) (Env, error) {
	if err := auth.Configured(); err != nil {
		return Env{}, err
	}
	cfg := config.Load()
	return Env{
		Config:  cfg,
		LabsURL: config.Env("LABS_URL", "http://localhost:8080"),
		SelfURL: config.Env("TOOL_URL", "http://localhost"+cfg.HTTPAddr),
		WebDir:  config.Env("WEB_DIR", webDir),
	}, nil
}

// ReceiverLocation is where the station's antenna is, from RECEIVER_LAT and
// RECEIVER_LON: nil, nil when neither is set.
func ReceiverLocation() (lat, lon *float64, err error) {
	la, lo := os.Getenv("RECEIVER_LAT"), os.Getenv("RECEIVER_LON")
	if la == "" && lo == "" {
		return nil, nil, nil
	}
	return geo.ParseLocation(la + "," + lo)
}

// Start runs work in the background until the returned stop is called. stop
// cancels work's context and waits for work to return, so whatever it keeps
// in memory is saved first. Calling stop again does nothing.
//
// work's context is not the service's: it keeps running while the service
// shuts down, until the service stops it in its turn.
func Start(work func(ctx context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		work(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// Every calls f now, then once every d, until ctx is done.
func Every(ctx context.Context, d time.Duration, f func()) {
	tk := time.NewTicker(d)
	defer tk.Stop()
	for {
		f()
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// Handler is a tool service's HTTP handler: its API on mux, its page from
// webDir for everything else, and only for callers holding the station's key.
func Handler(mux *http.ServeMux, webDir string) http.Handler {
	mux.Handle("/", http.FileServer(http.Dir(webDir)))
	return auth.Service(mux)
}

// Serve serves h on addr until ctx is done, then gives requests in flight up
// to grace to finish. It returns nil after a clean stop, or the error that
// stopped the server. logAttrs are added to the "listening" log line.
func Serve(ctx context.Context, addr string, h http.Handler, grace time.Duration, logAttrs ...any) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", append([]any{"addr", addr}, logAttrs...)...)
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
	shCtx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	return nil
}
