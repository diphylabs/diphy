// SPDX-License-Identifier: AGPL-3.0-or-later

// Package record keeps what the Satellites tool records: a row and a folder for
// each pass, the live picture of the passes on the air (level, S/N, Doppler, a
// waterfall of the channel), the decoding afterwards (SatDump for pictures, a WAV
// for audio), and what is worth a line in the Labs timeline. Each satellite heard
// is a Logbook entry.
package record

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"diphy/internal/core/events"
	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/model"
	"diphy/tools/satellites/orbit"
	"diphy/tools/satellites/plan"
)

// RawFile is the name of a pass's recording before decoding.
func RawFile(mode string) string {
	if mode == "audio" {
		return "audio.pcm"
	}
	return "baseband.cs16"
}

// Store keeps the passes.
type Store struct {
	DB      *gorm.DB
	Dir     string             // where pass folders go
	SatDump string             // the decoder
	TLEs    func() string      // element sets for SatDump, in three-line form
	Emit    func(events.Event) // Labs events (nil: none)
	Changed func()             // the passes or choices changed (the plan is redone)

	mu      sync.Mutex
	live    map[uint64]*Live
	choices plan.Choices
	queue   chan uint64
	working uint64 // the pass being decoded
}

// New makes a store.
func New(gdb *gorm.DB, dir, satdump string) *Store {
	return &Store{DB: gdb, Dir: dir, SatDump: satdump, live: map[uint64]*Live{}, choices: plan.Choices{}, queue: make(chan uint64, 1000)}
}

// Load reads the choices, and queues the passes whose decoding a restart cut off.
func (s *Store) Load() error {
	var cs []model.Choice
	if err := s.DB.Where("aos > ?", time.Now().Add(-24*time.Hour)).Find(&cs).Error; err != nil {
		return fmt.Errorf("load choices: %w", err)
	}
	s.mu.Lock()
	for _, c := range cs {
		s.choices[plan.KeyOf(c.Norad, c.Downlink, c.AOS)] = c.Action
	}
	s.mu.Unlock()
	var ids []uint64
	s.DB.Model(&model.Pass{}).Where("status = ?", model.Decoding).Order("aos").Pluck("id", &ids)
	for _, id := range ids {
		s.queue <- id
	}
	return os.MkdirAll(s.Dir, 0o755)
}

// ---------------------------------------------------------------- choices

// Choices is what people chose about passes, by plan key.
func (s *Store) Choices() plan.Choices {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(plan.Choices, len(s.choices))
	for k, v := range s.choices {
		out[k] = v
	}
	return out
}

// Choose records a choice: skip, record, or "" to leave it to the plan.
func (s *Store) Choose(norad int, downlink string, aos time.Time, action, by string) error {
	aos = aos.UTC().Truncate(time.Minute)
	key := plan.KeyOf(norad, downlink, aos)
	switch action {
	case "skip", "record":
		c := model.Choice{Norad: norad, Downlink: downlink, AOS: aos, Action: action, By: by, At: time.Now()}
		if err := s.DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&c).Error; err != nil {
			return err
		}
	case "":
		if err := s.DB.Where("norad = ? AND downlink = ? AND aos = ?", norad, downlink, aos).Delete(&model.Choice{}).Error; err != nil {
			return err
		}
	default:
		return fmt.Errorf("action %q: want skip, record or nothing", action)
	}
	s.mu.Lock()
	if action == "" {
		delete(s.choices, key)
	} else {
		s.choices[key] = action
	}
	s.mu.Unlock()
	if s.Changed != nil {
		s.Changed()
	}
	return nil
}

// ---------------------------------------------------------------- recording

// Live is a pass on the air.
type Live struct {
	ID      uint64    `json:"id"`
	Item    plan.Item `json:"pass"`
	Radio   string    `json:"radio"`
	Started time.Time `json:"started"`
	At      time.Time `json:"at"` // the last word from the recorder
	SNR     float64   `json:"snr_db"`
	Peak    float64   `json:"peak_snr"`
	Level   float64   `json:"level_db"`
	Doppler float64   `json:"doppler"`
	Bytes   int64     `json:"bytes"`
	Rate    float64   `json:"rate"`
	Span    float64   `json:"span"`           // the channel's width in the waterfall (Hz)
	Seq     int64     `json:"seq"`            // the newest waterfall row
	Rows    [][]int8  `json:"rows,omitempty"` // waterfall rows (dB above the floor), oldest first
	snr     [][2]float64
	sum     float64
	n       int
}

const keepRows = 240 // two minutes at two rows a second

