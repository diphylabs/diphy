// SPDX-License-Identifier: AGPL-3.0-or-later

package station

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTopics(t *testing.T) {
	for q, want := range map[string][]Topic{
		"How many tasks are on the platform?":          {Watches},
		"What is in the planner today?":                {Watches},
		"How many watches are on the platform?":        {Watches},
		"How many alerts were there in the past 24h?":  {Alerts, Watches},
		"Which radios are connected right now?":        {Radios},
		"What was heard today?":                        {Heard},
		"Is Aircraft running?":                         {Heard, Tools},
		"How do I give a radio to a tool?":             nil, // how to, not what is
		"How do I add a task?":                         nil,
		"Tune the Receiver":                            nil,
		"How many aircraft did the station see today?": {Heard},
		"what aircraft are on the air now?":            {OnAirOf("aircraft")},
		"Which ships are around?":                      {OnAirOf("vessel")},
		"is anything wrong with the station?":          {Tools, Radios},
	} {
		if got := Topics(q, ""); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", q, got, want)
		}
	}
	if got := Topics("is anything wrong?", "What was heard today?"); !slices.Equal(got, []Topic{Tools, Radios}) {
		t.Errorf("health after another question: %v", got)
	}
	if got := Topics("and the paused ones?", "How many tasks are there?"); !slices.Equal(got, []Topic{Watches}) {
		t.Errorf("follow-up: %v", got)
	}
}

// labs answers as Labs does, with the fields the station reads.
func labs(t *testing.T) *httptest.Server {
	body := map[string]string{
		"/api/labs/watches": `{"watches":[
			{"name":"Band 433","paused":false,"on_air":1,"alerts_24h":173,"last_alert":"2026-10-25T05:24:00Z"},
			{"name":"PMR","paused":true,"on_air":0,"alerts_24h":0,"last_alert":"0001-01-01T00:00:00Z"}]}`,
		"/api/labs/summary": `{"entities":18,"first_heard":3,"heard":12,"events":{"watch.appeared":177,"watch.quiet":1,"exposure.high":2,"aircraft.seen":26,"band.active":329}}`,
		"/api/labs/tools": `{"tools":[{"name":"Aircraft","status":"available","radios":{"total":1,"working":1}},
			{"name":"Logbook","status":"available"},{"name":"Vessels","status":"offline"},{"name":"LoRa","status":"planned"}]}`,
		"/api/labs/devices": `{"devices":[{"name":"sim-a","label":"","driver":"diphysim","host_id":2,"online":true,"connected":true,"assigned_to":"observatory","lease":{}},
			{"name":"rtl-1","label":"Roof","driver":"rtlsdr","host_id":1,"connected":false,"assigned_to":""},
			{"name":"gone","driver":"rtlsdr","host_id":null,"online":false}]}`,
		"/api/labs/hosts": `{"hosts":[{"name":"Simulator","ok":true},{"name":"Shack","ok":false}]}`,
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := body[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(b))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestSections(t *testing.T) {
	ts := labs(t)
	now := time.Date(2026, 10, 25, 5, 30, 0, 0, time.UTC)
	c := &Client{Labs: ts.URL, Now: func() time.Time { return now }}
	got := c.Sections(context.Background(), []Topic{Watches, Alerts, Heard, Tools, Radios})
	want := []string{
		"The Planner has 2 tasks. 1 of them is paused and 1 active. Together they raised 173 alerts in the last 24 hours.",
		`Task "Band 433" (active): 173 alerts in the last 24 hours, the last 6 minutes ago, 1 thing on the air now.`,
		`Task "PMR" (paused): 0 alerts in the last 24 hours.`,
		"got 180 alerts in the last 24 hours: 2 exposure above the limits, 177 things a task looks for that came on the air, 1 things a task looks for that went quiet.",
		"The Logbook has 18 things on record. 12 things were heard in the last 24 hours, and 3 of them for the first time.",
		"In the last 24 hours: 26 aircraft seen.",
		"2 tools and connectors are running: Aircraft (1 of 1 radio working), Logbook.",
		"Not running: Vessels.",
		"2 radios on the radio hosts, 1 connected and 1 in use by a tool now.",
		"Radio sim-a (diphysim): connected, used by observatory.",
		"Radio Roof (rtlsdr): not connected, used by no tool.",
		"Radio hosts: Simulator (answering), Shack (not answering).",
		"Read from the station at 05:30 UTC.",
	}
	all := ""
	for _, s := range got {
		if s.Page == "" || len(s.Links) == 0 {
			t.Errorf("%s has no page to link", s.Title)
		}
		all += s.Text + "\n"
	}
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("missing %q in\n%s", w, all)
		}
	}
	if strings.Contains(all, "LoRa") || strings.Contains(all, "gone") {
		t.Error("planned tools or forgotten radios were listed")
	}
}

