// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"net/http"
	"net/url"
	"strings"
)

// SameOrigin is a WebSocket CheckOrigin for tools behind the Labs proxy: it
// accepts pages served from the host the browser used, which through Labs is
// X-Forwarded-Host (the proxy rewrites Host). Other sites cannot steer a radio.
func SameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // not a browser
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	return strings.EqualFold(u.Host, host)
}
