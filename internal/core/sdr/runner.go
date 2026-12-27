// SPDX-License-Identifier: AGPL-3.0-or-later

package sdr

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/iq"
)

// Event is what a runner reports: a row of a segment, or the end of a segment run
// (so the consumer can close a partial sweep).
type Event struct {
	Scanner string
	Segment int
	Phase   int // hop grid of a scan-plan pass (PhaseRevisit: a single confirming hop)
	Row     *Row
	End     bool
}

// Handler consumes events. It is called from the runner goroutine.
type Handler func(Event)

// Status is a snapshot of a runner for the API.
type Status struct {
	Name     string    `json:"name"`
	Driver   string    `json:"driver"`
	State    string    `json:"state"` // stopped | starting | scanning | decoding | measuring | streaming | backoff
	Error    string    `json:"error,omitempty"`
	Segment  int       `json:"segment"`
	Command  string    `json:"command,omitempty"`
	LastRow  time.Time `json:"last_row"`
	Rows     int64     `json:"rows"`
	Unit     string    `json:"unit,omitempty"` // what Rows counts, when not sweep rows (e.g. "messages")
	Lo       float64   `json:"lo,omitempty"`   // band being received now (Hz), for tools that tune freely
	Hi       float64   `json:"hi,omitempty"`
	Restarts int       `json:"restarts"`
}

// Working says whether the radio does what its tool is for: it receives, or stands by
// for the next satellite pass.
func (s Status) Working() bool {
	switch s.State {
	case "scanning", "decoding", "measuring", "streaming", "capturing", "recording", "standby":
		return true
	}
	return false
}

// Runner drives one scanner: it runs its segments in turn and restarts the
// underlying tool with backoff when it fails (e.g. device unplugged).
type Runner struct {
	cfg     config.Scanner
	handler Handler

	mu        sync.Mutex
	st        Status
	cancel    context.CancelFunc
	done      chan struct{}
	segCancel context.CancelFunc // stops the current sweep tool so a capture can use the radio
	jobs      []*captureJob
	requests  chan float64 // revisit requests for the running scan plan
}

type captureJob struct {
	fc, bw float64
	whole  bool // record all of bw around fc, and measure nothing
	feats  iq.Features
	rec    *Recording
	err    error
	done   chan struct{}
}

// Capture records the signal at fc (width bw) and measures its IQ fingerprint,
// returning the recording with it. While scanning, the sweep is paused for the
// capture and then resumes.
func (r *Runner) Capture(ctx context.Context, fc, bw float64) (iq.Features, *Recording, error) {
	job := &captureJob{fc: fc, bw: bw, done: make(chan struct{})}
	if err := r.do(ctx, job); err != nil {
		return iq.Features{}, nil, err
	}
	return job.feats, job.rec, nil
}

// CaptureBand records the whole of lo–hi. While scanning, the sweep is paused for
// it and then resumes.
func (r *Runner) CaptureBand(ctx context.Context, lo, hi float64) (*Recording, error) {
	job := &captureJob{fc: (lo + hi) / 2, bw: hi - lo, whole: true, done: make(chan struct{})}
	if err := r.do(ctx, job); err != nil {
		return nil, err
	}
	return job.rec, nil
}

// do runs a capture when the radio is free for it, and waits for it.
func (r *Runner) do(ctx context.Context, job *captureJob) error {
	if r.cfg.Driver == "simulator" {
		return fmt.Errorf("IQ capture is not supported by the simulator")
	}
	r.mu.Lock()
	if r.cancel == nil { // not scanning: the radio is free
		r.mu.Unlock()
		job.run(ctx, r.cfg)
		return job.err
	}
	r.jobs = append(r.jobs, job)
	if r.segCancel != nil {
		r.segCancel()
	}
	r.mu.Unlock()
	select {
	case <-job.done:
		return job.err
	case <-ctx.Done(): // it may still be running: its results are not to be read
		return ctx.Err()
	}
}

func (j *captureJob) run(ctx context.Context, cfg config.Scanner) {
	if j.whole {
		j.rec, j.err = RecordBand(ctx, cfg, j.fc-j.bw/2, j.fc+j.bw/2)
	} else {
		j.feats, j.rec, j.err = IdentifyCapture(ctx, cfg, j.fc, j.bw)
	}
	close(j.done)
}

// runJobs performs queued captures between sweep runs; it reports whether there were any.
func (r *Runner) runJobs(ctx context.Context) bool {
	r.mu.Lock()
	jobs := r.jobs
	r.jobs = nil
	r.mu.Unlock()
	for _, j := range jobs {
		r.set(func(s *Status) { s.State = "capturing" })
		time.Sleep(300 * time.Millisecond) // let the sweep tool release the USB device
		j.run(ctx, r.cfg)
		if j.err != nil {
			slog.Warn("capture failed", "scanner", r.cfg.Name, "fc_hz", int64(j.fc), "err", j.err)
		}
	}
	return len(jobs) > 0
}

