// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"diphy/internal/core/httpx"
	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/model"
	"diphy/tools/satellites/orbit"
	"diphy/tools/satellites/plan"
	"diphy/tools/satellites/receivers"
)

// ---------------------------------------------------------------- the sky to come

// shown lists the catalogue's satellites, the simulator's only beside a simulated radio.
func (s *Server) shown() []catalog.Satellite {
	sim := s.simAny()
	return slices.DeleteFunc(s.Catalog.All(), func(x catalog.Satellite) bool { return x.Sim() && !sim })
}

// ahead is every pass over st until the plan's horizon, with what the plan does with it.
func (s *Server) ahead(st orbit.Station, items []plan.Item, now time.Time) []plan.Ahead {
	get := func(norad int) *orbit.Satellite { el, _ := s.Elements.Get(norad); return el }
	return plan.LookAhead(st, s.shown(), get, items, now, now.Add(receivers.Horizon))
}

// sky: every pass to come over the station, recorded or not, those worth a look marked,
// and the nights between.
func (s *Server) sky(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	st, radio := s.station(r)
	out := map[string]any{"now": now, "hours": receivers.Horizon.Hours(), "passes": []plan.Ahead{}, "nights": [][2]time.Time{}}
	if st != nil {
		items, _ := s.Radios.Plan()
		passes := s.ahead(*st, items, now)
		plan.Point(passes, s.received(), now)
		out["passes"], out["nights"] = passes, orbit.Nights(*st, now, now.Add(receivers.Horizon))
		out["station"] = map[string]any{"lat": st.Lat, "lon": st.Lon, "radio": radio}
	}
	httpx.WriteJSON(w, 200, out)
}

// received is how many passes of each satellite gave something.
func (s *Server) received() map[int]int {
	var rows []struct{ Norad, N int }
	s.DB.Model(&model.Pass{}).Select("norad, count(*) AS n").Where("status = ?", model.Done).Group("norad").Scan(&rows)
	out := make(map[int]int, len(rows))
	for _, r := range rows {
		out[r.Norad] = r.N
	}
	return out
}

// ---------------------------------------------------------------- the collection

// Kept is a satellite and what the station has received from it.
type Kept struct {
	Norad      int         `json:"norad"`
	Name       string      `json:"name"`
	Group      string      `json:"group"`
	Passes     int         `json:"passes"`     // recorded
	Received   int         `json:"received"`   // of those, how many gave something
	Pictures   int         `json:"pictures"`   // how many gave pictures
	Recordings int         `json:"recordings"` // and how many a recording to listen to
	PeakSNR    float64     `gorm:"column:peak_snr" json:"peak_snr"`
	First      *time.Time  `json:"first,omitempty"` // first and last received
	Last       *time.Time  `json:"last,omitempty"`
	Best       *model.Pass `gorm:"-" json:"best,omitempty"` // the pass with its best picture
}

// Feat is a pass that stands out in the station's record.
type Feat struct {
	Kind string     `json:"kind"` // strongest | longest | lowest
	Pass model.Pass `json:"pass"`
}

// collection: every satellite of the catalogue with what was received from it, any other the
// station has received, and the passes that stand out.
func (s *Server) collection(w http.ResponseWriter, _ *http.Request) {
	var rows []Kept
	err := s.DB.Model(&model.Pass{}).Select(`norad, max(name) AS name, count(*) AS passes, count(*) FILTER (WHERE status = 'done') AS received,
		count(*) FILTER (WHERE status = 'done' AND decoder = 'satdump') AS pictures, count(*) FILTER (WHERE status = 'done' AND decoder = 'audio') AS recordings,
		coalesce(max(peak_snr) FILTER (WHERE status = 'done'), 0) AS peak_snr, min(aos) FILTER (WHERE status = 'done') AS first, max(aos) FILTER (WHERE status = 'done') AS last`).
		Group("norad").Order("norad").Scan(&rows).Error
	if err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	// The best picture of each: by day (by night only the infrared shows anything), then the longest.
	var best []model.Pass
	s.DB.Raw(`SELECT DISTINCT ON (norad) id, norad, name, downlink, link, decoder, aos, tca, los, max_el, status, products, lines, peak_snr, daylight FROM satellite_passes
		WHERE status = 'done' AND decoder = 'satdump' ORDER BY norad, daylight DESC, lines DESC, peak_snr DESC, id`).Scan(&best)
	kept := map[int]*Kept{}
	for i := range rows {
		kept[rows[i].Norad] = &rows[i]
	}
	for i := range best {
		if k := kept[best[i].Norad]; k != nil {
			k.Best = &best[i]
		}
	}
	out := []Kept{}
	for _, sat := range s.Catalog.All() {
		k := kept[sat.Norad]
		delete(kept, sat.Norad)
		if k == nil {
			if sat.Sim() && !s.simAny() {
				continue
			}
			k = &Kept{Norad: sat.Norad}
		}
		k.Name, k.Group = sat.Name, sat.Group // as the catalogue has them now
		out = append(out, *k)
	}
	for _, k := range rows { // received once, no longer in the catalogue
		if kept[k.Norad] != nil && k.Received > 0 {
			out = append(out, k)
		}
	}
	var since *time.Time
	passes, received := 0, 0
	for _, k := range out {
		passes, received = passes+k.Passes, received+k.Received
		if k.First != nil && (since == nil || k.First.Before(*since)) {
			since = k.First
		}
	}
	httpx.WriteJSON(w, 200, map[string]any{"satellites": out, "groups": catalog.Groups, "passes": passes, "received": received, "since": since, "feats": s.feats()})
}

