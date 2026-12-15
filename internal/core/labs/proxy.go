// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"diphy/internal/core/auth"
)

// proxy serves /tools/<id>/... from the tool's own service, so every tool lives
// under one address (its page, API and WebSockets alike).
func (s *Server) proxy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	base, ok := s.toolURL(id)
	if !ok {
		s.toolDown(w, id)
		return
	}
	target, err := url.Parse(base)
	if err != nil {
		http.Error(w, "bad tool URL", http.StatusBadGateway)
		return
	}
	prefix := "/tools/" + id
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = strings.TrimSuffix(target.Path, "/") + "/" + strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, prefix), "/")
			pr.Out.URL.RawPath = ""
			pr.SetXForwarded()
			pr.Out.Header.Set("X-Forwarded-Prefix", prefix)
			// The tool trusts Labs, not the browser: it gets the station's token in place
			// of the person's session, which stays with Labs.
			pr.Out.Header.Del("Cookie")
			for _, c := range r.Cookies() {
				if c.Name != SessionCookie {
					pr.Out.AddCookie(c)
				}
			}
			auth.Authorize(pr.Out)
			pr.Out.Header.Del(auth.UserHeader) // only Labs says who it is
			if name := UserOf(r); name != "" {
				pr.Out.Header.Set(auth.UserHeader, name)
			}
		},
		// The tools send no cache headers: keep their pages from outliving an update, as /ui/ does.
		ModifyResponse: func(res *http.Response) error {
			if res.Header.Get("Cache-Control") == "" {
				res.Header.Set("Cache-Control", "no-cache")
			}
			return nil
		},
		FlushInterval: -1, // stream (live feeds)
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			s.toolDown(w, id)
		},
	}
	rp.ServeHTTP(w, r)
}

// toolDown answers for a tool whose service is not running: not installed on this
// station (setup.sh adds it), or installed and stopped.
func (s *Server) toolDown(w http.ResponseWriter, id string) {
	name := id
	for _, t := range Catalog {
		if t.ID == id {
			name = t.Name
		}
	}
	title, body := name+" is not running",
		`<p>Its service has not checked in with Labs. This page retries every few seconds.</p><p>With Docker: <code>docker compose up -d `+html.EscapeString(id)+`</code></p>`
	if s.Installed != nil && !s.Installed[id] {
		title, body = name+" is not installed here",
			`<p>This station does not run it yet. To add it, run <code>./setup.sh</code> again and tick it.</p>`
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="refresh" content="5"><title>%[1]s · Diphy Labs</title><link rel="stylesheet" href="/ui/diphy.css"><script src="/ui/diphy.js"></script>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--text);font:14px/1.5 var(--font)}
main{max-width:460px;padding:24px 16px}h1{font:600 18px/1.3 var(--font-display);margin:0 0 8px;color:var(--strong)}p{color:var(--muted)}a{color:var(--primary)}code{background:var(--chip);padding:1px 5px;border-radius:4px}</style></head>
<body><main><h1>%[2]s</h1>%[3]s<p><a href="/">← Diphy Labs</a></p></main></body></html>`,
		html.EscapeString(name), html.EscapeString(title), body)
}
