//go:build windows

package gui

import (
	"fmt"
	"strings"
	"testing"

	"bauderick/internal/profile"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// TestSixelPixels checks that an image reaches the screen pixel for pixel,
// clipped to its own size, and that nothing is lost when it scrolls.
func TestSixelPixels(t *testing.T) {
	_, tb := testApp(t)
	v := tb.view
	w, h := v.cellW*3+4, v.cellH+5 // neither is a whole number of cells
	img := &term.Image{W: w, H: h, Pix: make([]uint32, w*h), CellW: v.cellW, CellH: v.cellH}
	for i := range img.Pix {
		img.Pix[i] = 0xff000000 | uint32(i*2654435761)&0xffffff
	}
	tb.sess.Lock()
	tb.sess.Term.Write([]byte("\x1b[2J\x1b[H"))
	for row := 0; row < 2; row++ {
		l := tb.sess.Term.Line(row)
		l.Img = make([]term.ImgFrag, len(l.Cells))
		for c := 0; c < 4; c++ {
			l.Img[c+2] = term.ImgFrag{Img: img, X: c * v.cellW, Y: row * v.cellH}
		}
	}
	tb.sess.Unlock()
	check := func(when string, y0 int) {
		t.Helper()
		v.drawFor(t)
		v.canvas.Flush()
		x0, bad := v.frame.x0+2*v.cellW, 0
		for y := 0; y < v.cellH*2; y++ {
			for x := 0; x < v.cellW*4; x++ {
				want := v.scheme.Bg
				if x < w && y < h {
					want = img.Pix[y*w+x] & 0xffffff
				}
				if v.canvas.Pix[(y0+y)*v.canvas.W+x0+x]&0xffffff != want {
					bad++
				}
			}
		}
		if bad > 0 {
			t.Errorf("%s: %d pixels are wrong", when, bad)
		}
	}
	check("in place", 0)
	tb.sess.Lock()
	tb.sess.Term.Write([]byte("\x1b[999;1H\r\n\r\n\r\n\r\n\r\n"))
	tb.sess.Unlock()
	v.scroll, v.lastPushed = 5, tb.sess.Term.Pushed()
	check("scrolled back", 0)
}

// TestDroppedImages gives a session more images than it may keep: the bitmaps
// of those given up must go too, even if nothing is drawn.
func TestDroppedImages(t *testing.T) {
	a, tb := testApp(t)
	edit(tb, func(p *profile.Profile) { p.SixelMemoryMB = profile.MinSixelMB })
	a.pump()
	v := tb.view
	feed(tb, "\x1b[2J\x1b[H\x1bPq#1"+strings.Repeat("!300~-", 10)+"\x1b\\\r\n")
	v.drawFor(t)
	if len(v.images.m) != 1 {
		t.Fatalf("%d bitmaps", len(v.images.m))
	}
	for i := 0; i < 12; i++ {
		feed(tb, "\x1bPq#1"+strings.Repeat("!2000~-", 300)+"\x1b\\\r\n")
	}
	v.changed()
	if len(v.images.m) != 0 {
		t.Error("the bitmap of a dropped image is kept")
	}
	v.drawFor(t)
}

func TestResample(t *testing.T) {
	src := []uint32{0xff102030, 0xff102030, 0xff102030, 0xff102030}
	for _, n := range []int{1, 2, 3, 7} {
		dst := make([]uint32, n*n)
		resample(dst, n, n, src, 2, 2, 2/float64(n), 2/float64(n))
		for i, p := range dst {
			if p != 0xff102030 {
				t.Fatalf("size %d pixel %d is %08x", n, i, p)
			}
		}
	}
}

func TestSelectedImage(t *testing.T) {
	_, tb := testApp(t)
	v := tb.view
	clearAll(tb)
	feed(tb, "\x1bPq#1;2;100;0;0#1!200~-!200~-!200~\x1b\\")
	v.drawFor(t)
	in, _ := v.middle(1, 0)
	out, _ := v.middle(4, 0)
	const red = 0xff0000
	if v.pixel(in, 3) != red || v.pixel(out, 3) != red {
		t.Fatalf("the image is %06x and %06x", v.pixel(in, 3), v.pixel(out, 3))
	}
	line := v.frame.firstLine
	v.sel = selection{from: position{line, 0}, to: position{line, 3}}
	v.drawFor(t)
	got, want := v.pixel(in, 3), win.Mix(red, v.scheme.SelBg, 140.0/255)
	for shift := 0; shift < 24; shift += 8 {
		if d := int(got>>shift&0xff) - int(want>>shift&0xff); d < -2 || d > 2 {
			t.Errorf("selected it is %06x, want about %06x", got, want)
			break
		}
	}
	if v.pixel(out, 3) != red {
		t.Errorf("beside the selection it is %06x", v.pixel(out, 3))
	}
}

// TestPartialImage draws an image while it comes in, scrolling, and checks
// that each row is on the screen as soon as it is there, and that no more
// bitmaps are held than are of use.
func TestPartialImage(t *testing.T) {
	_, tb := testApp(t)
	v := tb.view
	clearAll(tb)
	const rows = 60 // more than fit
	red, blue := uint32(0xff0000), uint32(0x0000ff)
	v.drawFor(t)
	before := len(v.images.m)
	feed(tb, fmt.Sprintf("\x1b[3;1H\x1bPq\"1;1;%d;%d#1;2;100;0;0#2;2;0;0;100", 3*v.cellW, rows*v.cellH))
	drawn := 0 // pixel rows
	for row := range rows {
		for ; drawn < (row+1)*v.cellH; drawn += 6 {
			feed(tb, fmt.Sprintf("#1!%d~-", 3*v.cellW))
		}
		v.drawFor(t)
		_, y, _ := tb.sess.Term.Cursor()
		// the last row that is complete, which may have the next below it
		if last := (drawn+v.cellH-1)/v.cellH - 1; last > row {
			y--
		}
		if px, py := v.middle(1, y); v.pixel(px, py) != red {
			t.Fatalf("row %d: the image is %06x", row, v.pixel(px, py))
		}
		if n := len(v.images.m) - before; n > v.frame.shown+imageMaxCount {
			t.Fatalf("row %d: %d bitmaps", row, n)
		}
	}
	// a change to the row that is not complete must show
	feed(tb, fmt.Sprintf("#1!%d@", 3*v.cellW))
	v.drawFor(t)
	_, y, _ := tb.sess.Term.Cursor()
	x, _ := v.middle(1, y)
	top := v.frame.y0 + y*v.cellH + drawn%v.cellH
	if p := v.pixel(x, top); p != red {
		t.Fatalf("the top of the band is %06x", p)
	}
	feed(tb, fmt.Sprintf("$#2!%d~", 3*v.cellW))
	v.drawFor(t)
	if p := v.pixel(x, top); p != blue {
		t.Errorf("drawn over it is %06x", p)
	}
	feed(tb, "\x1b\\")
	v.drawFor(t)
	if n := len(v.images.m) - before; n != 1 {
		t.Errorf("%d bitmaps for the complete image", n)
	}
	if p := v.pixel(x, top); p != blue {
		t.Errorf("in the end it is %06x", p)
	}
}
