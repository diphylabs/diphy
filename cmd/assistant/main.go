// SPDX-License-Identifier: AGPL-3.0-or-later

// Command assistant runs the Assistant, a Diphy Labs connector, as its own service.
// It uses no radio: it answers questions about the platform from the Handbook and
// Labs, and carries out commands such as /listen 145.5. It needs no language model; one
// on a model server the station reaches (Ollama, LM Studio, llama.cpp, vLLM) adds its
// analysis under the answers.
package main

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
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/tools/assistant/api"
	"diphy/tools/assistant/llm"
	"diphy/tools/assistant/model"
	"diphy/tools/assistant/station"
)

const holder = "assistant"

// tool is how the connector appears in Labs.
var tool = labs.Tool{
	ID: holder, Name: "Assistant", Group: "Connectors", Path: "/tools/assistant/", Icon: "chat",
	Summary: "Ask how to use the station or what it is doing. It answers from the Handbook and Labs, and links the pages it used.",
	Uses:    []string{"Handbook", "Logbook", "a model server"}, Radioless: true,
}

func main() {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if err := auth.Configured(); err != nil {
		return err
	}
	cfg := config.Load()
	labsURL := envOr("LABS_URL", "http://localhost:8080")
	selfURL := envOr("TOOL_URL", "http://localhost"+cfg.HTTPAddr)
	webDir := envOr("WEB_DIR", "tools/assistant/web")

	gdb, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(labsURL, holder)

	api.DefaultServerURL = envOr("MODEL_SERVER_URL", api.DefaultServerURL)
	srv := &api.Server{DB: gdb, Remote: &llm.Remote{}, Station: &station.Client{Labs: labsURL}}
	srv.Start(ctx, api.LoadSettings(gdb))

	// Check in with Labs: it lists the connector as running, with how its links are doing, and proxies its page. No radios.
	go func() {
		tk := time.NewTicker(3 * time.Second)
		defer tk.Stop()
		registered, warned := false, false
		for {
			_, err := lc.Heartbeat(ctx, labs.Heartbeat{Tool: tool, URL: selfURL, Links: srv.Links()})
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
					slog.Info("checked in with Labs", "labs", labsURL)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
		}
	}()

	mux := http.NewServeMux()
	srv.Register(mux)
	mux.Handle("/", http.FileServer(http.Dir(webDir)))
	hs := &http.Server{Addr: cfg.HTTPAddr, Handler: auth.Service(mux), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.HTTPAddr, "labs", labsURL)
		errc <- hs.ListenAndServe()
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
	_ = hs.Shutdown(shCtx)
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
