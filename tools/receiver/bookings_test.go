// SPDX-License-Identifier: AGPL-3.0-or-later

package receiver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"diphy/internal/core/booking"
	"diphy/internal/core/broker"
	"diphy/internal/core/events"
	"diphy/tools/receiver/owrx"
)

// fakeEngine speaks OpenWebRX+'s receiver protocol: it answers a tuning with levels
// and sound (a signal only on the channel, from signalAfter on), and what the test
// has it decode.
type fakeEngine struct {
	t           *testing.T
	freq        float64
	signalAfter time.Duration
	decodes     []any
	startErr    error // for the first start
	hangUp      bool  // the first connection ends by itself

	mu      sync.Mutex
	starts  int
	running int
	tuned   []map[string]any
	srv     *httptest.Server
	wg      sync.WaitGroup
}

func (f *fakeEngine) Start(ctx context.Context, r owrx.Radio, freq float64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	if f.startErr != nil && f.starts == 1 {
		return "", f.startErr
	}
	f.running++
	f.wg.Add(1)
	go func() {
		<-ctx.Done()
		f.mu.Lock()
		f.running--
		f.mu.Unlock()
		f.wg.Done()
	}()
	if f.srv == nil {
		f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
		f.t.Cleanup(f.srv.Close)
	}
	return strings.TrimPrefix(f.srv.URL, "http://"), nil
}

func (f *fakeEngine) Wait() { f.wg.Wait() }

func (f *fakeEngine) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	f.mu.Lock()
	first := f.starts == 1
	f.mu.Unlock()
	var mu sync.Mutex
	offset, started := math.NaN(), false
	go func() {
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var m struct {
				Type, Action string
				Params       map[string]any
			}
			if json.Unmarshal(msg, &m) != nil || m.Type != "dspcontrol" {
				continue
			}
			mu.Lock()
			if o, ok := m.Params["offset_freq"].(float64); ok {
				offset = o
				f.mu.Lock()
				f.tuned = append(f.tuned, m.Params)
				f.mu.Unlock()
			}
			started = started || m.Action == "start"
			mu.Unlock()
		}
	}()
	centre := f.freq + 600e3
	send := func(kind string, v any) { _ = conn.WriteJSON(map[string]any{"type": kind, "value": v}) }
	_ = conn.WriteMessage(websocket.TextMessage, []byte("CLIENT DE SERVER server=openwebrx version=v1.2.133"))
	send("config", map[string]any{"center_freq": centre, "samp_rate": 2.4e6})
	send("modes", []map[string]any{
		{"modulation": "usb", "type": "analog", "bandpass": map[string]any{"low_cut": 150, "high_cut": 2750}},
		{"modulation": "nfm", "type": "analog", "bandpass": map[string]any{"low_cut": -4000, "high_cut": 4000}},
		{"modulation": "fax", "type": "digimode", "underlying": []string{"usb"}},
		{"modulation": "ism", "type": "digimode", "underlying": []string{"empty"}, "ifRate": 250000},
	})
	t0, sent := time.Now(), false
	for time.Since(t0) < 20*time.Second {
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		on, o := started, offset
		mu.Unlock()
		if !on {
			continue
		}
		here := math.Abs(o-(f.freq-centre)) < 1
		level, amp := 1e-9, int16(10) // -90 dB: noise
		if here && time.Since(t0) >= f.signalAfter {
			level, amp = 1e-5, 8000
		}
		send("smeter", level)
		pcm := []byte{2}
		for range 240 { // 20 ms at 12 kHz
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(amp))
		}
		if conn.WriteMessage(websocket.BinaryMessage, pcm) != nil {
			return
		}
		if here && !sent && time.Since(t0) > 400*time.Millisecond+f.signalAfter {
			sent = true
			for _, d := range f.decodes {
				send("secondary_demod", d)
			}
		}
		if first && f.hangUp && time.Since(t0) > 600*time.Millisecond {
			return
		}
	}
}

