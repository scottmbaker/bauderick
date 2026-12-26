//go:build windows

package gui

import (
	"strings"
	"testing"

	"bauderick/internal/profile"
	"bauderick/internal/session"
	"bauderick/internal/win"
)

func TestTabs(t *testing.T) {
	a, first := testApp(t)
	second := a.openDemo()
	if a.current != second || len(a.tabs) != 2 {
		t.Fatal("the new tab is not current")
	}
	a.runCommand(cmdNextTab)
	if a.current != first {
		t.Error("Next Tab did not go round to the first")
	}
	a.runCommand(cmdDisconnect)
	a.wait(t, func() bool { return first.sess.Status().State == session.Disconnected && first.mark == 0 })
	a.runCommand(cmdReconnect)
	a.wait(t, func() bool { return first.mark == 2 })
	a.closeTab(first)
	if a.current != second {
		t.Error("closing a tab did not show the other")
	}
	a.closeTab(second)
	a.pump()
	if a.current != nil || len(a.tabs) != 0 {
		t.Error("tabs left after closing all")
	}
}

// TestCloseAsk checks the question before a connected session is closed.
func TestCloseAsk(t *testing.T) {
	a, demo := testApp(t)
	tb, _ := a.listener(t, profile.TypeTCP)
	answers.yes = false
	a.runCommand(cmdCloseTab)
	a.runCommand(cmdCloseOthers) // the demo goes without a question
	if a.tabIndex(tb) < 0 || a.tabIndex(demo) >= 0 || len(said) != 1 {
		t.Errorf("%d tabs, said %q", len(a.tabs), said)
	}
	if a.mayExit() {
		t.Error("the window would close without consent")
	}
	a.settings.ConfirmClose = false
	if !a.mayExit() {
		t.Error("asked although turned off")
	}
}

func TestDuplicateTab(t *testing.T) {
	a, _ := testApp(t)
	tb, _ := a.listener(t, profile.TypeTCP)
	a.runCommand(cmdDuplicateTab)
	if len(a.tabs) != 3 || a.current == tb || a.current.name != "Net" {
		t.Error("not duplicated")
	}
}

// TestCloseUnsaved closes tabs and the window with settings that are not saved.
func TestCloseUnsaved(t *testing.T) {
	a, _ := testApp(t)
	size := func(name string) int { p, _ := a.store.Load(name); return p.FontSize }
	open := func(name string) *tab {
		p := profile.Default()
		p.Name, p.Type = name, profile.TypeDemo
		a.store.Save(p)
		tb := a.openProfile(name, true)
		a.runCommand(cmdZoomIn)
		return tb
	}
	one := open("One")
	answers.save = win.IDCANCEL
	a.runCommand(cmdCloseTab)
	if a.tabIndex(one) < 0 || len(said) != 1 || said[0] != `Save the changed settings to the session "One" before closing it?` {
		t.Errorf("%d tabs, said %q", len(a.tabs), said)
	}
	answers.save = win.IDNO
	a.runCommand(cmdCloseTab)
	if a.tabIndex(one) >= 0 || size("One") != 11 {
		t.Errorf("Don't Save: %d tabs, size %d", len(a.tabs), size("One"))
	}
	open("One")
	answers.save = win.IDYES
	a.runCommand(cmdCloseTab)
	if len(a.tabs) != 1 || size("One") != 12 {
		t.Errorf("Save: %d tabs, size %d", len(a.tabs), size("One"))
	}

	// the window, with several of them: one question
	open("One")
	open("Two")
	said, answers.save = nil, win.IDCANCEL
	if a.mayExit() || len(said) != 1 || !strings.HasSuffix(said[0], "One\nTwo") {
		t.Errorf("exit cancelled: said %q", said)
	}
	if size("Two") != 11 {
		t.Error("saved although cancelled")
	}
	answers.save = win.IDNO
	if !a.mayExit() || size("Two") != 11 {
		t.Error("exit without saving")
	}
	answers.save = win.IDYES
	if !a.mayExit() || size("One") != 12 || size("Two") != 12 {
		t.Errorf("exit with saving: sizes %d, %d", size("One"), size("Two"))
	}
	said = nil
	if !a.mayExit() || len(said) != 0 {
		t.Errorf("asked with nothing to save: %q", said)
	}
	// connected as well: still one question
	tb, _ := a.listener(t, profile.TypeTCP)
	a.saveTab(tb, "Net")
	a.runCommand(cmdZoomIn)
	said, answers.save = nil, win.IDCANCEL
	if a.askClose(tb) || len(said) != 1 || !strings.HasPrefix(said[0], "Net is connected.\n\nSave ") {
		t.Errorf("connected and changed: said %q", said)
	}
	a.settings.ConfirmClose, said = false, nil
	if !a.askClose(tb) || len(said) != 0 {
		t.Errorf("asked although turned off: %q", said)
	}

	// the real dialog
	for id, want := range map[int]int{win.IDYES: win.IDYES, win.IDNO: win.IDNO, win.IDCANCEL: win.IDCANCEL} {
		got := 0
		a.dialog(func() { got = saveDialog(a.hwnd, "Save?", id == win.IDYES) }, func(d *win.Dlg) { click(d, id) })
		if got != want {
			t.Errorf("button %d gave %d", id, got)
		}
	}
}
