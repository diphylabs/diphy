// SPDX-License-Identifier: AGPL-3.0-or-later

package receiver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"diphy/internal/core/booking"
	"diphy/internal/core/sdr"
	"diphy/tools/receiver/owrx"
)

// Lent is a radio Labs lends to the Receiver for a booking.
type Lent struct {
	Radio owrx.Radio
	Job   booking.Job
}

// Engine runs a receiver of its own on one radio, for one booking.
type Engine interface {
	// Start returns where it listens once the radio works; it runs until ctx ends.
	Start(ctx context.Context, r owrx.Radio, freq float64) (addr string, err error)
	// Wait returns when what Start started has stopped and the radio is free.
	Wait()
}

// Bookings does what was booked: it takes the radio Labs lends, tunes it on an
// engine of its own (the pages' one goes on undisturbed), records the sound,
// decodes it as it comes, and gives the radio back. What it makes goes on the
// channel of that frequency in the Logbook.
type Bookings struct {
	Leases   Leaser
	Radios   *Manager // the pages' radios: one lent to a booking is taken from them first
	Channels *Channels
	Decodes  *Decodes
	Report   func(ctx context.Context, run uint, r booking.Report) error
	Engine   func() Engine

	mu   sync.Mutex
	runs map[string]*bookingRun // by radio
	over map[uint]time.Time     // runs that are finished here, until their end
	quit bool
}

const (
	bookingRetry  = time.Second      // for the radio, and an engine that stopped
	bookingReport = 5 * time.Second  // between two looks at whether there is something to report
	bookingRepeat = time.Minute      // between two reports that say the same
	preRoll       = 3                // seconds kept from before a signal opens the gate
	engineStart   = 45 * time.Second // for an engine to start its radio
)

// Sync takes the radios lent now: a new one starts its booking, and one no longer
// lent stops. Its booking was deleted, or Labs has just restarted and lends it again
// in a moment.
func (b *Bookings) Sync(lent []Lent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.quit {
		return
	}
	if b.runs == nil {
		b.runs, b.over = map[string]*bookingRun{}, map[uint]time.Time{}
	}
	now := time.Now()
	for id, end := range b.over {
		if now.After(end.Add(time.Hour)) {
			delete(b.over, id)
		}
	}
	want := map[string]uint{}
	for _, l := range lent {
		want[l.Radio.Name] = l.Job.Run
		if r := b.runs[l.Radio.Name]; r != nil && r.job.Run == l.Job.Run {
			r.until(l.Job.End) // someone gave it more time, or less
		}
		if _, done := b.over[l.Job.Run]; done || b.runs[l.Radio.Name] != nil || !now.Before(l.Job.End) {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		r := &bookingRun{b: b, radio: l.Radio, job: l.Job, cancel: cancel, done: make(chan struct{}), state: booking.Waiting,
			end: l.Job.End, timer: time.AfterFunc(time.Until(l.Job.End), cancel)}
		b.runs[l.Radio.Name] = r
		go func() {
			defer close(r.done)
			defer cancel()
			defer r.timer.Stop()
			r.run(ctx)
			b.mu.Lock()
			delete(b.runs, r.radio.Name)
			if !r.gone() { // else it goes on if Labs lends the radio again
				b.over[r.job.Run] = r.ends()
			}
			b.mu.Unlock()
		}()
	}
	for name, r := range b.runs {
		if id, ok := want[name]; !ok || id != r.job.Run { // at its end it stops by itself
			r.stop("the radio was taken back")
		}
	}
}

// Busy says whether a booking still has the radio.
func (b *Bookings) Busy(radio string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.runs[radio] != nil
}

// Drop stops the booking on a radio whose lease was lost.
func (b *Bookings) Drop(radio string) {
	b.mu.Lock()
	r := b.runs[radio]
	b.mu.Unlock()
	if r != nil {
		r.stop("the radio was taken away")
	}
}

// Going is a booking as the Receiver's page tells of it.
type Going struct {
	Radio string      `json:"radio"`
	Job   booking.Job `json:"job"`
	State string      `json:"state"`
	Note  string      `json:"note,omitempty"`
}

// Going lists the bookings on now.
func (b *Bookings) Going() []Going {
	out := []Going{}
	if b == nil {
		return out
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.runs {
		r.mu.Lock()
		g := Going{Radio: r.radio.Name, Job: r.job, State: r.state, Note: r.note}
		g.Job.End = r.end
		out = append(out, g)
		r.mu.Unlock()
	}
	return out
}

// Stop ends every booking, keeping what was recorded, and waits for the radios.
// One whose time is not over goes on when the Receiver is back.
func (b *Bookings) Stop() {
	b.mu.Lock()
	b.quit = true
	var rs []*bookingRun
	for _, r := range b.runs {
		rs = append(rs, r)
	}
	b.mu.Unlock()
	for _, r := range rs {
		r.stop("the Receiver stopped")
	}
	for _, r := range rs {
		<-r.done
	}
}

// RadioStatuses is how the lent radios are doing, for Labs.
func (b *Bookings) RadioStatuses() []sdr.Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []sdr.Status
	for _, r := range b.runs {
		out = append(out, r.status())
	}
	return out
}

// bookingRun is one occurrence of a booking on its radio.
type bookingRun struct {
	b      *Bookings
	radio  owrx.Radio
	job    booking.Job
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	end     time.Time   // when it ends: the job's, until that is changed
	timer   *time.Timer // cancels it then
	state   string
	note    string
	stopped string  // why it was stopped early ("": it was not)
	low     float64 // the band it listens on (Hz)
	high    float64
	last    time.Time      // sound or a level came
	all     booking.Report // everything so far
	unsent  booking.Report // since the last report that arrived
	told    booking.Report // the last one that arrived
	toldAt  time.Time
}

// stop ends the run before its time. At its time it ends by itself, and Labs taking
// the radio back then is no failure.
func (r *bookingRun) stop(why string) {
	if !time.Now().Before(r.ends()) {
		return
	}
	r.mu.Lock()
	if r.stopped == "" {
		r.stopped = why
	}
	r.mu.Unlock()
	r.cancel()
}

func (r *bookingRun) ends() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.end
}