type fakeLeases struct {
	mu   sync.Mutex
	busy int // refusals still to give
	held map[string]bool
}

func (l *fakeLeases) Acquire(device, holder, mode string) (broker.Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy > 0 {
		l.busy--
		return broker.Lease{}, errors.New("held by observatory")
	}
	if l.held == nil {
		l.held = map[string]bool{}
	}
	l.held[device] = true
	return broker.Lease{}, nil
}

func (l *fakeLeases) Release(device, holder string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.held, device)
	return nil
}

type bookBench struct {
	*Bookings
	leases *fakeLeases
	mu     sync.Mutex
	evs    []events.Event
	total  booking.Report // counts added up, with the last state
}

func newBookBench(t *testing.T, e *fakeEngine) *bookBench {
	b := &bookBench{leases: &fakeLeases{}}
	ch := &Channels{Dir: t.TempDir(), Emit: func(ev events.Event) { b.mu.Lock(); b.evs = append(b.evs, ev); b.mu.Unlock() }}
	b.Bookings = &Bookings{Leases: b.leases, Channels: ch, Engine: func() Engine { return e },
		Report: func(_ context.Context, run uint, r booking.Report) error {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.total.State, b.total.Note = r.State, r.Note
			b.total.Recordings += r.Recordings
			b.total.Pictures += r.Pictures
			b.total.Decodes += r.Decodes
			return nil
		}}
	return b
}

func (b *bookBench) wait(t *testing.T, radio string) booking.Report {
	t.Helper()
	for t0 := time.Now(); b.Busy(radio); time.Sleep(10 * time.Millisecond) {
		if time.Since(t0) > 15*time.Second {
			t.Fatal("the booking does not end")
		}
	}
	if len(b.leases.held) != 0 {
		t.Error("the radio was not given back")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}

func (b *bookBench) files(t *testing.T, ext string) []string {
	t.Helper()
	all, _ := os.ReadDir(b.Channels.Dir)
	var out []string
	for _, f := range all {
		if !RecordingName.MatchString(f.Name()) {
			t.Errorf("left behind: %s", f.Name())
		}
		if filepath.Ext(f.Name()) == ext {
			out = append(out, filepath.Join(b.Channels.Dir, f.Name()))
		}
	}
	return out
}

func (b *bookBench) kinds() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var s []string
	for _, e := range b.evs {
		s = append(s, e.Kind)
	}
	return strings.Join(s, " ")
}

func seconds(t *testing.T, path string) float64 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, _ := f.Stat()
	s, err := wavSeconds(f, fi.Size())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func job(freq float64, mode, dec, trigger string, starts, lasts time.Duration) booking.Job {
	now := time.Now()
	return booking.Job{Run: 1, Name: "Test", FreqHz: freq, Mode: mode, Decoder: dec, Trigger: trigger, Start: now.Add(starts), End: now.Add(starts + lasts)}
}

