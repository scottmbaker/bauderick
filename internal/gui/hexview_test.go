//go:build windows

package gui

import (
	"strings"
	"testing"
	"time"

	"bauderick/internal/capture"
	"bauderick/internal/win"
)

func TestHexSelection(t *testing.T) {
	a, tb := testApp(t)
	tb.sess.Lock()
	tb.sess.Cap.Clear()
	now := time.Now()
	for i := 0; i < 64; i++ {
		tb.sess.Cap.Add(capture.RX, []byte{byte(i)}, now)
	}
	tb.sess.Cap.Add(capture.TX, []byte("Hello"), now)
	tb.sess.Cap.Add(capture.RX, []byte{0xaa, 0xbb}, now)
	base := tb.sess.Cap.Start()
	tb.sess.Unlock()
	v := tb.view
	v.setHex(true)
	v.drawFor(t)
	at := func(pos uint64, ascii bool) uintptr {
		n := uint64(v.frame.hexRow)
		colHex, colASCII, _ := v.hexCols(int(n))
		col := colHex + hexCol(int(pos%n))
		if ascii {
			col = colASCII + int(pos%n)
		}
		return uintptr((int(pos/n-v.hexTop)+1)*v.cellH+2)<<16 | uintptr(v.hexX0()+col*v.cellW+2)
	}
	drag := func(from, to uint64, ascii bool) {
		v.wndProc(win.WM_LBUTTONDOWN, 0, at(from, ascii))
		v.wndProc(win.WM_MOUSEMOVE, 0, at(to, ascii))
		v.wndProc(win.WM_LBUTTONUP, 0, at(to, ascii))
	}
	drag(base+65, base+67, false)
	if s := v.hexText(false); s != "65 6C 6C" {
		t.Errorf("hex %q", s)
	}
	drag(base+68, base+64, true) // backwards, in the text column
	if s, x := v.hexText(true), v.hexText(false); s != "Hello" || x != "48 65 6C 6C 6F" {
		t.Errorf("text %q, hex %q", s, x)
	}
	if ok, _ := a.commands[cmdCopyASCII].state(); !ok {
		t.Error("Copy as ASCII is disabled")
	}
	a.runCommand(cmdHex8)
	a.runCommand(cmdSelectAll)
	v.drawFor(t)
	if v.frame.hexRow != 8 || strings.Count(v.hexText(false), "\r\n") != 8 {
		t.Errorf("rows of %d: %q", v.frame.hexRow, v.hexText(false))
	}
	if v.hexCols(32); v.hexWidth(8) >= v.hpage() || v.hexWidth(32) <= v.hpage() {
		t.Fatalf("the window has %d columns", v.hpage())
	}
	a.runCommand(cmdHex32) // wider than the window, so it scrolls
	v.drawFor(t)
	v.updateHBar()
	v.hscroll(win.SB_BOTTOM)
	v.drawFor(t)
	drag(base+65, base+67, true)
	if s := v.hexText(true); s != "ell" || v.hexPos == 0 {
		t.Errorf("scrolled by %d, text %q", v.hexPos, s)
	}
	a.runCommand(cmdHex8)
	a.runCommand(cmdHexTX)
	if v.hasSel() {
		t.Error("the selection outlived its positions")
	}
	v.drawFor(t)
	if s := string(v.frame.hexBytes); !strings.HasSuffix(s, "Hello") {
		t.Errorf("sent bytes shown %q", s)
	}
	a.runCommand(cmdSelectAll)
	if s := v.hexText(true); s != "Hello" {
		t.Errorf("selected %q", s)
	}
}

// TestHexLight checks that the colours of the two directions follow the
// background, not the name of the scheme.
func TestHexLight(t *testing.T) {
	_, tb := testApp(t)
	v := tb.view
	v.setHex(true)
	uses := func(rgb uint32) bool {
		for y := 0; y < v.cellH; y++ { // the heading has a square of each
			for x := 0; x < v.w; x++ {
				if v.pixel(x, y) == rgb {
					return true
				}
			}
		}
		return false
	}
	v.drawFor(t)
	s := &v.scheme
	if !uses(s.ANSI[10]) || !uses(s.ANSI[11]) {
		t.Error("the bright colours are not used on a dark background")
	}
	s.Bg = 0xfff8e0
	v.drawFor(t)
	if !uses(s.ANSI[2]) || !uses(s.ANSI[1]) || uses(s.ANSI[10]) {
		t.Error("the dark colours are not used on a light background")
	}
}