// until moves the run's end.
func (r *bookingRun) until(end time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.end.Equal(end) && time.Now().Before(r.end) {
		r.end = end
		r.timer.Reset(time.Until(end))
	}
}

func (r *bookingRun) gone() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped != ""
}

func (r *bookingRun) set(state, note string) {
	r.mu.Lock()
	r.state, r.note = state, note
	r.mu.Unlock()
}

func (r *bookingRun) status() sdr.Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := sdr.Status{Name: r.radio.Name, Driver: "openwebrx", Unit: "decodes", Rows: int64(r.all.Decodes), Lo: r.low, Hi: r.high, LastRow: r.last}
	switch r.state {
	case booking.Recording:
		st.State = "recording"
	case booking.Listening:
		st.State = "streaming"
	default:
		st.State = "starting"
		if r.note != "" {
			st.State, st.Error = "waiting", r.note
		}
	}
	return st
}

// add counts what was made.
func (r *bookingRun) add(recordings, pictures, decodes int, file string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range []*booking.Report{&r.all, &r.unsent} {
		x.Recordings += recordings
		x.Pictures += pictures
		x.Decodes += decodes
		if file != "" {
			x.File = file
		}
	}
}

// report tells Labs how it goes; counts that do not arrive go with the next one.
func (r *bookingRun) report(ctx context.Context) error {
	r.mu.Lock()
	rep := r.unsent
	rep.State, rep.Note = r.state, r.note
	// Nothing new is said again now and then only, in case Labs lost it.
	same := r.unsent == booking.Report{} && rep.State == r.told.State && rep.Note == r.told.Note && time.Since(r.toldAt) < bookingRepeat
	r.unsent = booking.Report{}
	r.mu.Unlock()
	if r.b.Report == nil || same {
		return nil
	}
	err := r.b.Report(ctx, r.job.Run, rep)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.told, r.toldAt = rep, time.Now()
	} else {
		r.unsent.Recordings += rep.Recordings
		r.unsent.Pictures += rep.Pictures
		r.unsent.Decodes += rep.Decodes
		if r.unsent.File == "" {
			r.unsent.File = rep.File
		}
	}
	return err
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (r *bookingRun) run(ctx context.Context) {
	log := slog.With("booking", r.job.Name, "radio", r.radio.Name)
	reporting, stopReports := context.WithCancel(context.Background())
	reports := make(chan struct{})
	go func() {
		defer close(reports)
		tk := time.NewTicker(bookingReport)
		defer tk.Stop()
		for {
			_ = r.report(reporting)
			select {
			case <-reporting.Done():
				return
			case <-tk.C:
			}
		}
	}()

	if r.lease(ctx) {
		log.Info("booking: got the radio")
		e := r.b.Engine()
		for ctx.Err() == nil {
			err := r.listen(ctx, e)
			if ctx.Err() != nil {
				break
			}
			log.Warn("booking: trying again", "err", err)
			r.set(booking.Waiting, err.Error())
			pause(ctx, bookingRetry)
		}
		e.Wait()
		if err := r.b.Leases.Release(r.radio.Name, Holder); err != nil {
			log.Warn("booking: release", "err", err)
		}
	}

	stopReports()
	<-reports
	r.mu.Lock()
	made := r.all.Recordings + r.all.Pictures + r.all.Decodes
	switch {
	case r.stopped != "": // Labs hands the job out again if there is still time for it
		r.state, r.note = booking.Waiting, r.stopped
	case made > 0:
		r.state, r.note = booking.Done, ""
	case r.last.IsZero():
		r.state = booking.Failed // with the note that says why
		if r.note == "" {
			r.note = "the radio did not start in time"
		}
	default:
		r.state, r.note = booking.Done, "nothing was heard"
	}
	log.Info("booking: over", "state", r.state, "recordings", r.all.Recordings, "pictures", r.all.Pictures, "decodes", r.all.Decodes)
	r.mu.Unlock()
	end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for r.report(end) != nil && end.Err() == nil {
		pause(end, bookingRetry)
	}
}

