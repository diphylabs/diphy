// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"diphy/internal/core/auth"
	"diphy/internal/core/events"
)

// An app connects over MCP as it would to a station, on PostgreSQL (see watch_db_test.go):
// it registers, someone signs in and lets it in, it gets its tokens and calls the tools.

type mcpStation struct {
	t     *testing.T
	b     *watchBench
	users *auth.Store
	srv   *httptest.Server
	http  *http.Client // with the person's session, not following redirects
	id    string       // the app's client id
}

func newMCPStation(t *testing.T) *mcpStation {
	b := newWatchBench(t)
	t.Setenv(auth.TokenEnv, testToken)
	st := &mcpStation{t: t, b: b, users: &auth.Store{DB: b.s.DB}}
	for _, err := range []error{auth.Migrate(b.s.DB), MigrateBookings(b.s.DB),
		b.s.DB.Exec("TRUNCATE labs_users, labs_sessions, labs_oauth_grants, labs_oauth_tokens, bookings, booking_runs RESTART IDENTITY CASCADE").Error, b.s.LoadMCP()} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.users.SetPassword("ann", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	b.s.Users, b.s.Apps = st.users, st.users
	b.s.mcpOn.Store(true)
	mux := http.NewServeMux()
	b.s.Register(mux)
	st.srv = httptest.NewServer(Gzip(b.s.Guard(mux)))
	t.Cleanup(st.srv.Close)
	st.http = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var reg struct {
		ID string `json:"client_id"`
	}
	resp, err := http.Post(st.srv.URL+"/oauth/register", "application/json", strings.NewReader(`{"client_name":"Test app","redirect_uris":["http://localhost/cb"]}`))
	if err != nil {
		t.Fatal(err)
	}
	st.json(resp, 201, &reg)
	st.id = reg.ID
	return st
}

func (st *mcpStation) json(resp *http.Response, code int, v any) {
	st.t.Helper()
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != code {
		st.t.Fatalf("%s: %d %s", resp.Request.URL.Path, resp.StatusCode, body)
	}
	if v != nil {
		if err := json.Unmarshal(body, v); err != nil {
			st.t.Fatal(err)
		}
	}
}

// allow signs ann in and lets the app in; it returns the code.
func (st *mcpStation) allow(share ...string) string {
	st.t.Helper()
	u, ok := st.users.Check("ann", "correct horse battery")
	if !ok {
		st.t.Fatal("ann cannot sign in")
	}
	tok, err := st.users.Open(u)
	if err != nil {
		st.t.Fatal(err)
	}
	v := askQuery(st.id, map[string]string{"redirect_uri": "http://localhost:5555/cb", "resource": st.srv.URL + "/mcp", "decision": "allow"})
	v["share"] = share
	r, _ := http.NewRequest("POST", st.srv.URL+"/oauth/authorize", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", st.srv.URL)
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	resp, err := st.http.Do(r)
	if err != nil {
		st.t.Fatal(err)
	}
	resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Host != "localhost:5555" || loc.Query().Get("code") == "" {
		st.t.Fatalf("no code: %d %s", resp.StatusCode, loc)
	}
	return loc.Query().Get("code")
}

type tokenAnswer struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Scope   string `json:"scope"`
	Error   string `json:"error"`
}

func (st *mcpStation) token(code int, v url.Values) (a tokenAnswer) {
	st.t.Helper()
	v.Set("client_id", st.id)
	resp, err := http.PostForm(st.srv.URL+"/oauth/token", v)
	if err != nil {
		st.t.Fatal(err)
	}
	st.json(resp, code, &a)
	return a
}

// The verifier of RFC 7636's example, whose challenge is testChallenge.
const testVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"

func (st *mcpStation) redeem(code int, c, verifier string) tokenAnswer {
	st.t.Helper()
	return st.token(code, url.Values{"grant_type": {"authorization_code"}, "code": {c}, "redirect_uri": {"http://localhost:5555/cb"}, "code_verifier": {verifier}})
}

func (st *mcpStation) refresh(code int, tok string) tokenAnswer {
	st.t.Helper()
	return st.token(code, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok}})
}

