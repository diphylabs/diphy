// SPDX-License-Identifier: AGPL-3.0-or-later

// Package record takes the Science tool's results as they come: it stores them,
// keeps the live picture (the latest spectrum, recent echoes and the hour's
// count, the last minutes of each carrier), and tells Labs about what is worth
// a line in the timeline: an hour of meteors, a long meteor, the hydrogen line
// each hour, a carrier heard or lost. Each thing measured is a Logbook entry, from
// the first time it is heard and for as long as it is (events.Heard in between).
package record

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/events"
	"diphy/tools/science/measure"
	"diphy/tools/science/model"
)

const (
	recentEchoes = 30               // kept with their pictures for the live page
	carrierLive  = 15 * time.Minute // once-a-second readings kept for the live page
	bucket       = 10 * time.Second // carrier readings are stored as medians over this
	longEcho     = 8.0              // seconds: a long meteor gets its own timeline line
	heardSNR     = 10.0             // dB: a carrier counts as heard above this for a minute ...
	lostSNR      = 6.0              // ... and as lost below this for five
	lineSNR      = 5.0              // the hydrogen line counts as seen from this S/N
)

// Point is one once-a-second carrier reading.
type Point struct {
	T       time.Time `json:"t"`
	Doppler float64   `json:"doppler"`
	Raw     float64   `json:"raw"`
	LevelDB float64   `json:"level_db"`
	SNRDB   float64   `json:"snr_db"`
}

type hydrogen struct {
	Radio    string            `json:"radio"`
	Spectrum *measure.Spectrum `json:"spectrum,omitempty"`
	Progress float64           `json:"progress"`
	At       time.Time         `json:"at"` // the last word from the radio
	logged   time.Time
	heardAt  time.Time // last told Labs the line is seen
}

type meteors struct {
	Freq    float64         `json:"freq"`
	Name    string          `json:"name"`
	Radios  []string        `json:"radios"`
	Recent  []measure.Echo  `json:"recent"`
	NoiseDB float64         `json:"noise_db"`
	Masked  int             `json:"masked"`
	At      time.Time       `json:"at"`
	hours   map[int64]int   // start of the hour (unix) → echoes (long ones left out)
	radios  map[string]bool // radios watching it now
	logged  int64           // the last hour sent to Labs
	first   time.Time
	heardAt time.Time // last told Labs of an echo
}

type carrier struct {
	Freq   float64   `json:"freq"`
	Name   string    `json:"name"`
	Radio  string    `json:"radio"`
	Ref    float64   `json:"ref,omitempty"`
	Points []Point   `json:"points"`
	Heard  bool      `json:"heard"`
	Since  time.Time `json:"since"` // heard (or lost) since
	acc    []Point   // the current bucket
	good   time.Time // since when it has been above heardSNR (zero: it is not)
	bad    time.Time // since when it has been below lostSNR
	first  time.Time
	told   time.Time // last told Labs it is still heard
}

// Recorder keeps the live picture and stores what comes in.
type Recorder struct {
	DB   *gorm.DB
	Emit func(events.Event) // Labs events (nil: none)
	now  func() time.Time

	mu       sync.Mutex
	hydrogen map[string]*hydrogen
	meteors  map[float64]*meteors
	carriers map[float64]*carrier
}

func New(gdb *gorm.DB) *Recorder {
	return &Recorder{DB: gdb, now: time.Now, hydrogen: map[string]*hydrogen{}, meteors: map[float64]*meteors{}, carriers: map[float64]*carrier{}}
}