func TestSectionsWhenLabsDoesNotAnswer(t *testing.T) {
	c := &Client{Labs: "http://127.0.0.1:1"}
	got := c.Sections(context.Background(), []Topic{Watches})
	if len(got) != 1 || !strings.Contains(got[0].Text, "not known now") {
		t.Fatalf("%+v", got)
	}
}

func TestLogbook(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/labs/entities" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("q") != "klara" {
			w.Write([]byte(`{"entities":[]}`))
			return
		}
		w.Write([]byte(`{"entities":[{"id":630,"kind":"channel","name":"Klara Radio","source":"receiver","freq_hz":90400000,
			"attrs":"{\"band\": \"FM broadcast\", \"mode\": \"WFM\", \"receiver_mode\": \"wfm\", \"bandwidth_hz\": 400000}",
			"last_seen":"2026-10-25T05:42:38Z"}]}`))
	}))
	defer ts.Close()
	c := &Client{Labs: ts.URL, Now: func() time.Time { return time.Date(2026, 10, 25, 5, 45, 0, 0, time.UTC) }}
	if got := names("Listen to Klara Radio on 90.4 MHz"); !slices.Equal(got, []string{"klara"}) {
		t.Fatalf("names %v", got)
	}
	got := c.Logbook(context.Background(), "Listen to Klara Radio")
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	s := got[0]
	if s.Links[0] != [2]string{"Listen in the Receiver", "/tools/receiver/?f=90.4&mode=wfm"} || s.Links[1][1] != "/logbook/?id=630" {
		t.Fatalf("links %v", s.Links)
	}
	if !strings.Contains(s.Text, `"Klara Radio" is in the Logbook, a channel on 90.4 MHz (FM broadcast, WFM), from receiver, last heard 2 minutes ago.`) {
		t.Fatal(s.Text)
	}
	if c.Logbook(context.Background(), "how do I listen to the radio?") != nil {
		t.Fatal("a question without a name looked in the Logbook")
	}
}

func TestTagged(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/labs/entities/facets":
			w.Write([]byte(`{"all_tags":[{"value":"favorite","n":2},{"value":"repeaters","n":0}]}`))
		case r.URL.Path == "/api/labs/entities" && r.URL.Query().Get("tag") == "favorite" && r.URL.Query().Get("sort") == "last":
			w.Write([]byte(`{"total":2,"entities":[
				{"id":630,"kind":"channel","name":"Klara Radio","freq_hz":90400000,"attrs":"{\"receiver_mode\":\"wfm\"}","last_seen":"2026-10-25T05:40:00Z"},
				{"id":10,"kind":"aircraft","name":"SIM5","freq_hz":1090000000,"attrs":"{}","last_seen":"2026-10-25T04:00:00Z"}]}`))
		case r.URL.Path == "/api/labs/entities":
			w.Write([]byte(`{"total":0,"entities":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c := &Client{Labs: ts.URL, Now: func() time.Time { return time.Date(2026, 10, 25, 5, 45, 0, 0, time.UTC) }}
	got := c.Tagged(context.Background(), "Which favourite signal was seen last?")
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	s := got[0]
	for _, want := range []string{"The Logbook has 2 favourites. The one heard last is \"Klara Radio\", 5 minutes ago.", "\"SIM5\" (aircraft, 1090 MHz), 1 hour ago"} {
		if !strings.Contains(s.Text, want) {
			t.Errorf("missing %q in\n%s", want, s.Text)
		}
	}
	if s.Links[0][1] != "/logbook/?tag=favorite" || s.Links[1] != [2]string{"Listen to Klara Radio", "/tools/receiver/?f=90.4&mode=wfm"} {
		t.Errorf("links %v", s.Links)
	}
	if got := c.Tagged(context.Background(), "show the repeater"); len(got) != 1 || !strings.Contains(got[0].Text, "Nothing in the Logbook is tagged repeaters") {
		t.Errorf("repeaters: %+v", got)
	}
	if got := c.Tagged(context.Background(), "how do I tune the Receiver?"); len(got) != 0 {
		t.Errorf("no tag asked: %+v", got)
	}
}

// A watch at set times that raises no alerts is a watch too; one that is over is not.
func TestWatchesAtSetTimes(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/labs/watches":
			w.Write([]byte(`{"watches":[{"name":"Fax","alerts_24h":2}]}`))
		case "/api/labs/bookings":
			w.Write([]byte(`{"bookings":[{"watch":1,"next":{"start":"2026-10-25T14:00:00Z"}},{"paused":true,"next":{"start":"2026-10-25T14:00:00Z"}},{"next":null}]}`))
		}
	}))
	defer ts.Close()
	got := (&Client{Labs: ts.URL}).Sections(context.Background(), []Topic{Watches})[0].Text
	for _, want := range []string{"The Planner has 2 tasks. 1 of them is paused and 1 active. Together they raised 2 alerts", "1 task takes a radio at set times and raises no alerts."} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in:\n%s", want, got)
		}
	}
}