// lease waits for the radio: the tool that has it, or the pages here, let go first.
func (r *bookingRun) lease(ctx context.Context) bool {
	for ctx.Err() == nil {
		why := "the Receiver's pages still have the radio"
		if r.b.Radios == nil || !r.b.Radios.Holding(r.radio.Name) {
			_, err := r.b.Leases.Acquire(r.radio.Name, Holder, "booking")
			if err == nil {
				r.set(booking.Waiting, "")
				return true
			}
			why = err.Error()
		}
		r.set(booking.Waiting, why)
		pause(ctx, bookingRetry)
	}
	return false
}

// listen runs the engine and takes what it sends until ctx ends or it fails.
func (r *bookingRun) listen(ctx context.Context, e Engine) error {
	ctx, cancel := context.WithCancel(ctx)
	defer e.Wait() // after cancel: the radio is free before it is tried again
	defer cancel()
	addr, err := e.Start(ctx, r.radio, r.job.FreqHz)
	if err != nil {
		return err
	}
	t := owrx.Tuning{FreqHz: r.job.FreqHz, Mode: r.job.Mode, Decoder: r.job.Decoder, Low: r.job.LowHz, High: r.job.HighHz,
		Pick: r.job.PickHz, Probe: r.job.Trigger == booking.OnSignal}
	tk := &take{r: r}
	defer tk.finish()
	err = owrx.Listen(ctx, addr, t, owrx.Handler{Tuned: tk.tuned, Audio: tk.audio, Level: tk.level, Decoded: tk.decoded, Text: tk.text})
	if err == nil && ctx.Err() == nil {
		err = errors.New("the receiver stopped")
	}
	return err
}

