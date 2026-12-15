// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHashVerify(t *testing.T) {
	h, err := Hash("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "pbkdf2-sha256$600000$") {
		t.Errorf("stored form %q", h)
	}
	if !Verify("correct horse", h) {
		t.Error("the right password is refused")
	}
	for _, bad := range []string{"correct hors", "Correct horse", ""} {
		if Verify(bad, h) {
			t.Errorf("%q is accepted", bad)
		}
	}
	if h2, _ := Hash("correct horse"); h2 == h {
		t.Error("two hashes of one password are the same: the salt is not random")
	}
	for _, broken := range []string{"", "plain", "md5$1$a$b", "pbkdf2-sha256$x$a$b", "pbkdf2-sha256$1$!!$b"} {
		if Verify("x", broken) {
			t.Errorf("stored form %q verifies", broken)
		}
	}
}

func TestCheckName(t *testing.T) {
	for _, ok := range []string{"operator", "Ann", "pa3xyz", "a.b-c_d@club"} {
		if CheckName(ok) != nil {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", " ", "-lead", "with space", "x/y", strings.Repeat("a", 65)} {
		if CheckName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if NormalName("  Ann ") != "ann" {
		t.Error("names are kept trimmed and in lower case")
	}
}

func TestCheckPassword(t *testing.T) {
	if CheckPassword("short") == nil || CheckPassword(strings.Repeat("x", 257)) == nil {
		t.Error("too short or too long accepted")
	}
	if CheckPassword("long enough") != nil {
		t.Error("a good password refused")
	}
}

func TestService(t *testing.T) {
	tok := strings.Repeat("t", 40)
	t.Setenv(TokenEnv, tok)
	h := Service(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, c := range []struct {
		auth string
		want int
	}{
		{"", http.StatusUnauthorized},
		{"Bearer wrong", http.StatusUnauthorized},
		{"Basic " + tok, http.StatusUnauthorized},
		{"Bearer " + tok, http.StatusNoContent},
	} {
		r := httptest.NewRequest("GET", "/api/radios", nil)
		if c.auth != "" {
			r.Header.Set("Authorization", c.auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("Authorization %q: %d, want %d", c.auth, w.Code, c.want)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set(UserHeader, "ann")
	if SignedIn(r) != "" {
		t.Error("a name without the station's token is believed")
	}
	Authorize(r)
	if !FromService(r) {
		t.Error("a request Authorize marked is not taken as from a service")
	}
	if SignedIn(r) != "ann" {
		t.Error("the name Labs' proxy passes on is lost")
	}
}

func TestConfigured(t *testing.T) {
	t.Setenv(TokenEnv, "")
	if Configured() == nil {
		t.Error("no token accepted")
	}
	t.Setenv(TokenEnv, "short")
	if Configured() == nil {
		t.Error("a short token accepted")
	}
	t.Setenv(TokenEnv, strings.Repeat("k", 32))
	if Configured() != nil {
		t.Error("a good token refused")
	}
	t.Setenv(TokenEnv, "")
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer ")
	if FromService(r) {
		t.Error("an empty token lets an empty bearer in")
	}
}
