//go:build windows

package gui

import (
	"slices"
	"testing"

	"bauderick/internal/profile"
	"bauderick/internal/win"
	"golang.org/x/sys/windows"
)

// TestWindowPlace saves where the window is and reads it back.
func TestWindowPlace(t *testing.T) {
	a := startApp(t, &profile.Store{Dir: t.TempDir()})
	if _, known := startPlace(&a.settings); known {
		t.Error("a position is known before one was saved")
	}
	save := func(r win.RECT) profile.App {
		win.SetPlacement(a.hwnd, win.WINDOWPLACEMENT{ShowCmd: win.SW_HIDE, Normal: r})
		a.saveSettings()
		return a.store.LoadApp()
	}
	r := win.Rect(120, 80, 910, 620)
	s := save(r)
	if p, known := startPlace(&s); !known || p.Normal != r || p.ShowCmd != win.SW_SHOWNORMAL {
		t.Errorf("place %+v, known %v", p, known)
	}
	s.RestoreWindow = false
	if _, known := startPlace(&s); known {
		t.Error("the position is used although that is turned off")
	}
	// the two numbers that stand for "never saved" can also be a real place
	s = save(win.Rect(-1, -1, 910, 620))
	if p, known := startPlace(&s); !known || p.Normal != win.Rect(0, -1, 910, 620) {
		t.Errorf("at -1, -1: place %+v, known %v", p, known)
	}

	save(r)
	maximize(a.hwnd)
	a.saveSettings()
	s = a.store.LoadApp()
	if p, known := startPlace(&s); !known || p.Normal != r || p.ShowCmd != win.SW_SHOWMAXIMIZED {
		t.Errorf("maximised: place %+v, known %v", p, known)
	}
	s.RestoreWindow = false
	if p, _ := startPlace(&s); p.ShowCmd != win.SW_SHOWNORMAL {
		t.Error("maximised again although that is turned off")
	}
}

// maximize gives a hidden window the style of a maximised one. ShowWindow
// would put it on the screen.
func maximize(h win.HWND) {
	const wsMaximize = 0x01000000
	style := ^uintptr(15) // GWL_STYLE
	user32 := windows.NewLazySystemDLL("user32.dll")
	old, _, _ := user32.NewProc("GetWindowLongPtrW").Call(uintptr(h), style)
	user32.NewProc("SetWindowLongPtrW").Call(uintptr(h), style, old|wsMaximize)
}

// TestSettingsKept closes the window and opens another with the same store.
func TestSettingsKept(t *testing.T) {
	bars := func(a *App) []bool {
		return []bool{a.panes[0].visible(), a.panes[1].visible(), a.panes[2].visible(), a.panes[3].visible(), a.panes[4].visible(),
			a.settings.ShowToolbar, a.settings.ShowStatus}
	}
	want := []bool{false, true, true, true, false, false, false} // find, console, macros, send, signals, tool bar, status bar

	a, _ := testApp(t)
	for _, cmd := range []int{cmdConsole, cmdMacroBar, cmdSendBar, cmdSignalBar, cmdToolbar, cmdStatusBar} {
		a.runCommand(cmd)
	}
	if got := bars(a); !slices.Equal(got, want) {
		t.Fatalf("bars %v, want %v", got, want)
	}
	for _, s := range []string{"first", "second"} {
		win.SetText(a.sendBar.edit, s)
		a.key(a.sendBar.edit, win.VK_RETURN, 0)
	}
	a.runCommand(cmdFind)
	win.SetText(a.find.edit, "sixel")
	a.find.find(1)
	win.PostMessage(a.hwnd, win.WM_CLOSE, 0, 0)
	a.pump()
	if len(a.tabs) != 0 || len(said) != 0 {
		t.Fatalf("the window did not close; said %q", said)
	}

	b := startApp(t, a.store)
	b.openDemo()
	if got := bars(b); !slices.Equal(got, want) {
		t.Errorf("bars %v after opening again, want %v", got, want)
	}
	recall := func(box win.HWND, want ...string) {
		t.Helper()
		for _, s := range want {
			b.key(box, win.VK_UP, 0)
			if got := win.Text(box); got != s {
				t.Errorf("history has %q, want %q", got, s)
			}
		}
	}
	recall(b.sendBar.edit, "second", "first")
	b.runCommand(cmdFind)
	recall(b.find.edit, "sixel")
}