// Load picks up where the tool left off: the last two days of meteor counts and
// the latest echoes, and the last spectrum of each radio.
func (r *Recorder) Load() error {
	if r.DB == nil {
		return nil
	}
	var counts []struct {
		FreqHz float64
		Hour   time.Time
		N      int
	}
	err := r.DB.Raw(`SELECT freq_hz, date_trunc('hour', time) AS hour, count(*) AS n FROM science_echoes
		WHERE time >= ? AND NOT long GROUP BY 1, 2`, r.now().Add(-48*time.Hour)).Scan(&counts).Error
	if err != nil {
		return fmt.Errorf("load meteor counts: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range counts {
		m := r.meteorsOf(c.FreqHz)
		m.hours[c.Hour.Unix()] = c.N
	}
	for f, m := range r.meteors {
		var rows []model.Echo
		r.DB.Where("freq_hz = ?", f).Order("time DESC").Limit(recentEchoes).Find(&rows)
		for i := len(rows) - 1; i >= 0; i-- {
			m.Recent = append(m.Recent, EchoOf(rows[i]))
		}
		m.logged = hourOf(r.now()) - 3600 // the hour just past was reported before the restart (or is lost)
	}
	var spectra []model.Spectrum
	r.DB.Raw(`SELECT DISTINCT ON (radio) * FROM science_spectra WHERE time >= ? ORDER BY radio, time DESC`, r.now().Add(-6*time.Hour)).Scan(&spectra)
	for _, s := range spectra {
		sp := SpectrumOf(s)
		r.hydrogen[s.Radio] = &hydrogen{Radio: s.Radio, Spectrum: &sp, At: s.Time, logged: s.Time}
	}
	return nil
}

func hourOf(t time.Time) int64 { return t.Truncate(time.Hour).Unix() }

func (r *Recorder) meteorsOf(f float64) *meteors {
	m := r.meteors[f]
	if m == nil {
		m = &meteors{Freq: f, Name: TransmitterName(f), hours: map[int64]int{}, radios: map[string]bool{}, logged: hourOf(r.now()) - 3600}
		r.meteors[f] = m
	}
	return m
}

// ---------------------------------------------------------------- names

// TransmitterName names a meteor-scatter transmitter.
func TransmitterName(f float64) string {
	switch {
	case math.Abs(f-143.05e6) < 2e3:
		return "GRAVES radar, France"
	case math.Abs(f-49.97e6) < 5e3:
		return "BRAMS beacon, Belgium"
	}
	return ""
}

// CarrierName names a time-signal carrier ("" when unknown).
func CarrierName(f float64) string {
	known := []struct {
		hz   float64
		name string
	}{
		{2.5e6, "WWV, WWVH, BPM"}, {5e6, "WWV, WWVH, BPM"}, {10e6, "WWV, WWVH, BPM"}, {15e6, "WWV, WWVH, BPM"},
		{20e6, "WWV"}, {25e6, "WWV"}, {3.33e6, "CHU"}, {7.85e6, "CHU"}, {14.67e6, "CHU"},
		{4.996e6, "RWM"}, {9.996e6, "RWM"}, {14.996e6, "RWM"}, {77.5e3, "DCF77"}, {60e3, "MSF, WWVB"},
	}
	for _, k := range known {
		if math.Abs(f-k.hz) < 50 {
			return k.name
		}
	}
	return ""
}

// fmtMHz writes a frequency as people say it: "10 MHz", "143.050 MHz".
func fmtMHz(f float64) string {
	if math.Mod(f, 1e6) == 0 {
		return fmt.Sprintf("%.0f MHz", f/1e6)
	}
	return fmt.Sprintf("%.3f MHz", f/1e6)
}

// ---------------------------------------------------------------- entities

func entity(key, name string, f float64, attrs map[string]any, first, last time.Time) *events.Entity {
	attrs["heard_by"] = "science"
	return &events.Entity{Kind: "measurement", Key: key, Name: name, Source: "science", FreqHz: f,
		Attrs: events.JSON(attrs), FirstSeen: first, LastSeen: last}
}

func hydrogenEntity(first, last time.Time) *events.Entity {
	return entity("science/hydrogen", "Hydrogen line (21 cm)", measure.HIRest,
		map[string]any{"measurement": measure.Hydrogen, "service": "radio astronomy"}, first, last)
}

func (m *meteors) entity(last time.Time) *events.Entity {
	name := "Meteor echoes on " + fmtMHz(m.Freq)
	if m.Name != "" {
		name += " (" + m.Name + ")"
	}
	return entity(fmt.Sprintf("science/meteors/%.0f", m.Freq), name, m.Freq,
		map[string]any{"measurement": measure.Meteors, "transmitter": m.Name}, m.first, last)
}

func (c *carrier) entity(last time.Time) *events.Entity {
	name := "Carrier " + fmtMHz(c.Freq)
	if c.Name != "" {
		name += " (" + c.Name + ")"
	}
	return entity(fmt.Sprintf("science/doppler/%.0f", c.Freq), name, c.Freq,
		map[string]any{"measurement": measure.Doppler, "station": c.Name, "mode": "CW"}, c.first, last)
}

func (r *Recorder) emit(ev events.Event) {
	if r.Emit != nil {
		ev.Source = "science"
		r.Emit(ev)
	}
}

// still says that something is on the air, with no line in the timeline: it puts the
// entry in the Logbook, or keeps its last heard and the Planner's activity up to date.
func still(at time.Time, f, level float64, ent *events.Entity) events.Event {
	return events.Event{Time: at, Kind: events.Heard, FreqHz: f, LevelDb: level, Entity: ent}
}

// ---------------------------------------------------------------- hydrogen

// Spectrum takes one integration of the hydrogen line.
func (r *Recorder) Spectrum(cfg measure.Config, s measure.Spectrum) {
	row := model.Spectrum{Time: s.End, Radio: cfg.Name, Seconds: s.End.Sub(s.Start).Seconds(), Rest: s.Rest, F0: s.F0, DF: s.DF,
		Ratio: model.Floats(s.Ratio), Noise: s.Noise, Peak: s.Peak, PeakHz: s.PeakHz, SNR: s.SNR, Area: s.Area, PowerDB: s.PowerDB,
		SecondsOn: s.SecondsOn, Switched: s.Switched}
	if c := s.Coords; c != nil {
		row.RA, row.Dec, row.L, row.B, row.VLSRCorr = &c.RA, &c.Dec, &c.L, &c.B, &c.VLSRCorr
	}
	if r.DB != nil {
		if err := r.DB.Create(&row).Error; err != nil {
			slog.Error("store spectrum", "radio", cfg.Name, "err", err)
		}
	}
	r.mu.Lock()
	h := r.hydrogen[cfg.Name]
	if h == nil {
		h = &hydrogen{Radio: cfg.Name}
		r.hydrogen[cfg.Name] = h
	}
	h.Spectrum, h.Progress, h.At = &s, 0, s.End
	due := s.End.Sub(h.logged) >= time.Hour
	if due {
		h.logged = s.End
	}
	seen := s.SNR >= lineSNR && s.End.Sub(h.heardAt) >= events.HeardEvery
	if seen {
		h.heardAt = s.End
	}
	r.mu.Unlock()
	level := 10 * math.Log10(math.Max(s.Peak, 1e-6)/math.Max(s.Noise, 1e-9))
	if !due {
		if seen {
			r.emit(still(s.End, s.PeakHz, level, hydrogenEntity(s.Start, s.End)))
		}
		return
	}
	v := s.Velocity(s.PeakHz)
	frame := "against the local standard of rest"
	where := ""
	if s.Coords == nil {
		frame = "as seen from here"
	} else {
		where = fmt.Sprintf(" at Galactic longitude %.0f°", s.Coords.L)
	}
	sum := fmt.Sprintf("Hydrogen line%s: %.1f %% above the noise at %+.0f km/s %s (S/N %.0f)", where, s.Peak*100, v, frame, s.SNR)
	if s.SNR < lineSNR {
		sum = fmt.Sprintf("Hydrogen line%s: not seen (S/N %.1f)", where, s.SNR)
	}
	data := map[string]any{"radio": cfg.Name, "peak": s.Peak, "velocity": v, "snr": s.SNR, "area": s.Area}
	if s.Coords != nil {
		data["l"], data["b"] = s.Coords.L, s.Coords.B
	}
	r.emit(events.Event{Time: s.End, Kind: "hydrogen.spectrum", FreqHz: s.PeakHz, LevelDb: level,
		Summary: sum, Data: events.JSON(data), Entity: hydrogenEntity(s.Start, s.End)})
}

// ---------------------------------------------------------------- meteors

// Echo takes one meteor echo.
func (r *Recorder) Echo(cfg measure.Config, e measure.Echo) {
	if r.DB != nil {
		img, _ := base64.StdEncoding.DecodeString(e.Img)
		row := model.Echo{Time: e.Start, Radio: cfg.Name, FreqHz: e.Freq, Duration: e.Duration, PeakSNR: e.PeakSNR, Doppler: e.Doppler,
			Long: e.Long, Img: img, ImgW: e.ImgW, ImgH: e.ImgH, ImgDT: e.ImgDT}
		if err := r.DB.Create(&row).Error; err != nil {
			slog.Error("store echo", "radio", cfg.Name, "err", err)
		}
	}
	r.mu.Lock()
	m := r.meteorsOf(e.Freq)
	m.radios[cfg.Name] = true
	if m.first.IsZero() {
		m.first = e.Start
	}
	if m.Recent = append(m.Recent, e); len(m.Recent) > recentEchoes {
		m.Recent = m.Recent[len(m.Recent)-recentEchoes:]
	}
	if !e.Long {
		m.hours[hourOf(e.Start)]++
	}
	ent := m.entity(e.Start)
	m.At = r.now()
	// What lasts a minute is interference, not a meteor: it is not heard as one.
	seen := !e.Long && e.Start.Sub(m.heardAt) >= events.HeardEvery
	if seen {
		m.heardAt = e.Start
	}
	r.mu.Unlock()
	if e.Long || e.Duration < longEcho {
		if seen {
			r.emit(still(e.Start, e.Freq+e.Doppler, e.PeakSNR, ent))
		}
		return
	}
	r.emit(events.Event{Time: e.Start, Kind: "meteor.long", FreqHz: e.Freq + e.Doppler, LevelDb: e.PeakSNR,
		Summary: fmt.Sprintf("A long meteor echo: %.1f s, %.0f dB, on %s", e.Duration, e.PeakSNR, fmtMHz(e.Freq)),
		Data:    events.JSON(map[string]any{"radio": cfg.Name, "duration": e.Duration, "peak_snr": e.PeakSNR, "doppler": e.Doppler}), Entity: ent})
}

// Progress takes a status line.
func (r *Recorder) Progress(cfg measure.Config, p measure.Progress) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch cfg.Measurement {
	case measure.Hydrogen:
		h := r.hydrogen[cfg.Name]
		if h == nil {
			h = &hydrogen{Radio: cfg.Name}
			r.hydrogen[cfg.Name] = h
		}
		h.Progress, h.At = p.Progress, p.T
	case measure.Meteors:
		m := r.meteorsOf(cfg.Freq)
		m.radios[cfg.Name] = true
		if m.first.IsZero() {
			m.first = p.T
		}
		m.NoiseDB, m.Masked, m.At = p.NoiseDB, p.Masked, p.T
	}
}

