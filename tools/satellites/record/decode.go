// SPDX-License-Identifier: AGPL-3.0-or-later

package record

import (
	"bufio"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // SatDump writes PNG
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"diphy/internal/core/events"
	"diphy/tools/satellites/catalog"
	"diphy/tools/satellites/model"
)

const decodeTimeout = 30 * time.Minute

// decode turns a recorded pass into its products.
func (s *Store) decode(ctx context.Context, id uint64) {
	var p model.Pass
	if err := s.DB.First(&p, id).Error; err != nil {
		return
	}
	started := time.Now()
	var prods []model.Product
	lines := 0
	var log string
	var err error
	if p.Decoder == catalog.Audio {
		prods, err = s.decodeAudio(p)
	} else {
		prods, lines, log, err = s.decodeSatDump(ctx, p)
	}
	if ctx.Err() != nil {
		return // shutting down: it stays queued ("decoding") for the next start
	}
	now := time.Now()
	up := map[string]any{"decoded": now, "products": model.Marshal(prods), "lines": lines, "log": log}
	pictures := 0
	for _, x := range prods {
		if x.Kind == "picture" {
			pictures++
		}
	}
	switch {
	case err != nil:
		up["status"], up["error"] = model.Failed, err.Error()
	case p.Decoder == catalog.Audio && p.PeakSNR < 4:
		up["status"] = model.Empty // kept to listen to, but nothing stood out of the noise
	case p.Decoder == catalog.SatDump && (lines == 0 || pictures == 0):
		up["status"] = model.Empty
	default:
		up["status"] = model.Done
	}
	s.DB.Model(&model.Pass{}).Where("id = ?", id).Updates(up)
	slog.Info("pass decoded", "pass", id, "satellite", p.Name, "status", up["status"], "lines", lines, "products", len(prods), "took", time.Since(started).Round(time.Second))

	// what remains of the recording
	if p.Decoder == catalog.SatDump && !p.Kept {
		os.Remove(s.Path(p, RawFile("baseband")))
	}
	if p.Decoder == catalog.Audio && err == nil {
		os.Remove(s.Path(p, RawFile("audio")))
	}

	ev := events.Event{Time: now, FreqHz: p.FreqHz, LevelDb: p.PeakSNR, Entity: s.entity(p),
		Data: events.JSON(map[string]any{"pass": p.ID, "radio": p.Radio, "lines": lines, "products": len(prods), "peak_snr": p.PeakSNR, "max_el": p.MaxEl})}
	switch up["status"] {
	case model.Done:
		if p.Decoder == catalog.Audio {
			ev.Kind = "satellite.recording"
			ev.Summary = fmt.Sprintf("%s: %s of %s recorded (strongest %.0f dB above the noise)", p.Name, minutes(p.LOS.Sub(p.AOS)), p.Link, p.PeakSNR)
		} else {
			ev.Kind = "satellite.pictures"
			ev.Summary = fmt.Sprintf("%s: %d picture%s from %s, %d lines (strongest %.0f dB above the noise)", p.Name, pictures, plural(pictures), p.Link, lines, p.PeakSNR)
		}
	default:
		ev.Kind = "satellite.nosignal"
		why := fmt.Sprintf("strongest %.0f dB above the noise", p.PeakSNR)
		if err != nil {
			why = err.Error()
		}
		ev.Summary = fmt.Sprintf("%s: nothing decoded from %s (%s)", p.Name, p.Link, why)
	}
	s.emit(ev)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func minutes(d time.Duration) string {
	m := int(math.Round(d.Minutes()))
	if m == 1 {
		return "a minute"
	}
	return fmt.Sprintf("%d minutes", m)
}

func (s *Store) decodeAudio(p model.Pass) ([]model.Product, error) {
	rate := p.Rate
	if rate <= 0 {
		rate = 24000
	}
	n, err := wav(s.Path(p, RawFile("audio")), s.Path(p, "audio.wav"), rate)
	if err != nil {
		return nil, fmt.Errorf("audio: %w", err)
	}
	return []model.Product{{File: "audio.wav", Name: p.Link + " (audio)", Kind: "audio", Main: true, Bytes: n}}, nil
}

var linesRe = regexp.MustCompile(`Lines\s*:\s*(\d+)`)
var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// satdumpHome prepares SatDump's settings: no fetching of elements at start (the
// station may be offline; SatDump would wait on it), and the elements this tool
// holds, for the pictures' timing and projections.
func (s *Store) satdumpHome() (string, error) {
	home := filepath.Join(s.Dir, ".satdump")
	cfg := filepath.Join(home, ".config", "satdump")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(cfg, "settings.json"), []byte(`{"satdump_general": {"tle_update_interval": {"value": "Never"}}}`+"\n"), 0o644); err != nil {
		return "", err
	}
	if s.TLEs != nil {
		if err := os.WriteFile(filepath.Join(cfg, "satdump_tles.txt"), []byte(s.TLEs()), 0o644); err != nil {
			return "", err
		}
	}
	return home, nil
}

