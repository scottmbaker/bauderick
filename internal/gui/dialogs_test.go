//go:build windows

package gui

import (
	"strings"
	"testing"
	"time"

	"bauderick"
	"bauderick/internal/profile"
	"bauderick/internal/win"
)

// TestDialogKeys checks Tab order and that Enter and Esc work in dialogs.
func TestDialogKeys(t *testing.T) {
	a, tb := testApp(t)
	for name, open := range map[string]func(){
		"New Session": a.newSessionDialog, "Sessions": a.sessionsDialog, "Options": func() { a.optionsDialog(tb, "") },
		"Save":   func() { saveDialog(a.hwnd, "Save?", true) },
		"Global": a.globalOptionsDialog, "Log": func() { a.logDialog(tb) }, "Macro": func() { macroDialog(a.hwnd, &profile.Macro{}) },
		"Keyword": func() { keywordDialog(a, a.hwnd, &profile.Highlight{}) }, "Shortcuts": a.shortcutsDialog,
	} {
		a.dialog(open, func(d *win.Dlg) {
			// from the first control, Tab has to come round to it again
			first := win.GetFocus()
			n := 0
			for ; n < 60; n++ {
				win.DialogKeys(d.Hwnd, &win.MSG{Hwnd: win.GetFocus(), Message: win.WM_KEYDOWN, WParam: win.VK_TAB})
				if win.GetFocus() == first {
					break
				}
			}
			if first == 0 || n >= 60 || n == 0 && name != "Shortcuts" {
				t.Errorf("%s: focus %x, %d steps round", name, first, n)
			}
			def := int(win.SendMessage(d.Hwnd, win.DM_GETDEFID, 0, 0))
			if def>>16 != win.DC_HASDEFID {
				t.Errorf("%s has no default button", name)
			}
			win.DialogKeys(d.Hwnd, &win.MSG{Hwnd: win.GetFocus(), Message: win.WM_KEYDOWN, WParam: win.VK_ESCAPE})
			a.post(func() { // Esc is posted, so look later
				if x := win.ActiveDialog(); x == d {
					t.Errorf("%s: Esc does not close it", name)
					d.End(0)
				}
			})
		})
	}
}

// TestDialogMnemonics looks for letters that are used twice in a dialog,
// the page and the frame of the options taken together.
func TestDialogMnemonics(t *testing.T) {
	a, tb := testApp(t)
	tb.profile = "Demo"
	check := func(name string, hs ...win.HWND) {
		seen := map[string]string{}
		for _, h := range hs {
			_, m, ok := strings.Cut(strings.ReplaceAll(win.Text(h), "&&", ""), "&")
			if !ok || m == "" {
				continue
			}
			k := strings.ToLower(m[:1])
			if seen[k] != "" {
				t.Errorf("%s: Alt+%s is both %q and %q", name, k, seen[k], win.Text(h))
			}
			seen[k] = win.Text(h)
		}
	}
	// texts of edits are not labels
	controls := func(d *win.Dlg, items []win.Item) (out []win.HWND) {
		for h := win.HWND(0); ; {
			if h = win.NextChild(d.Hwnd, h); h == 0 {
				return out
			}
			for _, it := range items {
				if it.Class != win.WC_EDIT && it.Text != "" && it.Text == win.Text(h) {
					out = append(out, h)
					break
				}
			}
		}
	}
	for name, open := range map[string]func(){
		"New Session": a.newSessionDialog, "Sessions": a.sessionsDialog, "Global": a.globalOptionsDialog,
		"Save": func() { saveDialog(a.hwnd, "Save?", true) },
		"Log":  func() { a.logDialog(tb) }, "Macro": func() { macroDialog(a.hwnd, &profile.Macro{}) },
		"Keyword": func() { keywordDialog(a, a.hwnd, &profile.Highlight{}) },
	} {
		a.dialog(open, func(d *win.Dlg) {
			check(name, controls(d, d.Template().Items)...)
			d.End(0)
		})
	}
	a.sendDialog()
	check("Send", controls(a.sendDlg, a.sendDlg.Template().Items)...)
	a.sendDlg.End(0)
	a.dialog(func() { a.optionsDialog(tb, "") }, func(d *win.Dlg) {
		for _, g := range a.options.pages {
			win.TreeSelect(d.Item(idOptTree), g.item)
			check(g.name, append(controls(d, d.Template().Items), controls(g.d, g.t.Items)...)...)
		}
		d.End(0)
	})
}

// TestHandles opens and closes every dialog 20 times and counts handles.
func TestHandles(t *testing.T) {
	a, tb := testApp(t)
	p := profile.Default()
	p.Name, p.Highlights = "x", profile.HighlightPresets()
	a.store.Save(p)
	cancel := func(d *win.Dlg) { a.pump(); d.End(win.IDCANCEL) }
	dialogs := map[string]func(){
		"New Session":  func() { a.dialog(a.newSessionDialog, cancel) },
		"Sessions":     func() { a.dialog(a.sessionsDialog, cancel) },
		"Options":      func() { a.dialog(func() { a.optionsDialog(tb, pageAppearance) }, cancel) },
		"Global":       func() { a.dialog(a.globalOptionsDialog, cancel) },
		"Log":          func() { a.dialog(func() { a.logDialog(tb) }, cancel) },
		"Macro":        func() { a.dialog(func() { macroDialog(a.hwnd, &profile.Macro{}) }, cancel) },
		"Keyword":      func() { a.dialog(func() { keywordDialog(a, a.hwnd, &profile.Highlight{}) }, cancel) },
		"Shortcuts":    func() { a.dialog(a.shortcutsDialog, cancel) },
		"Reference":    func() { a.dialog(a.scriptReference, cancel) },
		"Options list": func() { a.dialog(a.commandLineDialog, cancel) },
		"About":        func() { a.dialog(a.aboutDialog, cancel) },
		"Pulse":        func() { a.dialog(func() { a.pulseWidthDialog(tb) }, cancel) },
		"Send":         func() { a.sendDialog(); a.pump(); a.sendDlg.End(0) },
		"a tab": func() {
			x := a.openDemo()
			a.showConsole(true)
			a.settle(60 * time.Millisecond)
			a.closeTab(x)
			a.closing.Wait()
		},
		"the macrobar": func() { a.macros.refresh(true) },
	}
	for name, f := range dialogs {
		f() // what is made once and kept does not count
		f()
		g0, u0 := win.Resources()
		for i := 0; i < 20; i++ {
			f()
			a.pump()
		}
		g1, u1 := win.Resources()
		t.Logf("%-14s GDI %d to %d, USER %d to %d", name, g0, g1, u0, u1)
		if g1 > g0+5 || u1 > u0+15 { // the rich edit keeps a few until about 50 were made
			t.Errorf("%s leaks handles", name)
		}
	}
}

// TestAbout checks that Help > About shows the version from the VERSION file.
func TestAbout(t *testing.T) {
	a, _ := testApp(t)
	var got string
	a.dialog(func() { win.SendMessage(a.hwnd, win.WM_COMMAND, cmdAbout, 0) }, func(d *win.Dlg) {
		got = d.Text(idAboutTitle)
		d.End(win.IDOK)
	})
	if want := "Bauderick " + bauderick.Version; got != want {
		t.Errorf("About shows %q, want %q", got, want)
	}
}
