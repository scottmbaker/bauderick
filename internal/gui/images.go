//go:build windows

package gui

import (
	"math"

	"bauderick/internal/term"
	"bauderick/internal/win"
)

// imageBitmap is a sixel image as a GDI bitmap, scaled so that one of its
// cells is cellW by cellH.
type imageBitmap struct {
	c            *win.Canvas
	cellW, cellH int
	used         int // frame that last drew it
}

// imageCache keeps bitmaps of the images on the screen. An image that has
// not been drawn for a while is dropped, and made again if it returns.
type imageCache struct {
	m     map[*term.Image]*imageBitmap
	frame int
	dot   *win.Canvas // one pixel, for tint
}

const (
	imageKeepFrames = 60      // a second or so of steady output
	imageMaxPixels  = 1 << 26 // beyond this an image is not rescaled in advance
	imageMaxUnused  = 1 << 24 // pixels held for images that are not on the screen
	imageMaxCount   = 32      // with more bitmaps than this, unused ones go at once
)

func (ic *imageCache) begin() { ic.frame++ }

// get returns the bitmap of img for a cell size, or nil if there is no
// memory for it.
func (ic *imageCache) get(img *term.Image, cw, ch int) *imageBitmap {
	w := (img.W*cw + img.CellW - 1) / img.CellW
	h := (img.H*ch + img.CellH - 1) / img.CellH
	if w*h > imageMaxPixels {
		w, h, cw, ch = img.W, img.H, img.CellW, img.CellH
	}
	b := ic.m[img]
	if b == nil || b.cellW != cw || b.cellH != ch {
		if b != nil {
			b.c.Free()
			delete(ic.m, img)
		}
		c := win.NewCanvas(w, h)
		if c == nil {
			return nil
		}
		if cw == img.CellW && ch == img.CellH {
			copy(c.Pix, img.Pix)
		} else {
			resample(c.Pix, w, h, img.Pix, img.W, img.H, float64(img.CellW)/float64(cw), float64(img.CellH)/float64(ch))
		}
		b = &imageBitmap{c: c, cellW: cw, cellH: ch}
		if ic.m == nil {
			ic.m = map[*term.Image]*imageBitmap{}
		}
		ic.m[img] = b
	}
	b.used = ic.frame
	return b
}

// sweep drops bitmaps that have gone out of use.
func (ic *imageCache) sweep() {
	ic.purge()
	idle := 0
	for img, b := range ic.m {
		if b.used == ic.frame {
			continue
		}
		idle += b.c.W * b.c.H
		if ic.frame-b.used > imageKeepFrames || idle > imageMaxUnused || len(ic.m) > imageMaxCount {
			b.c.Free()
			delete(ic.m, img)
		}
	}
}

// purge drops the bitmaps of images that the terminal has given up. The keys
// of the cache would keep their pixels in memory too.
func (ic *imageCache) purge() {
	for img, b := range ic.m {
		if img.Dropped() {
			b.c.Free()
			delete(ic.m, img)
		}
	}
}

func (ic *imageCache) clear() {
	for _, b := range ic.m {
		b.c.Free()
	}
	ic.m = nil
	ic.dot.Free()
	ic.dot = nil
}

// tint covers an area with a half-transparent colour, for selected images.
func (ic *imageCache) tint(dst *win.Canvas, rgb uint32, x, y, w, h int) {
	if ic.dot == nil {
		if ic.dot = win.NewCanvas(1, 1); ic.dot == nil {
			return
		}
	}
	ic.dot.Flush()
	ic.dot.Pix[0] = 0xff000000 | rgb
	win.AlphaBlend(dst.DC, x, y, w, h, ic.dot.DC, 0, 0, 1, 1, 140)
}

// resample scales premultiplied pixels with a triangle filter, which
// interpolates when enlarging and averages when shrinking. sx and sy are
// source pixels per destination pixel.
func resample(dst []uint32, dw, dh int, src []uint32, sw, sh int, sx, sy float64) {
	type weights struct {
		first int
		w     []float32
	}
	filter := func(n, srcN int, step float64) []weights {
		r := math.Max(step, 1)
		out := make([]weights, n)
		for i := range out {
			c := (float64(i)+0.5)*step - 0.5
			lo, hi := max(int(math.Ceil(c-r)), 0), min(int(math.Floor(c+r)), srcN-1)
			if lo > hi { // just past the edge
				lo = min(lo, srcN-1)
				hi = lo
			}
			var sum float64
			w := make([]float32, 0, hi-lo+1)
			for j := lo; j <= hi; j++ {
				k := math.Max(1-math.Abs(float64(j)-c)/r, 1e-6)
				sum += k
				w = append(w, float32(k))
			}
			for j := range w {
				w[j] /= float32(sum)
			}
			out[i] = weights{lo, w}
		}
		return out
	}
	// rows are filtered first, into four channels per pixel
	tmp := make([]float32, dw*sh*4)
	for y, fx := 0, filter(dw, sw, sx); y < sh; y++ {
		row := src[y*sw : (y+1)*sw]
		for x := range fx {
			var a, r, g, b float32
			for j, k := range fx[x].w {
				p := row[fx[x].first+j]
				a += k * float32(p>>24)
				r += k * float32(p>>16&0xff)
				g += k * float32(p>>8&0xff)
				b += k * float32(p&0xff)
			}
			t := tmp[(y*dw+x)*4:]
			t[0], t[1], t[2], t[3] = a, r, g, b
		}
	}
	for y, w := range filter(dh, sh, sy) {
		for x := 0; x < dw; x++ {
			var a, r, g, b float32
			for j, k := range w.w {
				t := tmp[((w.first+j)*dw+x)*4:]
				a, r, g, b = a+k*t[0], r+k*t[1], g+k*t[2], b+k*t[3]
			}
			dst[y*dw+x] = uint32(a+0.5)<<24 | uint32(r+0.5)<<16 | uint32(g+0.5)<<8 | uint32(b+0.5)
		}
	}
}
