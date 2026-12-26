// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"diphy/internal/core/auth"
)

// Labs is the OAuth authorization server of its own MCP endpoint (mcp.go), as the MCP
// authorization spec asks: OAuth 2.1's authorization code with PKCE, found through RFC 9728
// and RFC 8414 metadata, with RFC 7591 registration. An app sends the person's browser to
// /oauth/authorize; they sign in to Labs as always, see which app asks and choose what it
// may read.

// Apps is the apps let in over MCP (auth.Store; replaceable in tests).
type Apps interface {
	Allow(user string, g auth.Grant, clientID, challenge, redirect string) (code string, err error)
	Redeem(code, clientID, redirect, verifier string) (auth.Tokens, error)
	Refresh(token, clientID string) (auth.Tokens, error)
	Access(token string) (auth.Grant, time.Time, error)
	Grants() ([]auth.Grant, error)
	EndGrant(id uint) error
	EndToken(token, clientID string) error
}

const (
	mcpPath          = "/mcp"
	resourceMetaPath = "/.well-known/oauth-protected-resource"
	serverMetaPath   = "/.well-known/oauth-authorization-server"
)

// appPaths answer apps, which have no session: each checks what it needs itself. None of
// them takes the station's token, or a session. /oauth/authorize is not here: it is for a person.
var appPaths = []string{mcpPath, resourceMetaPath, resourceMetaPath + mcpPath, serverMetaPath, "/oauth/register", "/oauth/token", "/oauth/revoke"}

func (s *Server) registerOAuth(mux *http.ServeMux) {
	// Whatever the method: on a path without a session, nothing else on the mux may answer.
	only := func(method string, h http.HandlerFunc) http.HandlerFunc {
		return s.whenMCP(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != method {
				w.Header().Set("Allow", method)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			h(w, r)
		})
	}
	mux.HandleFunc(resourceMetaPath, only("GET", resourceMeta))
	mux.HandleFunc(resourceMetaPath+mcpPath, only("GET", resourceMeta))
	mux.HandleFunc(serverMetaPath, only("GET", serverMeta))
	mux.HandleFunc("/oauth/register", only("POST", registerClient))
	mux.HandleFunc("/oauth/token", only("POST", s.token))
	mux.HandleFunc("/oauth/revoke", only("POST", s.revoke))
	mux.HandleFunc("GET /oauth/authorize", s.whenMCP(s.authorize))
	mux.HandleFunc("POST /oauth/authorize", s.whenMCP(s.decide))
}

// whenMCP answers 404 while MCP is turned off.
func (s *Server) whenMCP(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Apps == nil || !s.mcpOn.Load() {
			http.Error(w, "MCP is turned off on this station: turn it on in Labs, under Connectors", http.StatusNotFound)
			return
		}
		h(w, r)
	}
}

// baseURL is the address the station was reached at, such as https://station.example.
func baseURL(r *http.Request) string {
	scheme, host := "http", r.Header.Get("X-Forwarded-Host")
	if secure(r) {
		scheme = "https"
	}
	if host == "" {
		host = r.Host
	}
	return scheme + "://" + strings.ToLower(host)
}

func resourceMeta(w http.ResponseWriter, r *http.Request) {
	base := baseURL(r)
	writeJSON(w, 200, map[string]any{"resource": base + mcpPath, "resource_name": "Diphy Labs", "authorization_servers": []string{base},
		"scopes_supported": defaultScopes(), "bearer_methods_supported": []string{"header"}})
}

func serverMeta(w http.ResponseWriter, r *http.Request) {
	base := baseURL(r)
	writeJSON(w, 200, map[string]any{"issuer": base, "authorization_endpoint": base + "/oauth/authorize", "token_endpoint": base + "/oauth/token",
		"registration_endpoint": base + "/oauth/register", "revocation_endpoint": base + "/oauth/revoke", "scopes_supported": allScopes(),
		"response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"},
		"grant_types_supported":                      []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported":      []string{"none"},
		"revocation_endpoint_auth_methods_supported": []string{"none"},
		"code_challenge_methods_supported":           []string{"S256"}, "authorization_response_iss_parameter_supported": true})
}

func oauthErr(w http.ResponseWriter, code int, kind, what string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, code, map[string]string{"error": kind, "error_description": what})
}

// ---------------------------------------------------------------- registering

const (
	maxRedirects = 5
	maxRedirect  = 500
)

// loopback: a redirect to a program on the computer the browser runs on.
func loopback(u *url.URL) bool {
	h := u.Hostname()
	ip := net.ParseIP(h)
	return strings.EqualFold(h, "localhost") || ip != nil && ip.IsLoopback()
}

