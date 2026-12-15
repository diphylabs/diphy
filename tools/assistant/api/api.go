// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Assistant's JSON API (under /tools/assistant/ in Labs):
// its settings, the chat and the commands.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/tools/assistant/actions"
	"diphy/tools/assistant/llm"
	"diphy/tools/assistant/model"
	"diphy/tools/assistant/station"
)

// Settings are the operator's: whether a language model adds its analysis to the answers,
// and the model server it runs on (Ollama, LM Studio, llama.cpp, vLLM: anything with the
// OpenAI chat API). The answers themselves need no model.
type Settings struct {
	Enabled bool           `json:"enabled"`
	Server  ServerSettings `json:"server"`
}

// ServerSettings are the model server's: where it is, its key if it wants one, and which of its models.
type ServerSettings struct {
	URL   string `json:"url"`
	Key   string `json:"key"`
	Model string `json:"model"`
}

// DefaultServerURL is where a model server is looked for at first: Ollama on the station's host.
var DefaultServerURL = "http://host.docker.internal:11434"

// DefaultSettings: no analysis, looking for Ollama on the host.
func DefaultSettings() Settings { return Settings{Server: ServerSettings{URL: DefaultServerURL}} }

func (s *Settings) Normalize() error {
	s.Server.URL, s.Server.Key, s.Server.Model = strings.TrimSpace(s.Server.URL), strings.TrimSpace(s.Server.Key), strings.TrimSpace(s.Server.Model)
	_, err := llm.BaseURL(s.Server.URL)
	return err
}

// Masked shows the key's ends only, for the page.
func (s Settings) Masked() Settings {
	if k := s.Server.Key; len(k) > 6 {
		s.Server.Key = k[:2] + strings.Repeat("•", len(k)-4) + k[len(k)-2:]
	} else if k != "" {
		s.Server.Key = strings.Repeat("•", len(k))
	}
	return s
}

// LoadSettings reads the stored settings, or the defaults. Analysis stays off until a
// server model is chosen (settings from when the model could run on the station have none).
func LoadSettings(gdb *gorm.DB) Settings {
	st := DefaultSettings()
	var row model.Setting
	if gdb.Where("key = ?", "settings").Limit(1).Find(&row).Error == nil && row.Value != "" {
		_ = json.Unmarshal([]byte(row.Value), &st)
		if st.Normalize() != nil {
			st = DefaultSettings()
		}
		if st.Server.URL == "" {
			st.Server.URL = DefaultServerURL
		}
		if st.Server.Model == "" {
			st.Enabled = false
		}
	}
	return st
}

type Server struct {
	DB     *gorm.DB
	Remote *llm.Remote // the model server
	// Station reads what the station is doing now, for questions about it.
	Station *station.Client
	ctx     context.Context
	mu      sync.Mutex // one change of settings at a time
	set     Settings
}

// Start puts the stored settings to work: the model server is checked from then on.
func (s *Server) Start(ctx context.Context, st Settings) {
	s.ctx = ctx
	s.mu.Lock()
	s.set = st
	s.apply()
	s.mu.Unlock()
}

// apply points the client at the server (s.mu held). It is checked on or off, so its models
// can be chosen before the analysis is turned on.
func (s *Server) apply() {
	base, _ := llm.BaseURL(s.set.Server.URL)
	s.Remote.Apply(s.ctx, base, s.set.Server.Key, s.set.Server.Model)
}

func (s *Server) settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	mux.HandleFunc("POST /api/server/check", s.checkServer)
	mux.HandleFunc("POST /api/chat", s.chat)
	mux.HandleFunc("GET /api/lookup", s.lookup)
	mux.HandleFunc("GET /api/commands", s.commands)
	mux.HandleFunc("GET /api/missed", s.missed)
	mux.HandleFunc("DELETE /api/missed", s.clearMissed)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	var missed int64
	s.DB.Model(&model.Missed{}).Count(&missed)
	writeJSON(w, 200, map[string]any{
		"settings": s.settings().Masked(),
		"server":   s.Remote.Status(),
		"missed":   missed,
	})
}

func (s *Server) getSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, s.settings().Masked())
}