func (s *Store) decodeSatDump(ctx context.Context, p model.Pass) ([]model.Product, int, string, error) {
	in := s.Path(p, RawFile("baseband"))
	if _, err := os.Stat(in); err != nil {
		return nil, 0, "", fmt.Errorf("the recording is missing")
	}
	out := s.Path(p, "products")
	os.RemoveAll(out)
	home, err := s.satdumpHome()
	if err != nil {
		return nil, 0, "", err
	}
	cctx, cancel := context.WithTimeout(ctx, decodeTimeout)
	defer cancel()
	args := []string{p.Pipeline, "baseband", in, out, "--samplerate", strconv.FormatFloat(p.Rate, 'f', 0, 64), "--baseband_format", "cs16"}
	if p.Pipeline == "noaa_apt" { // its own time for the pictures, as SatDump cannot read it from the file's name
		args = append(args, "--start_timestamp", strconv.FormatInt(p.Started.Unix(), 10))
	}
	cmd := exec.CommandContext(cctx, s.SatDump, args...)
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.Dir = home
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, "", err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, 0, "", fmt.Errorf("SatDump: %w", err)
	}
	lines := 0
	var tail []string
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		l := ansiRe.ReplaceAllString(sc.Text(), "")
		if strings.Contains(l, "(D)") || strings.Contains(l, "(T)") {
			continue
		}
		if m := linesRe.FindStringSubmatch(l); m != nil {
			if n, _ := strconv.Atoi(m[1]); n > lines {
				lines = n
			}
		}
		if tail = append(tail, l); len(tail) > 60 {
			tail = tail[1:]
		}
	}
	werr := cmd.Wait()
	log := strings.Join(tail, "\n")
	if cctx.Err() == context.DeadlineExceeded {
		return nil, lines, log, fmt.Errorf("SatDump took longer than %s", decodeTimeout)
	}
	if ctx.Err() != nil {
		return nil, 0, log, ctx.Err()
	}
	// SatDump's soft symbols are as large as the recording and of no further use.
	filepath.WalkDir(out, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".soft") {
			os.Remove(path)
		}
		return nil
	})
	prods := products(s, p, out)
	if werr != nil && len(prods) == 0 {
		msg := "SatDump failed"
		for i := len(tail) - 1; i >= 0; i-- {
			if strings.Contains(tail[i], "(E)") {
				msg = "SatDump: " + strings.TrimSpace(tail[i][strings.Index(tail[i], "(E)")+3:])
				break
			}
		}
		return nil, lines, log, fmt.Errorf("%s", msg)
	}
	return prods, lines, log, nil
}

// products lists the pictures (with thumbnails) and data files SatDump wrote:
// each picture once (SatDump saves some under two names), without the unsynced
// raw frames, the best first.
func products(s *Store, p model.Pass, out string) []model.Product {
	var prods []model.Product
	base := s.Path(p, "")
	thumbs := s.Path(p, "thumbs")
	os.MkdirAll(thumbs, 0o755)
	filepath.WalkDir(out, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(base, path)
		fi, _ := d.Info()
		ext := strings.ToLower(filepath.Ext(path))
		switch ext {
		case ".png", ".jpg", ".jpeg":
			if strings.Contains(strings.ToLower(filepath.Base(path)), "unsync") {
				return nil
			}
			pr := model.Product{File: rel, Name: prettyName(path), Kind: "picture", Bytes: fi.Size()}
			if w, h, thumb, err := thumbnail(path, filepath.Join(thumbs, fmt.Sprintf("%d.jpg", len(prods)))); err == nil {
				pr.W, pr.H = w, h
				pr.Thumb, _ = filepath.Rel(base, thumb)
			} else {
				slog.Debug("thumbnail", "file", path, "err", err)
			}
			if pr.H < 4 {
				return nil // an empty channel
			}
			prods = append(prods, pr)
		case ".cadu", ".json", ".hpt", ".txt", ".csv", ".cbor", ".nc":
			prods = append(prods, model.Product{File: rel, Name: filepath.Base(path), Kind: "data", Bytes: fi.Size()})
		}
		return nil
	})
	sort.SliceStable(prods, func(i, j int) bool {
		if prods[i].Kind != prods[j].Kind {
			return prods[i].Kind == "picture"
		}
		return score(prods[i], p.Daylight) > score(prods[j], p.Daylight)
	})
	seen := map[string]bool{}
	kept := prods[:0]
	for _, x := range prods {
		k := fmt.Sprint(x.Kind, x.W, x.H, x.Bytes)
		if x.Kind == "picture" && seen[k] {
			os.Remove(filepath.Join(base, x.Thumb))
			continue
		}
		seen[k] = true
		kept = append(kept, x)
	}
	prods = kept
	if len(prods) > 0 && prods[0].Kind == "picture" {
		prods[0].Main = true
	}
	return prods
}