// goodRedirect: https, or a program on the person's own computer.
func goodRedirect(v string) bool {
	u, err := url.Parse(v)
	if err != nil || len(v) > maxRedirect || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.ContainsAny(v, "# \\") {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && loopback(u)
}

// allowedRedirect: v is one of the client's, exactly; a program on the person's computer
// may pick another port each time (RFC 8252).
func allowedRedirect(c auth.Client, v string) bool {
	if !goodRedirect(v) {
		return false
	}
	noPort := func(v string) string {
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "http" || !loopback(u) {
			return v
		}
		u.Host = u.Hostname()
		return u.String()
	}
	return slices.ContainsFunc(c.RedirectURIs, func(reg string) bool { return reg == v || noPort(reg) == noPort(v) })
}

func registerClient(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string   `json:"client_name"`
		Redirects []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_client_metadata", "the registration is not in the form this call takes")
		return
	}
	if len(req.Redirects) == 0 || len(req.Redirects) > maxRedirects || !allOf(req.Redirects, goodRedirect) {
		oauthErr(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris: 1 to 5 addresses, each https or http on localhost")
		return
	}
	c := auth.Client{Name: plain(req.Name, 60), RedirectURIs: req.Redirects}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"client_id": auth.ClientID(c), "client_id_issued_at": time.Now().Unix(),
		"client_name": c.Name, "redirect_uris": c.RedirectURIs, "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
}

func allOf(list []string, ok func(string) bool) bool {
	return !slices.ContainsFunc(list, func(v string) bool { return !ok(v) })
}

// ---------------------------------------------------------------- letting an app in

// An S256 challenge: 32 bytes, base64url without padding.
var pkceChallenge = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// ask is what an app asks for, from the query of /oauth/authorize or the form on its page.
type ask struct {
	ClientID, Redirect, State, Challenge, Resource string
	Scopes                                         []string
	Client                                         auth.Client
}

// readAsk checks an app's request. stop: it was answered, with an error. As long as the
// client or its redirect is in doubt, the error stays on a page here: never a redirect.
func readAsk(w http.ResponseWriter, r *http.Request, q url.Values) (a ask, stop bool) {
	a = ask{ClientID: q.Get("client_id"), Redirect: q.Get("redirect_uri"), State: q.Get("state"), Challenge: q.Get("code_challenge"),
		Resource: q.Get("resource"), Scopes: strings.Fields(q.Get("scope"))}
	var ok bool
	if a.Client, ok = auth.ReadClient(a.ClientID); !ok {
		consentPage(w, http.StatusBadRequest, consentData{Error: "This station does not know the app that sent you here. Remove the station from the app and add it again."})
		return a, true
	}
	if a.Redirect == "" && len(a.Client.RedirectURIs) == 1 {
		a.Redirect = a.Client.RedirectURIs[0]
	}
	if !allowedRedirect(a.Client, a.Redirect) {
		consentPage(w, http.StatusBadRequest, consentData{Error: "The app wants the answer sent to an address it did not register. Nothing was shared."})
		return a, true
	}
	switch {
	case q.Get("response_type") != "code":
		a.answer(w, r, url.Values{"error": {"unsupported_response_type"}})
	case !pkceChallenge.MatchString(a.Challenge) || q.Get("code_challenge_method") != "S256":
		a.answer(w, r, url.Values{"error": {"invalid_request"}, "error_description": {"PKCE with S256 is required"}})
	case !ourResource(r, a.Resource):
		a.answer(w, r, url.Values{"error": {"invalid_target"}, "error_description": {"resource is not this station's MCP address"}})
	default:
		return a, false
	}
	return a, true
}

// ourResource: the token is wanted for this station's MCP endpoint (or, by older apps, unsaid).
func ourResource(r *http.Request, v string) bool {
	return v == "" || strings.EqualFold(strings.TrimRight(v, "/"), baseURL(r)+mcpPath) || strings.EqualFold(strings.TrimRight(v, "/"), baseURL(r))
}

// answer sends the browser back to the app, with who answers (RFC 9207).
func (a ask) answer(w http.ResponseWriter, r *http.Request, v url.Values) {
	u, err := url.Parse(a.Redirect)
	if err != nil {
		http.Error(w, "bad redirect", http.StatusBadRequest)
		return
	}
	if a.State != "" {
		v.Set("state", a.State)
	}
	v.Set("iss", baseURL(r))
	q := u.Query()
	for k := range v {
		q.Set(k, v.Get(k))
	}
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Location", u.String()) // allowedRedirect has checked it
	w.WriteHeader(http.StatusSeeOther)
}

// authorize shows who asks for what.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	a, stop := readAsk(w, r, r.URL.Query())
	if stop {
		return
	}
	d := consentData{App: a.Client.Name, Returns: returnsTo(a.Redirect), User: UserOf(r), Ask: a}
	if u, err := url.Parse(a.Redirect); err == nil {
		d.Local = loopback(u)
	}
	if d.App == "" {
		d.App = "An app without a name"
	}
	for _, x := range Shares {
		wants := slices.Contains(a.Scopes, x.Scope)
		if wants && !x.On { // off at first, even when the app asks: the page says it did
			d.Wants = append(d.Wants, x.Name)
		}
		x.On = x.Always || x.On && (wants || len(a.Scopes) == 0)
		d.Shares = append(d.Shares, x)
	}
	consentPage(w, http.StatusOK, d)
}

