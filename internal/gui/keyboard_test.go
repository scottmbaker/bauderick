//go:build windows

package gui

import (
	"strings"
	"testing"

	"bauderick/internal/win"
)

func TestKeyboard(t *testing.T) {
	a, tb := testApp(t)
	check := func(name string, vk, mod int, want string) {
		t.Helper()
		if got := sent(a, tb, func() { press(a, tb, vk, mod) }); string(got) != want {
			t.Errorf("%s sent %q, want %q", name, got, want)
		}
	}
	check("a", 'A', 0, "a")
	check("Shift+a", 'A', keyShift, "A")
	check("Ctrl+C", 'C', keyCtrl, "\x03")
	check("Ctrl+Z", 'Z', keyCtrl, "\x1a")
	check("Ctrl+Space", win.VK_SPACE, keyCtrl, "\x00")
	check("Ctrl+2", '2', keyCtrl, "\x00")
	check("Ctrl+[", 0xdb, keyCtrl, "\x1b")
	check("Ctrl+\\", 0xdc, keyCtrl, "\x1c")
	check("Ctrl+]", 0xdd, keyCtrl, "\x1d")
	check("Ctrl+^", '6', keyCtrl|keyShift, "\x1e")
	check("Ctrl+_", win.VK_OEM_MINUS, keyCtrl|keyShift, "\x1f")
	check("Alt+x", 'X', keyAlt, "\x1bx")
	check("Enter", win.VK_RETURN, 0, "\r")
	check("keypad Enter", win.VK_RETURN, keyExtended, "\r")
	check("Backspace", win.VK_BACK, 0, "\b")
	check("Tab", win.VK_TAB, 0, "\t")
	check("Shift+Tab", win.VK_TAB, keyShift, "\x1b[Z")
	check("Esc", win.VK_ESCAPE, 0, "\x1b")
	check("Up", win.VK_UP, keyExtended, "\x1b[A")
	check("Ctrl+Up", win.VK_UP, keyExtended|keyCtrl, "\x1b[1;5A")
	check("Delete", win.VK_DELETE, keyExtended, "\x1b[3~")
	check("PageUp", win.VK_PRIOR, keyExtended, "\x1b[5~")
	check("F1", win.VK_F1, 0, "\x1bOP")
	check("F5", win.VK_F1+4, 0, "\x1b[15~")
	check("F10", win.VK_F10, 0, "\x1b[21~")
	check("keypad 5", win.VK_NUMPAD0+5, 0, "5")
	check("keypad +", win.VK_ADD, 0, "+")
	// keys that act here must not reach the device
	check("Shift+PageUp", win.VK_PRIOR, keyShift|keyExtended, "")
	check("Ctrl+Shift+C", 'C', keyCtrl|keyShift, "")
	check("Ctrl+=", win.VK_OEM_PLUS, keyCtrl, "")
	if p := tb.sess.Profile(); p.FontSize != tb.fontSize+1 {
		t.Errorf("font size after Ctrl+= is %d", p.FontSize)
	}
	check("Ctrl+0", '0', keyCtrl, "")

	tb.sess.Lock()
	tb.sess.Term.Write([]byte("\x1b="))
	tb.sess.Unlock()
	check("xterm application keypad 5", win.VK_NUMPAD0+5, 0, "5")
	check("xterm application keypad .", win.VK_DECIMAL, 0, ".")
	check("xterm application keypad -", win.VK_SUBTRACT, 0, "-")
	check("xterm application keypad Enter", win.VK_RETURN, keyExtended, "\r")
	p := tb.sess.Profile()
	p.Emulation = "VT220"
	tb.sess.SetProfile(p)
	check("VT220 application keypad 5", win.VK_NUMPAD0+5, 0, "\x1bOu")
	check("VT220 application keypad Enter", win.VK_RETURN, keyExtended, "\x1bOM")
	p.Emulation = "xterm"
	tb.sess.SetProfile(p)

	p = tb.sess.Profile()
	p.Charset, p.EnterSends = "CP437", "crlf"
	tb.sess.SetProfile(p)
	a.pump()
	check("Enter as CR LF", win.VK_RETURN, 0, "\r\n")
	char := func(r uint16) {
		win.PostMessage(tb.view.hwnd, win.WM_CHAR, uintptr(r), 1)
	}
	if got := sent(a, tb, func() { char('é'); char('€') }); string(got) != "\x82" {
		t.Errorf("CP437 characters sent %q", got)
	}
	p.Charset = "UTF-8"
	tb.sess.SetProfile(p)
	a.pump()
	if got := sent(a, tb, func() { char(0xd83d); char(0xde00) }); string(got) != "\U0001f600" {
		t.Errorf("surrogate pair sent %q", got)
	}
}

// TestNotConnected types into a session that is not connected: the user is
// told, rather than nothing happening.
func TestNotConnected(t *testing.T) {
	a, tb := testApp(t)
	tb.sess.Disconnect()
	for name, vk := range map[string]int{"letter": 'A', "arrow": win.VK_UP, "Enter": win.VK_RETURN} {
		a.message = ""
		press(a, tb, vk, 0)
		if !strings.HasPrefix(a.message, "Not connected") {
			t.Errorf("%s: %q in the status bar", name, a.message)
		}
	}
}
