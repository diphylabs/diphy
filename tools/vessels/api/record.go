// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/httpx"
	"diphy/internal/core/reach"
	"diphy/tools/vessels/flag"
	"diphy/tools/vessels/model"
	"diphy/tools/vessels/track"
)

// TypeRow is a type of ship the station has heard.
type TypeRow struct {
	TypeName  string    `json:"type_name"`
	Group     string    `json:"group"`
	Vessels   int       `json:"vessels"`
	Passages  int       `json:"passages"`
	Longest   int       `json:"longest"` // m
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// FlagRow is a country whose ships the station has heard.
type FlagRow struct {
	Country     string    `json:"country"`
	CountryCode string    `json:"country_code"`
	Vessels     int       `json:"vessels"`
	Passages    int       `json:"passages"`
	FirstSeen   time.Time `json:"first_seen"`
	LastSeen    time.Time `json:"last_seen"`
}

// ships selects the stations that are vessels, not base stations or aids to navigation.
func (s *Server) ships() *gorm.DB { return s.DB.Model(&model.Vessel{}).Where("class IN ('A', 'B')") }

// collection: every ship the station has heard since it started, by type and by flag.
func (s *Server) collection(w http.ResponseWriter, _ *http.Request) {
	var all []model.Vessel
	if err := s.ships().Select("mmsi, ship_type, length, passages, first_seen, last_seen").Scan(&all).Error; err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	var since *time.Time
	types, flags := map[string]*TypeRow{}, map[string]*FlagRow{}
	for _, v := range all {
		if since == nil || v.FirstSeen.Before(*since) {
			since = &v.FirstSeen
		}
		if name, group := track.ShipType(v.ShipType); name != "" {
			t := types[name]
			if t == nil {
				t = &TypeRow{TypeName: name, Group: group, FirstSeen: v.FirstSeen}
				types[name] = t
			}
			t.Vessels++
			t.Passages += v.Passages
			if v.Length <= track.MaxLength {
				t.Longest = max(t.Longest, v.Length)
			}
			t.FirstSeen, t.LastSeen = widen(t.FirstSeen, t.LastSeen, v)
		}
		if st := flag.Of(v.MMSI); st.Code != "" {
			f := flags[st.Code]
			if f == nil {
				f = &FlagRow{Country: st.Country, CountryCode: st.Code, FirstSeen: v.FirstSeen}
				flags[st.Code] = f
			}
			f.Vessels++
			f.Passages += v.Passages
			f.FirstSeen, f.LastSeen = widen(f.FirstSeen, f.LastSeen, v)
		}
	}
	typeRows, flagRows := make([]TypeRow, 0, len(types)), make([]FlagRow, 0, len(flags))
	for _, t := range types {
		typeRows = append(typeRows, *t)
	}
	for _, f := range flags {
		flagRows = append(flagRows, *f)
	}
	sort.Slice(typeRows, func(i, j int) bool {
		a, b := typeRows[i], typeRows[j]
		return a.Passages > b.Passages || a.Passages == b.Passages && a.TypeName < b.TypeName
	})
	sort.Slice(flagRows, func(i, j int) bool {
		a, b := flagRows[i], flagRows[j]
		return a.Vessels > b.Vessels || a.Vessels == b.Vessels && a.Country < b.Country
	})
	httpx.WriteJSON(w, 200, map[string]any{"types": typeRows, "flags": flagRows, "vessels": len(all), "since": since})
}

func widen(first, last time.Time, v model.Vessel) (time.Time, time.Time) {
	if v.FirstSeen.Before(first) {
		first = v.FirstSeen
	}
	if v.LastSeen.After(last) {
		last = v.LastSeen
	}
	return first, last
}

const maxVessels = 200

// vesselList: the ships heard most often, of a type (?type, its name) or flag
// (?country, its two letters), or matching ?q (name, MMSI, IMO number, call sign or
// destination). ?sort=length lists the longest first.
func (s *Server) vesselList(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query()
	q := s.ships()
	if v := p.Get("type"); v != "" {
		codes := []int{-1} // none, for a name that is no type's
		for code := range 100 {
			if name, _ := track.ShipType(code); name == v {
				codes = append(codes, code)
			}
		}
		q = q.Where("ship_type IN ?", codes)
	}
	if term := strings.TrimSpace(p.Get("q")); term != "" {
		like := "%" + strings.ToUpper(term) + "%"
		q = q.Where("upper(name) LIKE ? OR mmsi::text LIKE ? OR (imo > 0 AND imo::text LIKE ?) OR upper(callsign) LIKE ? OR upper(destination) LIKE ?", like, like, like, like, like)
	}
	order := "passages DESC, last_seen DESC"
	if p.Get("sort") == "length" {
		q, order = q.Where("length <= ?", track.MaxLength), "length DESC, passages DESC"
	}
	var all []model.Vessel
	if err := q.Order(order + ", mmsi").Scan(&all).Error; err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	rows, total, country := []VesselRow{}, 0, p.Get("country")
	for _, v := range all { // the flag is read from the MMSI, not stored
		if country != "" && flag.Of(v.MMSI).Code != country {
			continue
		}
		if total++; len(rows) < maxVessels {
			rows = append(rows, rowOf(v))
		}
	}
	httpx.WriteJSON(w, 200, map[string]any{"vessels": rows, "total": total})
}

// MonthCount is how many passages began in a month.
type MonthCount struct {
	Month string `json:"month"` // 2026-12
	Count int    `json:"count"`
}

// byMonth counts a station's passages in each of the last 12 months that has any.
func (s *Server) byMonth(mmsi uint32) []MonthCount {
	out := []MonthCount{}
	s.DB.Model(&model.Passage{}).Select("to_char(start, 'YYYY-MM') AS month, count(*) AS count").
		Where("mmsi = ? AND start >= date_trunc('month', now()) - interval '11 months'", mmsi).Group("month").Order("month").Scan(&out)
	return out
}

// DayPassage is a passage of a replayed day, with its track thinned out.
type DayPassage struct {
	PassageRow
	Points [][4]float64 `json:"points"` // seconds since from, latitude, longitude, speed (kn; -1 unknown)
}

const maxDay = 26 * time.Hour // a day is 25 hours long when the clocks go back

// dayStep is how far apart a day's points are: a busy day is thinned out more, so
// that the whole of it stays quick to send and to draw.
func dayStep(passages int) time.Duration {
	switch {
	case passages <= 300:
		return time.Minute
	case passages <= 1500:
		return 2 * time.Minute
	}
	return 5 * time.Minute
}

// span reads ?from and ?to (RFC 3339), at most a day apart.
func span(r *http.Request) (from, to time.Time, err error) {
	from, err1 := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	to, err2 := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	if err1 != nil || err2 != nil || !to.After(from) || to.Sub(from) > maxDay {
		return from, to, errors.New("from and to must be times (2026-12-26T00:00:00Z), at most a day apart")
	}
	return from, to, nil
}

// day: every ship heard between ?from and ?to, with its track, to replay it.
func (s *Server) day(w http.ResponseWriter, r *http.Request) {
	from, to, err := span(r)
	if err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	var rows []PassageRow
	if err := s.passageRows().Where("p.\"end\" >= ? AND p.start < ? AND v.class IN ('A', 'B')", from, to).Order("p.start").Scan(&rows).Error; err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	step := dayStep(len(rows)).Seconds()
	var pts []struct {
		PassageID uint
		T         float64
		Lat, Lon  float64
		Sog       *float64
	}
	err = s.DB.Raw(`SELECT DISTINCT ON (passage_id, b) passage_id, extract(epoch FROM time) - ? AS t, lat, lon, sog
		FROM (SELECT *, floor(extract(epoch FROM time) / ?) AS b FROM vessel_positions WHERE time >= ? AND time < ?) p
		ORDER BY passage_id, b, time`, from.Unix(), step, from, to).Scan(&pts).Error
	if err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	tracks := map[uint][][4]float64{}
	for _, p := range pts {
		sog := -1.0
		if p.Sog != nil {
			sog = math.Round(*p.Sog*10) / 10
		}
		tracks[p.PassageID] = append(tracks[p.PassageID], [4]float64{math.Round(p.T), round5(p.Lat), round5(p.Lon), sog})
	}
	out := make([]DayPassage, 0, len(rows))
	for _, p := range rows {
		p.describe()
		d := DayPassage{PassageRow: p, Points: tracks[p.ID]}
		if d.Points == nil {
			d.Points = [][4]float64{}
		}
		out = append(out, d)
	}
	httpx.WriteJSON(w, 200, map[string]any{"from": from, "to": to, "passages": out})
}

func round5(v float64) float64 { return math.Round(v*1e5) / 1e5 }

// positions is where the range comes from: ships only, as a buoy can be a virtual one, sent from elsewhere.
var positions = reach.Source{Table: "vessel_positions", Where: "mmsi IN (SELECT mmsi FROM vessels WHERE class IN ('A', 'B'))", MaxKm: 500}

// reach: the range by direction, from the first radio whose location is known.
func (s *Server) reach(w http.ResponseWriter, _ *http.Request) {
	var lat, lon *float64
	for _, r := range s.Tracker.View().Receivers {
		if r.Lat != nil && r.Lon != nil {
			lat, lon = r.Lat, r.Lon
			break
		}
	}
	out, err := s.reached.Read(s.DB, positions, lat, lon)
	if err != nil {
		httpx.WriteErr(w, 500, err)
		return
	}
	httpx.WriteJSON(w, 200, out)
}
