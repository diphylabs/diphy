// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/httpx"
	"diphy/internal/core/labs"
	"diphy/tools/sensors/model"
	"diphy/tools/sensors/track"
)

const (
	maxTrends   = 60              // sensors in one request for trends
	trendPoints = 144             // points over the period: ten minutes each in a day
	trendStep   = 2 * time.Minute // but no finer than this: a reading is kept once a minute at most
	maxChain    = 12              // sensors followed back from one: a battery a year is plenty
)

// replaced follows the sensors m replaces, the latest first.
func (s *Server) replaced(m model.Sensor) ([]model.Sensor, error) {
	var out []model.Sensor
	seen := map[string]bool{m.Key: true}
	for prev := m.Replaces; prev != "" && !seen[prev] && len(out) < maxChain; {
		seen[prev] = true
		var b model.Sensor
		if err := s.DB.First(&b, "key = ?", prev).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			break
		} else if err != nil {
			return nil, err
		}
		out, prev = append(out, b), b.Replaces
	}
	return out, nil
}

// Trend is one sensor over a period: a measurement averaged over each step, how
// low and high it went, the rain that fell, and since when its door is as it is.
type Trend struct {
	Value  string       `json:"value"`  // which value: temperature_C ...
	Step   float64      `json:"step"`   // seconds between points
	Points [][2]float64 `json:"points"` // [Unix seconds, value], oldest first
	Min    *float64     `json:"min,omitempty"`
	Max    *float64     `json:"max,omitempty"`
	Avg    *float64     `json:"avg,omitempty"`
	Rain   *float64     `json:"rain,omitempty"`  // mm in the period; gauges send only a running total
	Since  *time.Time   `json:"since,omitempty"` // a contact's last change
	Open   [][2]float64 `json:"open,omitempty"`  // when it was open: from, to in Unix seconds
}

// contact is what a door's or window's sensor said, and when (Unix seconds).
type contact struct {
	T    float64
	Open bool
}

// openings are the stretches of from..to in which a contact was open, by its readings,
// oldest first. The first may be from before the period: it says how the period began.
func openings(rs []contact, from, to float64) [][2]float64 {
	var out [][2]float64
	start := -1.0
	for _, r := range rs {
		at := max(r.T, from)
		switch {
		case r.Open && start < 0:
			start = at
		case !r.Open && start >= 0:
			if at > start {
				out = append(out, [2]float64{start, at})
			}
			start = -1
		}
	}
	if start >= 0 && to > start {
		out = append(out, [2]float64{start, to})
	}
	return out
}

// The measurement asked for is a key of the readings' JSON.
var valueName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

// trends returns ?hours (default 24, at most 90 days) of each ?key (repeated, at
// most maxTrends), for the charts of several sensors: of their main measurement, or
// of ?value. Sensors that have nothing to show are left out. The points of a sensor
// first heard within the period are closer together, so a new one has a chart soon.
func (s *Server) trends(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	keys, value := q["key"], q.Get("value")
	if len(keys) > maxTrends {
		httpx.WriteErr(w, 400, errors.New("at most 60 sensors at a time"))
		return
	}
	if value != "" && !valueName.MatchString(value) {
		httpx.WriteErr(w, 400, errors.New("value: a measurement such as temperature_C"))
		return
	}
	hours, err := strconv.ParseFloat(q.Get("hours"), 64)
	if err != nil || !(hours > 0) {
		hours = 24
	}
	hours = min(hours, 90*24)
	now := time.Now()
	since := now.Add(-time.Duration(hours * float64(time.Hour)))
	out := map[string]Trend{}
	var rows []model.Sensor
	if len(keys) > 0 {
		if err := s.DB.Where("key IN ?", keys).Find(&rows).Error; err != nil {
			httpx.WriteErr(w, 500, err)
			return
		}
	}
	for _, m := range rows {
		t, err := s.trend(m, value, since, now)
		if err != nil {
			httpx.WriteErr(w, 500, err)
			return
		}
		if t != nil {
			out[m.Key] = *t
		}
	}
	httpx.WriteJSON(w, 200, map[string]any{"hours": hours, "trends": out})
}

