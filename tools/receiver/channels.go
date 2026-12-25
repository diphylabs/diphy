// SPDX-License-Identifier: AGPL-3.0-or-later

package receiver

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"diphy/internal/core/bandplan"
	"diphy/internal/core/booking"
	"diphy/internal/core/events"
)

// Channels are stretches of spectrum someone saved to the Logbook from the Receiver:
// a tuned frequency and its passband, in a mode. Each is an entity of the Labs
// record (kind "channel"). While the Receiver is tuned inside one, what its decoders
// produce is logged on it (if the channel asks for decodes), and so are the
// recordings made there (if it asks for recordings), the way a sensor's
// readings are logged on the sensor.
type Channel struct {
	ID         uint    `json:"id,omitempty"` // the entity's, once Labs has it
	Key        string  `json:"key"`
	Name       string  `json:"name"`
	FreqHz     float64 `json:"freq_hz"` // the tuned frequency
	LoHz       float64 `json:"lo_hz"`   // the passband
	HiHz       float64 `json:"hi_hz"`
	Mode       string  `json:"mode"`              // the Receiver's mode: nfm, usb …
	Decoder    string  `json:"decoder,omitempty"` // and its decoder, if any: ism, packet …
	Decodes    bool    `json:"log_decodes"`
	Recordings bool    `json:"log_recordings"`
}

// ChannelKey is the entity key of the channel saved on a frequency (10 Hz steps).
func ChannelKey(f float64) string { return fmt.Sprintf("receiver/channel/%.0f", math.Round(f/10)*10) }

// tuneSlack: a channel covers its passband, and its frequency give or take this.
const tuneSlack = 500

func (c Channel) covers(dial float64) bool {
	return dial >= math.Min(c.LoHz, c.FreqHz)-tuneSlack && dial <= math.Max(c.HiHz, c.FreqHz)+tuneSlack
}

type Channels struct {
	Emit     func(events.Event)
	Fetch    func(context.Context) ([]events.Entity, error) // the saved channels, from Labs
	Dir      string                                         // where recordings are kept ("": not kept)
	MaxBytes int64                                          // recordings beyond this go, oldest first
	Now      func() time.Time                               // for tests

	mu    sync.Mutex
	list  map[string]Channel
	local map[string]time.Time // saved here lately: kept over what Labs says until it has caught up
	last  map[string]time.Time // what was logged when, to drop repeats
	sent  map[string][]time.Time
}

const (
	maxPerMinute  = 30        // events per channel and minute, at most
	maxRecording  = 128 << 20 // bytes in one upload
	localPriority = time.Minute
)

