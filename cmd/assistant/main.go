// SPDX-License-Identifier: AGPL-3.0-or-later

// Command assistant runs the Assistant, a Diphy Labs connector, as its own service.
// It uses no radio: it answers questions about the platform from the Handbook and
// Labs, and carries out commands such as /listen 145.5. It needs no language model; one
// on a model server the station reaches (Ollama, LM Studio, llama.cpp, vLLM) adds its
// analysis under the answers.
package main

import (
	"context"
	"net/http"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/db"
	"diphy/internal/core/labs"
	"diphy/internal/core/labsclient"
	"diphy/internal/core/service"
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

func main() { service.Main(run) }

func run(ctx context.Context) error {
	env, err := service.Load("tools/assistant/web")
	if err != nil {
		return err
	}

	gdb, err := db.Open(ctx, env.DatabaseURL)
	if err != nil {
		return err
	}
	if err := model.Migrate(gdb); err != nil {
		return err
	}
	lc := labsclient.New(env.LabsURL, holder)

	api.DefaultServerURL = config.Env("MODEL_SERVER_URL", api.DefaultServerURL)
	srv := &api.Server{DB: gdb, Remote: &llm.Remote{}, Station: &station.Client{Labs: env.LabsURL}}
	srv.Start(ctx, api.LoadSettings(gdb))

	go service.CheckIn{Labs: lc, Tool: tool, URL: env.SelfURL, Links: srv.Links}.Run(ctx) // no radios

	mux := http.NewServeMux()
	srv.Register(mux)
	return service.Serve(ctx, env.HTTPAddr, service.Handler(mux, env.WebDir), 10*time.Second,
		"labs", env.LabsURL)
}
