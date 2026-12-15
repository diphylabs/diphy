// SPDX-License-Identifier: AGPL-3.0-or-later

// Package auth is who may use a station. People sign in to Labs with a name and
// a password and get a session (Store). The services of the station (Labs, the
// tools, the Observatory's agents, the health checks) prove themselves to each
// other with the station's token, LABS_TOKEN, which setup.sh makes. There is one
// role: whoever is signed in may do everything.
package auth

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
)

// TokenEnv names the setting that holds the station's token.
const TokenEnv = "LABS_TOKEN"

const minToken = 32

// Token is the station's token, or "" when it is not set.
func Token() string { return strings.TrimSpace(os.Getenv(TokenEnv)) }

// Configured says why the station's token cannot be used, or nil. Labs and every
// tool refuse to start without one: an unset token would leave them open.
func Configured() error {
	switch t := Token(); {
	case t == "":
		return errors.New(TokenEnv + " is not set: run ./setup.sh, which makes one")
	case len(t) < minToken:
		return fmt.Errorf("%s is too short: it needs at least %d characters", TokenEnv, minToken)
	}
	return nil
}

// Authorize adds the station's token to a request one service makes to another.
func Authorize(r *http.Request) {
	if t := Token(); t != "" {
		r.Header.Set("Authorization", "Bearer "+t)
	}
}

// FromService reports whether a request carries the station's token.
func FromService(r *http.Request) bool {
	t := Token()
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && t != "" && subtle.ConstantTimeCompare([]byte(got), []byte(t)) == 1
}

// UserHeader carries the signed-in person's name from Labs' proxy to a tool.
const UserHeader = "X-Diphy-User"

// SignedIn is who a request came from, as Labs' proxy says: "" when it came from a
// service, or without the station's token (then nobody vouches for the name).
func SignedIn(r *http.Request) string {
	if !FromService(r) {
		return ""
	}
	return r.Header.Get(UserHeader)
}

// Service lets through only the requests that carry the station's token. It
// guards a tool's own server, which Labs' proxy, other tools and the tool's
// health check reach; people reach it through Labs, signed in.
func Service(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !FromService(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="diphy"`)
			http.Error(w, "this service answers Labs and the station's services only", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}