func (st *mcpStation) works(access string) bool {
	st.t.Helper()
	r, _ := http.NewRequest("POST", st.srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	r.Header.Set("Authorization", "Bearer "+access)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		st.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func (st *mcpStation) connect(access string) *mcp.ClientSession {
	st.t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: st.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(access)}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		st.t.Fatal(err)
	}
	st.t.Cleanup(func() { cs.Close() })
	return cs
}

// call runs a tool and returns its answer, as text and decoded into out.
func (st *mcpStation) call(cs *mcp.ClientSession, tool string, args map[string]any, out any) string {
	st.t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		st.t.Fatalf("%s: %v", tool, err)
	}
	txt := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		if out != nil {
			st.t.Fatalf("%s %v: %s", tool, args, txt)
		}
		return "error: " + txt
	}
	if out != nil {
		if err := json.Unmarshal([]byte(txt), out); err != nil {
			st.t.Fatalf("%s: %v in %s", tool, err, txt)
		}
	}
	return txt
}

func TestMCPTokens(t *testing.T) {
	st := newMCPStation(t)

	c := st.allow(scopePlanner)
	st.redeem(400, c, strings.Repeat("a", 43)) // someone who saw the code, without the verifier
	a := st.redeem(200, c, testVerifier)
	if a.Scope != "logbook planner" || !st.works(a.Access) {
		t.Fatalf("first tokens: %+v", a)
	}
	if st.works(a.Refresh) || st.works(c) || st.works("") {
		t.Error("something else than an access token opens MCP")
	}

	// A refresh gives a new pair; repeated at once (the answer got lost) it still works.
	b := st.refresh(200, a.Refresh)
	st.refresh(200, a.Refresh)
	if !st.works(b.Access) || !st.works(a.Access) {
		t.Error("tokens stopped working after a refresh")
	}
	// Coming back later, a used refresh token was copied: everything of the grant ends.
	st.b.s.DB.Exec("UPDATE labs_oauth_tokens SET used_at = used_at - interval '5 minutes' WHERE used_at IS NOT NULL")
	st.refresh(400, a.Refresh)
	if st.works(b.Access) {
		t.Error("the tokens live on after a refresh token was used twice")
	}
	st.refresh(400, b.Refresh)

	// So does a code used twice.
	c = st.allow()
	a = st.redeem(200, c, testVerifier)
	st.redeem(400, c, testVerifier)
	if st.works(a.Access) {
		t.Error("the tokens live on after a code was used twice")
	}

	// Another app cannot use this one's.
	a = st.redeem(200, st.allow(), testVerifier)
	mine := st.id
	st.id = auth.ClientID(auth.Client{Name: "other", RedirectURIs: []string{"http://localhost/cb"}})
	st.refresh(400, a.Refresh)
	st.id = mine

	// Out of time.
	st.b.s.DB.Exec("UPDATE labs_oauth_tokens SET expires_at = now() - interval '1 second' WHERE kind = 'access'")
	if st.works(a.Access) {
		t.Error("an access token works after it ran out")
	}
	a = st.refresh(200, a.Refresh)

	// Turned off, disconnected, a new password, the account gone: each shuts the app out.
	st.b.s.mcpOn.Store(false)
	if st.works(a.Access) {
		t.Error("works while MCP is off")
	}
	st.b.s.mcpOn.Store(true)
	if !st.works(a.Access) {
		t.Error("does not work once MCP is on again")
	}
	gs, err := st.users.Grants()
	if err != nil || len(gs) != 1 || gs[0].App != "Test app" || gs[0].User != "ann" || gs[0].UsedAt == nil {
		t.Fatalf("grants: %+v %v", gs, err)
	}
	if err := st.users.EndGrant(gs[0].ID); err != nil || st.works(a.Access) {
		t.Errorf("works after it was disconnected (%v)", err)
	}
	a = st.redeem(200, st.allow(), testVerifier)
	resp, _ := http.PostForm(st.srv.URL+"/oauth/revoke", url.Values{"client_id": {st.id}, "token": {a.Refresh}})
	st.json(resp, 200, nil)
	if st.works(a.Access) {
		t.Error("works after the app revoked its token")
	}
	a = st.redeem(200, st.allow(), testVerifier)
	if _, err := st.users.SetPassword("ann", "correct horse battery"); err != nil || st.works(a.Access) {
		t.Errorf("works after a new password (%v)", err)
	}
	a = st.redeem(200, st.allow(), testVerifier)
	if err := st.users.Remove("ann"); err != nil || st.works(a.Access) {
		t.Errorf("works after the user was removed (%v)", err)
	}
}