// decide takes the answer. Guard let it through only signed in and from Labs' own page.
func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	who := UserOf(r)
	if who == "" { // the station's token is no person
		http.Error(w, "someone signed in decides this", http.StatusForbidden)
		return
	}
	a, stop := readAsk(w, r, r.PostForm)
	if stop {
		return
	}
	if r.PostForm.Get("decision") != "allow" {
		a.answer(w, r, url.Values{"error": {"access_denied"}})
		return
	}
	g := auth.Grant{App: a.Client.Name, Returns: returnsTo(a.Redirect), Scope: strings.Join(cleanScopes(r.PostForm["share"]), " ")}
	if g.App == "" {
		g.App = g.Returns
	}
	code, err := s.Apps.Allow(who, g, a.ClientID, a.Challenge, a.Redirect)
	if err != nil {
		slog.Error("mcp: could not let the app in", "app", g.App, "err", err)
		a.answer(w, r, url.Values{"error": {"server_error"}})
		return
	}
	slog.Info("mcp: app let in", "app", g.App, "returns", g.Returns, "by", who, "scope", g.Scope)
	a.answer(w, r, url.Values{"code": {code}})
}

// returnsTo is where the answer goes, as shown to a person: a host, or localhost for a
// program on their own computer.
func returnsTo(redirect string) string {
	u, err := url.Parse(redirect)
	if err != nil {
		return ""
	}
	if loopback(u) {
		return "localhost"
	}
	return plain(u.Host, 255)
}

// ---------------------------------------------------------------- tokens

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := r.ParseForm(); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "the form could not be read")
		return
	}
	f := r.PostForm
	id := f.Get("client_id")
	if _, ok := auth.ReadClient(id); !ok {
		oauthErr(w, http.StatusUnauthorized, "invalid_client", "this station does not know the client: register again")
		return
	}
	if !ourResource(r, f.Get("resource")) {
		oauthErr(w, http.StatusBadRequest, "invalid_target", "resource is not this station's MCP address")
		return
	}
	var t auth.Tokens
	var err error
	switch f.Get("grant_type") {
	case "authorization_code":
		t, err = s.Apps.Redeem(f.Get("code"), id, f.Get("redirect_uri"), f.Get("code_verifier"))
	case "refresh_token":
		t, err = s.Apps.Refresh(f.Get("refresh_token"), id)
	default:
		oauthErr(w, http.StatusBadRequest, "unsupported_grant_type", "authorization_code or refresh_token")
		return
	}
	switch {
	case errors.Is(err, auth.ErrGrant):
		oauthErr(w, http.StatusBadRequest, "invalid_grant", err.Error())
	case err != nil:
		slog.Error("mcp: tokens", "err", err)
		oauthErr(w, http.StatusInternalServerError, "server_error", "Labs could not make the tokens")
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"access_token": t.Access, "token_type": "Bearer", "expires_in": int(auth.AccessTTL / time.Second),
			"refresh_token": t.Refresh, "scope": t.Scope})
	}
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := r.ParseForm(); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "the form could not be read")
		return
	}
	if err := s.Apps.EndToken(r.PostForm.Get("token"), r.PostForm.Get("client_id")); err != nil {
		oauthErr(w, http.StatusInternalServerError, "server_error", "Labs could not revoke the token")
		return
	}
	w.WriteHeader(http.StatusOK) // also for a token nobody knows
}

// ---------------------------------------------------------------- the page

type consentData struct {
	Error, App, Returns, User string
	Local                     bool // it goes back to a program on this computer
	Shares                    []Share
	Wants                     []string // asked for by the app, off until ticked
	Ask                       ask
}

