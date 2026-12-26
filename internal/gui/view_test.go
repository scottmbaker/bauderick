//go:build windows

package gui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bauderick/internal/profile"
	"bauderick/internal/win"
)

// TestScrollBack checks that the text in view stays put while output arrives.
func TestScrollBack(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	v.canvas = win.NewCanvas(v.w, v.h)
	out := func(n int) {
		tb.sess.Lock()
		for i := 0; i < n; i++ {
			tb.sess.Term.Write([]byte("filler\r\n"))
		}
		tb.sess.Unlock()
		v.drawTerminal()
	}
	out(200)
	v.scrollBy(-50)
	v.drawTerminal()
	line, first := v.frame.firstLine, v.frame.lines[0].cells[0]
	out(500)
	if v.frame.firstLine != line || v.frame.lines[0].cells[0] != first {
		t.Errorf("the view moved from line %d to %d", line, v.frame.firstLine)
	}
	press(a, tb, 'A', 0)
	v.drawTerminal()
	if v.scroll != 0 {
		t.Errorf("still scrolled back by %d after typing", v.scroll)
	}
}

// TestNarrowWide makes the window narrow and wide again, by its frame and by
// the zoom, and checks that no text is lost, in view or scrolled away.
func TestNarrowWide(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	feed(tb, "\x1b[2J\x1b[H")
	v.clearScrollback()
	var want strings.Builder
	for i := 0; i < 60; i++ {
		s := fmt.Sprintf("%02d %s end", i, strings.Repeat(string(rune('a'+i%26)), 70))
		want.WriteString(s + "\r\n")
		feed(tb, s+"\r\n")
	}
	check := func(when string) {
		t.Helper()
		if got := screenText(tb, true); got != want.String() {
			t.Errorf("%s the text is\n%s", when, got)
		}
		v.drawFor(t)
		if v.scroll < 0 || v.scroll > v.bar[0]-v.bar[1] {
			t.Errorf("%s: scrolled back by %d of %d", when, v.scroll, v.bar[0]-v.bar[1])
		}
	}
	cols := func() int { tb.sess.Lock(); defer tb.sess.Unlock(); c, _ := tb.sess.Term.Size(); return c }
	r, full := win.WindowRect(a.hwnd), cols()
	check("at first")
	v.scrollBy(-1000)
	v.drawFor(t)
	v.selectAll()
	win.MoveWindow(a.hwnd, 0, 0, r.W()/3, r.H())
	a.wait(t, func() bool { return cols() < 60 })
	check("narrow")
	if v.hasSel() {
		t.Error("the selection outlived the new wrapping")
	}
	win.MoveWindow(a.hwnd, 0, 0, r.W(), r.H())
	a.wait(t, func() bool { return cols() == full })
	check("wide again")
	for i := 0; i < 12; i++ {
		a.runCommand(cmdZoomIn)
		a.pump()
	}
	if cols() >= 78 {
		t.Fatalf("zoomed in there still are %d columns", cols())
	}
	check("zoomed in")
	a.runCommand(cmdZoomReset)
	a.pump()
	check("zoomed back")

	// a change of height alone keeps the selection
	v.sel = selection{from: position{int64(tb.sess.Term.Pushed()), 0}, to: position{int64(tb.sess.Term.Pushed()), 5}}
	win.MoveWindow(a.hwnd, 0, 0, r.W(), r.H()-60)
	a.settle(150 * time.Millisecond)
	if !v.hasSel() {
		t.Error("a change of height dropped the selection")
	}
}

func TestWideGrid(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	edit(tb, func(p *profile.Profile) { p.FitWindow, p.Cols, p.Rows = false, 300, 10 })
	a.showOff(900, 600)
	a.wait(t, func() bool { return v.hbar.on })
	feed(tb, "\x1b[2J\x1b[H"+strings.Repeat("0123456789", 30))
	v.changed()
	a.wait(t, func() bool { return v.hpos > 0 }) // follows the cursor
	if x := v.frame.x0 + v.frame.curX*v.cellW; x < 0 || x+v.cellW > v.w {
		t.Errorf("the cursor is at %d of %d", x, v.w)
	}
	v.hscroll(win.SB_TOP)
	a.settle(50 * time.Millisecond)
	if v.hpos != 0 {
		t.Errorf("scrolled to column %d", v.hpos)
	}
	h := v.h
	edit(tb, func(p *profile.Profile) { p.FitWindow = true })
	a.wait(t, func() bool { return !v.hbar.on && v.h > h })
}