func (s *Server) trend(m model.Sensor, value string, since, now time.Time) (*Trend, error) {
	v := rowOf(m).Values
	k := value
	if k == "" {
		k = track.MainValue(m.Category, v)
	}
	_, rains := v["rain_mm"].(float64)
	isOpen, opens := v["contact_open"].(float64)
	rains, opens = rains && value == "", opens && value == ""
	if k == "" && !rains && !opens {
		return nil, nil
	}
	chain, err := s.replaced(m)
	if err != nil {
		return nil, err
	}
	of, first := []string{m.Key}, m.FirstSeen
	for _, b := range chain {
		of, first = append(of, b.Key), b.FirstSeen
	}
	t := &Trend{Value: k, Points: [][2]float64{}}
	if k != "" {
		from := since
		if first.After(from) {
			from = first
		}
		step := max(now.Sub(from)/trendPoints, trendStep).Round(time.Minute).Seconds()
		t.Step = step
		var pts []struct {
			T, V, Lo, Hi float64
			N            int64
		}
		err := s.DB.Raw(`SELECT floor(extract(epoch FROM time) / @step) * @step AS t, avg((data->>@k)::double precision) AS v,
				min((data->>@k)::double precision) AS lo, max((data->>@k)::double precision) AS hi, count(*) AS n
			FROM sensor_readings WHERE sensor_key IN @of AND time >= @since AND jsonb_typeof(data->@k) = 'number'
			GROUP BY 1 ORDER BY 1`, map[string]any{"step": step, "k": k, "of": of, "since": since}).Scan(&pts).Error
		if err != nil {
			return nil, err
		}
		if len(pts) > 0 {
			lo, hi, sum, n := pts[0].Lo, pts[0].Hi, 0.0, int64(0)
			for _, p := range pts {
				t.Points = append(t.Points, [2]float64{p.T, p.V})
				lo, hi, sum, n = min(lo, p.Lo), max(hi, p.Hi), sum+p.V*float64(p.N), n+p.N
			}
			avg := sum / float64(n)
			t.Min, t.Max, t.Avg = &lo, &hi, &avg
		}
	}
	if rains {
		var totals []float64
		err := s.DB.Raw(`SELECT (data->>'rain_mm')::double precision FROM sensor_readings
			WHERE sensor_key = ? AND time >= ? AND jsonb_typeof(data->'rain_mm') = 'number' ORDER BY time`, m.Key, since).Scan(&totals).Error
		if err != nil {
			return nil, err
		}
		if len(totals) > 1 {
			mm := track.Fallen(totals)
			t.Rain = &mm
		}
	}
	if opens { // the first reading after the last one that said otherwise
		var at struct{ T *time.Time }
		err := s.DB.Raw(`SELECT min(time) AS t FROM sensor_readings WHERE sensor_key = @key AND time > (
				SELECT max(time) FROM sensor_readings WHERE sensor_key = @key
				AND jsonb_typeof(data->'contact_open') = 'number' AND (data->>'contact_open')::double precision <> @now)`,
			map[string]any{"key": m.Key, "now": isOpen}).Scan(&at).Error
		if err != nil {
			return nil, err
		}
		t.Since = at.T
		var rs []contact
		err = s.DB.Raw(`(SELECT extract(epoch FROM time)::double precision AS t, (data->>'contact_open')::double precision <> 0 AS open FROM sensor_readings
				WHERE sensor_key = @key AND time < @since AND jsonb_typeof(data->'contact_open') = 'number' ORDER BY time DESC LIMIT 1)
			UNION ALL (SELECT extract(epoch FROM time)::double precision, (data->>'contact_open')::double precision <> 0 FROM sensor_readings
				WHERE sensor_key = @key AND time >= @since AND jsonb_typeof(data->'contact_open') = 'number') ORDER BY t`,
			map[string]any{"key": m.Key, "since": since}).Scan(&rs).Error
		if err != nil {
			return nil, err
		}
		t.Open = openings(rs, float64(since.Unix()), float64(now.Unix()))
	}
	return t, nil
}

// link says that a sensor is one heard before under another id, whose readings
// it then continues: {"key", "replaces"}; "replaces" "" takes it back.
func (s *Server) link(w http.ResponseWriter, r *http.Request) {
	if !labs.SameOrigin(r) {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("sensors are linked from the Sensors page"))
		return
	}
	var req struct{ Key, Replaces string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	code := 400
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var m, old model.Sensor
		if err := tx.First(&m, "key = ?", req.Key).Error; err != nil {
			code = 404
			return errors.New("no such sensor: " + req.Key)
		}
		if req.Replaces != "" {
			if err := tx.First(&old, "key = ?", req.Replaces).Error; err != nil {
				code = 404
				return errors.New("no such sensor: " + req.Replaces)
			}
			if old.Model != m.Model {
				return errors.New("a sensor keeps its model when its id changes")
			}
			if !old.FirstSeen.Before(m.FirstSeen) { // also what keeps a chain from closing on itself
				return errors.New("the sensor it replaces has to be the older one")
			}
			var n int64
			if err := tx.Model(&model.Sensor{}).Where("replaces = ? AND key <> ?", old.Key, m.Key).Count(&n).Error; err != nil {
				code = 500
				return err
			}
			if n > 0 {
				return errors.New("another sensor already continues that one")
			}
		}
		if err := tx.Model(&m).Update("replaces", req.Replaces).Error; err != nil {
			code = 500
			return err
		}
		return nil
	})
	if err != nil {
		httpx.WriteErr(w, code, err)
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"key": req.Key, "replaces": req.Replaces})
}