func consentPage(w http.ResponseWriter, code int, d consentData) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "frame-ancestors 'none'")
	h.Set("Referrer-Policy", "same-origin") // not no-referrer: the form would then say "Origin: null"
	w.WriteHeader(code)
	_ = consentTmpl.Execute(w, d)
}

var consentTmpl = template.Must(template.New("consent").Funcs(template.FuncMap{"join": func(v []string) string { return strings.Join(v, ", ") }}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Connect an app · Diphy Labs</title>
<link rel="icon" href="/ui/favicon.png" type="image/png">
<link rel="stylesheet" href="/ui/diphy.css">
<script>try{var t=localStorage.getItem('diphy.theme');document.documentElement.dataset.theme=t==='daylight'||t==='midnight'?t:matchMedia('(prefers-color-scheme: light)').matches?'daylight':'midnight'}catch(e){}</script>
<style>
body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--text);font:14px/1.5 var(--font)}
main{width:100%;max-width:460px;padding:24px 16px;box-sizing:border-box}
.brand{display:flex;align-items:center;gap:8px;margin:0 0 18px;color:var(--muted)}
h1{margin:0 0 6px;font:700 21px/1.3 var(--font-display);color:var(--strong);overflow-wrap:anywhere}
p{margin:0 0 14px;color:var(--text-soft)}
p b{color:var(--strong);overflow-wrap:anywhere}
.warn{padding:9px 12px;border:1px solid var(--line-hi,var(--line));border-left:3px solid var(--warn);border-radius:6px;font-size:13px}
fieldset{border:0;border-top:1px solid var(--line);margin:0 0 14px;padding:0}
legend{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0)}
label{display:grid;grid-template-columns:18px minmax(0,1fr);gap:2px 10px;padding:10px 2px;border-bottom:1px solid var(--line);cursor:pointer}
label input{width:16px;height:16px;margin:2px 0 0;accent-color:var(--primary)}
label b{color:var(--strong);font-weight:600}
label span{grid-column:2;color:var(--muted);font-size:12.5px}
.never{font-size:13px;color:var(--muted)}
.row{display:flex;gap:10px;justify-content:flex-end}
button{font:inherit;font-weight:600;height:38px;padding:0 18px;border-radius:999px;cursor:pointer;color:var(--text);background:var(--panel2);border:1px solid var(--line)}
button.go{background:var(--primary-bg);border-color:var(--primary-line);color:var(--primary-text)}
button:hover{border-color:var(--primary)}
:focus-visible{outline:2px solid var(--accent2);outline-offset:2px}
</style></head>
<body><main>
<div class="brand"><img src="/ui/mark.png" width="26" height="26" alt="">Diphy Labs</div>
{{if .Error}}<h1>The app could not be connected</h1><p role="alert">{{.Error}}</p><p><a href="/connectors/mcp/">MCP in Labs</a></p>
{{else}}<h1>Let {{.App}} read this station?</h1>
<p>It will be told what you tick below, as <b>{{.User}}</b>, until you disconnect it. It cannot change anything. The answer goes to <b>{{if .Local}}this computer{{else}}{{.Returns}}{{end}}</b>.</p>
<p class="warn">{{if .Local}}Only go on if you just started this from an app on this computer. The app chose its own name: Labs cannot check it.{{else}}Only go on if you just started this yourself, and you trust {{.Returns}}. The app chose its own name: Labs cannot check it.{{end}} What it reads goes to whoever runs its model.</p>
{{if .Wants}}<p>It also asked for: <b>{{join .Wants}}</b>. Tick them if you agree.</p>{{end}}
<form method="post" action="/oauth/authorize">
<input type="hidden" name="response_type" value="code"><input type="hidden" name="code_challenge_method" value="S256">
<input type="hidden" name="client_id" value="{{.Ask.ClientID}}"><input type="hidden" name="redirect_uri" value="{{.Ask.Redirect}}">
<input type="hidden" name="state" value="{{.Ask.State}}"><input type="hidden" name="code_challenge" value="{{.Ask.Challenge}}"><input type="hidden" name="resource" value="{{.Ask.Resource}}">
<fieldset><legend>What it may read</legend>
{{range .Shares}}<label><input type="checkbox" name="share" value="{{.Scope}}"{{if .On}} checked{{end}}{{if .Always}} disabled{{end}}><b>{{.Name}}</b><span>{{.About}}</span></label>
{{end}}</fieldset>
<p class="never">Never shared: positions and tracks, where the station is, pager and other received messages, recordings and pictures.</p>
<div class="row"><button type="submit" name="decision" value="deny">Cancel</button><button type="submit" name="decision" value="allow" class="go">Allow</button></div>
</form>{{end}}
</main></body></html>
`))