// Every text that must never reach an app has this in it.
const secret = "SECRET"

func (st *mcpStation) seed() {
	b := st.b
	now := time.Now()
	add := func(ago time.Duration, kind, key, name, source string, freq float64, attrs, event, summary string) {
		e := events.Entity{Kind: kind, Key: key, Name: name, Source: source, FreqHz: freq, Attrs: attrs, FirstSeen: now.Add(-48 * time.Hour), LastSeen: now.Add(-ago)}
		b.send(events.Event{Time: now.Add(-ago), Kind: event, Source: source, FreqHz: freq, Summary: summary, Data: `{"lat":52.1,"text":"SECRET"}`, Entity: &e})
	}
	add(1*time.Minute, "rf.signal", "observatory/signal/1", "FM broadcast", "observatory", 98.1e6, `{"service":"broadcast","modulation":"WFM","bandwidth_hz":180000,"band":"FM broadcast"}`, "signal.new", "New signal: FM broadcast")
	add(2*time.Minute, "aircraft", "adsb/icao/SECRET1", "KLM123", "aircraft", 1090e6, `{"operator":"KLM","callsign":"KLM123","type_code":"B738"}`, "aircraft.seen", "KLM123, 12 km away SECRET")
	add(3*time.Minute, "aircraft", "adsb/icao/SECRET2", "PH-PRIV", "aircraft", 1090e6, `{"registration":"PH-PRIV"}`, "aircraft.seen", "PH-PRIV SECRET")
	add(4*time.Minute, "vessel", "ais/mmsi/1", "EVER BIG", "vessels", 162e6, `{"class":"A","ship_type":"Cargo","service":"maritime"}`, "vessel.seen", "EVER BIG SECRET")
	add(5*time.Minute, "vessel", "ais/mmsi/2", "MY YACHT", "vessels", 162e6, `{"class":"B","ship_type":"Sailing","service":"maritime"}`, "vessel.seen", "MY YACHT SECRET")
	add(6*time.Minute, "vessel", "ais/mmsi/3", "NOT YET KNOWN", "vessels", 162e6, `{"class":"A","service":"maritime"}`, "vessel.seen", "SECRET")
	add(7*time.Minute, "pager", "pager/SECRET", "POCSAG SECRET", "receiver", 169.65e6, `{"address":"SECRET"}`, "pager.message", "SECRET")
	add(8*time.Minute, "station", "aprs/N0CALL", "N0CALL", "receiver", 144.8e6, `{"comment":"SECRET","lat":52.1,"grid":"SECRET"}`, "station.heard", "N0CALL SECRET")
	add(9*time.Minute, "sensor", "sensor/1", "Neighbour's thermometer", "sensors", 433.92e6, `{"model":"Acurite"}`, "sensor.reading", "Neighbour's thermometer: 21 °C")
	add(10*time.Minute, "channel", "receiver/145500000", "2 m calling", "receiver", 145.5e6, `{"mode":"NFM"}`, "channel.decoded", "Text: SECRET")
	add(11*time.Minute, "drone", "rid/x", "DRONE-1", "drones", 2402e6, `{"uas_id":"SECRET"}`, "drone.seen", "SECRET")
	add(12*time.Minute, "future.kind", "future/1", "SECRET", "future", 1e6, `{}`, "future.seen", "SECRET")
	b.send(events.Event{Time: now, Kind: "pager.message", Source: "receiver", Summary: "SECRET"}, // its entry was deleted
		events.Event{Time: now, Kind: "exposure.high", Source: "exposure", Summary: "Above the limit"})
	fm := b.entity("observatory/signal/1")
	b.s.DB.Exec("INSERT INTO entity_reviews (entity_id, label, note) VALUES (?, 'Radio Klara', 'SECRET note')", fm.ID)
	b.s.DB.Exec("INSERT INTO entity_tags (entity_id, tag) VALUES (?, 'favorite')", fm.ID)
	b.s.DB.Exec("INSERT INTO watches (name, query, appears) VALUES ('Klara on air', 'q=klara', true)")
	b.s.DB.Exec("INSERT INTO entity_tags (entity_id, tag) VALUES (?, 'hidden-tag')", b.entity("adsb/icao/SECRET2").ID)
}

