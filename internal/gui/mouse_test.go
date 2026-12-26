//go:build windows

package gui

import (
	"slices"
	"strings"
	"testing"

	"bauderick/internal/win"
)

func TestMouseWheel(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	feed(tb, strings.Repeat("filler\r\n", 200))
	v.drawFor(t)
	lines := win.WheelLines()
	wheel := func(delta int) {
		x, y := v.middle(4, 2)
		x, y = win.MapPoint(v.hwnd, 0, x, y)
		v.wndProc(win.WM_MOUSEWHEEL, uintptr(uint16(delta))<<16, pointParam(x, y))
	}
	scrolled := func(when string, want int) {
		t.Helper()
		if v.scroll != want {
			t.Errorf("%s: scrolled back by %d, want %d", when, v.scroll, want)
		}
	}
	wheel(120)
	scrolled("a notch up", lines)
	wheel(-120)
	scrolled("and down", 0)
	wheel(50)
	wheel(50)
	scrolled("most of a notch", 0)
	wheel(50)
	scrolled("the rest of it", lines)
	wheel(-150)
	scrolled("back", 0)

	size := tb.sess.Profile().FontSize
	release := hold(keyCtrl)
	wheel(240)
	release()
	if n := tb.sess.Profile().FontSize; n != size+2 {
		t.Errorf("Ctrl+wheel made the font size %d of %d", n, size)
	}
	scrolled("Ctrl+wheel", 0)
	a.runCommand(cmdZoomReset)
	a.pump()

	feed(tb, "\x1b[?1000h\x1b[?1006h")
	v.drawFor(t)
	got := sent(a, tb, func() {
		wheel(120)
		wheel(-240)
	})
	if string(got) != "\x1b[<64;5;3M\x1b[<65;5;3M\x1b[<65;5;3M" {
		t.Errorf("wheel reports %q", got)
	}
	scrolled("reported", 0)
	release = hold(keyShift)
	got = sent(a, tb, func() { wheel(120) })
	release()
	if len(got) != 0 {
		t.Errorf("Shift+wheel sent %q", got)
	}
	scrolled("Shift+wheel", lines)
}

// menuIDs are the lines of a menu as the test's popup reports them.
func menuIDs(items []menuItem) (ids []int) {
	for _, it := range items {
		ids = append(ids, it.id)
	}
	return ids
}

func TestContextMenus(t *testing.T) {
	_, tb := testApp(t)
	v := tb.view
	check := func(name string, want []menuItem, open func()) {
		t.Helper()
		popped = nil
		if open(); !slices.Equal(popped, menuIDs(want)) {
			t.Errorf("%s: menu %v, want %v", name, popped, menuIDs(want))
		}
	}
	click := func() {
		v.drawFor(t)
		v.wndProc(win.WM_RBUTTONDOWN, 0, pointParam(50, 50))
		v.wndProc(win.WM_RBUTTONUP, 0, pointParam(50, 50))
	}
	key := func() { v.wndProc(win.WM_CONTEXTMENU, uintptr(v.hwnd), ^uintptr(0)) }
	check("terminal", viewMenu, click)
	check("terminal, from the keyboard", viewMenu, key)
	v.setHex(true)
	check("hex", hexMenu, click)
	check("hex, from the keyboard", hexMenu, key)
}

func TestTabMouse(t *testing.T) {
	a, first := testApp(t)
	second := a.openDemo()
	third := a.openDemo()
	mouse := func(msg uint32, tb *tab) {
		t.Helper()
		y := win.ClientRect(a.tabBar).H() / 2
		for x := 0; x < win.ClientRect(a.tabBar).W(); x += 4 {
			if win.TabHit(a.tabBar, x, y) == a.tabIndex(tb) {
				win.SendMessage(a.tabBar, msg, 0, pointParam(x+4, y))
				a.pump()
				return
			}
		}
		t.Fatal("the tab is not on the strip")
	}
	mouse(win.WM_LBUTTONDOWN, first)
	mouse(win.WM_LBUTTONUP, first)
	if a.current != first {
		t.Error("a click did not select the tab")
	}
	mouse(win.WM_RBUTTONUP, second)
	if a.current != second || !slices.Equal(popped, menuIDs(tabMenu)) {
		t.Errorf("a right click did not select the tab and show its menu, but %v", popped)
	}
	mouse(win.WM_MBUTTONUP, third)
	if a.tabIndex(third) >= 0 || len(a.tabs) != 2 || a.current != second {
		t.Errorf("a middle click left %d tabs", len(a.tabs))
	}
	popped = nil
	w := win.ClientRect(a.tabBar).W()
	win.SendMessage(a.tabBar, win.WM_RBUTTONUP, 0, pointParam(w-2, 5))
	win.SendMessage(a.tabBar, win.WM_MBUTTONUP, 0, pointParam(w-2, 5))
	if popped != nil || len(a.tabs) != 2 {
		t.Error("clicks beside the tabs did something")
	}
}
