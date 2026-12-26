// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"context"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"diphy/internal/core/auth"
)

// Users is who may sign in to the station (auth.Store; replaceable in tests).
type Users interface {
	Check(name, password string) (auth.User, bool)
	Open(u auth.User) (string, error)
	Session(token string) (string, bool)
	Close(token string)
	Count() (int64, error)
}

// SessionCookie holds a signed-in browser's session token.
const SessionCookie = "diphy_session"

type userKey struct{}

// UserOf is the name of whoever is signed in on a request ("" for a service).
func UserOf(r *http.Request) string {
	name, _ := r.Context().Value(userKey{}).(string)
	return name
}

// Guard lets a request through only when someone is signed in or it carries the
// station's token. That covers every path of Labs and every tool behind its
// proxy. Only the sign-in page answers anyone, with what it shows, and the paths
// apps use over MCP (appPaths), which check the app's own token.
func (s *Server) Guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if signInPath(r) || slices.Contains(appPaths, r.URL.Path) || auth.FromService(r) {
			h.ServeHTTP(w, r)
			return
		}
		name, ok := s.Users.Session(sessionToken(r))
		if !ok {
			signInFirst(w, r)
			return
		}
		if !safeMethod(r.Method) && !SameOrigin(r) {
			http.Error(w, "changes are made from Labs' own pages", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, name)))
	})
}

