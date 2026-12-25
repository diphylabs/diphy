// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api serves the Satellites tool's JSON API (under /tools/satellites/ in Labs).
package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/auth"
	"diphy/internal/core/httpx"
	"diphy/internal/core/labs"
	"diphy/internal/core/maptiles"
	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/elements"
	"diphy/tools/satellites/model"
	"diphy/tools/satellites/orbit"
	"diphy/tools/satellites/plan"
	"diphy/tools/satellites/receivers"
	"diphy/tools/satellites/record"
)

type Server struct {
	DB       *gorm.DB
	Store    *record.Store
	Radios   *receivers.Manager
	Catalog  *catalog.Book
	Elements *elements.Store
	Tiles    maptiles.Tiles
	// Station is where to look from when no radio has a location (RECEIVER_LAT/LON), or nil.
	Station *orbit.Station
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/config", s.config)
	mux.HandleFunc("GET /api/live", s.live)
	mux.HandleFunc("GET /api/radios", s.radios)
	mux.HandleFunc("GET /api/plan", s.plan)
	mux.HandleFunc("GET /api/upcoming", s.upcomingPasses)
	mux.HandleFunc("GET /api/track", s.track)
	mux.HandleFunc("GET /api/groundtracks", s.groundtracks)
	mux.HandleFunc("GET /api/passes", s.passes)
	mux.HandleFunc("GET /api/passes/{id}", s.pass)
	mux.HandleFunc("DELETE /api/passes/{id}", s.deletePass)
	mux.HandleFunc("POST /api/passes/{id}/decode", s.redecode)
	mux.HandleFunc("GET /api/files/{id}/{path...}", s.file)
	mux.HandleFunc("POST /api/choices", s.choose)
	mux.HandleFunc("GET /api/satellites", s.satellites)
	mux.HandleFunc("PUT /api/satellites/{norad}", s.putSatellite)
	mux.HandleFunc("DELETE /api/satellites/{norad}", s.resetSatellite)
	mux.HandleFunc("GET /api/elements", s.elements)
	mux.HandleFunc("GET /api/elements.tle", s.elementsTLE)
	mux.HandleFunc("POST /api/elements", s.addElements)
	mux.HandleFunc("POST /api/elements/fetch", s.fetchElements)
}

// changing says whether a request may change something: only pages of this site may.
func changing(w http.ResponseWriter, r *http.Request) bool {
	if !labs.SameOrigin(r) {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("changes are only taken from this site's own pages"))
		return false
	}
	return true
}

func (s *Server) config(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, map[string]any{"tiles": s.Tiles, "groups": catalog.Groups})
}

func (s *Server) radios(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, map[string]any{"radios": s.Radios.Statuses()})
}

// ---------------------------------------------------------------- where to look from

// station is the place passes are shown for: a radio's (?radio, or the first),
// else RECEIVER_LAT/LON.
func (s *Server) station(r *http.Request) (*orbit.Station, string) {
	rs := s.Radios.Radios()
	want := r.URL.Query().Get("radio")
	for _, x := range rs {
		if want == "" || x.Name == want {
			st := x.Station
			return &st, x.Name
		}
	}
	return s.Station, ""
}

// Position is where a satellite is now.
type Position struct {
	Norad     int     `json:"norad"`
	Name      string  `json:"name"`
	Group     string  `json:"group"`
	Az        float64 `json:"az"`
	El        float64 `json:"el"`
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	AltKm     float64 `json:"alt_km"`
	RangeKm   float64 `json:"range_km"`
	RangeRate float64 `json:"range_rate"`
	Sunlit    bool    `json:"sunlit"`
	Footprint float64 `json:"footprint_km"`
	Geo       bool    `json:"geo,omitempty"`
}

func (s *Server) positions(st orbit.Station, now time.Time) []Position {
	var out []Position
	sim := s.simAny()
	for _, sat := range s.Catalog.All() {
		if sat.Sim() && !sim {
			continue
		}
		el, _ := s.Elements.Get(sat.Norad)
		if el == nil {
			continue
		}
		l, err := el.Look(st, now)
		if err != nil {
			continue
		}
		out = append(out, Position{Norad: sat.Norad, Name: sat.Name, Group: sat.Group, Az: round(l.Az, 2), El: round(l.El, 2), Lat: round(l.Lat, 3),
			Lon: round(l.Lon, 3), AltKm: round(l.AltKm, 1), RangeKm: round(l.RangeKm, 1), RangeRate: round(l.RangeRate, 4), Sunlit: l.Sunlit,
			Footprint: round(l.FootprintKm(), 0), Geo: el.Geostationary()})
	}
	return out
}