// score ranks pictures for which to show first: colour composites, then corrected
// channels, the raw frames last; at night an infrared channel, since the visible
// ones are dark.
func score(p model.Product, daylight bool) float64 {
	n := strings.ToLower(p.File)
	v := 0.0
	if !daylight && infrared(n) {
		v += 60
	}
	for _, k := range []string{"rgb", "221", "natural", "colour", "color", "mcir", "false"} {
		if strings.Contains(n, k) {
			v += 50
			break
		}
	}
	if strings.Contains(n, "corrected") {
		v += 30
	}
	if strings.Contains(n, "channel_a") || strings.Contains(n, "apt-a") {
		v += 5
	}
	if strings.Contains(n, "projected") || strings.Contains(n, "map") {
		v -= 10
	}
	if strings.Contains(n, "raw_sync") {
		v -= 20
	}
	if strings.Contains(n, "unsync") {
		v -= 100
	}
	return v + math.Log10(float64(max(1, p.W*p.H)))
}

// infrared says whether a picture is of a thermal channel (it shows the clouds by night too).
func infrared(name string) bool {
	for _, k := range []string{"channel_b", "apt-b", "avhrr-3", "avhrr-4", "avhrr-5", "msu-mr-4", "msu-mr-5", "msu-mr-6", "thermal", "_ir"} {
		if strings.Contains(name, k) {
			return true
		}
	}
	return false
}

// What each imager channel sees, by its usual file name.
var channelWords = map[string]string{
	"avhrr-1": "visible", "avhrr-2": "near infrared", "avhrr-3": "short-wave infrared", "avhrr-4": "infrared", "avhrr-5": "infrared",
	"msu-mr-1": "visible", "msu-mr-2": "near infrared", "msu-mr-3": "short-wave infrared", "msu-mr-4": "infrared", "msu-mr-5": "infrared", "msu-mr-6": "infrared",
	"apt-a": "channel A", "apt-b": "channel B",
}

var upperWords = map[string]string{"avhrr": "AVHRR", "apt": "APT", "msu": "MSU", "mr": "MR", "rgb": "RGB", "mcir": "MCIR", "hrpt": "HRPT",
	"lrpt": "LRPT", "mhs": "MHS", "amsu": "AMSU", "iasi": "IASI", "virr": "VIRR", "mersi": "MERSI", "ir": "IR"}

// prettyName makes a file's name readable: "avhrr_3_APT_channel_A_corrected.png" → "AVHRR APT channel A, corrected".
func prettyName(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	parts := strings.FieldsFunc(name, func(r rune) bool { return r == '_' || r == ' ' })
	var out []string
	for i, w := range parts {
		lw := strings.ToLower(w)
		if u, ok := upperWords[lw]; ok {
			w = u
		}
		if lw == "3" && i > 0 && strings.ToLower(parts[i-1]) == "avhrr" {
			continue // the instrument's number
		}
		if lw == "corrected" {
			w = ", corrected"
		}
		out = append(out, w)
	}
	s := strings.ReplaceAll(strings.Join(out, " "), " , ", ", ")
	s = strings.ReplaceAll(s, "MSU MR", "MSU-MR")
	if w, ok := channelWords[strings.ToLower(name)]; ok {
		s += " (" + w + ")"
	}
	return s
}

// thumbnail writes a JPEG at most 480 pixels wide (box filtered) and gives the picture's size.
func thumbnail(src, dst string) (int, int, string, error) {
	f, err := os.Open(src)
	if err != nil {
		return 0, 0, "", err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0, "", err
	}
	if cfg.Width*cfg.Height > 80e6 {
		return cfg.Width, cfg.Height, "", fmt.Errorf("too large to make a thumbnail")
	}
	f.Seek(0, 0)
	img, _, err := image.Decode(f)
	if err != nil {
		return 0, 0, "", err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	tw := min(480, w)
	th := max(1, int(math.Round(float64(h)*float64(tw)/float64(w))))
	if th > 720 { // a long pass: keep it readable
		th = 720
		tw = max(1, int(math.Round(float64(w)*float64(th)/float64(h))))
	}
	out := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		y0, y1 := y*h/th, max(y*h/th+1, (y+1)*h/th)
		for x := 0; x < tw; x++ {
			x0, x1 := x*w/tw, max(x*w/tw+1, (x+1)*w/tw)
			var r, g, bl, n uint64
			for yy := y0; yy < y1; yy += max(1, (y1-y0)/4) {
				for xx := x0; xx < x1; xx += max(1, (x1-x0)/4) {
					cr, cg, cb, _ := img.At(b.Min.X+xx, b.Min.Y+yy).RGBA()
					r, g, bl, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), n+1
				}
			}
			out.Set(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 255})
		}
	}
	tf, err := os.Create(dst)
	if err != nil {
		return w, h, "", err
	}
	defer tf.Close()
	if err := jpeg.Encode(tf, out, &jpeg.Options{Quality: 82}); err != nil {
		return w, h, "", err
	}
	return w, h, dst, nil
}