// take is what one connection to the engine makes of what it hears.
type take struct {
	r     *bookingRun
	ch    Channel
	sound bool
	ready bool

	gate  gate
	wav   *wavFile
	fail  bool     // the recording could not be written: the decoder goes on
	early [][]byte // sound from just before a signal
	bytes int
	pic   *picture
	lines Text
}

func (t *take) tuned(low, high, noise float64, sound bool) {
	j := t.r.job
	t.sound, t.ready = sound, true
	t.gate = gate{noise: noise}
	if math.IsNaN(noise) {
		t.gate.noise = math.Inf(1) // the quietest level from here on
	}
	t.ch = t.r.b.Channels.forBooking(j, low, high)
	t.r.mu.Lock()
	t.r.state, t.r.note = booking.Listening, ""
	t.r.low, t.r.high = j.FreqHz+low, j.FreqHz+high
	t.r.last = time.Now()
	t.r.mu.Unlock()
}

// on: its time has come (the engine is ready a little before).
func (t *take) on(now time.Time) bool { return t.ready && !now.Before(t.r.job.Start) }

func (t *take) level(db float64) {
	now := time.Now()
	t.r.mu.Lock()
	t.r.last = now
	t.r.mu.Unlock()
	if t.r.job.Trigger != booking.OnSignal {
		return
	}
	if !t.gate.level(db, now) && t.wav != nil {
		t.keep()
	}
}

func (t *take) audio(pcm []byte, rate int) {
	now := time.Now()
	if !t.sound || t.fail || t.r.b.Channels.Dir == "" {
		return
	}
	if !t.on(now) || t.r.job.Trigger == booking.OnSignal && !t.gate.open {
		if t.r.job.Trigger == booking.OnSignal { // the start of a signal, before the gate knew
			t.early, t.bytes = append(t.early, append([]byte(nil), pcm...)), t.bytes+len(pcm)
			for len(t.early) > 1 && t.bytes-len(t.early[0]) >= preRoll*2*rate {
				t.bytes -= len(t.early[0])
				t.early = t.early[1:]
			}
		}
		return
	}
	if t.wav != nil && t.wav.rate != rate {
		t.keep()
	}
	if t.wav == nil {
		started := now.Add(-time.Duration(float64(t.bytes) / float64(2*rate) * float64(time.Second)))
		w, err := newWAV(t.r.b.Channels.Dir, rate, started)
		if err != nil {
			t.noRecording(err)
			return
		}
		t.wav = w
		for _, p := range t.early {
			if err := t.wav.write(p); err != nil {
				t.noRecording(err)
				return
			}
		}
		t.early, t.bytes = nil, 0
		t.r.set(booking.Recording, "")
	}
	if err := t.wav.write(pcm); err != nil {
		t.noRecording(err)
	}
}

func (t *take) noRecording(err error) {
	slog.Error("booking: recording", "booking", t.r.job.Name, "err", err)
	t.keep() // what was written so far
	t.fail = true
	t.r.set(booking.Listening, "could not record: "+err.Error())
}

// keep closes the recording and puts it in the Logbook.
func (t *take) keep() {
	w := t.wav
	t.wav = nil
	if w == nil {
		return
	}
	t.r.set(booking.Listening, "")
	if w.n == 0 {
		w.drop()
		return
	}
	seconds, n := w.seconds(), w.n+44
	path, err := w.close()
	if err != nil {
		slog.Error("booking: recording", "booking", t.r.job.Name, "err", err)
	}
	_, url, err := t.r.b.Channels.keepFile(t.ch, "/tools/"+Holder, path, ".wav", t.r.job.FreqHz, w.started,
		fmt.Sprintf("Recording, %s, at %.4f MHz (task: %s)", duration(seconds), t.r.job.FreqHz/1e6, t.r.job.Name),
		map[string]any{"seconds": math.Round(seconds*10) / 10, "bytes": n, "booking": t.r.job.Name, "run": t.r.job.Run})
	if err != nil {
		slog.Error("booking: keep the recording", "booking", t.r.job.Name, "err", err)
		return
	}
	t.r.add(1, 0, 0, url)
}