// TestDPI moves the window to a 150% monitor and back.
func TestDPI(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	from, w, h, bar := a.dpi, v.cellW, v.cellH, a.signals.height()
	to := func(dpi int) {
		r := win.WindowRect(a.hwnd)
		r.Right, r.Bottom = r.Left+int32(r.W()*dpi/a.dpi), r.Top+int32(r.H()*dpi/a.dpi)
		a.wndProc(a.hwnd, win.WM_DPICHANGED, uintptr(dpi|dpi<<16), uintptr(unsafe.Pointer(&r))) // Windows drops it if sent
		a.wait(t, func() bool {
			v.drawFor(t)
			c, _ := v.gridSize()
			return v.frame.cols == c
		})
	}
	to(from * 3 / 2)
	if v.cellW < w*5/4 || v.cellH < h*5/4 || a.signals.height() < bar*5/4 {
		t.Errorf("cell %dx%d, bar %d at 150%%; were %dx%d, %d", v.cellW, v.cellH, a.signals.height(), w, h, bar)
	}
	if dir := shots; dir != "" {
		savePNG(t, v.canvas, v.w, v.h, filepath.Join(dir, "dpi-view.png"))
		a.signals.refresh()
		a.signals.draw()
		savePNG(t, a.signals.canvas, a.signals.canvas.W, a.signals.canvas.H, filepath.Join(dir, "dpi-bar.png"))
	}
	to(from)
	if v.cellW != w || v.cellH != h {
		t.Errorf("cell %dx%d after going back, was %dx%d", v.cellW, v.cellH, w, h)
	}
}

func TestHighlights(t *testing.T) {
	a, tb := testApp(t)
	edit(tb, func(p *profile.Profile) {
		p.Highlights = []profile.Highlight{{Pattern: "FAIL", MatchCase: true, Color: 0x112233}, {Pattern: `f\w+`, Regex: true, Color: 0x445566}, {Pattern: "(", Regex: true}}
	})
	a.pump()
	v := tb.view
	feed(tb, "\x1b[2J\x1b[H漢 FAIL fail ok")
	v.drawFor(t)
	cells := v.frame.lines[0].cells
	looks := make([]look, len(cells))
	v.mark(cells, looks)
	for x, want := range map[int]uint32{0: 0, 2: 0, 3: 0x112233, 6: 0x112233, 7: 0, 8: 0x445566, 11: 0x445566, 13: 0} {
		if looks[x].fg != want {
			t.Errorf("column %d is %06x, want %06x", x, looks[x].fg, want)
		}
	}
	if len(v.marks) != 2 {
		t.Error("a broken pattern was kept")
	}
}

// TestFlood checks that the window answers while 20,000 lines come in, also
// with a dialog open.
func TestFlood(t *testing.T) {
	a, tb := testApp(t)
	a.showOff(1000, 700)
	a.settle(100 * time.Millisecond)
	rx := tb.sess.Status().RX
	var worst time.Duration
	pump := func() {
		start := time.Now()
		a.pump()
		worst = max(worst, time.Since(start))
	}
	tb.sess.Send([]byte("lines 20000\r"))
	begin := time.Now()
	a.dialog(func() { a.optionsDialog(tb, "") }, func(d *win.Dlg) { pump(); d.End(0) })
	opened := time.Since(begin)
	for time.Since(begin) < 20*time.Second && tb.sess.Status().RX < rx+20000*60 {
		pump()
		time.Sleep(time.Millisecond)
	}
	a.wait(t, func() bool { return strings.Contains(screen(tb), "20000") })
	t.Logf("20,000 lines in %v, longest pause %v, options opened and closed in %v", time.Since(begin), worst, opened)
	// normally well under 0.3 s; the rest is for a machine that is busy
	if worst > 3*time.Second {
		t.Errorf("the window did not answer for %v", worst)
	}
}

func TestVisualBell(t *testing.T) {
	a, tb := testApp(t)
	edit(tb, func(p *profile.Profile) { p.AudibleBell, p.VisualBell = false, true })
	a.pump()
	feed(tb, "\a")
	a.wait(t, func() bool { return tb.view.flash })
	a.wait(t, func() bool { return !tb.view.flash })
}