// Begin makes the row and folder of a pass about to be recorded.
func (s *Store) Begin(it plan.Item, radio string, keep bool, rate float64) (model.Pass, error) {
	p := model.Pass{Norad: it.Norad, Name: it.Name, Downlink: it.Downlink.ID, Link: it.Downlink.Name, FreqHz: it.Downlink.Freq,
		Decoder: it.Downlink.Decoder, Pipeline: it.Downlink.Pipeline, Radio: radio, AOS: it.AOS, TCA: it.TCA, LOS: it.LOS, MaxEl: it.MaxEl,
		AOSAz: it.AOSAz, LOSAz: it.LOSAz, Daylight: it.Daylight, Status: model.Recording, Started: time.Now(), Rate: rate, Kept: keep,
		Products: model.JSON("[]"), SNR: model.JSON("[]")}
	if err := s.DB.Create(&p).Error; err != nil {
		return p, err
	}
	p.Dir = filepath.Join(it.AOS.Local().Format("2006/01/02"), fmt.Sprintf("%d-%s-%s", p.ID, slug(it.Name), it.Downlink.ID))
	if err := os.MkdirAll(filepath.Join(s.Dir, p.Dir), 0o755); err != nil {
		return p, err
	}
	s.DB.Model(&p).Update("dir", p.Dir)
	s.mu.Lock()
	s.live[p.ID] = &Live{ID: p.ID, Item: it, Radio: radio, Started: p.Started, Rate: rate}
	s.mu.Unlock()
	return p, nil
}