func (t *take) decoded(v map[string]any) {
	if !t.on(time.Now()) {
		return
	}
	if m := strings.ToUpper(str(v, "mode")); m == "FAX" || m == "SSTV" {
		t.picture(v)
		return
	}
	if t.r.b.Decodes != nil {
		t.r.b.Decodes.Add(v, t.r.job.FreqHz)
	}
	if t.r.b.Channels.decodedOn(t.ch, v, t.r.job.FreqHz) {
		t.r.add(0, 0, 1, "")
	}
}

func (t *take) picture(v map[string]any) {
	if p := pictureStart(v); p != nil {
		t.keepPicture() // the last one was cut short
		t.pic = p
		return
	}
	if t.pic != nil && (v["line"] != nil || v["ended"] != nil) && t.pic.line(v) {
		t.keepPicture()
	}
}

func (t *take) keepPicture() {
	p := t.pic
	t.pic = nil
	c := t.r.b.Channels
	if p == nil || !p.worth() || c.Dir == "" {
		return
	}
	f, err := os.CreateTemp(c.Dir, tempRecording)
	if err != nil {
		slog.Error("booking: picture", "booking", t.r.job.Name, "err", err)
		return
	}
	err = p.encode(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	var url string
	if err == nil {
		_, url, err = c.keepFile(t.ch, "/tools/"+Holder, f.Name(), ".png", t.r.job.FreqHz, time.Now(),
			fmt.Sprintf("%s picture, %d×%d, at %.4f MHz (task: %s)", strings.ToUpper(p.mode), p.width, len(p.lines), t.r.job.FreqHz/1e6, t.r.job.Name),
			map[string]any{"width": p.width, "height": len(p.lines), "mode": strings.ToUpper(p.mode), "booking": t.r.job.Name, "run": t.r.job.Run})
	}
	if err != nil {
		_ = os.Remove(f.Name())
		slog.Error("booking: picture", "booking", t.r.job.Name, "err", err)
		return
	}
	t.r.add(0, 1, 0, url)
}

func (t *take) text(s string) {
	if t.on(time.Now()) {
		t.r.add(0, 0, t.r.b.Channels.textOn(&t.lines, t.ch, s, t.r.job.FreqHz), "")
	}
}

// finish keeps what is unfinished when the connection ends.
func (t *take) finish() {
	t.keep()
	t.keepPicture()
	if t.ready {
		t.r.add(0, 0, t.r.b.Channels.textOn(&t.lines, t.ch, "\n", t.r.job.FreqHz), "")
	}
}

// OwnEngine starts an OpenWebRX+ of its own for each booking.
type OwnEngine struct {
	Proc     *owrx.Process // the pages' one, for where the program is
	Lat, Lon *float64

	running sync.WaitGroup
}

// Start implements Engine.
func (e *OwnEngine) Start(ctx context.Context, r owrx.Radio, freq float64) (string, error) {
	settings, err := owrx.Tuned(r, owrx.Global{Lat: e.Lat, Lon: e.Lon}, freq)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "diphy-booking-")
	if err != nil {
		return "", err
	}
	p, err := e.Proc.Private(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	p.Apply(settings)
	e.running.Add(1)
	go func() {
		defer e.running.Done()
		defer os.RemoveAll(dir)
		p.Run(ctx)
	}()
	for t0 := time.Now(); ctx.Err() == nil; {
		if time.Since(t0) > engineStart {
			return "", errors.New("OpenWebRX+ could not open the radio (is the radio host reachable?)")
		}
		if src, err := p.Sources(ctx); err == nil && src[r.Name] {
			return p.URL(), nil
		}
		if _, why := p.Up(); why != "" {
			return "", errors.New(why)
		}
		pause(ctx, 500*time.Millisecond)
	}
	return "", ctx.Err()
}

// Wait implements Engine.
func (e *OwnEngine) Wait() { e.running.Wait() }