// simAny: a radio is simulated, so the sky and the map show the simulator's satellites
// beside the real ones.
func (s *Server) simAny() bool {
	for _, r := range s.Radios.Radios() {
		if r.Kind == "diphysim" {
			return true
		}
	}
	return false
}

// simOnly: all the radios are simulated, so the page shows the simulator's satellites.
func (s *Server) simOnly() bool {
	rs := s.Radios.Radios()
	if len(rs) == 0 {
		return false
	}
	for _, r := range rs {
		if r.Kind != "diphysim" {
			return false
		}
	}
	return true
}

func round(x float64, d int) float64 {
	p := math.Pow(10, float64(d))
	return math.Round(x*p) / p
}

// ---------------------------------------------------------------- live

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	st, radio := s.station(r)
	items, planned := s.Radios.Plan()
	next := []plan.Item{} // [] when nothing is planned (no radio): the page reads it as a list
	for _, it := range items {
		if (it.State == plan.Record || it.State == plan.Recording) && it.LOS.After(now) {
			next = append(next, it)
			if len(next) == 8 {
				break
			}
		}
	}
	working, queued := s.Store.Decoding()
	out := map[string]any{"now": now, "radios": s.Radios.Statuses(), "live": s.Store.LiveView(since), "next": next, "planned": planned,
		"decoding": map[string]any{"pass": working, "queued": queued}, "elements": s.Elements.Status(), "sim_only": s.simOnly()}
	if st != nil {
		out["station"] = map[string]any{"lat": st.Lat, "lon": st.Lon, "radio": radio, "sun_el": round(orbit.SunElevation(*st, now), 1)}
		out["positions"] = s.positions(*st, now)
	}
	midnight := time.Date(now.Local().Year(), now.Local().Month(), now.Local().Day(), 0, 0, 0, 0, time.Local)
	var stats struct {
		Today    int64 `json:"today"`
		Pictures int64 `json:"pictures_today"`
		Total    int64 `json:"total"`
	}
	s.DB.Model(&model.Pass{}).Where("aos >= ?", midnight).Count(&stats.Today)
	s.DB.Model(&model.Pass{}).Where("aos >= ? AND status = ? AND decoder = ?", midnight, model.Done, catalog.SatDump).Count(&stats.Pictures)
	s.DB.Model(&model.Pass{}).Count(&stats.Total)
	out["stats"] = stats
	var latest []model.Pass // the newest pictures, for the front page
	s.DB.Omit("log").Where("status = ?", model.Done).Order("aos DESC").Limit(6).Find(&latest)
	out["latest"] = latest
	httpx.WriteJSON(w, 200, out)
}

// ---------------------------------------------------------------- the plan

func (s *Server) plan(w http.ResponseWriter, r *http.Request) {
	items, planned := s.Radios.Plan()
	hours, _ := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
	if hours <= 0 || hours > receivers.Horizon.Hours() {
		hours = receivers.Horizon.Hours()
	}
	until := time.Now().Add(time.Duration(hours * float64(time.Hour)))
	out := []plan.Item{}
	for _, it := range items {
		if it.AOS.Before(until) {
			out = append(out, it)
		}
	}
	type radio struct {
		Name  string  `json:"name"`
		Kind  string  `json:"kind"`
		Lat   float64 `json:"lat"`
		Lon   float64 `json:"lon"`
		MinEl float64 `json:"min_el"`
	}
	rs := []radio{}
	radios := s.Radios.Radios()
	for _, x := range radios {
		rs = append(rs, radio{x.Name, x.Kind, x.Station.Lat, x.Station.Lon, x.MinEl})
	}
	httpx.WriteJSON(w, 200, map[string]any{"items": out, "planned": planned, "radios": rs, "unreachable": plan.Unreachable(radios), "hours": hours})
}