// feats finds the passes that stand out, once there are enough to compare.
func (s *Server) feats() []Feat {
	out := []Feat{}
	var n int64
	if s.DB.Model(&model.Pass{}).Where("status = ?", model.Done).Count(&n); n < 5 {
		return out
	}
	for _, f := range []struct{ kind, where, order string }{
		{"strongest", "peak_snr > 0", "peak_snr DESC"},
		{"longest", "decoder = 'satdump' AND lines > 0", "lines DESC"},
		{"lowest", "max_el > 0", "max_el"},
	} {
		var p []model.Pass
		s.DB.Omit("log", "snr").Where("status = ?", model.Done).Where(f.where).Order(f.order + ", id").Limit(1).Find(&p)
		if len(p) > 0 {
			out = append(out, Feat{f.kind, p[0]})
		}
	}
	return out
}

// MonthCount is how many passes were received in a month.
type MonthCount struct {
	Month string `json:"month"` // 2026-12
	Count int    `json:"count"`
}

// satellite: one satellite's record: how often it was received, by month, and its latest passes.
func (s *Server) satellite(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.PathValue("norad"))
	sat, known := s.Catalog.Get(n)
	latest, months := []model.Pass{}, []MonthCount{}
	if err := s.DB.Omit("log", "snr").Where("norad = ?", n).Order("aos DESC").Limit(12).Find(&latest).Error; err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	if !known && len(latest) == 0 {
		httpx.WriteErr(w, 404, errors.New("no such satellite"))
		return
	}
	s.DB.Model(&model.Pass{}).Select("to_char(aos, 'YYYY-MM') AS month, count(*) AS count").
		Where("norad = ? AND status = ? AND aos >= date_trunc('month', now()) - interval '11 months'", n, model.Done).Group("month").Order("month").Scan(&months)
	var sum struct {
		Passes, Received int
		First            *time.Time
	}
	s.DB.Model(&model.Pass{}).Select("count(*) AS passes, count(*) FILTER (WHERE status = 'done') AS received, min(aos) FILTER (WHERE status = 'done') AS first").
		Where("norad = ?", n).Scan(&sum)
	out := map[string]any{"norad": n, "latest": latest, "by_month": months, "passes": sum.Passes, "received": sum.Received, "first": sum.First}
	if known {
		out["satellite"] = sat
	} else {
		out["satellite"] = catalog.Satellite{Norad: n, Name: latest[0].Name, Downlinks: []catalog.Downlink{}}
	}
	httpx.WriteJSON(w, 200, out)
}

// trackOf is where a recorded pass went, across the sky ([unix s, azimuth, elevation]) and
// over the ground. It is worked out from the elements held now, which go wrong for a pass
// long ago: when they no longer give the height the pass had, there is none.
func (s *Server) trackOf(p model.Pass, r *http.Request) (sky [][3]float64, ground [][2]float64) {
	sat, _ := s.Elements.Get(p.Norad)
	if sat == nil {
		return nil, nil
	}
	st, _ := s.station(r)
	for _, x := range s.Radios.Radios() {
		if x.Name == p.Radio {
			st = &x.Station
			break
		}
	}
	if st == nil {
		return nil, nil
	}
	top := 0.0
	for _, l := range sat.Track(*st, p.AOS, p.LOS, 10*time.Second) {
		sky = append(sky, [3]float64{float64(l.T.Unix()), round(l.Az, 1), round(l.El, 1)})
		top = max(top, l.El)
	}
	if math.Abs(top-p.MaxEl) > 3 {
		return nil, nil
	}
	return sky, sat.GroundTrack(p.AOS, p.LOS, 15*time.Second)
}