func (c *Channels) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Run keeps the list of saved channels in step with Labs (where the Logbook
// may also have changed them) until ctx is done.
func (c *Channels) Run(ctx context.Context) {
	tk := time.NewTicker(30 * time.Second)
	defer tk.Stop()
	for {
		if err := c.Refresh(ctx); err != nil && ctx.Err() == nil {
			slog.Debug("saved channels", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// Refresh reads the saved channels from Labs.
func (c *Channels) Refresh(ctx context.Context) error {
	if c.Fetch == nil {
		return nil
	}
	ents, err := c.Fetch(ctx)
	if err != nil {
		return err
	}
	got := map[string]Channel{}
	for _, e := range ents {
		if ch, ok := channelOf(e); ok {
			got[ch.Key] = ch
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, t := range c.local {
		ch, fresh := c.list[k], c.now().Sub(t) < localPriority
		if _, there := got[k]; fresh && (there || ch.ID == 0) {
			ch.ID = max(ch.ID, got[k].ID)
			got[k] = ch
		} else { // caught up, or removed in the Logbook (it was there, and is not any more)
			delete(c.local, k)
		}
	}
	c.list = got
	return nil
}

func channelOf(e events.Entity) (Channel, bool) {
	var a struct {
		LoHz       float64 `json:"lo_hz"`
		HiHz       float64 `json:"hi_hz"`
		Mode       string  `json:"receiver_mode"`
		Decoder    string  `json:"receiver_dec"`
		Decodes    bool    `json:"log_decodes"`
		Recordings bool    `json:"log_recordings"`
	}
	if e.Kind != "channel" || json.Unmarshal([]byte(e.Attrs), &a) != nil || e.FreqHz <= 0 {
		return Channel{}, false
	}
	return Channel{ID: e.ID, Key: e.Key, Name: e.Name, FreqHz: e.FreqHz, LoHz: a.LoHz, HiHz: a.HiHz, Mode: a.Mode, Decoder: a.Decoder,
		Decodes: a.Decodes, Recordings: a.Recordings}, true
}

// List returns the saved channels by frequency.
func (c *Channels) List() []Channel {
	c.mu.Lock()
	out := make([]Channel, 0, len(c.list))
	for _, ch := range c.list {
		out = append(out, ch)
	}
	c.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].FreqHz < out[j].FreqHz })
	return out
}

// match returns the saved channel the dial is in (the nearest, if several).
func (c *Channels) match(dial float64) (Channel, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var best Channel
	found := false
	for _, ch := range c.list {
		if ch.covers(dial) && (!found || math.Abs(ch.FreqHz-dial) < math.Abs(best.FreqHz-dial)) {
			best, found = ch, true
		}
	}
	return best, found
}

func (c *Channels) byKey(key string) (Channel, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.list[key]
	return ch, ok
}

var modeName = regexp.MustCompile(`^[a-z0-9_-]{0,24}$`)

// Save saves a channel to the Logbook, or changes a saved one (same frequency).
func (c *Channels) Save(ch Channel) (Channel, error) {
	ch.Name = strings.Join(strings.Fields(ch.Name), " ")
	ch.Mode, ch.Decoder = strings.ToLower(ch.Mode), strings.ToLower(ch.Decoder)
	switch {
	case !(ch.FreqHz > 0 && ch.FreqHz < 10e9):
		return ch, errors.New("no frequency")
	case !(ch.HiHz > ch.LoHz) || ch.HiHz-ch.LoHz > 20e6 || math.Abs(ch.LoHz-ch.FreqHz) > 20e6:
		return ch, errors.New("the passband is empty or wider than 20 MHz")
	case utf8.RuneCountInString(ch.Name) > 128:
		return ch, errors.New("a name: at most 128 characters")
	case !modeName.MatchString(ch.Mode) || !modeName.MatchString(ch.Decoder):
		return ch, errors.New("unknown mode")
	}
	ch.Key = ChannelKey(ch.FreqHz)
	ch.ID = 0
	if ch.Name == "" {
		ch.Name = fmt.Sprintf("%.4f MHz %s", ch.FreqHz/1e6, strings.ToUpper(firstOf(ch.Decoder, ch.Mode)))
	}
	old, existed := c.byKey(ch.Key)
	ch.ID = old.ID
	kind, summary := "channel.saved", "Saved from the Receiver: "+describeChannel(ch)
	if existed {
		kind, summary = "channel.changed", "Changed in the Receiver: "+describeChannel(ch)
		if old.Name != ch.Name {
			summary += fmt.Sprintf(" (was “%s”)", old.Name)
		}
	}
	svc, band := bandAt(ch.FreqHz)
	attrs := map[string]any{"heard_by": "receiver", "mode": strings.ToUpper(firstOf(ch.Decoder, ch.Mode)),
		"receiver_mode": ch.Mode, "receiver_dec": ch.Decoder, "bandwidth_hz": math.Round(ch.HiHz - ch.LoHz),
		"lo_hz": math.Round(ch.LoHz), "hi_hz": math.Round(ch.HiHz), "log_decodes": ch.Decodes, "log_recordings": ch.Recordings,
		"service": svc, "band": band}
	now := c.now()
	if c.Emit != nil {
		c.Emit(events.Event{Time: now, Kind: kind, Source: "receiver", FreqHz: ch.FreqHz, Summary: trunc(summary, 255),
			Data: events.JSON(ch), Entity: &events.Entity{Kind: "channel", Key: ch.Key, Name: trunc(ch.Name, 128),
				Source: "receiver", FreqHz: ch.FreqHz, Attrs: events.JSON(attrs), LastSeen: now}})
	}
	c.mu.Lock()
	if c.list == nil {
		c.list = map[string]Channel{}
	}
	if c.local == nil { // Refresh may have made the list already
		c.local = map[string]time.Time{}
	}
	c.list[ch.Key], c.local[ch.Key] = ch, now
	c.mu.Unlock()
	return ch, nil
}

func describeChannel(ch Channel) string {
	s := fmt.Sprintf("%s · %.4f MHz, %s wide, %s", ch.Name, ch.FreqHz/1e6, hz(ch.HiHz-ch.LoHz), strings.ToUpper(ch.Mode))
	if ch.Decoder != "" {
		s += " + " + strings.ToUpper(ch.Decoder)
	}
	var logs []string
	if ch.Decodes {
		logs = append(logs, "decodes")
	}
	if ch.Recordings {
		logs = append(logs, "recordings")
	}
	if len(logs) > 0 {
		s += "; logs " + strings.Join(logs, " and ")
	}
	return s
}

func hz(f float64) string {
	switch {
	case f >= 1e6:
		return fmt.Sprintf("%.3g MHz", f/1e6)
	case f >= 1e3:
		return fmt.Sprintf("%.3g kHz", f/1e3)
	}
	return fmt.Sprintf("%.0f Hz", f)
}

// bandAt names the allocation a frequency is in (the narrowest), for the
// Logbook's application filter.
func bandAt(f float64) (svc, name string) {
	w := math.Inf(1)
	for _, b := range bandplan.Bands {
		if f >= b.Lo && f <= b.Hi && b.Hi-b.Lo < w {
			svc, name, w = b.Svc, b.Name, b.Hi-b.Lo
		}
	}
	return svc, name
}

// ---------------------------------------------------------------- decodes

// Decoded logs one decoder message heard on dial, on the saved channel there
// if it logs decodes.
func (c *Channels) Decoded(v map[string]any, dial float64) {
	if c == nil {
		return
	}
	if ch, ok := c.match(dial); ok && ch.Decodes {
		c.decodedOn(ch, v, dial)
	}
}

// decodedOn logs one decoder message on a channel, and says whether it did (not
// for a repeat, or for a line of a picture).
func (c *Channels) decodedOn(ch Channel, v map[string]any, dial float64) bool {
	summary, key, data := describeDecode(v, dial)
	return summary != "" && c.logOn(ch, "channel.decoded", dial, summary, data, key)
}

// describeDecode is what the Logbook says about a decoder message: the summary,
// the key under which repeats within a minute are dropped, and the values.
// Pictures are logged once, when they start; their lines are not.
func describeDecode(v map[string]any, dial float64) (summary, key, data string) {
	mode := strings.ToUpper(str(v, "mode"))
	switch {
	case mode == "ADSB-LIST": // the Aircraft tool keeps aircraft
		return "", "", ""
	case mode == "SSTV" || mode == "FAX":
		w, ok1 := num(v, "width")
		h, ok2 := num(v, "height")
		if !ok1 || !ok2 || v["line"] != nil || v["pixels"] != nil {
			return "", "", ""
		}
		s := fmt.Sprintf("%s picture, %.0f×%.0f", firstOf(str(v, "sstvMode"), str(v, "faxMode"), mode), w, h)
		return s, fmt.Sprintf("picture/%v", v["timestamp"]), events.JSON(map[string]any{"mode": mode, "width": w, "height": h})
	}
	if ev, k, ok := Decode(v, dial); ok {
		return ev.Summary, k, ev.Data
	}
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	vals := map[string]any{}
	var parts []string
	for _, k := range keys {
		if k == "mode" || k == "timestamp" || k == "time" {
			continue
		}
		switch x := v[k].(type) {
		case string, float64, bool:
			vals[k] = x
			parts = append(parts, fmt.Sprintf("%s %v", strings.ReplaceAll(k, "_", " "), x))
		}
	}
	if len(parts) == 0 {
		return "", "", ""
	}
	s := strings.Join(parts, " · ")
	if mode != "" {
		s = mode + ": " + s
	}
	return trunc(s, 255), s, events.JSON(vals)
}

// Text collects what a text decoder (RTTY, PSK31, CW, NAVTEX …) prints for one
// page, a line at a time.
type Text struct {
	key  string
	dial float64
	b    strings.Builder
}

const textLine = 200 // a line is logged at a newline or at this many characters

// Text adds what a text decoder printed on dial.
func (c *Channels) Text(t *Text, s string, dial float64) {
	if c == nil {
		return
	}
	ch, ok := c.match(dial)
	if !ok || !ch.Decodes {
		c.EndText(t)
		return
	}
	if t.key != ch.Key {
		c.EndText(t)
		t.key = ch.Key
	}
	t.dial = dial
	t.add(s, func(line string) { c.logText(ch, line, dial) })
}

// textOn logs what a booking's text decoder printed on its channel, and returns
// how many lines that made.
func (c *Channels) textOn(t *Text, ch Channel, s string, dial float64) (n int) {
	t.add(s, func(line string) {
		if c.logText(ch, line, dial) {
			n++
		}
	})
	return n
}

// add takes text and gives each line that is complete, tidied.
func (t *Text) add(s string, line func(string)) {
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
		case r >= 0x20 && r < 0x7f:
			t.b.WriteRune(r)
			if t.b.Len() < textLine {
				continue
			}
		default:
			continue
		}
		if l := t.take(); l != "" {
			line(l)
		}
	}
}

// take empties the line that was being printed.
func (t *Text) take() string {
	l := strings.Join(strings.Fields(t.b.String()), " ")
	t.b.Reset()
	return l
}

func (c *Channels) logText(ch Channel, line string, dial float64) bool {
	return c.logOn(ch, "channel.decoded", dial, "Text: "+line, events.JSON(map[string]string{"text": line}), "text/"+line)
}

// EndText logs what is left of the line (the page left, or tuned away).
func (c *Channels) EndText(t *Text) {
	if c == nil {
		return
	}
	c.textLine(t)
	t.key = ""
}

func (c *Channels) textLine(t *Text) {
	line := t.take()
	if line == "" || t.key == "" {
		return
	}
	if ch, ok := c.byKey(t.key); ok && ch.Decodes {
		c.logText(ch, line, t.dial)
	}
}

// logOn logs an event on a channel, dropping repeats within a minute and more
// than maxPerMinute a minute. It says whether it logged it.
func (c *Channels) logOn(ch Channel, kind string, dial float64, summary, data, key string) bool {
	if c.Emit == nil {
		return false
	}
	now := c.now()
	c.mu.Lock()
	if c.last == nil {
		c.last, c.sent = map[string]time.Time{}, map[string][]time.Time{}
	}
	k := ch.Key + "|" + key
	if t, seen := c.last[k]; key != "" && seen && now.Sub(t) < repeatAfter {
		c.mu.Unlock()
		return false
	}
	recent := c.sent[ch.Key][:0]
	for _, t := range c.sent[ch.Key] {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	if len(recent) >= maxPerMinute {
		c.sent[ch.Key] = recent
		c.mu.Unlock()
		return false
	}
	c.sent[ch.Key] = append(recent, now)
	c.last[k] = now
	if len(c.last) > 5000 {
		for x, t := range c.last {
			if now.Sub(t) >= repeatAfter {
				delete(c.last, x)
			}
		}
	}
	c.mu.Unlock()
	c.Emit(events.Event{Time: now, Kind: kind, Source: "receiver", FreqHz: dial, Summary: trunc(summary, 255), Data: data,
		Entity: &events.Entity{Kind: "channel", Key: ch.Key, Name: trunc(ch.Name, 128), Source: "receiver", FreqHz: ch.FreqHz, LastSeen: now}})
	return true
}

// ---------------------------------------------------------------- recordings

// RecordingName is what a kept recording, or a booking's picture, is called: when
// it started, where, and a random part.
var RecordingName = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9]+kHz-[0-9a-f]{6}\.(wav|png)$`)

// tempRecording names a file still being written (os.CreateTemp).
const tempRecording = ".recording-*"

// Clean removes files that were still being written when the Receiver last stopped.
func (c *Channels) Clean() {
	for _, pat := range []string{tempRecording, ".upload-*"} {
		old, _ := filepath.Glob(filepath.Join(c.Dir, pat))
		for _, f := range old {
			_ = os.Remove(f)
		}
	}
}

// forBooking is the channel a booking's decodes and recordings go on: the one saved
// on its frequency as it is, else a new one.
func (c *Channels) forBooking(j booking.Job, low, high float64) Channel {
	if ch, ok := c.byKey(ChannelKey(j.FreqHz)); ok {
		return ch
	}
	ch := Channel{Name: j.Name, FreqHz: j.FreqHz, LoHz: j.FreqHz + low, HiHz: j.FreqHz + high, Mode: j.Mode, Decoder: j.Decoder,
		Decodes: true, Recordings: true}
	saved, err := c.Save(ch)
	if err != nil {
		slog.Warn("booking: save the channel", "booking", j.Name, "err", err)
		ch.Key = ChannelKey(j.FreqHz)
		return ch
	}
	return saved
}

// keepFile puts a finished file under its own name among the recordings, and on
// the channel in the Logbook. It returns where it is served.
func (c *Channels) keepFile(ch Channel, path, ext string, dial float64, started time.Time, summary string, data map[string]any) (string, error) {
	var rnd [3]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("%s-%.0fkHz-%s%s", started.UTC().Format("20060102-150405"), dial/1e3, hex.EncodeToString(rnd[:]), ext)
	if err := os.Rename(path, filepath.Join(c.Dir, name)); err != nil {
		return "", err
	}
	c.prune()
	kind := "channel.recording"
	if ext == ".png" {
		kind = "channel.picture"
	}
	url := "/tools/" + Holder + "/api/recordings/" + name
	now := c.now()
	data["file"], data["url"], data["started"] = name, url, started.UTC()
	if c.Emit != nil {
		c.Emit(events.Event{Time: now, Kind: kind, Source: "receiver", FreqHz: dial, Summary: trunc(summary, 255), Data: events.JSON(data),
			Entity: &events.Entity{Kind: "channel", Key: ch.Key, Name: trunc(ch.Name, 128), Source: "receiver", FreqHz: ch.FreqHz, LastSeen: now}})
	}
	return url, nil
}

// Recording keeps a WAV recording made on a saved channel and logs it there.
// base is where the tool is reached (its Labs prefix), for the recording's link.
func (c *Channels) Recording(key string, dial float64, start time.Time, body io.Reader, base string) (string, error) {
	if c.Dir == "" {
		return "", errors.New("recordings are not kept here (RECORDINGS_DIR)")
	}
	ch, ok := c.byKey(key)
	if !ok {
		return "", errors.New("no channel saved there")
	}
	tmp, err := os.CreateTemp(c.Dir, ".upload-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(body, maxRecording+1))
	if err == nil && n > maxRecording {
		err = fmt.Errorf("a recording: at most %d MB", maxRecording>>20)
	}
	var seconds float64
	if err == nil {
		seconds, err = wavSeconds(tmp, n)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if dial <= 0 {
		dial = ch.FreqHz
	}
	var rnd [3]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("%s-%.0fkHz-%s.wav", start.UTC().Format("20060102-150405"), dial/1e3, hex.EncodeToString(rnd[:]))
	if err := os.Rename(tmp.Name(), filepath.Join(c.Dir, name)); err != nil {
		return "", err
	}
	c.prune()
	url := strings.TrimSuffix(base, "/") + "/api/recordings/" + name
	now := c.now()
	if c.Emit != nil {
		c.Emit(events.Event{Time: now, Kind: "channel.recording", Source: "receiver", FreqHz: dial,
			Summary: fmt.Sprintf("Recording, %s, at %.4f MHz", duration(seconds), dial/1e6),
			Data: events.JSON(map[string]any{"file": name, "url": url, "seconds": math.Round(seconds*10) / 10, "bytes": n,
				"started": start.UTC()}),
			Entity: &events.Entity{Kind: "channel", Key: ch.Key, Name: trunc(ch.Name, 128), Source: "receiver", FreqHz: ch.FreqHz, LastSeen: now}})
	}
	return name, nil
}

func duration(s float64) string {
	if s < 60 {
		return fmt.Sprintf("%.0f s", math.Max(1, math.Round(s)))
	}
	return fmt.Sprintf("%d min %02d s", int(s)/60, int(s)%60)
}

// wavSeconds checks that f (n bytes) is a PCM WAV file and returns its length.
func wavSeconds(f *os.File, n int64) (float64, error) {
	bad := errors.New("not a WAV recording")
	hdr := make([]byte, 12)
	if _, err := f.ReadAt(hdr, 0); err != nil || string(hdr[:4]) != "RIFF" || string(hdr[8:]) != "WAVE" {
		return 0, bad
	}
	for off := int64(12); off+8 <= n; {
		ck := make([]byte, 8)
		if _, err := f.ReadAt(ck, off); err != nil {
			return 0, bad
		}
		size := int64(binary.LittleEndian.Uint32(ck[4:]))
		if string(ck[:4]) == "fmt " {
			fm := make([]byte, 16)
			if size < 16 {
				return 0, bad
			}
			if _, err := f.ReadAt(fm, off+8); err != nil {
				return 0, bad
			}
			rate := binary.LittleEndian.Uint32(fm[8:])
			if binary.LittleEndian.Uint16(fm[0:]) != 1 || rate == 0 {
				return 0, bad
			}
			return float64(n-44) / float64(rate), nil
		}
		off += 8 + size + size%2
	}
	return 0, bad
}

// prune deletes the oldest recordings while they take more than MaxBytes.
func (c *Channels) prune() {
	if c.MaxBytes <= 0 {
		return
	}
	ents, err := os.ReadDir(c.Dir)
	if err != nil {
		return
	}
	type rec struct {
		name string
		size int64
	}
	var recs []rec
	var total int64
	for _, e := range ents {
		if !RecordingName.MatchString(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			recs = append(recs, rec{e.Name(), fi.Size()})
			total += fi.Size()
		}
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].name < recs[j].name }) // names start with the time
	for _, r := range recs {
		if total <= c.MaxBytes {
			break
		}
		if os.Remove(filepath.Join(c.Dir, r.name)) == nil {
			total -= r.size
			slog.Info("recording deleted (RECORDINGS_MAX_MB)", "file", r.name)
		}
	}
}