// upcomingPasses lists the passes to come over a place whether or not a radio is here,
// for booking one: of the ?satellites (as in the radio setting), over ?location (else
// where a radio is, or RECEIVER_LAT/LON), in the next ?hours, that rise to ?min_el
// degrees. With ?sim=1 they are the simulated radio's satellites.
func (s *Server) upcomingPasses(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sim := q.Get("sim") == "1"
	st, _ := s.station(r)
	switch loc := strings.TrimSpace(q.Get("location")); {
	case loc != "":
		x, err := receivers.ParseLocation(loc)
		if err != nil {
			httpx.WriteErr(w, 400, err)
			return
		}
		st = &x
	case st == nil && sim:
		x := receivers.SimStation()
		st = &x
	case st == nil:
		httpx.WriteJSON(w, 200, map[string]any{"passes": []any{}, "need_location": true})
		return
	}
	want := cmp.Or(q.Get("satellites"), catalog.Weather)
	if sim {
		want = cmp.Or(q.Get("satellites"), catalog.Simulator)
	}
	sats, err := catalog.ForGroups(s.Catalog.All(), want)
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	hours, _ := strconv.ParseFloat(q.Get("hours"), 64)
	if !(hours > 0 && hours <= receivers.Horizon.Hours()) {
		hours = receivers.Horizon.Hours()
	}
	minEl, _ := strconv.ParseFloat(q.Get("min_el"), 64)
	if !(minEl >= 0 && minEl <= 90) {
		minEl = 0
	}
	type item struct {
		Norad    int              `json:"norad"`
		Name     string           `json:"name"`
		Group    string           `json:"group"`
		Downlink catalog.Downlink `json:"downlink"`
		orbit.Pass
	}
	out, now, unknown := []item{}, time.Now().UTC(), 0 // satellites whose orbit is not known here
	for _, sat := range sats {
		el, _ := s.Elements.Get(sat.Norad)
		i := slices.IndexFunc(sat.Downlinks, func(d catalog.Downlink) bool { return d.Enabled })
		if i < 0 || sat.Sim() != sim {
			continue
		}
		if el == nil {
			unknown++
			continue
		}
		for _, p := range el.Passes(*st, now, now.Add(time.Duration(hours*float64(time.Hour))), minEl) {
			out = append(out, item{sat.Norad, sat.Name, sat.Group, sat.Downlinks[i], p})
		}
	}
	slices.SortFunc(out, func(a, b item) int { return a.AOS.Compare(b.AOS) })
	httpx.WriteJSON(w, 200, map[string]any{"passes": out, "lat": st.Lat, "lon": st.Lon, "unknown": unknown})
}

// track: where a satellite (?norad) goes from ?from to ?to (RFC 3339; default
// its next pass), seen from ?radio: the sky track every ?step seconds, and the
// Doppler shift of ?freq.
func (s *Server) track(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	norad, _ := strconv.Atoi(q.Get("norad"))
	sat, _ := s.Elements.Get(norad)
	if sat == nil {
		httpx.WriteErr(w, 404, errors.New("no elements for that satellite"))
		return
	}
	st, _ := s.station(r)
	if st == nil {
		httpx.WriteErr(w, 400, errors.New("no antenna location: set one on a radio"))
		return
	}
	from, err1 := time.Parse(time.RFC3339, q.Get("from"))
	to, err2 := time.Parse(time.RFC3339, q.Get("to"))
	if err1 != nil || err2 != nil || !to.After(from) || to.Sub(from) > 6*time.Hour {
		ps := sat.Passes(*st, time.Now(), time.Now().Add(48*time.Hour), 0)
		if len(ps) == 0 {
			httpx.WriteErr(w, 404, errors.New("no pass in the next two days"))
			return
		}
		from, to = ps[0].AOS, ps[0].LOS
	}
	step := 10 * time.Second
	if v, err := strconv.Atoi(q.Get("step")); err == nil && v >= 1 && v <= 600 {
		step = time.Duration(v) * time.Second
	}
	freq, _ := strconv.ParseFloat(q.Get("freq"), 64)
	type point struct {
		T       time.Time `json:"t"`
		Az      float64   `json:"az"`
		El      float64   `json:"el"`
		Lat     float64   `json:"lat"`
		Lon     float64   `json:"lon"`
		RangeKm float64   `json:"range_km"`
		Doppler float64   `json:"doppler,omitempty"`
		Sunlit  bool      `json:"sunlit"`
	}
	var pts []point
	for _, l := range sat.Track(*st, from, to, step) {
		p := point{T: l.T, Az: round(l.Az, 2), El: round(l.El, 2), Lat: round(l.Lat, 3), Lon: round(l.Lon, 3), RangeKm: round(l.RangeKm, 1), Sunlit: l.Sunlit}
		if freq > 0 {
			p.Doppler = round(l.Doppler(freq), 1)
		}
		pts = append(pts, p)
	}
	httpx.WriteJSON(w, 200, map[string]any{"norad": norad, "name": sat.Name, "from": from, "to": to, "points": pts})
}

