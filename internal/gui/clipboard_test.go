//go:build windows

package gui

import (
	"testing"

	"bauderick/internal/profile"
	"bauderick/internal/win"
)

func TestCopy(t *testing.T) {
	a, tb := testApp(t)
	clearAll(tb)
	feed(tb, "one\r\ntwo  three  ")
	if ok, _ := a.commands[cmdCopy].state(); ok {
		t.Error("Copy is enabled with nothing selected")
	}
	a.runCommand(cmdSelectAll)
	a.runCommand(cmdCopy)
	if copied != "one\r\ntwo  three" {
		t.Errorf("copied %q", copied)
	}
	if a.message != "Copied 15 characters" {
		t.Errorf("status bar %q", a.message)
	}
}

// TestDeviceCopy has the device put text on the clipboard, which it may do
// only if the session allows it.
func TestDeviceCopy(t *testing.T) {
	a, tb := testApp(t)
	for _, allow := range []bool{false, true} {
		edit(tb, func(p *profile.Profile) { p.AllowClipboard = allow })
		feed(tb, "\x1b]52;c;aGVsbG8=\a")
		a.pump()
		if (copied == "hello") != allow {
			t.Errorf("allowed %v: the clipboard has %q", allow, copied)
		}
	}
}

// TestClipboard uses the system's clipboard.
func TestClipboard(t *testing.T) {
	a, _ := testApp(t)
	borrowClipboard(t, a)
	const text = "a\r\n\u00e9 \U0001f600"
	if err := systemClipboard.set(a.hwnd, text); err != nil {
		t.Fatal(err)
	}
	if s := systemClipboard.get(a.hwnd); s != text || !systemClipboard.has() {
		t.Errorf("the clipboard has %q", s)
	}
}

func TestPaste(t *testing.T) {
	a, tb := testApp(t)
	if ok, _ := a.commands[cmdPaste].state(); ok {
		t.Error("Paste is enabled with nothing to paste")
	}
	copied = "a\r\nb\n\u00e9"
	check := func(when, want string) {
		t.Helper()
		if got := sent(a, tb, func() { a.runCommand(cmdPaste) }); string(got) != want {
			t.Errorf("%s: sent %q, want %q", when, got, want)
		}
	}
	check("UTF-8", "a\rb\r\u00e9")
	edit(tb, func(p *profile.Profile) { p.Charset = "CP437" })
	a.pump()
	check("CP437", "a\rb\r\x82")
	feed(tb, "\x1b[?2004h")
	check("bracketed", "\x1b[200~a\rb\r\x82\x1b[201~")
}

// TestStripKeys checks the keys that act on the text box of a bar rather than
// on the terminal.
func TestStripKeys(t *testing.T) {
	a, tb := testApp(t)
	borrowClipboard(t, a)
	a.runCommand(cmdSendBar)
	box := a.sendBar.edit
	selected := func() uintptr { return win.SendMessage(box, win.EM_GETSEL, 0, 0) }
	win.SetText(box, "hello")
	for name, mod := range map[string]int{"Ctrl+A": keyCtrl, "Ctrl+Shift+A": keyCtrl | keyShift} {
		win.SendMessage(box, win.EM_SETSEL, 0, 0)
		a.key(box, 'A', mod)
		if r := selected(); r != 5<<16 {
			t.Errorf("%s selected %x", name, r)
		}
	}
	got := sent(a, tb, func() {
		a.key(box, 'C', keyCtrl|keyShift)
		if s := win.Clipboard(a.hwnd); s != "hello" {
			t.Errorf("copied %q", s)
		}
		win.SetText(box, "say ")
		win.SendMessage(box, win.EM_SETSEL, 4, 4)
		a.key(box, 'V', keyCtrl|keyShift)
	})
	if s := win.Text(box); s != "say hello" || len(got) != 0 {
		t.Errorf("the box has %q after pasting, sent %q", s, got)
	}
	if tb.view.hasSel() {
		t.Error("text of the terminal was selected")
	}
	a.key(box, win.VK_ESCAPE, 0)
	if win.GetFocus() != tb.view.hwnd {
		t.Error("Esc did not go back to the terminal")
	}
}