// signInPath: the sign-in page, and the parts of the UI kit it shows (the
// stylesheet, its fonts and the mark). Nothing there is about the station.
func signInPath(r *http.Request) bool {
	p := r.URL.Path
	// Semgrep false positive: the path is only compared against an allow list, never opened.
	// nosemgrep: go.lang.security.filepath-clean-misuse.filepath-clean-misuse
	if p != path.Clean(p) {
		return false // the mux redirects it to the clean path, which is checked again
	}
	if p == "/login" {
		return true
	}
	if !safeMethod(r.Method) {
		return false
	}
	switch p {
	case "/ui/diphy.css", "/ui/mark.png", "/ui/favicon.png", "/ui/apple-touch-icon.png":
		return true
	}
	return strings.HasPrefix(p, "/ui/fonts/") && strings.HasSuffix(p, ".woff2")
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

func sessionToken(r *http.Request) string {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

// signInFirst sends a page to the sign-in page, and tells a script (fetch,
// WebSocket, event stream) with 401 and X-Diphy-Sign-In, so the UI kit can go there.
func signInFirst(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && wantsPage(r) {
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	w.Header().Set("X-Diphy-Sign-In", "/login")
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in first"})
}

// wantsPage: the browser is opening a page (the address bar, a link, a bookmark),
// not a script fetching something. Browsers do not all send the same headers
// (Brave, privacy extensions and proxies trim them), so any sign of a page counts,
// and a request with no sign either way is a page unless it looks like a script's.
func wantsPage(r *http.Request) bool {
	if r.Header.Get("Upgrade") != "" {
		return false // a WebSocket
	}
	h := r.Header
	switch {
	case h.Get("Sec-Fetch-Mode") == "navigate", h.Get("Sec-Fetch-User") == "?1":
		return true
	}
	switch h.Get("Sec-Fetch-Dest") {
	case "document", "iframe", "frame", "embed", "object":
		return true
	case "":
	default:
		return false // a fetch, script, style, image or font
	}
	accept := strings.ToLower(h.Get("Accept"))
	if strings.Contains(accept, "text/html") || strings.Contains(accept, "application/xhtml+xml") {
		return true
	}
	if strings.Contains(accept, "json") || strings.Contains(accept, "text/event-stream") ||
		h.Get("X-Requested-With") != "" {
		return false
	}
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/") || strings.Contains(p, "/api/") {
		return false
	}
	if ext := path.Ext(p); ext != "" && ext != ".html" {
		return false // a file: a script, a stylesheet, a picture, data
	}
	return r.Method == http.MethodGet || r.Method == http.MethodHead // a page is opened, never posted to, without a hint
}

// safeNext is where to go after signing in: a path on this station, never another site.
func safeNext(next string) string {
	u, err := url.Parse(next)
	if err != nil || next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.HasPrefix(next, "/\\") || u.Scheme != "" || u.Host != "" || strings.HasPrefix(next, "/login") {
		return "/"
	}
	return next
}

// ---------------------------------------------------------------- the sign-in page

func (s *Server) signInForm(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.URL.Query().Get("next"))
	if _, ok := s.Users.Session(sessionToken(r)); ok {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	s.signInPage(w, http.StatusOK, signInData{Next: next})
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	if !SameOrigin(r) {
		slog.Warn("sign-in refused: from another site", "origin", r.Header.Get("Origin"), "host", r.Host, "from", clientIP(r))
		http.Error(w, "sign in from Labs' own page", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	name, pw, next := r.PostFormValue("name"), r.PostFormValue("password"), safeNext(r.PostFormValue("next"))
	ip := clientIP(r)
	if wait := s.tries.wait(ip); wait > 0 {
		slog.Warn("sign-in refused: too many wrong tries", "from", ip)
		w.Header().Set("Retry-After", retryAfter(wait))
		s.signInPage(w, http.StatusTooManyRequests, signInData{Next: next, Name: name,
			Error: "Too many wrong tries. Wait " + minutes(wait) + " and try again."})
		return
	}
	u, ok := s.Users.Check(name, pw)
	if !ok {
		s.tries.fail(ip)
		slog.Warn("sign-in refused: wrong name or password", "name", name, "from", ip)
		s.signInPage(w, http.StatusUnauthorized, signInData{Next: next, Name: name, Error: "That name and password do not match."})
		return
	}
	s.tries.succeed(ip)
	tok, err := s.Users.Open(u)
	if err != nil {
		slog.Error("sign-in: could not start a session", "name", name, "err", err)
		s.signInPage(w, http.StatusInternalServerError, signInData{Next: next, Name: name, Error: "Labs could not start a session. Try again in a moment."})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: tok, Path: "/", MaxAge: int(auth.SessionTTL / time.Second),
		HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) {
	s.Users.Close(sessionToken(r))
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteLaxMode})
	if wantsPage(r) || r.Header.Get("Content-Type") == "application/x-www-form-urlencoded" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// whoami tells a page who is signed in.
func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"name": UserOf(r)})
}

// secure: the cookie only goes over HTTPS when the browser reached Labs that way
// (directly, or through a proxy in front of it that says so).
func secure(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type signInData struct {
	Next, Name, Error string
	NoUsers           bool
}

func (s *Server) signInPage(w http.ResponseWriter, code int, d signInData) {
	if n, err := s.Users.Count(); err == nil && n == 0 {
		d.NoUsers = true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.WriteHeader(code)
	_ = signInTmpl.Execute(w, d)
}

var signInTmpl = template.Must(template.New("signin").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Sign in · Diphy Labs</title>
<link rel="icon" href="/ui/favicon.png" type="image/png"><link rel="apple-touch-icon" href="/ui/apple-touch-icon.png">
<link rel="stylesheet" href="/ui/diphy.css">
<script>try{var t=localStorage.getItem('diphy.theme');document.documentElement.dataset.theme=t==='daylight'||t==='midnight'?t:matchMedia('(prefers-color-scheme: light)').matches?'daylight':'midnight'}catch(e){}</script>
<style>
body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--text);font:14px/1.5 var(--font)}
main{width:100%;max-width:340px;padding:24px 16px;box-sizing:border-box}
h1{display:flex;align-items:center;justify-content:center;gap:10px;margin:0 0 24px;font:700 24px/1.2 var(--font-display);color:var(--strong)}
form{display:grid;gap:10px;max-width:260px;margin:0 auto}
.field{position:relative;display:block}
.field svg{position:absolute;left:15px;top:50%;transform:translateY(-50%);width:18px;height:18px;color:var(--muted);pointer-events:none}
.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}
input{width:100%;box-sizing:border-box;font:inherit;font-size:15px;color:var(--text);background:var(--bg);border:1px solid var(--field-line);border-radius:999px;padding:0 16px 0 42px;height:42px}
input::placeholder{color:var(--muted)}
input:focus-visible,button:focus-visible{outline:2px solid var(--accent2);outline-offset:1px}
/* The sign-in button keeps the blue of the site's Get started, whatever the Labs primary. */
button[type=submit]{display:flex;align-items:center;justify-content:center;gap:8px;height:42px;margin-top:2px;font:inherit;font-size:15px;font-weight:600;cursor:pointer;border-radius:999px;--blue:#2196f3;background:color-mix(in srgb,var(--blue) 16%,var(--panel2));border:1px solid color-mix(in srgb,var(--blue) 60%,var(--line));color:color-mix(in srgb,var(--blue) 45%,var(--strong));transition:background .15s,border-color .15s}
button[type=submit]:hover{background:color-mix(in srgb,var(--blue) 24%,var(--panel2));border-color:var(--blue)}
button[type=submit] svg{width:18px;height:18px}
.err{margin:0;color:var(--err-soft);text-align:center}
.note{margin:20px 0 0;color:var(--muted);font-size:13px;text-align:center}
code{font-family:var(--font-mono);font-size:12px;background:var(--chip);padding:1px 5px;border-radius:4px}
</style></head>
<body><main>
<h1><img src="/ui/mark.png" width="45" height="45" alt="">Diphy Labs</h1>
<form method="post" action="/login">
<input type="hidden" name="next" value="{{.Next}}">
<label class="field"><span class="sr">Username</span><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/></svg><input name="name" value="{{.Name}}" placeholder="Username" autocomplete="username" autocapitalize="none" spellcheck="false" required {{if not .Name}}autofocus{{end}}></label>
<label class="field"><span class="sr">Password</span><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/></svg><input name="password" type="password" placeholder="Password" autocomplete="current-password" required {{if .Name}}autofocus{{end}}></label>
{{if .Error}}<p class="err" role="alert">{{.Error}}</p>{{end}}
<button type="submit"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M15 3h4a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2h-4"/><path d="M10 17l5-5-5-5"/><path d="M15 12H3"/></svg>Sign in</button>
</form>
{{if .NoUsers}}<p class="note">This station has no account yet. Make one on the station with <code>./setup.sh</code>, or with <code>docker compose exec labs diphy user set NAME</code>.</p>{{end}}
</main></body></html>
`))

// ---------------------------------------------------------------- wrong tries

// tries slows down guessing: after a few wrong passwords from one address, it
// has to wait, longer each time, up to a quarter of an hour.
type tries struct {
	mu sync.Mutex
	m  map[string]*try
}

type try struct {
	fails int
	until time.Time
	last  time.Time
}

const (
	freeTries = 5
	firstWait = 30 * time.Second
	maxWait   = 15 * time.Minute
)

func (t *tries) wait(ip string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if x := t.m[ip]; x != nil {
		return time.Until(x.until)
	}
	return 0
}

func (t *tries) fail(ip string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.m == nil {
		t.m = map[string]*try{}
	}
	for k, x := range t.m { // forget addresses quiet for an hour
		if now.Sub(x.last) > time.Hour {
			delete(t.m, k)
		}
	}
	x := t.m[ip]
	if x == nil {
		x = &try{}
		t.m[ip] = x
	}
	x.fails++
	x.last = now
	if x.fails >= freeTries {
		x.until = now.Add(min(maxWait, firstWait<<min(x.fails-freeTries, 10)))
	}
}

func (t *tries) succeed(ip string) {
	t.mu.Lock()
	delete(t.m, ip)
	t.mu.Unlock()
}

func retryAfter(d time.Duration) string {
	return strconv.Itoa(int((d + time.Second - 1) / time.Second))
}

func minutes(d time.Duration) string {
	if d <= time.Minute {
		return "a minute"
	}
	return strconv.Itoa(int((d+time.Minute-1)/time.Minute)) + " minutes"
}