// groundtracks: the ground track of each satellite shown, from ?back minutes ago to ?ahead minutes on.
func (s *Server) groundtracks(w http.ResponseWriter, r *http.Request) {
	back, _ := strconv.Atoi(r.URL.Query().Get("back"))
	ahead, _ := strconv.Atoi(r.URL.Query().Get("ahead"))
	back, ahead = min(max(back, 0), 180), min(max(ahead, 10), 240)
	if r.URL.Query().Get("ahead") == "" {
		ahead = 100
	}
	now := time.Now()
	out := map[string][][2]float64{}
	sim := s.simAny()
	for _, sat := range s.Catalog.All() {
		if sat.Sim() && !sim {
			continue
		}
		if el, _ := s.Elements.Get(sat.Norad); el != nil && !el.Geostationary() {
			out[strconv.Itoa(sat.Norad)] = el.GroundTrack(now.Add(-time.Duration(back)*time.Minute), now.Add(time.Duration(ahead)*time.Minute), 30*time.Second)
		}
	}
	httpx.WriteJSON(w, 200, map[string]any{"from": now.Add(-time.Duration(back) * time.Minute), "step": 30, "tracks": out})
}

// ---------------------------------------------------------------- recorded passes

func (s *Server) passes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	days, _ := strconv.ParseFloat(q.Get("days"), 64)
	if days <= 0 {
		days = 30
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	db := s.DB.Omit("log").Where("aos >= ?", time.Now().Add(-time.Duration(days*24*float64(time.Hour))))
	if n, err := strconv.Atoi(q.Get("norad")); err == nil {
		db = db.Where("norad = ?", n)
	}
	switch q.Get("show") {
	case "pictures":
		db = db.Where("status = ?", model.Done)
	case "empty":
		db = db.Where("status IN ?", []string{model.Empty, model.Failed})
	}
	var ps []model.Pass
	if err := db.Order("aos DESC").Limit(limit).Find(&ps).Error; err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	counts := []struct { // [] before anything is recorded: the page reads a list
		Norad int    `json:"norad"`
		Name  string `json:"name"`
		N     int    `json:"n"`
	}{}
	s.DB.Model(&model.Pass{}).Select("norad, max(name) AS name, count(*) AS n").Where("aos >= ?", time.Now().Add(-time.Duration(days*24*float64(time.Hour)))).
		Group("norad").Order("name").Scan(&counts)
	httpx.WriteJSON(w, 200, map[string]any{"passes": ps, "satellites": counts, "days": days})
}

func (s *Server) passOf(w http.ResponseWriter, r *http.Request) (model.Pass, bool) {
	var p model.Pass
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	err := s.DB.First(&p, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		httpx.WriteErr(w, 404, errors.New("no such pass"))
		return p, false
	} else if err != nil {
		httpx.WriteErr(w, 500, err)
		return p, false
	}
	return p, true
}

func (s *Server) pass(w http.ResponseWriter, r *http.Request) {
	p, ok := s.passOf(w, r)
	if !ok {
		return
	}
	out := map[string]any{"pass": p, "log": p.Log}
	// its track in the sky, from the elements held now (close enough for a picture of it)
	if sat, _ := s.Elements.Get(p.Norad); sat != nil {
		for _, x := range s.Radios.Radios() {
			if x.Name == p.Radio {
				var pts [][3]float64
				for _, l := range sat.Track(x.Station, p.AOS, p.LOS, 10*time.Second) {
					pts = append(pts, [3]float64{float64(l.T.Unix()), round(l.Az, 1), round(l.El, 1)})
				}
				out["sky"] = pts
				out["ground"] = sat.GroundTrack(p.AOS, p.LOS, 15*time.Second)
			}
		}
	}
	if sat, ok := s.Catalog.Get(p.Norad); ok {
		out["satellite"] = sat
	}
	httpx.WriteJSON(w, 200, out)
}

func (s *Server) deletePass(w http.ResponseWriter, r *http.Request) {
	if !changing(w, r) {
		return
	}
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err := s.Store.Delete(id); err != nil {
		httpx.WriteErr(w, 409, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"deleted": id})
}

func (s *Server) redecode(w http.ResponseWriter, r *http.Request) {
	if !changing(w, r) {
		return
	}
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err := s.Store.Redecode(id); err != nil {
		httpx.WriteErr(w, 409, err)
		return
	}
	httpx.WriteJSON(w, 202, map[string]any{"queued": id})
}