func entryNames(es []entryOut) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Name)
	}
	return out
}

func TestMCPTools(t *testing.T) {
	st := newMCPStation(t)
	st.seed()
	cs := st.connect(st.redeem(200, st.allow(), testVerifier).Access) // the Logbook alone

	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list.Tools {
		if x.Name == "planner" {
			t.Error("the planner tool shows without its scope")
		}
		if x.Annotations == nil || !x.Annotations.ReadOnlyHint {
			t.Errorf("%s does not say it only reads", x.Name)
		}
	}

	var all searchOut
	var texts []string
	texts = append(texts, st.call(cs, "search_logbook", nil, &all))
	if want := []string{"FM broadcast", "KLM123", "EVER BIG", "2 m calling"}; !slices.Equal(entryNames(all.Entries), want) || all.Total != 4 {
		t.Errorf("shared by default: %v (%d), want %v", entryNames(all.Entries), all.Total, want)
	}
	fm := all.Entries[0]
	if fm.IdentifiedAs != "Radio Klara" || fm.Modulation != "wfm" || fm.Application != "broadcast" || fm.MHz != 98.1 || fm.BandwidthKHz != 180 || fm.Times != 1 || !slices.Equal(fm.Tags, []string{"favorite"}) {
		t.Errorf("entry: %+v", fm)
	}

	search := func(cs *mcp.ClientSession, args map[string]any) []string {
		t.Helper()
		var o searchOut
		texts = append(texts, st.call(cs, "search_logbook", args, &o))
		if int(o.Total) != len(o.Entries) {
			t.Errorf("%v: total %d for %d entries", args, o.Total, len(o.Entries))
		}
		return entryNames(o.Entries)
	}
	for _, x := range []struct {
		args map[string]any
		want []string
	}{
		{map[string]any{"query": "klara"}, []string{"FM broadcast"}},
		{map[string]any{"query": "klm"}, []string{"KLM123"}},
		{map[string]any{"query": "%"}, nil},
		{map[string]any{"query": "PH-PRIV"}, nil},
		{map[string]any{"query": secret}, nil}, // in keys and notes only
		{map[string]any{"kinds": []string{"pager", "station", "drone"}}, nil},
		{map[string]any{"tags": []string{"hidden-tag"}}, nil},
		{map[string]any{"min_mhz": 90, "max_mhz": 150}, []string{"FM broadcast", "2 m calling"}},
		{map[string]any{"applications": []string{"aero"}, "modulations": []string{"pulse"}}, []string{"KLM123"}},
		{map[string]any{"heard_since": "3m", "sort": "freq"}, []string{"FM broadcast", "KLM123"}},
		{map[string]any{"first_heard_since": "24h"}, nil},
	} {
		if got := search(cs, x.args); !slices.Equal(got, x.want) {
			t.Errorf("%v: %v, want %v", x.args, got, x.want)
		}
	}
	for tool, args := range map[string]map[string]any{"search_logbook": {"heard_since": "yesterday"}, "logbook_entry": {"id": st.b.entity("adsb/icao/SECRET2").ID},
		"logbook_breakdown": {"by": "key"}, "band_plan": {}} {
		if got := st.call(cs, tool, args, nil); !strings.HasPrefix(got, "error: ") || strings.Contains(got, "could not answer") {
			t.Errorf("%s %v: %s", tool, args, got)
		}
	}

	var full entryFull
	texts = append(texts, st.call(cs, "logbook_entry", map[string]any{"id": fm.ID, "time_zone": "Europe/Amsterdam"}, &full))
	if len(full.Week) != 1 || len(full.Latest) != 1 || full.Latest[0].Text != "New signal: FM broadcast" || full.Entry.Note != "" {
		t.Errorf("entry in full: %+v", full)
	}
	var br breakdownOut
	texts = append(texts, st.call(cs, "logbook_breakdown", map[string]any{"by": "kind"}, &br))
	if br.Total != 4 || len(br.Counts) != 4 {
		t.Errorf("breakdown: %+v", br)
	}
	for _, by := range []string{"application", "modulation", "tool", "tag", "band", "operator"} {
		texts = append(texts, st.call(cs, "logbook_breakdown", map[string]any{"by": by}, &br))
		if strings.Contains(texts[len(texts)-1], "hidden-tag") {
			t.Error("counts a private aircraft's tag")
		}
	}
	var tl timelineOut
	texts = append(texts, st.call(cs, "timeline", nil, &tl))
	if tl.Total != 5 || len(tl.Events) != 5 || tl.Events[0].Kind != "exposure.high" {
		t.Errorf("timeline: %+v", tl)
	}
	tl = timelineOut{} // empty fields are left out of the answer
	st.call(cs, "timeline", map[string]any{"kinds": []string{"aircraft.*"}}, &tl)
	if tl.Total != 1 || tl.Events[0].Text != "" || tl.Events[0].Name != "KLM123" {
		t.Errorf("aircraft events: %+v", tl)
	}
	var ov overviewOut
	texts = append(texts, st.call(cs, "station_overview", nil, &ov))
	if len(ov.Kinds) != 4 || ov.Oldest == nil || len(ov.Tools) == 0 {
		t.Errorf("overview: %+v", ov)
	}
	var bp bandOut
	st.call(cs, "band_plan", map[string]any{"mhz": 98.1}, &bp)
	if len(bp.Bands) != 1 || bp.Bands[0].Name != "FM broadcast" {
		t.Errorf("band plan: %+v", bp)
	}

	// With everything ticked: the choices show, and what is never shared still does not.
	cs = st.connect(st.redeem(200, st.allow(allScopes()...), testVerifier).Access)
	if got := search(cs, nil); len(got) != 10 {
		t.Errorf("everything shared: %v", got)
	}
	var pl plannerOut
	texts = append(texts, st.call(cs, "planner", nil, &pl), st.call(cs, "timeline", nil, &tl), st.call(cs, "station_overview", nil, &ov))
	if len(pl.Watches) != 1 || pl.Watches[0].Name != "Klara on air" {
		t.Errorf("planner: %+v", pl)
	}
	for _, x := range texts {
		if i := strings.Index(x, secret); i >= 0 && !strings.Contains(x, "SECRET note") {
			t.Errorf("leaked: …%s…", x[max(0, i-80):min(len(x), i+40)])
		}
	}
	if !strings.Contains(st.call(cs, "logbook_entry", map[string]any{"id": fm.ID}, &full), "SECRET note") {
		t.Error("the note is not shared with its scope")
	}
}

// Every tool runs in a transaction the database itself keeps from writing.
func TestMCPToolsCannotWrite(t *testing.T) {
	st := newMCPStation(t)
	srv := mcp.NewServer(&mcp.Implementation{Name: "x"}, nil)
	var err error
	addTool(srv, st.b.s, nil, "write", "Write", "", func(rd reader, _ struct{}) (struct{}, error) {
		err = rd.tx.Exec("DELETE FROM entities").Error
		return struct{}{}, err
	})
	ct, sst := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), sst, nil); err != nil {
		t.Fatal(err)
	}
	cs, cerr := mcp.NewClient(&mcp.Implementation{Name: "x"}, nil).Connect(context.Background(), ct, nil)
	if cerr != nil {
		t.Fatal(cerr)
	}
	defer cs.Close()
	res, cerr := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "write"})
	if cerr != nil || !res.IsError || err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("a tool could write: %v, %v", err, cerr)
	}
}
