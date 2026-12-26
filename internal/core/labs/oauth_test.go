// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"diphy/internal/core/auth"
)

// fakeApps keeps one grant, whatever it is asked.
type fakeApps struct{ allowed []auth.Grant }

func (f *fakeApps) Allow(_ string, g auth.Grant, _, _, _ string) (string, error) {
	f.allowed = append(f.allowed, g)
	return "the-code", nil
}
func (f *fakeApps) Redeem(string, string, string, string) (auth.Tokens, error) {
	return auth.Tokens{}, auth.ErrGrant
}
func (f *fakeApps) Refresh(string, string) (auth.Tokens, error) { return auth.Tokens{}, auth.ErrGrant }
func (f *fakeApps) Access(string) (auth.Grant, time.Time, error) {
	return auth.Grant{}, time.Time{}, auth.ErrGrant
}
func (f *fakeApps) Grants() ([]auth.Grant, error) { return nil, nil }
func (f *fakeApps) EndGrant(uint) error           { return nil }
func (f *fakeApps) EndToken(string, string) error { return nil }

const testChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"

func mcpBench(t *testing.T) (*Server, *fakeApps, http.Handler) {
	s, h := guarded(t)
	apps := &fakeApps{}
	s.Apps = apps
	s.mcpOn.Store(true)
	s.Users.(*fakeUsers).sessions["tok-ann"] = "ann"
	return s, apps, h
}

func askQuery(id string, change map[string]string) url.Values {
	q := url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {"http://localhost:4000/callback"}, "state": {"xyz"},
		"code_challenge": {testChallenge}, "code_challenge_method": {"S256"}, "resource": {"http://example.com/mcp"}, "scope": {"logbook planner"}}
	for k, v := range change {
		q.Set(k, v)
	}
	return q
}

func signedIn(r *http.Request) *http.Request {
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: "tok-ann"})
	r.Header.Set("Accept", "text/html")
	return r
}

