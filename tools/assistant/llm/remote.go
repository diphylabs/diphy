// SPDX-License-Identifier: AGPL-3.0-or-later

package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Remote is a model server that is not the station's own: Ollama, LM Studio, llama.cpp's
// llama-server, vLLM or anything else with the OpenAI chat API (/v1/models and
// /v1/chat/completions). It is checked every little while, so the page shows whether it
// answers and which models it has.
type Remote struct {
	HTTP *http.Client

	mu     sync.Mutex
	base   string // …/v1
	key    string
	model  string
	st     Status
	fails  int // checks failed in a row: a server busy writing an answer can miss one
	cancel context.CancelFunc
}

// BaseURL turns what the operator typed into the API's base: http://host:11434 → http://host:11434/v1.
func BaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("the server's address is like http://host.docker.internal:11434")
	}
	p := strings.TrimSuffix(u.Path, "/")
	if !strings.HasSuffix(p, "/v1") {
		p += "/v1"
	}
	u.Path, u.RawQuery, u.Fragment = p, "", ""
	return u.String(), nil
}

// Apply points it at a server and model, and keeps checking that server; "" stops it.
func (r *Remote) Apply(ctx context.Context, base, key, model string) {
	r.mu.Lock()
	if r.cancel != nil && r.base == base && r.key == key {
		r.model = model
		r.st.Model = model
		r.st.State = r.state(r.st.Models, r.st.Error)
		r.mu.Unlock()
		return
	}
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.base, r.key, r.model = base, key, model
	r.st = Status{State: "off", Model: model}
	if base == "" {
		r.mu.Unlock()
		return
	}
	r.st.State = "loading"
	ctx, r.cancel = context.WithCancel(ctx)
	r.mu.Unlock()
	go r.watch(ctx)
}

// Refresh checks the server now.
func (r *Remote) Refresh(ctx context.Context) { r.check(ctx) }

func (r *Remote) watch(ctx context.Context) {
	for {
		r.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

// state: ready when the server answers and has the model (a server that lists none is taken at its word).
func (r *Remote) state(models []string, problem string) string {
	switch {
	case problem != "":
		return "unreachable"
	case r.model == "":
		return "nomodel"
	case len(models) > 0 && !contains(models, r.model):
		return "nomodel"
	}
	return "ready"
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func (r *Remote) check(ctx context.Context) {
	r.mu.Lock()
	base, key := r.base, r.key
	r.mu.Unlock()
	if base == "" {
		return
	}
	models, err := r.list(ctx, base, key)
	if ctx.Err() != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.base != base {
		return // pointed elsewhere meanwhile
	}
	if err != nil {
		if r.fails++; r.fails < 2 && r.st.State == "ready" {
			return // once is a busy server, not a gone one
		}
		r.st.Error = err.Error()
	} else {
		r.fails = 0
		r.st.Error = ""
		r.st.Models = models
	}
	r.st.State = r.state(r.st.Models, r.st.Error)
}

func (r *Remote) client() *http.Client {
	if r.HTTP != nil {
		return r.HTTP
	}
	return http.DefaultClient
}

func (r *Remote) list(ctx context.Context, base, key string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := r.client().Do(req)
	if err != nil {
		return nil, errors.New("it does not answer. Is it running, and listening beyond its own computer?")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errors.New("it refused the key")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("it answered %s, not a list of models", resp.Status)
	}
	var j struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&j) != nil {
		return nil, errors.New("its list of models could not be read")
	}
	out := make([]string, 0, len(j.Data))
	for _, m := range j.Data {
		out = append(out, m.ID)
	}
	sort.Strings(out)
	return out, nil
}

func (r *Remote) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.st
	st.Models = append([]string(nil), st.Models...)
	if st.State == "" {
		st.State = "off"
	}
	return st
}

// Chat asks the server, as Server.Chat asks llama-server.
func (r *Remote) Chat(ctx context.Context, msgs []Message, maxTokens int, temperature float64, each func(string) error) error {
	r.mu.Lock()
	base, key, model, state := r.base, r.key, r.model, r.st.State
	r.mu.Unlock()
	if base == "" || model == "" || state == "unreachable" {
		return ErrNotReady
	}
	ask := func(noThinking bool) (*http.Response, error) {
		req := map[string]any{
			"model": model, "messages": msgs, "stream": true, "max_tokens": maxTokens,
			"temperature": temperature, "top_p": 0.8, "presence_penalty": 1.5,
			"chat_template_kwargs": map[string]any{"enable_thinking": false}, // llama.cpp
		}
		if noThinking {
			req["reasoning_effort"] = "none" // Ollama: a thinking model would spend the answer's tokens thinking
		}
		body, _ := json.Marshal(req)
		hr, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		hr.Header.Set("Content-Type", "application/json")
		if key != "" {
			hr.Header.Set("Authorization", "Bearer "+key)
		}
		return r.client().Do(hr)
	}
	resp, err := ask(true)
	if err == nil && resp.StatusCode == http.StatusBadRequest { // a server that knows no "none": ask it plainly
		resp.Body.Close()
		resp, err = ask(false)
	}
	if err != nil {
		return errors.New("the model server does not answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("the model server: %s %s", resp.Status, strings.TrimSpace(string(b)))
	}
	r.mu.Lock() // it answered: it is there
	r.fails = 0
	if r.st.State == "unreachable" {
		r.st.Error = ""
		r.st.State = r.state(r.st.Models, "")
	}
	r.mu.Unlock()
	return ReadStream(resp.Body, each)
}