// checkServer asks the model server for its models again, now.
func (s *Server) checkServer(w http.ResponseWriter, r *http.Request) {
	s.Remote.Refresh(r.Context())
	writeJSON(w, 200, s.Remote.Status())
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	st := DefaultSettings()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&st); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := st.Normalize(); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The page never has the key: empty, or the masked one, keeps the stored key.
	if k := st.Server.Key; k == "" || k == s.set.Masked().Server.Key {
		st.Server.Key = s.set.Server.Key
	}
	switch {
	case st.Enabled && st.Server.URL == "":
		writeErr(w, 400, errors.New("give the model server's address"))
		return
	case st.Enabled && st.Server.Model == "":
		writeErr(w, 400, errors.New("choose one of the server's models"))
		return
	}
	raw, _ := json.Marshal(st)
	if err := s.DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&model.Setting{Key: "settings", Value: string(raw)}).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	s.set = st
	s.apply()
	writeJSON(w, 200, st.Masked())
}

// ChatRequest is a question with the Handbook sections the page found for it.
type ChatRequest struct {
	Question string    `json:"question"`
	Sections []Section `json:"sections"`
	History  []Turn    `json:"history"`
}

// chat answers as an event stream: {"sources": [...]} for the station's sections (with their
// facts) when there are some; with a model {"draft": instant answer, "model": name} first;
// then {"t": text}, the answer, as it comes; then {"done": true}, or {"error": …}.
func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	var req ChatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	req.Question = strings.TrimSpace(req.Question)
	if req.Question == "" {
		writeErr(w, 400, errors.New("ask a question"))
		return
	}
	if len(req.Sections) > maxSections {
		req.Sections = req.Sections[:maxSections]
	}
	// An instruction ("listen on 145.5", "open Aircraft") is answered at once, by rules: its link
	// is exact and the model has nothing to add. Its sources come after the page's sections.
	if acts := s.instructions(r.Context(), req.Question); len(acts) > 0 {
		var text []string
		for i, a := range acts {
			if len(a.Links) == 0 { // help: nothing to open
				text = append(text, a.Text)
				continue
			}
			text = append(text, fmt.Sprintf("%s [%d]", a.Text, len(req.Sections)+i+1))
		}
		s.stream(w, map[string]any{"sources": acts}, func(each func(string) error) error { return each(strings.Join(text, "\n")) })
		return
	}
	// A question about the station gets what Labs says now, after the Handbook's sections.
	// The page numbers them on from its own, and links them to the pages that show the same.
	// A name the Logbook knows ("listen to Klara Radio") gets its entry, with the links to open it.
	// Favourites and tagged entries ("which favourite was heard last?") answer for the Logbook
	// themselves, so the general summary of what was heard is left out then.
	var now []station.Section
	if s.Station != nil {
		tagged := s.Station.Tagged(r.Context(), req.Question)
		topics := station.Topics(req.Question, lastQuestion(req.History))
		if len(tagged) > 0 {
			topics = slices.DeleteFunc(topics, func(t station.Topic) bool { return t == station.Heard })
		}
		now = append(append(tagged, s.Station.Logbook(r.Context(), req.Question)...), s.Station.Sections(r.Context(), topics)...)
	}
	// When the station answers, its sections replace the Handbook's: they are the answer, and a
	// small model loses its way among pages that only share a word with the question.
	sections, book := req.Sections, req.Sections
	if len(now) > 0 {
		sections, book = nil, nil
		for _, n := range now {
			sections = append(sections, Section{Title: n.Title, Text: n.Text})
		}
	}
	if len(sections) == 0 { // nothing in the Handbook or the station: no model can answer from it
		s.keepMissed(req.Question, 0)
		s.stream(w, nil, func(each func(string) error) error { return each(Unknown) })
		return
	}
	var first any
	if len(now) > 0 {
		first = map[string]any{"sources": now, "replace": true}
	}
	// One answer. Without a model (none, off, not answering) it is the instant one built from the
	// sections. With one, the instant answer goes first as a draft, shown while the model writes,
	// and the model's answer takes its place; if the model fails, the draft stands.
	direct := Direct(req.Question, book, now)
	st := s.Remote.Status()
	if !s.settings().Enabled || st.State != "ready" {
		s.stream(w, first, func(each func(string) error) error { return each(direct) })
		return
	}
	s.stream(w, first, func(each func(string) error) error {
		f := flusher(w)
		if err := sendEvent(w, f, map[string]string{"draft": direct, "model": st.Model}); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		temp := 0.3
		if len(now) > 0 {
			temp = 0.1
		}
		var guard repeats
		var wrote strings.Builder
		err := s.Remote.Chat(ctx, Prompt(req.Question, sections, req.History), 350, temp, func(t string) error {
			if guard.add(t) { // a small model can go round in circles: it has said its piece
				return errRepeat
			}
			wrote.WriteString(t)
			return each(t)
		})
		if err != nil && !errors.Is(err, errRepeat) && ctx.Err() == nil {
			slog.Warn("the model did not answer, the instant answer stands", "err", err)
		}
		if strings.HasPrefix(strings.TrimSpace(wrote.String()), "I don't know") {
			s.keepMissed(req.Question, len(sections))
		}
		return nil
	})
}

