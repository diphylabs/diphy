// SPDX-License-Identifier: AGPL-3.0-or-later

package receiver

import (
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"slices"
)

const (
	maxPictureWidth  = 8192
	maxPictureHeight = 20000
	minPictureLines  = 40 // less than this is noise taken for a picture, or its first moments
)

// picture puts together a fax or SSTV picture from the lines a decoder sends.
type picture struct {
	mode  string // FAX | SSTV
	width int
	want  int      // lines in all
	lines [][]byte // width grey bytes, or width BGR triples
}

// pictureStart reads the message that announces a picture.
func pictureStart(v map[string]any) *picture {
	w, ok1 := num(v, "width")
	h, ok2 := num(v, "height")
	if !ok1 || !ok2 || v["line"] != nil || v["message"] != nil || w < 1 || w > maxPictureWidth || h < 1 {
		return nil
	}
	return &picture{mode: str(v, "mode"), width: int(w), want: int(min(h, maxPictureHeight))}
}

// line adds a line and says whether the picture is complete.
func (p *picture) line(v map[string]any) (done bool) {
	if ended, _ := v["ended"].(bool); ended {
		return true
	}
	n, ok := num(v, "line")
	raw, err := base64.StdEncoding.DecodeString(str(v, "pixels"))
	if !ok || err != nil || n < 0 || int(n) >= p.want {
		return false
	}
	if rle, _ := v["rle"].(bool); rle {
		raw = unRLE(raw, p.width*3)
	}
	for len(p.lines) <= int(n) {
		p.lines = append(p.lines, nil)
	}
	p.lines[int(n)] = raw
	return int(n) == p.want-1
}

// unRLE undoes the fax decoder's run-length encoding, up to limit bytes.
func unRLE(b []byte, limit int) []byte {
	var out []byte
	for i := 0; i+1 < len(b) && len(out) < limit; {
		if c := int(b[i]); c < 128 {
			end := min(i+c+2, len(b))
			out = append(out, b[i+1:end]...)
			i = end
		} else {
			for range c - 128 + 2 {
				out = append(out, b[i+1])
			}
			i += 2
		}
	}
	return out
}

// worth says whether enough of the picture came to keep it.
func (p *picture) worth() bool { return len(p.lines) >= min(minPictureLines, p.want) }

// encode writes the picture as PNG, as many lines as came. A fax is grey: a quarter of
// the memory, for a picture that can be large.
func (p *picture) encode(w io.Writer) error {
	if !slices.ContainsFunc(p.lines, func(l []byte) bool { return len(l) >= p.width*3 }) {
		img := image.NewGray(image.Rect(0, 0, p.width, len(p.lines)))
		for y, l := range p.lines {
			copy(img.Pix[y*img.Stride:(y+1)*img.Stride], l)
		}
		return png.Encode(w, img)
	}
	img := image.NewRGBA(image.Rect(0, 0, p.width, len(p.lines)))
	for y, l := range p.lines {
		grey := len(l) < p.width*3
		for x := range p.width {
			c := color.RGBA{A: 255}
			switch {
			case grey && x < len(l):
				c.R, c.G, c.B = l[x], l[x], l[x]
			case !grey:
				c.R, c.G, c.B = l[3*x+2], l[3*x+1], l[3*x]
			}
			img.SetRGBA(x, y, c)
		}
	}
	return png.Encode(w, img)
}