// ---------------------------------------------------------------- carriers

// Carriers takes one second's readings of a radio's carriers (with its reference, if any).
func (r *Recorder) Carriers(cfg measure.Config, batch []measure.Carrier) {
	var ref *measure.Carrier
	for i := range batch {
		if batch[i].Ref {
			ref = &batch[i]
		}
	}
	var store []model.Reading
	var evs []events.Event
	r.mu.Lock()
	for _, x := range batch {
		if x.Ref {
			continue
		}
		c := r.carriers[x.Freq]
		if c == nil || c.Radio != cfg.Name {
			c = &carrier{Freq: x.Freq, Name: CarrierName(x.Freq), Radio: cfg.Name, first: x.T, Since: x.T}
			r.carriers[x.Freq] = c
		}
		c.Ref = cfg.Ref
		p := Point{T: x.T, Doppler: x.Offset, Raw: x.Offset, LevelDB: x.LevelDB, SNRDB: x.SNRDB}
		// The radio's clock is off by the same share at every frequency: what the
		// reference shows, scaled to this carrier, is not the ionosphere's doing.
		if ref != nil && ref.Freq > 0 && ref.SNRDB >= heardSNR {
			p.Doppler = x.Offset - ref.Offset*x.Freq/ref.Freq
		}
		c.Points = append(c.Points, p)
		cut := 0
		for cut < len(c.Points) && x.T.Sub(c.Points[cut].T) > carrierLive {
			cut++
		}
		c.Points = c.Points[cut:]
		if len(c.acc) > 0 && x.T.Truncate(bucket) != c.acc[0].T.Truncate(bucket) {
			store = append(store, median(cfg.Name, c.Freq, c.acc))
			c.acc = c.acc[:0]
		}
		c.acc = append(c.acc, p)
		if ev := c.follow(p); ev != nil {
			evs = append(evs, *ev)
		}
	}
	r.mu.Unlock()
	if r.DB != nil && len(store) > 0 {
		if err := r.DB.Create(&store).Error; err != nil {
			slog.Error("store carrier readings", "radio", cfg.Name, "err", err)
		}
	}
	for _, ev := range evs {
		r.emit(ev)
	}
}

