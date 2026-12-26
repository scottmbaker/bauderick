//go:build windows

package gui

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/win"
)

func TestFind(t *testing.T) {
	a, tb := testApp(t)
	edit(tb, func(p *profile.Profile) { p.FitWindow, p.Cols, p.Rows = false, 20, 10 })
	a.pump()
	feed(tb, "\x1b[2J\x1b[H")
	tb.view.clearScrollback()
	// a match cut in two by the line end, with a wide character before it
	feed(tb, "first Needle\r\n漢字漢字漢字漢xneedle tail\r\n")
	for i := 0; i < 5000; i++ {
		feed(tb, "hay\r\n")
	}
	feed(tb, "NEEDLE last\r\n")
	a.runCommand(cmdFind)
	b := a.find
	win.SetText(b.edit, "needle")
	v := tb.view
	step := func(shift int, want string, wrapped bool) {
		t.Helper()
		a.key(b.edit, win.VK_F1+2, shift)
		if got := v.selText(); got != want {
			t.Errorf("found %q at %v, want %q", got, v.sel.from, want)
		}
		if got := strings.HasPrefix(win.Text(b.msg), "Continued"); got != wrapped {
			t.Errorf("message %q", win.Text(b.msg))
		}
		v.drawFor(t)
		if l := v.sel.from.line - v.frame.firstLine; l < 0 || l >= int64(v.frame.shown) {
			t.Errorf("the match is on row %d of %d", l, v.frame.shown)
		}
	}
	step(0, "NEEDLE", false)
	step(0, "Needle", true)
	step(0, "needle", false)
	if v.sel.from.line == v.sel.to.line {
		t.Error("the match was meant to go over a line end")
	}
	step(0, "NEEDLE", false)
	step(keyShift, "needle", false)
	step(keyShift, "Needle", false)
	step(keyShift, "NEEDLE", true)
	win.SendMessage(b.cs, win.BM_SETCHECK, 1, 0)
	b.changed()
	step(0, "needle", true)
	step(0, "needle", true)
	win.SetText(b.edit, `[A-Z]{6} l\w+`)
	a.key(b.edit, win.VK_RETURN, 0)
	if s := win.Text(b.msg); s != "Not found" {
		t.Errorf("message %q", s)
	}
	win.SendMessage(b.rx, win.BM_SETCHECK, 1, 0)
	b.changed()
	step(0, "NEEDLE last", false)
	win.SetText(b.edit, `(`)
	if s := win.Text(b.msg); !strings.Contains(s, "missing") {
		t.Errorf("message for a bad expression %q", s)
	}
	a.key(b.edit, win.VK_ESCAPE, 0)
	if b.open || v.found != nil {
		t.Error("Esc left the find bar open")
	}
	if got := sent(a, tb, func() { press(a, tb, win.VK_F1+2, 0) }); string(got) != "\x1bOR" {
		t.Errorf("F3 sent %q with the bar closed", got)
	}
}

// TestFindNewTab opens a tab while the find bar is open.
func TestFindNewTab(t *testing.T) {
	a, _ := testApp(t)
	a.find.show(true)
	win.SetText(a.find.edit, "demo")
	a.pump()
	if tb := a.openDemo(); tb.view.found == nil {
		t.Error("the matches in the new tab are not marked")
	}
}

// TestFindFocus changes an option of the find bar: typing goes on in its text
// box.
func TestFindFocus(t *testing.T) {
	a, _ := testApp(t)
	a.find.show(true)
	win.SetFocus(a.find.rx)
	a.find.command(idFindRegex, win.BN_CLICKED)
	if win.GetFocus() != a.find.edit {
		t.Error("the find bar does not go back to its text box")
	}
}

// TestFindDuringOutput has a match arrive while a long search is under way.
func TestFindDuringOutput(t *testing.T) {
	a, tb := testApp(t)
	edit(tb, func(p *profile.Profile) { p.Scrollback = 20 * searchRows })
	a.pump()
	clearAll(tb)
	feed(tb, strings.Repeat("hay\r\n", 10*searchRows))
	v := tb.view
	v.drawFor(t)
	v.scrollBy(-v.bar[0])
	needle, done := regexp.MustCompile("needle"), make(chan bool)
	tb.sess.Lock()
	go func() {
		// the search takes the lock first, and one that has been waited for
		// this long is handed over at the next chance
		straw := strings.Repeat("straw\r\n", 100)
		feed(tb, straw+"needle\r\n"+straw)
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	tb.sess.Unlock()
	found, wrapped := v.find(needle, 1)
	<-done
	if !found || wrapped || v.selText() != "needle" {
		t.Errorf("found %v, wrapped %v, selected %q", found, wrapped, v.selText())
	}
	v.drawFor(t)
	if l := v.sel.from.line - v.frame.firstLine; l < 0 || l >= int64(v.frame.shown) {
		t.Errorf("the match is on row %d of %d", l, v.frame.shown)
	}
}
