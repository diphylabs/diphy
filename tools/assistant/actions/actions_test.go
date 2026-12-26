// SPDX-License-Identifier: AGPL-3.0-or-later

package actions

import "testing"

var tools = []Tool{{ID: "aircraft", Name: "Aircraft", Path: "/tools/aircraft/"}, {ID: "vessels", Name: "Vessels", Path: "/tools/vessels/"},
	{ID: "watch", Name: "Planner", Path: "/planner/"}, {ID: "receiver", Name: "Receiver", Path: "/tools/receiver/"}}

func TestParse(t *testing.T) {
	for q, want := range map[string]string{
		"listen on 145.5":               "/tools/receiver/?f=145.5&mode=nfm",
		"Listen on 145.500 MHz":         "/tools/receiver/?f=145.5&mode=nfm",
		"tune to 90.4 MHz FM":           "/tools/receiver/?f=90.4&mode=wfm",
		"listen 90.4":                   "/tools/receiver/?f=90.4&mode=wfm",
		"listen to 121.5":               "/tools/receiver/?f=121.5&mode=am",
		"listen on 7074 kHz":            "/tools/receiver/?f=7.074&mode=lsb",
		"listen to 14.2 MHz ssb":        "/tools/receiver/?f=14.2&mode=usb",
		"play 1008 khz":                 "/tools/receiver/?f=1.008&mode=am",
		"listen on 433.92 in am":        "/tools/receiver/?f=433.92&mode=am",
		"decode FT8 on 14.074":          "/tools/receiver/?dec=ft8&f=14.074&mode=usb",
		"decode FT8":                    "/tools/receiver/?dec=ft8&f=14.074&mode=usb",
		"decode APRS":                   "/tools/receiver/?dec=packet&f=144.8&mode=nfm",
		"decode pagers":                 "/tools/receiver/?dec=page",
		"open Aircraft":                 "/tools/aircraft/",
		"show me the ships":             "/tools/vessels/",
		"take me to the planner":        "/planner/",
		"take me to the watchlist":      "/planner/",
		"open the handbook":             "/handbook/",
		"find PI3UTR":                   "/logbook/?q=pi3utr",
		"search the logbook for klara":  "/logbook/?q=klara",
		"what was heard on 433.92 MHz?": "/logbook/?f=433907500-433932500",
	} {
		got := Parse(q, tools)
		if len(got) != 1 || got[0].Links[0][1] != want {
			t.Errorf("%q: %+v, want %s", q, got, want)
		}
	}
	for _, q := range []string{"How do I listen to the radio?", "listen to Klara Radio", "how many tasks are there?", "open the pod bay doors",
		"What does FT8 mean?", "listen on 2 m"} {
		if got := Parse(q, tools); len(got) != 0 {
			t.Errorf("%q: %+v, want nothing", q, got)
		}
	}
}

func TestFreq(t *testing.T) {
	for in, want := range map[string]float64{"145.5": 145.5e6, "90,4 MHz": 90.4e6, "7074": 7.074e6, "1.09 GHz": 1.09e9, "FT8": 0, "3 GHz": 0} {
		if got := Freq(in); got != want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
}

func TestRun(t *testing.T) {
	resolve := func(n string) (Entry, bool) {
		if n == "klara radio" || n == "Klara" {
			return Entry{ID: 630, Name: "Klara Radio", Listen: "/tools/receiver/?f=90.4&mode=wfm"}, true
		}
		return Entry{}, false
	}
	for q, want := range map[string]string{
		"/listen 145.5":       "/tools/receiver/?f=145.5&mode=nfm",
		"/listen 145.5 am":    "/tools/receiver/?f=145.5&mode=am",
		"/tune 90.4":          "/tools/receiver/?f=90.4&mode=wfm",
		"/listen klara radio": "/tools/receiver/?f=90.4&mode=wfm",
		"/listen nobody":      "/logbook/?q=nobody",
		"/decode ft8":         "/tools/receiver/?dec=ft8&f=14.074&mode=usb",
		"/decode ais":         "/tools/receiver/?dec=ais&f=161.975&mode=nfm",
		"/task 433.92":        "/planner/?name=433.92+MHz&new=lo%3D433907500%26hi%3D433932500",
		"/watch 90.4":         "/planner/?name=90.4+MHz&new=lo%3D90300000%26hi%3D90500000",
		"/task Klara":         "/planner/?name=Klara+Radio&new=entity%3D630",
		"/watch PI3UTR":       "/planner/?name=PI3UTR&new=q%3DPI3UTR",
		"/find PI3UTR":        "/logbook/?q=PI3UTR",
		"/logbook 433.92":     "/logbook/?f=433907500-433932500",
		"/band 145.5":         "/handbook/#/f/145.5",
		"/open vessels":       "/tools/vessels/",
	} {
		a := Run(q, tools, resolve)
		if len(a.Links) == 0 || a.Links[0][1] != want {
			t.Errorf("%q: %+v, want %s", q, a, want)
		}
	}
	for _, q := range []string{"/help", "/nope", "/listen", "/decode something", "/open pod bay", "/band"} {
		if a := Run(q, tools, resolve); a.Kind != "help" || a.Text == "" {
			t.Errorf("%q: %+v, want help", q, a)
		}
	}
}