// follow notes whether the carrier is heard, and returns an event when that changes, or
// a mention now and then while it is.
func (c *carrier) follow(p Point) *events.Event {
	switch {
	case p.SNRDB >= heardSNR:
		c.bad = time.Time{}
		if c.good.IsZero() {
			c.good = p.T
		}
	case p.SNRDB < lostSNR:
		c.good = time.Time{}
		if c.bad.IsZero() {
			c.bad = p.T
		}
	default:
		c.good, c.bad = time.Time{}, time.Time{}
	}
	var kind, sum string
	last := p.T
	switch {
	case !c.Heard && !c.good.IsZero() && p.T.Sub(c.good) >= time.Minute:
		c.Heard, c.Since = true, c.good
		kind, sum = "carrier.heard", "Heard over the ionosphere"
	case c.Heard && !c.bad.IsZero() && p.T.Sub(c.bad) >= 5*time.Minute:
		c.Heard, c.Since = false, c.bad
		last = c.bad // not heard in the minutes it took to be sure
		kind, sum = "carrier.lost", "Faded out"
	case c.Heard && p.SNRDB >= lostSNR && p.T.Sub(c.told) >= events.HeardEvery:
		c.told = p.T
		ev := still(p.T, c.Freq, p.SNRDB, c.entity(p.T))
		return &ev
	default:
		return nil
	}
	c.told = p.T
	name := fmtMHz(c.Freq)
	if c.Name != "" {
		name += " (" + c.Name + ")"
	}
	return &events.Event{Time: c.Since, Kind: kind, FreqHz: c.Freq, LevelDb: p.SNRDB,
		Summary: fmt.Sprintf("%s: %s", name, strings.ToLower(sum[:1])+sum[1:]),
		Data:    events.JSON(map[string]any{"radio": c.Radio, "snr_db": p.SNRDB, "doppler": p.Doppler}), Entity: c.entity(last)}
}