// file serves one of a pass's files (pictures, thumbnails, audio, data).
func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	p, ok := s.passOf(w, r)
	if !ok {
		return
	}
	rel := filepath.Clean("/" + r.PathValue("path"))[1:]
	if rel == "" || strings.HasPrefix(rel, ".") || p.Dir == "" {
		httpx.WriteErr(w, 404, errors.New("no such file"))
		return
	}
	path := filepath.Join(s.Store.Dir, p.Dir, rel)
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		httpx.WriteErr(w, 404, errors.New("no such file"))
		return
	}
	if r.URL.Query().Get("download") != "" {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s-%s"`, strings.ReplaceAll(p.Name, " ", "_"),
			p.AOS.Local().Format("20060102-1504"), filepath.Base(rel)))
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeFile(w, r, path)
}

// choose: {"key": plan key, "action": "skip" | "record" | ""}, kept under whoever is signed in.
func (s *Server) choose(w http.ResponseWriter, r *http.Request) {
	if !changing(w, r) {
		return
	}
	var c struct{ Key, Action string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&c); err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	norad, dl, aos, ok := plan.Split(c.Key)
	if !ok {
		httpx.WriteErr(w, 400, errors.New("key: want norad/downlink/time as the plan gives it"))
		return
	}
	if err := s.Store.Choose(norad, dl, aos, c.Action, auth.SignedIn(r)); err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"key": c.Key, "action": c.Action})
}

// ---------------------------------------------------------------- the catalogue

// Upcoming is a predicted pass of a satellite over the antenna, whether a radio
// records it or not: State, Radio and Why are the plan's, when it has the pass.
type Upcoming struct {
	orbit.Pass
	State string `json:"state,omitempty"`
	Radio string `json:"radio,omitempty"`
	Why   string `json:"why,omitempty"`
}

// upcoming predicts every satellite's passes at least plan.Listed degrees up
// over st until the plan's horizon, at most 12 each.
func (s *Server) upcoming(st orbit.Station, items []plan.Item, now time.Time) map[int][]Upcoming {
	byNorad := map[int][]plan.Item{}
	for _, it := range items {
		byNorad[it.Norad] = append(byNorad[it.Norad], it)
	}
	sim := s.simAny()
	out := map[int][]Upcoming{}
	for _, sat := range s.Catalog.All() {
		if sat.Sim() && !sim {
			continue
		}
		el, _ := s.Elements.Get(sat.Norad)
		if el == nil {
			continue
		}
		ps := el.Passes(st, now, now.Add(receivers.Horizon), plan.Listed)
		list := make([]Upcoming, 0, min(len(ps), 12))
		for _, p := range ps[:min(len(ps), 12)] {
			u := Upcoming{Pass: p}
			// The plan has a pass once per downlink: the one recorded wins.
			for _, it := range byNorad[sat.Norad] {
				if d := it.AOS.Sub(p.AOS); d > -2*time.Minute && d < 2*time.Minute && (u.State == "" || it.State == plan.Record || it.State == plan.Recording) {
					u.State, u.Radio, u.Why = it.State, it.Radio, it.Why
				}
			}
			list = append(list, u)
		}
		out[sat.Norad] = list
	}
	return out
}

