//go:build windows

package gui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"bauderick/internal/term"
	"bauderick/internal/win"
)

func TestMouse(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	write := func(s string) {
		feed(tb, s)
		v.drawFor(t)
	}
	at := func(col, row int) uintptr {
		x, y := v.frame.x0+col*v.cellW+1, v.frame.y0+row*v.cellH+v.cellH/2
		return uintptr(y<<16 | x)
	}
	text := func() string {
		tb.sess.Lock()
		defer tb.sess.Unlock()
		pushed := int64(tb.sess.Term.Pushed())
		return v.sel.text(func(l int64) *term.Line { return gridLine(tb.sess.Term, int(l-pushed)) })
	}
	mouse := func(msg uint32, lp uintptr) { v.wndProc(msg, 0, lp) }
	write("\x1b[2J\x1b[Halpha beta-1.txt (gamma)\r\nsecond line   \r\nthird")

	mouse(win.WM_LBUTTONDOWN, at(2, 0))
	mouse(win.WM_MOUSEMOVE, at(3, 1))
	mouse(win.WM_LBUTTONUP, at(3, 1))
	if s := text(); s != "pha beta-1.txt (gamma)\r\nsec" {
		t.Errorf("drag selected %q", s)
	}
	// the text stays selected when it scrolls away
	write("\x1b[999;1H" + string(bytes.Repeat([]byte("\r\n"), 40)))
	if s := text(); s != "pha beta-1.txt (gamma)\r\nsec" {
		t.Errorf("after scrolling the selection is %q", s)
	}
	write("\x1b[2J\x1b[Halpha beta-1.txt (gamma)\r\nsecond line   \r\nthird")
	v.clickAt = 0
	mouse(win.WM_LBUTTONDOWN, at(8, 0))
	mouse(win.WM_LBUTTONUP, at(8, 0))
	mouse(win.WM_LBUTTONDBLCLK, at(8, 0))
	mouse(win.WM_LBUTTONUP, at(8, 0))
	if s := text(); s != "beta-1.txt" {
		t.Errorf("double click selected %q", s)
	}
	mouse(win.WM_LBUTTONDOWN, at(8, 0))
	mouse(win.WM_LBUTTONUP, at(8, 0))
	if s := text(); s != "alpha beta-1.txt (gamma)" {
		t.Errorf("triple click selected %q", s)
	}
	v.clickAt = 0
	release := hold(keyAlt)
	mouse(win.WM_LBUTTONDOWN, at(1, 0))
	mouse(win.WM_MOUSEMOVE, at(4, 2))
	mouse(win.WM_LBUTTONUP, at(4, 2))
	release()
	if s := text(); s != "lph\r\neco\r\nhir" {
		t.Errorf("Alt+drag selected %q", s)
	}

	// mouse reporting takes over, except with Shift
	write("\x1b[?1000h\x1b[?1006h")
	got := sent(a, tb, func() {
		mouse(win.WM_LBUTTONDOWN, at(4, 2))
		mouse(win.WM_LBUTTONUP, at(4, 2))
	})
	if string(got) != "\x1b[<0;5;3M\x1b[<0;5;3m" {
		t.Errorf("mouse report %q", got)
	}
	release = hold(keyShift)
	got = sent(a, tb, func() {
		mouse(win.WM_LBUTTONDOWN, at(4, 2))
		mouse(win.WM_LBUTTONUP, at(4, 2))
	})
	release()
	if len(got) != 0 {
		t.Errorf("Shift+click sent %q", got)
	}
}

// TestTypingWhileSelecting sends a key during a drag: the selection still
// begins where the mouse went down.
func TestTypingWhileSelecting(t *testing.T) {
	_, tb := testApp(t)
	v := tb.view
	v.drawFor(t)
	at := func(col, row int) (int, int) {
		return v.frame.x0 + col*v.cellW + 1, v.frame.y0 + row*v.cellH + v.cellH/2
	}
	x, y := at(2, 3)
	v.mouse(win.WM_LBUTTONDOWN, x, y)
	v.typed()
	x, y = at(8, 3)
	v.mouse(win.WM_MOUSEMOVE, x, y)
	v.mouse(win.WM_LBUTTONUP, x, y)
	if s := v.sel; s.from.line != s.to.line || s.from.col != 2 || s.to.col != 8 {
		t.Errorf("selected %+v", s)
	}
}

func TestWrappedCopy(t *testing.T) {
	tm := term.New(10, 4, term.DefaultOptions())
	tm.Write([]byte("0123456789abc\r\nnext"))
	tm.Resize(20, 4) // the wrapped line becomes one, with padding that must not be copied
	s := selection{from: position{0, 0}, to: position{1, 20}}
	got := s.text(func(l int64) *term.Line { return tm.Line(int(l)) })
	if want := "0123456789abc\r\nnext"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestDragScroll holds the mouse above and then below the window while
// selecting. The mouse stays where it is; the window is moved, far to the
// left of the screen.
func TestDragScroll(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	a.showOff(900, 600)
	feed(tb, strings.Repeat("filler\r\n", 300))
	v.changed()
	a.wait(t, func() bool { return v.bar[0] > 300 && !v.dirty })
	place := func(y int) {
		win.SetWindowPos(a.hwnd, 0, -20000, y, 0, 0, win.SWP_NOSIZE|win.SWP_NOZORDER|win.SWP_NOACTIVATE)
	}
	_, cursor := win.CursorPos()
	x, y := v.middle(2, 5)
	x -= v.cellW / 2
	line, last := v.frame.firstLine+5, v.frame.firstLine+int64(v.frame.shown)-1
	v.mouse(win.WM_LBUTTONDOWN, x, y)
	place(cursor + 300)
	v.mouse(win.WM_MOUSEMOVE, x, -10)
	a.wait(t, func() bool { return v.scroll > 50 })
	if s := v.sel; s.from.line >= line-40 || s.to.line != line || s.to.col != 2 {
		t.Errorf("above the window: selected %v to %v, begun on line %d", s.from, s.to, line)
	}
	place(cursor - 1500)
	a.wait(t, func() bool { return v.scroll == 0 && v.sel.to.line == last })
	if s := v.sel; s.from != (position{line, 2}) {
		t.Errorf("below the window: selected %v to %v, begun on line %d", s.from, s.to, line)
	}
	v.mouse(win.WM_LBUTTONUP, x, y)
	if v.selecting {
		t.Error("still selecting")
	}
	a.settle(100 * time.Millisecond)
	if v.scroll != 0 {
		t.Error("it scrolls on after the button was let go")
	}
}