func median(radio string, f float64, ps []Point) model.Reading {
	med := func(get func(Point) float64) float64 {
		v := make([]float64, len(ps))
		for i, p := range ps {
			v[i] = get(p)
		}
		sort.Float64s(v)
		if len(v)%2 == 1 {
			return v[len(v)/2]
		}
		return (v[len(v)/2-1] + v[len(v)/2]) / 2
	}
	return model.Reading{Time: ps[0].T.Truncate(bucket), Radio: radio, FreqHz: f,
		Doppler: med(func(p Point) float64 { return p.Doppler }), Raw: med(func(p Point) float64 { return p.Raw }),
		LevelDB: med(func(p Point) float64 { return p.LevelDB }), SNRDB: med(func(p Point) float64 { return p.SNRDB })}
}

// ---------------------------------------------------------------- radios and hours

// DropRadio forgets what a radio was doing once it is handed back.
func (r *Recorder) DropRadio(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.hydrogen, name)
	for _, m := range r.meteors {
		delete(m.radios, name)
	}
	for f, c := range r.carriers {
		if c.Radio == name {
			delete(r.carriers, f)
		}
	}
}

// Run sends each completed hour of meteor counts to Labs, until ctx is done.
func (r *Recorder) Run(ctx context.Context) {
	tk := time.NewTicker(30 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
		r.hourly()
	}
}

func (r *Recorder) hourly() {
	now := r.now()
	cur := hourOf(now)
	var evs []events.Event
	r.mu.Lock()
	for _, m := range r.meteors {
		for h := range m.hours {
			if h < cur-48*3600 {
				delete(m.hours, h)
			}
		}
		if len(m.radios) == 0 || m.first.IsZero() {
			m.logged = cur - 3600
			continue
		}
		for h := m.logged + 3600; h < cur; h += 3600 {
			m.logged = h
			if time.Unix(h, 0).Before(m.first) {
				continue // the hour was not watched from its start
			}
			end := time.Unix(h+3600, 0)
			n := m.hours[h]
			// The event's time is the hour's end, shown in each viewer's own time zone.
			evs = append(evs, events.Event{Time: end, Kind: "meteor.count", FreqHz: m.Freq,
				Summary: fmt.Sprintf("%d meteor echo%s in an hour on %s", n, map[bool]string{true: "", false: "es"}[n == 1],
					fmtMHz(m.Freq)),
				Data: events.JSON(map[string]any{"count": n, "hour": time.Unix(h, 0).UTC()}), Entity: m.entity(end)})
		}
	}
	r.mu.Unlock()
	for _, ev := range evs {
		r.emit(ev)
	}
}

// ---------------------------------------------------------------- the live picture