// A fax: the radio comes late, and the whole time is recorded while the picture is decoded.
func TestBookingFax(t *testing.T) {
	t.Parallel()
	const freq = 7878.1e3
	grey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{200}, 64))
	decodes := []any{map[string]any{"mode": "Fax", "width": 64, "height": 60, "faxMode": "IOC-576 120LPM"}}
	for i := range 50 {
		decodes = append(decodes, map[string]any{"mode": "Fax", "line": i, "width": 64, "height": 60, "rle": false, "ended": false, "pixels": grey})
	}
	decodes = append(decodes, map[string]any{"mode": "Fax", "line": 50, "width": 64, "height": 60, "ended": true, "pixels": grey}, "NAWS 12Z\n")
	e := &fakeEngine{t: t, freq: freq, decodes: decodes}
	b := newBookBench(t, e)
	b.leases.busy = 1
	lent := []Lent{{owrx.Radio{Name: "rtl"}, job(freq, "usb", "fax", booking.AtTime, 500*time.Millisecond, 3*time.Second)}}
	b.Sync(lent)
	b.Sync(lent) // Labs says it again every few seconds
	r := b.wait(t, "rtl")
	if r.State != booking.Done || r.Recordings != 1 || r.Pictures != 1 || r.Decodes != 1 || e.starts != 1 || e.running != 0 {
		t.Fatalf("%+v, %d starts, %d running", r, e.starts, e.running)
	}
	if k := b.kinds(); !strings.HasPrefix(k, "channel.saved ") || !strings.Contains(k, "channel.picture") || !strings.Contains(k, "channel.recording") {
		t.Errorf("events: %s", k)
	}
	if w := b.files(t, ".wav"); len(w) != 1 || seconds(t, w[0]) < 1 || seconds(t, w[0]) > 3.2 {
		t.Errorf("recordings %v", w)
	}
	pics := b.files(t, ".png")
	if len(pics) != 1 {
		t.Fatalf("pictures %v", pics)
	}
	f, _ := os.Open(pics[0])
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil || img.Bounds().Dx() != 64 || img.Bounds().Dy() != 50 {
		t.Fatalf("picture: %v %v", img.Bounds(), err)
	}
	if v, _, _, _ := img.At(3, 3).RGBA(); v>>8 != 200 {
		t.Errorf("grey %d", v>>8)
	}
	if p := e.tuned[0]; p["mod"] != "usb" || p["secondary_mod"] != "fax" || p["low_cut"] != 150.0 || p["squelch_level"] != -150.0 || p["offset_freq"] != -600000.0 {
		t.Errorf("tuned %v", p)
	}
	// Done: the same job again does nothing, though Labs has yet to take the radio back.
	lent[0].Job.End = time.Now().Add(time.Minute)
	b.Sync(lent)
	if b.Busy("rtl") {
		t.Error("a booking that was over began again")
	}
}

// Waiting for a signal: nothing is recorded before it, but its first moments are.
func TestBookingOnSignal(t *testing.T) {
	t.Parallel()
	const freq = 145.5e6
	e := &fakeEngine{t: t, freq: freq, signalAfter: 7 * time.Second}
	b := newBookBench(t, e)
	b.Sync([]Lent{{owrx.Radio{Name: "rtl"}, job(freq, "nfm", "", booking.OnSignal, 0, 9*time.Second)}})
	r := b.wait(t, "rtl")
	if r.State != booking.Done || r.Recordings != 1 {
		t.Fatalf("%+v", r)
	}
	if s := seconds(t, b.files(t, ".wav")[0]); s < 2 || s > 4.5 {
		t.Errorf("%.1f s recorded: want the signal and a little before it", s)
	}
	if len(e.tuned) != 5 { // four looks beside the channel, then the channel
		t.Errorf("tuned %d times", len(e.tuned))
	}
}