var nonWord = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	return strings.Trim(nonWord.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// Path is a file of a pass's folder.
func (s *Store) Path(p model.Pass, name string) string { return filepath.Join(s.Dir, p.Dir, name) }

// Started tells Labs the pass is being recorded.
func (s *Store) Started(p model.Pass, radio string) {
	s.mu.Lock()
	var pass orbit.Pass
	if l := s.live[p.ID]; l != nil {
		pass = l.Item.Pass
	}
	s.mu.Unlock()
	s.emit(events.Event{Time: p.Started, Kind: "satellite.pass", FreqHz: p.FreqHz,
		Summary: fmt.Sprintf("%s %s: recording %s on %s", p.Name, plan.Describe(pass), p.Link, catalog.FormatFreq(p.FreqHz)),
		Data:    events.JSON(map[string]any{"pass": p.ID, "radio": radio, "max_el": p.MaxEl, "aos": p.AOS, "los": p.LOS, "downlink": p.Link}),
		Entity:  s.entity(p)})
}

// Line takes one line of the recorder's output.
func (s *Store) Line(id uint64, line []byte) {
	if len(line) == 0 || line[0] != '{' {
		return
	}
	var v struct {
		Type    string
		SNR     float64 `json:"snr_db"`
		Level   float64 `json:"level_db"`
		Doppler float64
		Bytes   int64
		Rate    float64
		Span    float64
		DB      []float64 `json:"db"`
	}
	if json.Unmarshal(line, &v) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.live[id]
	if l == nil {
		return
	}
	l.At = time.Now()
	switch v.Type {
	case "status":
		l.SNR, l.Level, l.Doppler, l.Bytes = v.SNR, v.Level, v.Doppler, v.Bytes
		if v.Rate > 0 {
			l.Rate = v.Rate
		}
		if v.SNR > l.Peak {
			l.Peak = v.SNR
		}
		l.sum += v.SNR
		l.n++
		if len(l.snr) == 0 || time.Now().Unix()-int64(l.snr[len(l.snr)-1][0]) >= 2 {
			l.snr = append(l.snr, [2]float64{float64(time.Now().Unix()), v.SNR})
		}
	case "spectrum":
		row := make([]int8, len(v.DB))
		for i, d := range v.DB {
			row[i] = int8(max(-20, min(100, d)))
		}
		l.Span = v.Span
		l.Seq++
		if l.Rows = append(l.Rows, row); len(l.Rows) > keepRows {
			l.Rows = l.Rows[len(l.Rows)-keepRows:]
		}
	case "done":
		l.Bytes = v.Bytes
		if v.Rate > 0 {
			l.Rate = v.Rate
		}
	}
}

// Finish closes a recording and queues it for decoding.
func (s *Store) Finish(id uint64, cancelled bool, problem string) {
	s.mu.Lock()
	l := s.live[id]
	delete(s.live, id)
	s.mu.Unlock()
	now := time.Now()
	up := map[string]any{"ended": now, "status": model.Decoding}
	if l != nil {
		mean := 0.0
		if l.n > 0 {
			mean = l.sum / float64(l.n)
		}
		up["peak_snr"], up["mean_snr"], up["snr"], up["rate"] = l.Peak, mean, model.Marshal(l.snr), l.Rate
	}
	if problem != "" {
		up["error"] = problem
	}
	var p model.Pass
	if err := s.DB.First(&p, id).Error; err != nil {
		slog.Error("finish pass", "id", id, "err", err)
		return
	}
	if fi, err := os.Stat(s.Path(p, RawFile(map[bool]string{true: "audio"}[p.Decoder == catalog.Audio]))); err == nil {
		up["bytes"] = fi.Size()
	} else {
		up["status"], up["error"] = model.Failed, firstOf(problem, "nothing was recorded")
	}
	if cancelled && now.Before(p.LOS.Add(-time.Minute)) {
		up["error"] = firstOf(problem, "the radio was taken away during the pass")
	}
	s.DB.Model(&model.Pass{}).Where("id = ?", id).Updates(up)
	if up["status"] == model.Decoding {
		select {
		case s.queue <- id:
		default:
			slog.Warn("decode queue full", "pass", id)
		}
	}
	if s.Changed != nil {
		s.Changed()
	}
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// LiveView is the passes on the air now, each with the waterfall rows after seq.
func (s *Store) LiveView(since int64) []Live {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Live, 0, len(s.live))
	for _, l := range s.live {
		c := *l
		first := c.Seq - int64(len(c.Rows)) + 1
		skip := int(max(0, since-first+1))
		if skip >= len(c.Rows) {
			c.Rows = nil
		} else {
			c.Rows = append([][]int8(nil), c.Rows[skip:]...)
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Decoding is the pass being decoded now (0: none) and how many wait.
func (s *Store) Decoding() (uint64, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.working, len(s.queue)
}

// ---------------------------------------------------------------- the Logbook

func (s *Store) entity(p model.Pass) *events.Entity {
	mod := "data"
	if p.Decoder == catalog.Audio {
		mod = "FM"
	}
	return &events.Entity{Kind: "satellite", Key: fmt.Sprintf("satellite/%d", p.Norad), Name: p.Name, Source: "satellites", FreqHz: p.FreqHz,
		Attrs:     events.JSON(map[string]any{"norad": p.Norad, "downlink": p.Link, "service": "satellite", "modulation": mod, "heard_by": "satellites"}),
		FirstSeen: p.AOS, LastSeen: time.Now()}
}

func (s *Store) emit(ev events.Event) {
	if s.Emit != nil {
		ev.Source = "satellites"
		s.Emit(ev)
	}
}

// ---------------------------------------------------------------- upkeep

// Run decodes what is queued and keeps the folder within its limits, until ctx ends.
func (s *Store) Run(ctx context.Context, retentionDays int, maxBytes int64) {
	go func() {
		tk := time.NewTicker(time.Hour)
		defer tk.Stop()
		for {
			s.prune(retentionDays, maxBytes)
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-s.queue:
			s.mu.Lock()
			s.working = id
			s.mu.Unlock()
			s.decode(ctx, id)
			s.mu.Lock()
			s.working = 0
			s.mu.Unlock()
			if s.Changed != nil {
				s.Changed()
			}
		}
	}
}

// Delete removes a pass and its files.
func (s *Store) Delete(id uint64) error {
	var p model.Pass
	if err := s.DB.First(&p, id).Error; err != nil {
		return err
	}
	if p.Status == model.Recording || p.Status == model.Decoding {
		return fmt.Errorf("the pass is still being %s", map[bool]string{true: "recorded", false: "decoded"}[p.Status == model.Recording])
	}
	if p.Dir != "" {
		os.RemoveAll(filepath.Join(s.Dir, p.Dir))
	}
	return s.DB.Delete(&model.Pass{}, id).Error
}

// Redecode queues a pass whose recording was kept.
func (s *Store) Redecode(id uint64) error {
	var p model.Pass
	if err := s.DB.First(&p, id).Error; err != nil {
		return err
	}
	if p.Decoder != catalog.SatDump || !p.Kept {
		return fmt.Errorf("only a kept recording can be decoded again")
	}
	if _, err := os.Stat(s.Path(p, RawFile("baseband"))); err != nil {
		return fmt.Errorf("the recording is gone")
	}
	if p.Status == model.Recording || p.Status == model.Decoding {
		return fmt.Errorf("it is not finished yet")
	}
	s.DB.Model(&p).Updates(map[string]any{"status": model.Decoding, "error": ""})
	s.queue <- id
	return nil
}

func (s *Store) prune(days int, maxBytes int64) {
	for _, p := range model.Purge(s.DB, days) {
		_ = s.Delete(p.ID)
	}
	if maxBytes <= 0 {
		return
	}
	// The oldest passes go first once the folder is over its size.
	type dir struct {
		p    model.Pass
		size int64
	}
	var ps []model.Pass
	s.DB.Where("status NOT IN ?", []string{model.Recording, model.Decoding}).Order("aos").Find(&ps)
	var total int64
	var ds []dir
	for _, p := range ps {
		n := dirSize(filepath.Join(s.Dir, p.Dir))
		total += n
		ds = append(ds, dir{p, n})
	}
	for _, d := range ds {
		if total <= maxBytes {
			break
		}
		if s.Delete(d.p.ID) == nil {
			total -= d.size
			slog.Info("pass deleted to keep within the size limit", "pass", d.p.ID, "satellite", d.p.Name)
		}
	}
}

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// ---------------------------------------------------------------- audio

// wav wraps raw 16-bit mono PCM into a WAV file.
func wav(pcm, out string, rate float64) (int64, error) {
	in, err := os.Open(pcm)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return 0, err
	}
	n := uint32(fi.Size() &^ 1)
	f, err := os.Create(out)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	r := uint32(rate + 0.5)
	h := make([]byte, 44)
	copy(h, "RIFF")
	binary.LittleEndian.PutUint32(h[4:], 36+n)
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], r)
	binary.LittleEndian.PutUint32(h[28:], r*2)
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], n)
	if _, err := f.Write(h); err != nil {
		return 0, err
	}
	if _, err := io.CopyN(f, in, int64(n)); err != nil {
		return 0, err
	}
	return int64(n) + 44, nil
}