// MeteorView is one transmitter's meteors now.
type MeteorView struct {
	meteors
	ThisHour int         `json:"this_hour"`
	LastHour int         `json:"last_hour"`
	Today    int         `json:"today"` // since local midnight
	Hours    []HourCount `json:"hours"` // the last 24 hours, oldest first
}

// HourCount is the echoes of one hour.
type HourCount struct {
	Hour time.Time `json:"hour"`
	N    int       `json:"n"`
}

// CarrierView is one carrier now.
type CarrierView struct {
	carrier
	Now *Point `json:"now,omitempty"`
}

// View is the live picture.
type View struct {
	Hydrogen []hydrogen    `json:"hydrogen"`
	Meteors  []MeteorView  `json:"meteors"`
	Carriers []CarrierView `json:"carriers"`
}

// View returns the live picture.
func (r *Recorder) View() View {
	now := r.now()
	cur := hourOf(now)
	y, mo, d := now.Date()
	midnight := time.Date(y, mo, d, 0, 0, 0, 0, now.Location()).Unix()
	r.mu.Lock()
	defer r.mu.Unlock()
	v := View{Hydrogen: []hydrogen{}, Meteors: []MeteorView{}, Carriers: []CarrierView{}}
	for _, h := range r.hydrogen {
		v.Hydrogen = append(v.Hydrogen, *h)
	}
	for _, m := range r.meteors {
		if len(m.radios) == 0 && len(m.hours) == 0 {
			continue
		}
		mv := MeteorView{meteors: *m, ThisHour: m.hours[cur], LastHour: m.hours[cur-3600]}
		mv.Radios = make([]string, 0, len(m.radios))
		for n := range m.radios {
			mv.Radios = append(mv.Radios, n)
		}
		sort.Strings(mv.Radios)
		mv.Recent = append([]measure.Echo{}, m.Recent...)
		for h, n := range m.hours {
			if h >= midnight {
				mv.Today += n
			}
		}
		for h := cur - 23*3600; h <= cur; h += 3600 {
			mv.Hours = append(mv.Hours, HourCount{Hour: time.Unix(h, 0).UTC(), N: m.hours[h]})
		}
		v.Meteors = append(v.Meteors, mv)
	}
	for _, c := range r.carriers {
		cv := CarrierView{carrier: *c}
		cv.Points = append([]Point{}, c.Points...)
		if len(cv.Points) > 0 {
			p := cv.Points[len(cv.Points)-1]
			cv.Now = &p
		}
		v.Carriers = append(v.Carriers, cv)
	}
	sort.Slice(v.Hydrogen, func(i, j int) bool { return v.Hydrogen[i].Radio < v.Hydrogen[j].Radio })
	sort.Slice(v.Meteors, func(i, j int) bool { return v.Meteors[i].Freq < v.Meteors[j].Freq })
	sort.Slice(v.Carriers, func(i, j int) bool { return v.Carriers[i].Freq < v.Carriers[j].Freq })
	return v
}

// ---------------------------------------------------------------- conversions

// SpectrumOf turns a stored spectrum back into a measured one.
func SpectrumOf(s model.Spectrum) measure.Spectrum {
	out := measure.Spectrum{Start: s.Time.Add(-time.Duration(s.Seconds * float64(time.Second))), End: s.Time, Rest: s.Rest, F0: s.F0, DF: s.DF,
		Ratio: model.Unfloats(s.Ratio), Noise: s.Noise, Peak: s.Peak, PeakHz: s.PeakHz, SNR: s.SNR, Area: s.Area, PowerDB: s.PowerDB,
		SecondsOn: s.SecondsOn, Switched: s.Switched}
	if s.L != nil && s.B != nil && s.VLSRCorr != nil {
		out.Coords = &measure.Coords{L: *s.L, B: *s.B, VLSRCorr: *s.VLSRCorr}
		if s.RA != nil && s.Dec != nil {
			out.Coords.RA, out.Coords.Dec = *s.RA, *s.Dec
		}
	}
	return out
}

// EchoOf turns a stored echo back into a measured one.
func EchoOf(e model.Echo) measure.Echo {
	return measure.Echo{Start: e.Time, Freq: e.FreqHz, Duration: e.Duration, PeakSNR: e.PeakSNR, Doppler: e.Doppler, Long: e.Long,
		Img: base64.StdEncoding.EncodeToString(e.Img), ImgW: e.ImgW, ImgH: e.ImgH, ImgDT: e.ImgDT}
}