func TestScrollBar(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	feed(tb, strings.Repeat("filler\r\n", 200))
	v.drawFor(t)
	total, page := v.bar[0], v.bar[1]
	last := total - page
	for _, step := range []struct {
		name string
		code uintptr
		pos  int
	}{
		{"line up", win.SB_LINEUP, last - 1},
		{"page up", win.SB_PAGEUP, last - page},
		{"line down", win.SB_LINEDOWN, last - page + 1},
		{"top", win.SB_TOP, 0},
		{"line up at the top", win.SB_LINEUP, 0},
		{"page down", win.SB_PAGEDOWN, page - 1},
		{"bottom", win.SB_BOTTOM, last},
		{"line down at the bottom", win.SB_LINEDOWN, last},
	} {
		win.SendMessage(v.hwnd, win.WM_VSCROLL, step.code, 0)
		v.drawFor(t)
		if v.bar != [3]int{total, page, step.pos} || v.scroll != last-step.pos {
			t.Errorf("%s: bar %v, scrolled back by %d, want position %d of %d", step.name, v.bar, v.scroll, step.pos, last)
		}
	}

	// sideways, with a grid wider than the window
	edit(tb, func(p *profile.Profile) { p.FitWindow, p.Cols, p.Rows = false, 300, 10 })
	a.pump()
	clearAll(tb)
	v.drawFor(t)
	v.updateHBar()
	page = v.hpage()
	last = 300 - page
	for _, step := range []struct {
		name string
		code uintptr
		pos  int
	}{
		{"line right", win.SB_LINEDOWN, 1},
		{"page right", win.SB_PAGEDOWN, page},
		{"line left", win.SB_LINEUP, page - 1},
		{"page left", win.SB_PAGEUP, 0},
		{"line left at the edge", win.SB_LINEUP, 0},
		{"right edge", win.SB_BOTTOM, last},
		{"page right at the edge", win.SB_PAGEDOWN, last},
		{"left edge", win.SB_TOP, 0},
	} {
		win.SendMessage(v.hwnd, win.WM_HSCROLL, step.code, 0)
		v.drawFor(t)
		if v.hpos != step.pos || v.hbar != (hbar{true, 300, page, step.pos}) {
			t.Errorf("%s: at column %d, bar %+v, want %d", step.name, v.hpos, v.hbar, step.pos)
		}
	}
}

func TestClearAndReset(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	state := func() (x, y, mouse, kept int, visible bool) {
		tb.sess.Lock()
		defer tb.sess.Unlock()
		x, y, visible = tb.sess.Term.Cursor()
		return x, y, tb.sess.Term.MouseMode(), tb.sess.Term.ScrollbackLen(), visible
	}
	prepare := func() {
		clearAll(tb)
		feed(tb, strings.Repeat("filler\r\n", 100)+"\x1b[?1000h\x1b[?25ltext")
		v.drawFor(t)
		v.selectAll()
		v.scrollBy(-10)
	}
	prepare()
	_, _, _, before, _ := state()
	a.runCommand(cmdClearScreen)
	x, y, mouse, kept, visible := state()
	if s := screenText(tb, false); s != "\r\n" || x != 0 || y != 0 || v.hasSel() {
		t.Errorf("Clear Screen: cursor at %d, %d, selection %v, text %q", x, y, v.hasSel(), s)
	}
	if kept != before || mouse != 1000 || visible {
		t.Errorf("Clear Screen changed more: %d lines of %d kept, mouse mode %d, cursor shown %v", kept, before, mouse, visible)
	}

	prepare()
	a.runCommand(cmdResetTerminal)
	x, y, mouse, _, visible = state()
	if s := screenText(tb, false); s != "\r\n" || x != 0 || y != 0 || v.hasSel() || v.scroll != 0 {
		t.Errorf("Reset: cursor at %d, %d, selection %v, scrolled back by %d, text %q", x, y, v.hasSel(), v.scroll, s)
	}
	if mouse != 0 || !visible {
		t.Errorf("Reset: mouse mode %d, cursor shown %v", mouse, visible)
	}
}

func TestShowControls(t *testing.T) {
	a, tb := testApp(t)
	on := func() bool { _, checked := a.commands[cmdShowControls].state(); return checked }
	show := func(want string) {
		t.Helper()
		a.runCommand(cmdClearScreen)
		feed(tb, "a\tb")
		if s := screenText(tb, false); s != want+"\r\n" {
			t.Errorf("on %v: %q, want %q", on(), s, want)
		}
	}
	// it changes what is received from then on, not the cells already there
	toggle := func() {
		t.Helper()
		a.runCommand(cmdSelectAll)
		before := tb.view.selText()
		a.runCommand(cmdShowControls)
		if s := tb.view.selText(); s != before || !tb.view.hasSel() {
			t.Errorf("%q was selected, and now %q", before, s)
		}
	}
	show("a       b")
	toggle()
	if !on() {
		t.Error("not marked in the menu")
	}
	show("a\u2409b")
	toggle()
	show("a       b")
}
