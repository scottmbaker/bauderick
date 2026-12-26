//go:build windows

package gui

import (
	"strings"
	"testing"

	"bauderick/internal/win"
)

// TestMenus checks that every line of every menu does something, and that
// no shortcut is given twice.
func TestMenus(t *testing.T) {
	a, _ := testApp(t)
	var walk func(items []menuItem)
	walk = func(items []menuItem) {
		seen := map[string]bool{}
		for _, it := range items {
			if it.list != nil {
				walk(it.list(a))
			} else if it.sub != nil {
				walk(it.sub)
			} else if it.id != 0 && it.id != cmdNone && a.commands[it.id] == nil {
				t.Errorf("%q does nothing", it.text)
			}
			if _, m, ok := strings.Cut(strings.ReplaceAll(it.text, "&&", ""), "&"); ok {
				k := strings.ToLower(m[:1])
				if seen[k] {
					t.Errorf("Alt+%s is there twice: %q", k, it.text)
				}
				seen[k] = true
			}
		}
	}
	walk(menuBar())
	walk(tabMenu)
	walk(viewMenu)
	walk(hexMenu)
	keys := map[string]bool{}
	for _, r := range shortcutRows() {
		if keys[r[0]] || r[1] == "" {
			t.Errorf("key %q for %q", r[0], r[1])
		}
		keys[r[0]] = true
	}
}

// TestToolbarStart checks that the buttons are grey while no session is open.
func TestToolbarStart(t *testing.T) {
	a, tb := testApp(t)
	enabled := func(b *toolBar, cmd int) bool {
		return win.SendMessage(b.hwnd, win.TB_ISBUTTONENABLED, uintptr(cmd), 0) != 0
	}
	if enabled(a.toolbar, cmdCopy) || !enabled(a.toolbar, cmdFind) {
		t.Error("Copy is enabled with nothing selected, or Find is not")
	}
	a.closeTab(tb)
	// a tool bar of its own, as at the start of the program
	b := newToolBar(a)
	defer win.DestroyWindow(b.hwnd)
	b.refresh()
	for _, cmd := range []int{cmdToggleConnect, cmdCopy, cmdPaste, cmdFind, cmdToggleLog, cmdSendFile, cmdRunScript, cmdOptions} {
		if enabled(b, cmd) {
			t.Errorf("button %d is enabled without a session", cmd)
		}
	}
	if !enabled(b, cmdNewSession) || !enabled(b, cmdSessions) {
		t.Error("New Session is not enabled")
	}
}
