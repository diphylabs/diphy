// SPDX-License-Identifier: AGPL-3.0-or-later

package receiver

import (
	"encoding/binary"
	"os"
	"time"
)

// wavFile writes 16-bit mono sound to a WAV file as it comes. Its header is filled
// in when it is closed.
type wavFile struct {
	f       *os.File
	rate    int
	n       int64 // bytes of sound
	started time.Time
}

func newWAV(dir string, rate int, started time.Time) (*wavFile, error) {
	f, err := os.CreateTemp(dir, tempRecording)
	if err != nil {
		return nil, err
	}
	w := &wavFile{f: f, rate: rate, started: started}
	if _, err := f.Write(make([]byte, 44)); err != nil {
		w.drop()
		return nil, err
	}
	return w, nil
}

func (w *wavFile) write(pcm []byte) error {
	n, err := w.f.Write(pcm)
	w.n += int64(n)
	return err
}

func (w *wavFile) seconds() float64 { return float64(w.n) / float64(2*w.rate) }

// close completes the file and returns its path.
func (w *wavFile) close() (string, error) {
	h := make([]byte, 0, 44)
	h = append(h, "RIFF"...)
	h = binary.LittleEndian.AppendUint32(h, uint32(36+w.n))
	h = append(h, "WAVEfmt "...)
	h = binary.LittleEndian.AppendUint32(h, 16)
	h = binary.LittleEndian.AppendUint16(h, 1) // PCM
	h = binary.LittleEndian.AppendUint16(h, 1) // mono
	h = binary.LittleEndian.AppendUint32(h, uint32(w.rate))
	h = binary.LittleEndian.AppendUint32(h, uint32(2*w.rate))
	h = binary.LittleEndian.AppendUint16(h, 2)
	h = binary.LittleEndian.AppendUint16(h, 16)
	h = append(h, "data"...)
	h = binary.LittleEndian.AppendUint32(h, uint32(w.n))
	_, err := w.f.WriteAt(h, 0)
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	return w.f.Name(), err
}

func (w *wavFile) drop() {
	_ = w.f.Close()
	_ = os.Remove(w.f.Name())
}

// gate says when there is a signal: the level has stayed over the noise for a
// moment. It closes once nothing was heard for a while, so the pauses in a net or
// between overs do not cut it into pieces.
type gate struct {
	noise float64 // dB; the quietest level seen, when it falls below what was measured
	over  time.Time
	loud  time.Time
	open  bool
}

const (
	gateOver  = 10.0                   // dB over the noise is a signal
	gateUnder = 6.0                    // and less than this is none
	gateMin   = 300 * time.Millisecond // a click is not a signal
	gateHold  = 30 * time.Second
)

// level takes a reading and says whether the gate is open.
func (g *gate) level(db float64, now time.Time) bool {
	if db < g.noise {
		g.noise = db
	}
	need := gateOver
	if g.open {
		need = gateUnder
	}
	if db < g.noise+need {
		g.over = time.Time{}
	} else if g.over.IsZero() {
		g.over = now
	}
	if !g.over.IsZero() && now.Sub(g.over) >= gateMin {
		g.open, g.loud = true, now
	}
	if g.open && now.Sub(g.loud) >= gateHold {
		g.open = false
	}
	return g.open
}