func (s *Server) satellites(w http.ResponseWriter, r *http.Request) {
	items, _ := s.Radios.Plan()
	next := map[int]*plan.Item{}
	for i, it := range items {
		if it.State == plan.Record || it.State == plan.Recording {
			if n := next[it.Norad]; n == nil {
				next[it.Norad] = &items[i]
			}
		}
	}
	now := time.Now().UTC()
	st, radio := s.station(r)
	var passes map[int][]Upcoming
	if st != nil {
		passes = s.upcoming(*st, items, now)
	}
	listening := map[int][]string{}
	for _, r := range s.Radios.Radios() {
		for _, sat := range r.Sats {
			listening[sat.Norad] = append(listening[sat.Norad], r.Name)
		}
	}
	type entry struct {
		catalog.Satellite
		Epoch   *time.Time `json:"epoch,omitempty"`
		Source  string     `json:"source,omitempty"`
		AgeDays *float64   `json:"age_days,omitempty"`
		Period  float64    `json:"period_min,omitempty"`
		Next    *plan.Item `json:"next,omitempty"`
		Passes  []Upcoming `json:"passes"` // predicted over the antenna, recorded or not
		Radios  []string   `json:"radios"`
		Last    *time.Time `json:"last,omitempty"` // last recorded
	}
	var lasts []struct {
		Norad int
		Last  time.Time
	}
	s.DB.Model(&model.Pass{}).Select("norad, max(aos) AS last").Group("norad").Scan(&lasts)
	last := map[int]time.Time{}
	for _, l := range lasts {
		last[l.Norad] = l.Last
	}
	var out []entry
	for _, sat := range s.Catalog.All() {
		e := entry{Satellite: sat, Next: next[sat.Norad], Passes: passes[sat.Norad], Radios: listening[sat.Norad]}
		if e.Passes == nil {
			e.Passes = []Upcoming{}
		}
		if e.Radios == nil {
			e.Radios = []string{}
		}
		if el, src := s.Elements.Get(sat.Norad); el != nil {
			ep, age := el.Epoch, el.Age(time.Now()).Hours()/24
			e.Epoch, e.Source, e.AgeDays, e.Period = &ep, src, &age, round(el.PeriodMinutes(), 1)
		}
		if t, ok := last[sat.Norad]; ok {
			e.Last = &t
		}
		out = append(out, e)
	}
	radios := s.Radios.Radios()
	res := map[string]any{"satellites": out, "groups": catalog.Groups, "unreachable": plan.Unreachable(radios),
		"elements": s.Elements.Status(), "old_days": elements.Old.Hours() / 24, "hours": receivers.Horizon.Hours(), "min_el": plan.Listed}
	if st != nil {
		res["station"] = map[string]any{"lat": st.Lat, "lon": st.Lon, "radio": radio}
	}
	httpx.WriteJSON(w, 200, res)
}

func (s *Server) putSatellite(w http.ResponseWriter, r *http.Request) {
	if !changing(w, r) {
		return
	}
	var in catalog.Satellite
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&in); err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	if n, _ := strconv.Atoi(r.PathValue("norad")); n != in.Norad {
		httpx.WriteErr(w, 400, errors.New("the number in the address and the entry differ"))
		return
	}
	if err := s.Catalog.Put(in, auth.SignedIn(r)); err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	s.Radios.Recatalog()
	sat, _ := s.Catalog.Get(in.Norad)
	httpx.WriteJSON(w, 200, sat)
}

func (s *Server) resetSatellite(w http.ResponseWriter, r *http.Request) {
	if !changing(w, r) {
		return
	}
	n, _ := strconv.Atoi(r.PathValue("norad"))
	if err := s.Catalog.Reset(n); err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	s.Radios.Recatalog()
	httpx.WriteJSON(w, 200, map[string]any{"reset": n})
}

// ---------------------------------------------------------------- elements

func (s *Server) elements(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, 200, s.Elements.Status())
}

func (s *Server) elementsTLE(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="satellites.tle"`)
	_, _ = io.WriteString(w, s.Elements.Text())
}

// addElements takes element sets pasted (text) or uploaded (a form's "file").
func (s *Server) addElements(w http.ResponseWriter, r *http.Request) {
	if !changing(w, r) {
		return
	}
	var text string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		f, _, err := r.FormFile("file")
		if err != nil {
			httpx.WriteErr(w, 400, err)
			return
		}
		defer f.Close()
		b, _ := io.ReadAll(io.LimitReader(f, 8<<20))
		text = string(b)
	} else {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		text = string(b)
	}
	read, newer, problems := s.Elements.Add(text, elements.Upload)
	if read == 0 {
		msg := "no element sets found: paste the two-line sets (with or without name lines), as CelesTrak gives them"
		if len(problems) > 0 {
			msg = problems[0]
		}
		httpx.WriteErr(w, 400, errors.New(msg))
		return
	}
	sort.Strings(problems)
	httpx.WriteJSON(w, 200, map[string]any{"read": read, "newer": newer, "problems": problems})
}

func (s *Server) fetchElements(w http.ResponseWriter, r *http.Request) {
	if !changing(w, r) {
		return
	}
	if !s.Elements.Status().Online {
		httpx.WriteErr(w, 400, errors.New("fetching is turned off (SATELLITES_TLE_URLS is empty): paste or upload the elements instead"))
		return
	}
	if err := s.Elements.Fetch(r.Context()); err != nil {
		httpx.WriteErr(w, 502, err)
		return
	}
	httpx.WriteJSON(w, 200, s.Elements.Status())
}