// On the air from the start: the look beside the channel tells it from noise.
func TestBookingSignalAlreadyThere(t *testing.T) {
	t.Parallel()
	const freq = 145.5e6
	b := newBookBench(t, &fakeEngine{t: t, freq: freq})
	b.Sync([]Lent{{owrx.Radio{Name: "rtl"}, job(freq, "nfm", "", booking.OnSignal, 0, 7*time.Second)}})
	if r := b.wait(t, "rtl"); r.State != booking.Done || r.Recordings != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestBookingNothingHeard(t *testing.T) {
	t.Parallel()
	const freq = 145.5e6
	b := newBookBench(t, &fakeEngine{t: t, freq: freq, signalAfter: time.Hour})
	b.Sync([]Lent{{owrx.Radio{Name: "rtl"}, job(freq, "nfm", "", booking.OnSignal, 0, 6500*time.Millisecond)}})
	if r := b.wait(t, "rtl"); r.State != booking.Done || r.Recordings != 0 || r.Note != "nothing was heard" {
		t.Fatalf("%+v", r)
	}
}

// An engine that fails, and one that dies: the booking goes on with what is left of its time.
func TestBookingTriesAgain(t *testing.T) {
	t.Parallel()
	const freq = 7e6
	e := &fakeEngine{t: t, freq: freq, hangUp: true}
	b := newBookBench(t, e)
	b.Sync([]Lent{{owrx.Radio{Name: "rtl"}, job(freq, "usb", "", booking.AtTime, 0, 3*time.Second)}})
	if r := b.wait(t, "rtl"); r.State != booking.Done || r.Recordings != 2 || e.starts != 2 {
		t.Fatalf("%+v after %d starts", r, e.starts)
	}
	e = &fakeEngine{t: t, freq: freq, startErr: errors.New("no radio")}
	b = newBookBench(t, e)
	b.Sync([]Lent{{owrx.Radio{Name: "rtl"}, job(freq, "usb", "", booking.AtTime, 0, 2500*time.Millisecond)}})
	if r := b.wait(t, "rtl"); r.State != booking.Done || r.Recordings != 1 {
		t.Fatalf("%+v", r)
	}
	b = newBookBench(t, &fakeEngine{t: t, freq: freq})
	b.Sync([]Lent{{owrx.Radio{Name: "rtl"}, job(freq, "usb", "nosuch", booking.AtTime, 0, 1500*time.Millisecond)}})
	if r := b.wait(t, "rtl"); r.State != booking.Failed || !strings.Contains(r.Note, "nosuch") {
		t.Fatalf("%+v", r)
	}
}

// Deleted while it is on, and the Receiver stopping: what was recorded is kept.
func TestBookingStopped(t *testing.T) {
	t.Parallel()
	const freq = 7e6
	start := func() *bookBench {
		b := newBookBench(t, &fakeEngine{t: t, freq: freq})
		b.Sync([]Lent{{owrx.Radio{Name: "rtl"}, job(freq, "usb", "", booking.AtTime, 0, time.Minute)}})
		for t0 := time.Now(); time.Since(t0) < 5*time.Second; time.Sleep(20 * time.Millisecond) {
			if s := b.RadioStatuses(); len(s) == 1 && s[0].State == "recording" {
				time.Sleep(200 * time.Millisecond)
				return b
			}
		}
		t.Fatal("it does not record")
		return nil
	}
	b := start()
	if g := b.Going(); len(g) != 1 || g[0].State != booking.Recording {
		t.Errorf("going: %+v", g)
	}
	b.Sync(nil)
	if r := b.wait(t, "rtl"); r.State != booking.Waiting || r.Recordings != 1 {
		t.Errorf("taken back: %+v", r)
	}
	// Labs restarted, and lends it again: it goes on.
	b.Sync([]Lent{{owrx.Radio{Name: "rtl"}, job(freq, "usb", "", booking.AtTime, 0, 1500*time.Millisecond)}})
	if r := b.wait(t, "rtl"); r.State != booking.Done || r.Recordings != 2 {
		t.Errorf("lent again: %+v", r)
	}
	b = start()
	b.Stop()
	if r := b.wait(t, "rtl"); r.State != booking.Waiting || r.Recordings != 1 || len(b.files(t, ".wav")) != 1 {
		t.Errorf("stopped: %+v", r)
	}
}

func TestGate(t *testing.T) {
	g := gate{noise: -90}
	now := time.Now()
	step := func(db float64, d time.Duration) bool {
		open := false
		for end := now.Add(d); now.Before(end); now = now.Add(100 * time.Millisecond) {
			open = g.level(db, now)
		}
		return open
	}
	if step(-89, time.Second) || step(-60, 200*time.Millisecond) || step(-89, time.Second) {
		t.Error("opened on noise or a click")
	}
	if !step(-60, time.Second) || !step(-89, 20*time.Second) || !step(-60, time.Second) {
		t.Error("a pause in a net closed it")
	}
	if step(-89, 31*time.Second) {
		t.Error("still open half a minute after the last signal")
	}
}