func NewRunner(cfg config.Scanner, h Handler) *Runner {
	return &Runner{cfg: cfg, handler: h, st: Status{Name: cfg.Name, Driver: cfg.Driver, State: "stopped"},
		requests: make(chan float64, 16)}
}

// Planned reports whether the scanner runs its segments as one scan plan
// (SoapySDR radios, through diphy-soapy).
func (r *Runner) Planned() bool { return r.cfg.Driver == "soapy" }

// Revisit asks the running scan plan to look at fc again straight away, from a
// hop centred elsewhere, to confirm a new detection. Requests beyond what the
// plan can take are dropped.
func (r *Runner) Revisit(fc float64) {
	if !r.Planned() {
		return
	}
	select {
	case r.requests <- fc:
	default:
	}
}

func (r *Runner) Config() config.Scanner { return r.cfg }

func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

func (r *Runner) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cancel != nil
}

// Start launches the scan loop; it is a no-op if already running.
func (r *Runner) Start(parent context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	r.cancel, r.done = cancel, make(chan struct{})
	r.st.State, r.st.Error = "starting", ""
	go r.loop(ctx, r.done)
}

// Stop cancels the scan loop and waits for the tool to exit.
func (r *Runner) Stop() {
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

func (r *Runner) set(fn func(*Status)) {
	r.mu.Lock()
	fn(&r.st)
	r.mu.Unlock()
}

func (r *Runner) loop(ctx context.Context, done chan struct{}) {
	defer func() {
		r.mu.Lock()
		r.cancel, r.done = nil, nil
		r.st.State = "stopped"
		r.mu.Unlock()
		close(done)
	}()
	defer func() { // fail captures still queued when the scanner stops
		r.mu.Lock()
		for _, j := range r.jobs {
			j.err = errors.New("scanner stopped")
			close(j.done)
		}
		r.jobs = nil
		r.mu.Unlock()
	}()
	backoff := 2 * time.Second
	units := len(r.cfg.Segments) // segments run one after the other, or a scan plan running them all
	if r.Planned() {
		units = 1
	}
	for ctx.Err() == nil {
		for i := 0; i < units; i++ {
			if ctx.Err() != nil {
				return
			}
			r.set(func(s *Status) { s.Segment = i; s.State = "starting" })
			var rows int64
			var err error
			if r.Planned() {
				rows, err = r.runPlan(ctx)
			} else {
				rows, err = r.runSegment(ctx, i)
				r.handler(Event{Scanner: r.cfg.Name, Segment: i, End: true})
			}
			if ctx.Err() != nil {
				return
			}
			if r.runJobs(ctx) {
				i-- // interrupted for a capture: resume the same segment
				continue
			}
			if err == nil {
				backoff = 2 * time.Second
				continue
			}
			if rows > 0 {
				backoff = 2 * time.Second
			}
			slog.Warn("scanner failed", "scanner", r.cfg.Name, "segment", i, "err", err, "retry_in", backoff)
			r.set(func(s *Status) { s.State, s.Error = "backoff", err.Error(); s.Restarts++ })
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 30*time.Second)
		}
	}
}