func flusher(w http.ResponseWriter) http.Flusher { f, _ := w.(http.Flusher); return f }

// sendEvent writes one server-sent event.
func sendEvent(w http.ResponseWriter, f http.Flusher, v any) error {
	b, _ := json.Marshal(v)
	if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
		return err
	}
	if f != nil {
		f.Flush()
	}
	return nil
}

// lookup gives the Logbook entries a question names, with their links, without the model:
// the C key's field uses it while the Assistant is off.
func (s *Server) lookup(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	out := []any{}
	if q != "" {
		for _, a := range s.instructions(r.Context(), q) {
			out = append(out, a)
		}
	}
	if q != "" && s.Station != nil && !actions.IsCommand(q) { // a command found its entry itself
		for _, e := range s.Station.Logbook(r.Context(), clip(q, maxQuestion)) {
			out = append(out, e)
		}
	}
	writeJSON(w, 200, map[string]any{"sources": out})
}

// instructions are what the question asks to open, with the tools Labs lists now.
func (s *Server) instructions(ctx context.Context, q string) []actions.Action {
	var tools []actions.Tool
	if s.Station != nil {
		tools = s.Station.Tools(ctx)
	}
	if actions.IsCommand(q) {
		resolve := func(string) (actions.Entry, bool) { return actions.Entry{}, false }
		if s.Station != nil {
			resolve = func(name string) (actions.Entry, bool) { return s.Station.Entry(ctx, name) }
		}
		return []actions.Action{actions.Run(clip(q, maxQuestion), tools, resolve)}
	}
	return actions.Parse(clip(q, maxQuestion), tools)
}

// commands lists the slash commands, for the page's completion.
func (s *Server) commands(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"commands": actions.Commands})
}

var errRepeat = errors.New("the answer repeats itself")

// repeats notices when an answer starts saying a sentence again.
type repeats struct {
	line strings.Builder
	seen map[string]bool
}

// add takes the next piece of the answer; true once a finished line was already said.
func (r *repeats) add(t string) bool {
	for _, c := range t {
		if c != '\n' && c != '.' {
			r.line.WriteRune(c)
			continue
		}
		l := strings.ToLower(strings.TrimSpace(citeRe.ReplaceAllString(r.line.String(), "")))
		r.line.Reset()
		if len(l) < 12 {
			continue
		}
		if r.seen == nil {
			r.seen = map[string]bool{}
		}
		if r.seen[l] {
			return true
		}
		r.seen[l] = true
	}
	return false
}

// lastQuestion is the person's question before this one, for follow-ups.
func lastQuestion(h []Turn) string {
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == "user" {
			return h[i].Content
		}
	}
	return ""
}

// stream writes first (when there is one) and what run produces as server-sent events.
func (s *Server) stream(w http.ResponseWriter, first any, run func(each func(string) error) error) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	fl, _ := w.(http.Flusher)
	send := func(v any) error {
		b, _ := json.Marshal(v)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return err
		}
		if fl != nil {
			fl.Flush()
		}
		return nil
	}
	if first != nil {
		_ = send(first)
	}
	if err := run(func(t string) error { return send(map[string]string{"t": t}) }); err != nil {
		slog.Warn("chat failed", "err", err)
		_ = send(map[string]string{"error": err.Error()})
		return
	}
	_ = send(map[string]bool{"done": true})
}

const keepMissed = 500

func (s *Server) keepMissed(q string, found int) {
	if err := s.DB.Create(&model.Missed{At: time.Now().UTC(), Question: clip(q, maxQuestion), Found: found}).Error; err != nil {
		slog.Warn("could not keep the question", "err", err)
		return
	}
	s.DB.Exec(`DELETE FROM assistant_missed WHERE id NOT IN (SELECT id FROM assistant_missed ORDER BY id DESC LIMIT ?)`, keepMissed)
}

func (s *Server) missed(w http.ResponseWriter, _ *http.Request) {
	var rows []model.Missed
	if err := s.DB.Order("id DESC").Limit(100).Find(&rows).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"missed": rows})
}

func (s *Server) clearMissed(w http.ResponseWriter, _ *http.Request) {
	if err := s.DB.Exec(`DELETE FROM assistant_missed`).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
