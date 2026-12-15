// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"diphy/internal/core/auth"
)

// fakeUsers is a Users with one user, "ann" / "correct horse".
type fakeUsers struct{ sessions map[string]string }

func (f *fakeUsers) Check(name, pw string) (auth.User, bool) {
	if auth.NormalName(name) == "ann" && pw == "correct horse" {
		return auth.User{ID: 1, Name: "ann"}, true
	}
	return auth.User{}, false
}

func (f *fakeUsers) Open(u auth.User) (string, error) {
	tok := "tok-" + u.Name
	f.sessions[tok] = u.Name
	return tok, nil
}

func (f *fakeUsers) Session(tok string) (string, bool) { n, ok := f.sessions[tok]; return n, ok }
func (f *fakeUsers) Close(tok string)                  { delete(f.sessions, tok) }
func (f *fakeUsers) Count() (int64, error)             { return 1, nil }

const testToken = "a-station-token-of-at-least-32-characters"

func guarded(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	t.Setenv(auth.TokenEnv, testToken)
	s := &Server{Users: &fakeUsers{sessions: map[string]string{}}}
	mux := http.NewServeMux()
	s.Register(mux)
	mux.HandleFunc("/ui/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return s, s.Guard(mux)
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func signInForm(name, pw string) *http.Request {
	r := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"name": {name}, "password": {pw}, "next": {"/tools/aircraft/"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestGuardWithoutSession(t *testing.T) {
	_, h := guarded(t)
	page := httptest.NewRequest("GET", "/tools/aircraft/?radio=a", nil)
	page.Header.Set("Accept", "text/html,application/xhtml+xml")
	w := serve(h, page)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login?next=%2Ftools%2Faircraft%2F%3Fradio%3Da" {
		t.Errorf("a page: %d to %q, want the sign-in page", w.Code, w.Header().Get("Location"))
	}
	// A browser that sends no Fetch Metadata and only */* (Brave, some extensions
	// and proxies) still goes to the sign-in page when it opens a page.
	for _, p := range []string{"/", "/handbook/", "/tools/aircraft/", "/logbook/index.html"} {
		w := serve(h, httptest.NewRequest("GET", p, nil))
		if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/login?next=") {
			t.Errorf("%s with no hints: %d to %q, want the sign-in page", p, w.Code, w.Header().Get("Location"))
		}
	}
	nav := httptest.NewRequest("GET", "/", nil)
	nav.Header.Set("Sec-Fetch-Mode", "navigate")
	nav.Header.Set("Accept", "*/*")
	if w := serve(h, nav); w.Code != http.StatusSeeOther {
		t.Errorf("a navigation: %d, want the sign-in page", w.Code)
	}
	fetch := httptest.NewRequest("GET", "/tools/aircraft/", nil)
	fetch.Header.Set("Sec-Fetch-Dest", "empty")
	if w := serve(h, fetch); w.Code != http.StatusUnauthorized {
		t.Errorf("a script's fetch: %d, want 401", w.Code)
	}
	for _, p := range []string{"/api/labs/tools", "/api/labs/session", "/tools/aircraft/api/radios", "/ui/diphy.js", "/ui/fonts/../diphy.js", "/map/style.json"} {
		w := serve(h, httptest.NewRequest("GET", p, nil))
		if w.Code != http.StatusUnauthorized || w.Header().Get("X-Diphy-Sign-In") != "/login" {
			t.Errorf("%s: %d, want 401 with the sign-in hint", p, w.Code)
		}
	}
	for _, p := range []string{"/login", "/ui/diphy.css", "/ui/mark.png", "/ui/fonts/red-hat-text-latin.woff2"} {
		if w := serve(h, httptest.NewRequest("GET", p, nil)); w.Code != http.StatusOK {
			t.Errorf("%s is for the sign-in page: %d", p, w.Code)
		}
	}
	if w := serve(h, httptest.NewRequest("POST", "/api/labs/events", strings.NewReader("[]"))); w.Code != http.StatusUnauthorized {
		t.Errorf("a tool's events without the token: %d", w.Code)
	}
}

func TestGuardServiceToken(t *testing.T) {
	_, h := guarded(t)
	r := httptest.NewRequest("GET", "/api/labs/tools", nil)
	r.Header.Set("Authorization", "Bearer "+testToken)
	if w := serve(h, r); w.Code != http.StatusOK {
		t.Errorf("with the station's token: %d", w.Code)
	}
	r.Header.Set("Authorization", "Bearer not-the-token")
	if w := serve(h, r); w.Code != http.StatusUnauthorized {
		t.Errorf("with another token: %d", w.Code)
	}
}

func TestSignInAndOut(t *testing.T) {
	_, h := guarded(t)
	if w := serve(h, signInForm("ann", "wrong")); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "do not match") {
		t.Fatalf("a wrong password: %d", w.Code)
	}
	w := serve(h, signInForm("Ann", "correct horse"))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/tools/aircraft/" {
		t.Fatalf("signing in: %d to %q", w.Code, w.Header().Get("Location"))
	}
	var c *http.Cookie
	for _, k := range w.Result().Cookies() {
		if k.Name == SessionCookie {
			c = k
		}
	}
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("session cookie %+v", c)
	}

	r := httptest.NewRequest("GET", "/api/labs/session", nil)
	r.AddCookie(c)
	if w := serve(h, r); w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"ann"`) {
		t.Errorf("signed in: %d %s", w.Code, w.Body)
	}

	other := httptest.NewRequest("POST", "/api/labs/watches", strings.NewReader("{}"))
	other.Header.Set("Origin", "https://elsewhere.example")
	other.AddCookie(c)
	if w := serve(h, other); w.Code != http.StatusForbidden {
		t.Errorf("a change from another site: %d", w.Code)
	}

	out := httptest.NewRequest("POST", "/logout", nil)
	out.AddCookie(c)
	if w := serve(h, out); w.Code != http.StatusNoContent {
		t.Errorf("signing out: %d", w.Code)
	}
	if w := serve(h, r); w.Code != http.StatusUnauthorized {
		t.Errorf("after signing out: %d", w.Code)
	}
}

func TestSignInFromAnotherSite(t *testing.T) {
	_, h := guarded(t)
	r := signInForm("ann", "correct horse")
	r.Header.Set("Origin", "https://elsewhere.example")
	if w := serve(h, r); w.Code != http.StatusForbidden {
		t.Errorf("a sign-in posted from another site: %d", w.Code)
	}
}

func TestWrongTriesWait(t *testing.T) {
	s, h := guarded(t)
	for i := 0; i < freeTries; i++ {
		serve(h, signInForm("ann", "guess"))
	}
	w := serve(h, signInForm("ann", "correct horse"))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("after %d wrong tries the right one: %d, want 429", freeTries, w.Code)
	}
	s.tries.m["192.0.2.1"].until = time.Now().Add(-time.Second) // the wait is over
	if w := serve(h, signInForm("ann", "correct horse")); w.Code != http.StatusSeeOther {
		t.Errorf("after the wait: %d", w.Code)
	}
	if _, kept := s.tries.m["192.0.2.1"]; kept {
		t.Error("signing in does not clear the wrong tries")
	}
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"": "/", "/": "/", "/tools/aircraft/?x=1": "/tools/aircraft/?x=1",
		"//evil.example/": "/", "/\\evil.example": "/", "https://evil.example/": "/",
		"javascript:alert(1)": "/", "tools/": "/", "/login?next=/x": "/",
	} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProxyHandsTheToolTheToken(t *testing.T) {
	s, h := guarded(t)
	var got *http.Request
	tool := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Clone(r.Context()) }))
	defer tool.Close()
	s.tools["aircraft"] = &registration{tool: Tool{ID: "aircraft"}, url: tool.URL, beat: time.Now()}
	tok, _ := s.Users.Open(auth.User{Name: "ann"})

	r := httptest.NewRequest("GET", "/tools/aircraft/api/radios", nil)
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	r.AddCookie(&http.Cookie{Name: "map", Value: "keep"})
	r.Header.Set(auth.UserHeader, "mallory") // a browser cannot say who it is
	if w := serve(h, r); w.Code != http.StatusOK {
		t.Fatalf("through the proxy: %d", w.Code)
	}
	if got.Header.Get("Authorization") != "Bearer "+testToken {
		t.Errorf("the tool got Authorization %q", got.Header.Get("Authorization"))
	}
	if u := got.Header.Get(auth.UserHeader); u != "ann" {
		t.Errorf("the tool was told the user is %q", u)
	}
	if _, err := got.Cookie(SessionCookie); err == nil {
		t.Error("the session cookie reached the tool")
	}
	if c, err := got.Cookie("map"); err != nil || c.Value != "keep" {
		t.Error("the tool's own cookies are lost")
	}
}