// runSegment runs one segment until its dwell elapses (nil error), the context is
// cancelled, or the tool exits on its own (error). It returns the rows produced.
func (r *Runner) runSegment(ctx context.Context, idx int) (int64, error) {
	seg := r.cfg.Segments[idx]
	var sctx context.Context
	var cancel context.CancelFunc
	if seg.DwellDur > 0 {
		sctx, cancel = context.WithTimeout(ctx, seg.DwellDur)
	} else {
		sctx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	r.mu.Lock()
	r.segCancel = cancel
	pending := len(r.jobs) > 0
	r.mu.Unlock()
	if pending {
		cancel() // a capture is waiting: hand the radio over straight away
	}
	defer func() { r.mu.Lock(); r.segCancel = nil; r.mu.Unlock() }()
	var rows int64
	emit := func(row *Row) {
		if !row.Clip(seg.Lo, seg.Hi) {
			return
		}
		rows++
		r.set(func(s *Status) { s.State, s.Error, s.LastRow = "scanning", "", time.Now(); s.Rows++ })
		r.handler(Event{Scanner: r.cfg.Name, Segment: idx, Row: row})
	}

	if r.cfg.Driver == "simulator" {
		r.set(func(s *Status) { s.Command = "built-in simulator" })
		runSimulator(sctx, r.cfg.Name, seg, emit)
		return rows, nil
	}

	var name string
	var args []string
	switch r.cfg.Driver {
	case "rtlsdr":
		name, args = "rtl_power", RTLPowerArgs(r.cfg, seg)
	case "hackrf":
		name, args = "hackrf_sweep", HackRFSweepArgs(r.cfg, seg)
	case "soapy":
		name, args = "diphy-soapy", SoapySweepArgs(r.cfg, seg)
	}
	if err := runTool(sctx, name, args, r, nil, func(row *Row, end bool) {
		if !end {
			if r.cfg.Driver == "hackrf" {
				row.Frames = 1 // hackrf_sweep reports single FFTs: rough noise, which the detector must allow for
			}
			emit(row)
		}
	}); err != nil {
		if sctx.Err() != nil && ctx.Err() == nil {
			return rows, nil // dwell elapsed: normal hand-over to the next segment
		}
		return rows, err
	}
	if ctx.Err() == nil && sctx.Err() == nil {
		return rows, fmt.Errorf("%s exited", name)
	}
	return rows, nil
}

// runPlan runs all segments as one diphy-soapy scan plan until the context is
// cancelled (or a capture needs the radio) or the tool exits. Each row goes to
// its layer's trace; the end of a pass closes it.
func (r *Runner) runPlan(ctx context.Context) (int64, error) {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.mu.Lock()
	r.segCancel = cancel
	pending := len(r.jobs) > 0
	r.mu.Unlock()
	if pending {
		cancel()
	}
	defer func() { r.mu.Lock(); r.segCancel = nil; r.mu.Unlock() }()
	segs := r.cfg.Segments
	var rows int64
	handle := func(row *Row, end bool) {
		if row.Layer < 0 || row.Layer >= len(segs) {
			return
		}
		ev := Event{Scanner: r.cfg.Name, Segment: row.Layer, Phase: row.Phase}
		if end {
			ev.End = true
			r.handler(ev)
			return
		}
		g := segs[row.Layer]
		if !row.Clip(g.Lo, g.Hi) {
			return
		}
		row.MaskOut(g.Mask)
		rows++
		r.set(func(s *Status) {
			s.State, s.Error, s.LastRow, s.Segment = "scanning", "", time.Now(), row.Layer
			s.Rows++
		})
		ev.Row = row
		r.handler(ev)
	}
	err := runTool(sctx, "diphy-soapy", SoapyPlanArgs(r.cfg), r, r.requests, handle)
	for i := range segs { // close the passes cut short
		r.handler(Event{Scanner: r.cfg.Name, Segment: i, End: true})
	}
	if err != nil {
		if sctx.Err() != nil && ctx.Err() == nil {
			return rows, nil // stopped for a capture
		}
		return rows, err
	}
	if ctx.Err() == nil && sctx.Err() == nil {
		return rows, fmt.Errorf("diphy-soapy exited")
	}
	return rows, nil
}

// runTool runs a sweep tool and hands each parsed line to handle (end: a
// scan-plan pass is over). Values sent on requests are written to the tool's
// stdin as revisit requests.
func runTool(ctx context.Context, name string, args []string, r *Runner, requests <-chan float64, handle func(*Row, bool)) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if requests != nil {
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		go func() {
			defer stdin.Close()
			for {
				select {
				case <-ctx.Done():
					return
				case fc := <-requests:
					if _, err := fmt.Fprintf(stdin, "revisit %.0f\n", fc); err != nil {
						return
					}
				}
			}
		}()
	}
	tail := &tailWriter{max: 40}
	cmd.Stderr = tail
	r.set(func(s *Status) { s.Command = name + " " + strings.Join(args, " ") })
	slog.Info("starting scanner tool", "scanner", r.cfg.Name, "cmd", name+" "+strings.Join(args, " "))
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		row, end, err := ParsePlanLine(line)
		if err != nil {
			slog.Debug("skipping line", "scanner", r.cfg.Name, "err", err)
			continue
		}
		handle(&row, end)
	}
	werr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if werr != nil || sc.Err() != nil {
		msg := tail.String()
		if msg == "" {
			msg = errors.Join(werr, sc.Err()).Error()
		}
		return fmt.Errorf("%s: %s", name, msg)
	}
	return nil
}

// tailWriter keeps the last few lines written to it (the tool's stderr).
type tailWriter struct {
	mu    sync.Mutex
	max   int
	lines []string
	part  string
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.part + strings.ReplaceAll(string(p), "\r", "\n")
	parts := strings.Split(s, "\n")
	t.part = parts[len(parts)-1]
	for _, l := range parts[:len(parts)-1] {
		if l = strings.TrimSpace(l); l != "" {
			t.lines = append(t.lines, l)
		}
	}
	if len(t.lines) > t.max {
		t.lines = t.lines[len(t.lines)-t.max:]
	}
	return len(p), nil
}

var errLine = regexp.MustCompile(`(?i)fail|error|not found|no supported|unable|cannot|invalid|busy|denied|usb_`)

// String returns the lines that look like errors (the tools print usage text or
// tuning chatter after the real cause), falling back to the last few lines.
func (t *tailWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := t.lines
	if p := strings.TrimSpace(t.part); p != "" {
		lines = append(lines, p)
	}
	var errs []string
	for _, l := range lines {
		if errLine.MatchString(l) {
			errs = append(errs, l)
		}
	}
	if len(errs) > 0 {
		lines = errs
	}
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	return strings.Join(lines, " | ")
}