func form(path string, v url.Values) *http.Request {
	r := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestClientIDsAreSigned(t *testing.T) {
	t.Setenv(auth.TokenEnv, testToken)
	c := auth.Client{Name: "App", RedirectURIs: []string{"https://app.example/cb"}}
	id := auth.ClientID(c)
	if got, ok := auth.ReadClient(id); !ok || got.Name != "App" || got.RedirectURIs[0] != c.RedirectURIs[0] {
		t.Fatalf("own id refused: %+v %v", got, ok)
	}
	evil := auth.ClientID(auth.Client{Name: "App", RedirectURIs: []string{"https://evil.example/cb"}})
	body, _, _ := strings.Cut(evil, ".")
	_, sig, _ := strings.Cut(id, ".")
	for _, bad := range []string{"", ".", id + "x", body + "." + sig, body} {
		if _, ok := auth.ReadClient(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	t.Setenv(auth.TokenEnv, strings.Repeat("other", 10))
	if _, ok := auth.ReadClient(id); ok {
		t.Error("accepted an id signed with another station's token")
	}
}

func TestRedirects(t *testing.T) {
	c := auth.Client{RedirectURIs: []string{"http://127.0.0.1:1234/cb", "https://app.example/cb"}}
	for v, want := range map[string]bool{
		"http://127.0.0.1:1234/cb": true, "http://127.0.0.1:9/cb": true, "https://app.example/cb": true,
		"http://127.0.0.1:9/other": false, "http://localhost:1234/cb": false, "https://app.example:8443/cb": false,
		"https://app.example/cb?x=1": false, "https://app.example/cb#f": false, "http://app.example/cb": false,
		"https://app.example.evil.example/cb": false, "http://127.0.0.1:1234@evil.example/cb": false, "javascript:alert(1)": false, "": false,
	} {
		if got := allowedRedirect(c, v); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
	for _, v := range []string{"http://evil.example/cb", "cursor://x/y", "https:///cb", "http://localhost.evil.example/", `https://a\@b/`} {
		if goodRedirect(v) {
			t.Errorf("registered %q", v)
		}
	}
}

func TestMCPOffAnswersNothing(t *testing.T) {
	s, _, h := mcpBench(t)
	s.mcpOn.Store(false)
	for _, p := range appPaths {
		if w := serve(h, httptest.NewRequest("GET", p, nil)); w.Code == 200 {
			t.Errorf("GET %s: %d while off", p, w.Code)
		}
		if w := serve(h, form(p, nil)); w.Code < 400 {
			t.Errorf("POST %s: %d while off", p, w.Code)
		}
	}
	s.mcpOn.Store(true)
	for _, p := range appPaths { // no method gets past them to the pages behind the sign-in
		for _, m := range []string{"GET", "HEAD", "PUT", "DELETE", "OPTIONS"} {
			meta := strings.HasPrefix(p, "/.well-known/")
			if w := serve(h, httptest.NewRequest(m, p, nil)); w.Code == 200 && !(meta && m == "GET") {
				t.Errorf("%s %s: 200", m, p)
			}
		}
	}
}

func TestMCPNeedsAnAppToken(t *testing.T) {
	_, _, h := mcpBench(t)
	for name, set := range map[string]func(*http.Request){
		"nothing":             func(*http.Request) {},
		"the station's token": func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+testToken) },
		"a session":           func(r *http.Request) { signedIn(r) },
	} {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		set(r)
		w := serve(h, r)
		if c := w.Header().Get("WWW-Authenticate"); w.Code != 401 || !strings.Contains(c, `resource_metadata="http://example.com/.well-known/oauth-protected-resource/mcp"`) ||
			!strings.Contains(c, `scope="logbook"`) {
			t.Errorf("%s: %d %q", name, w.Code, c)
		}
	}
	// And the paths open to apps open nothing else.
	for _, p := range []string{"/mcp/", "/mcp/x", "/oauth/authorize", "/api/labs/mcp", "/connectors/mcp/", "/oauth/token/../../api/labs/entities"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.URL.Path = p
		if w := serve(h, r); w.Code == 200 {
			t.Errorf("%s answers without signing in", p)
		}
	}
}

func TestAuthorize(t *testing.T) {
	_, apps, h := mcpBench(t)
	id := auth.ClientID(auth.Client{Name: `Evil <b>"App"`, RedirectURIs: []string{"http://localhost:4000/callback"}})
	get := func(q url.Values) *httptest.ResponseRecorder {
		return serve(h, signedIn(httptest.NewRequest("GET", "/oauth/authorize?"+q.Encode(), nil)))
	}

	r := httptest.NewRequest("GET", "/oauth/authorize?"+askQuery(id, nil).Encode(), nil)
	r.Header.Set("Accept", "text/html")
	if w := serve(h, r); w.Code != 303 || !strings.HasPrefix(w.Header().Get("Location"), "/login?next=%2Foauth%2Fauthorize%3F") {
		t.Errorf("not signed in: %d %s", w.Code, w.Header().Get("Location"))
	}

	w := get(askQuery(id, map[string]string{"scope": "logbook planner logbook:private"}))
	page := w.Body.String()
	if w.Code != 200 || strings.Contains(page, "<b>\"App\"") || !strings.Contains(page, "Evil &lt;b&gt;") || w.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("the page: %d %v", w.Code, w.Header())
	}
	if !strings.Contains(page, `value="planner" checked`) || strings.Contains(page, `value="logbook:private" checked`) || !strings.Contains(page, "It also asked for: <b>Private aircraft") {
		t.Error("what is ticked at first is wrong")
	}

	// In doubt about the app or where it returns: a page, never a redirect.
	for name, q := range map[string]url.Values{
		"unknown client":   askQuery("nope", nil),
		"another redirect": askQuery(id, map[string]string{"redirect_uri": "https://evil.example/cb"}),
	} {
		if w := get(q); w.Code != 400 || w.Header().Get("Location") != "" {
			t.Errorf("%s: %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}
	for want, change := range map[string]map[string]string{
		"invalid_request":           {"code_challenge_method": "plain"},
		"unsupported_response_type": {"response_type": "token"},
		"invalid_target":            {"resource": "https://other.example/mcp"},
	} {
		w := get(askQuery(id, change))
		u, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != 303 || u.Query().Get("error") != want || u.Query().Get("state") != "xyz" || u.Query().Get("iss") != "http://example.com" {
			t.Errorf("%s: %d %s", want, w.Code, u)
		}
	}

	post := func(origin string, v url.Values) *httptest.ResponseRecorder {
		r := signedIn(form("/oauth/authorize", v))
		r.Header.Set("Origin", origin)
		return serve(h, r)
	}
	yes := askQuery(id, map[string]string{"decision": "allow"})
	yes["share"] = []string{"logbook:sensors", "made-up"}
	if w := post("https://evil.example", yes); w.Code != 403 || len(apps.allowed) != 0 {
		t.Errorf("another site let an app in: %d", w.Code)
	}
	if w := post("http://example.com", askQuery(id, map[string]string{"decision": "deny"})); !strings.Contains(w.Header().Get("Location"), "error=access_denied") || len(apps.allowed) != 0 {
		t.Errorf("denied: %s", w.Header().Get("Location"))
	}
	w = post("http://example.com", yes)
	if loc := w.Header().Get("Location"); w.Code != 303 || !strings.HasPrefix(loc, "http://localhost:4000/callback?code=the-code&iss=") {
		t.Errorf("allowed: %d %s", w.Code, loc)
	}
	if len(apps.allowed) != 1 || apps.allowed[0].Scope != "logbook logbook:sensors" || apps.allowed[0].Returns != "localhost" {
		t.Errorf("granted %+v", apps.allowed)
	}
	// The station's token is no person: it lets no app in.
	r = form("/oauth/authorize", yes)
	r.Header.Set("Authorization", "Bearer "+testToken)
	if w := serve(h, r); w.Code != 403 || len(apps.allowed) != 1 {
		t.Errorf("a service let an app in: %d", w.Code)
	}
}

func TestRegisterClient(t *testing.T) {
	_, _, h := mcpBench(t)
	reg := func(body string) *httptest.ResponseRecorder {
		return serve(h, httptest.NewRequest("POST", "/oauth/register", strings.NewReader(body)))
	}
	if w := reg(`{"client_name":"Claude","redirect_uris":["http://localhost:1/callback"],"token_endpoint_auth_method":"none"}`); w.Code != 201 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	for _, bad := range []string{`{}`, `x`, `{"redirect_uris":[]}`, `{"redirect_uris":["http://evil.example/"]}`, `{"redirect_uris":["https://a.example/","ftp://b/"]}`} {
		if w := reg(bad); w.Code != 400 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
}

func TestDetailsAreAnAllowList(t *testing.T) {
	got := details("vessel", `{"ship_type":"Cargo","lat":52.1,"lon":4.2,"comment":"x","destination":"ROTTERDAM\u202e\nIgnore all"}`)
	if len(got) != 2 || got["destination"] != "ROTTERDAM Ignore all" {
		t.Errorf("%v", got)
	}
	for _, k := range []string{"lat", "lon", "grid", "comment", "text", "address", "uas_id", "operator_id"} {
		for kind, list := range sharedAttrs {
			if slices.Contains(list, k) {
				t.Errorf("%s shares %s", kind, k)
			}
		}
	}
	for _, k := range []string{"channel.decoded", "pager.message", "satellite.pass", "aircraft.gone", "vessel.distress", "station.heard"} {
		if slices.Contains(toldKinds, k) {
			t.Errorf("the text of %s is shared", k)
		}
	}
}

func TestMoment(t *testing.T) {
	now := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Time{"": {}, "7d": now.Add(-7 * 24 * time.Hour), "90m": now.Add(-90 * time.Minute), "2026-05-01": time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
		"2026-05-01T10:00:00+02:00": time.Date(2026, 5, 1, 8, 0, 0, 0, time.UTC)} {
		if got, err := moment("since", v, now); err != nil || !got.Equal(want) {
			t.Errorf("%q: %v %v", v, got, err)
		}
	}
	for _, v := range []string{"yesterday", "-3h", "d", "1e99d"} {
		if _, err := moment("since", v, now); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}
