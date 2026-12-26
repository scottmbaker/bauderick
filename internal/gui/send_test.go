//go:build windows

package gui

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/win"
)

func TestSendBar(t *testing.T) {
	a, tb := testApp(t)
	a.runCommand(cmdSendBar)
	b := a.sendBar
	if !a.settings.ShowSendBar || win.ClientRect(b.edit).W() < 100 {
		t.Fatal("the bar is not laid out")
	}
	win.SetText(b.edit, "one")
	if got := sent(a, tb, func() { a.key(b.edit, win.VK_RETURN, 0) }); string(got) != "one\r" {
		t.Errorf("sent %q", got)
	}
	if win.Text(b.edit) != "" {
		t.Error("the box was not cleared")
	}
	win.SendMessage(b.end, win.CB_SETCURSEL, 2, 0)
	b.command(idBarEnd, win.CBN_SELCHANGE)
	win.SetText(b.edit, "two")
	if got := sent(a, tb, func() { a.key(b.edit, win.VK_RETURN, 0) }); string(got) != "two\r\n" {
		t.Errorf("sent %q", got)
	}
	a.key(b.edit, win.VK_UP, 0)
	a.key(b.edit, win.VK_UP, 0)
	if s := win.Text(b.edit); s != "one" {
		t.Errorf("two up in the history: %q", s)
	}
	a.key(b.edit, win.VK_DOWN, 0)
	a.key(b.edit, win.VK_DOWN, 0)
	if s := win.Text(b.edit); s != "" {
		t.Errorf("back down: %q", s)
	}

	// keys edit the text; nothing is sent and no command runs
	win.SetText(b.edit, "abc")
	tabs, size := len(a.tabs), tb.sess.Profile().FontSize
	got := sent(a, tb, func() {
		for _, k := range []int{'W', 'N', 'C', 'Z', win.VK_INSERT, win.VK_OEM_PLUS, '0'} {
			a.key(b.edit, k, keyCtrl)
		}
		a.key(b.edit, win.VK_HOME, 0)
		a.key(b.edit, win.VK_END, keyShift)
	})
	if len(got) != 0 || len(a.tabs) != tabs || tb.sess.Profile().FontSize != size {
		t.Errorf("sent %q; %d tabs", got, len(a.tabs))
	}
	if r := win.SendMessage(b.edit, win.EM_GETSEL, 0, 0); r != 3<<16 {
		t.Errorf("Home, Shift+End selected %x", r)
	}
	a.key(b.edit, 'H', keyCtrl|keyShift) // but Ctrl+Shift commands work
	if !tb.view.hex {
		t.Error("Ctrl+Shift+H did nothing in the bar")
	}
	tb.view.setHex(false)

	win.SendMessage(b.hex, win.BM_SETCHECK, 1, 0)
	b.command(idBarHex, 0)
	win.SetText(b.edit, "zz")
	if got := sent(a, tb, func() { a.key(b.edit, win.VK_RETURN, 0) }); len(got) != 0 || !strings.Contains(a.message, "not hex") {
		t.Errorf("sent %q, said %q", got, a.message)
	}
	win.SetText(b.edit, "41 42")
	if got := sent(a, tb, func() { a.key(b.edit, win.VK_RETURN, 0) }); string(got) != "AB\r\n" {
		t.Errorf("sent %q", got)
	}
}

func TestMacros(t *testing.T) {
	a, tb := testApp(t)
	edit(tb, func(p *profile.Profile) {
		p.Charset = "CP437"
		p.Macros = []profile.Macro{{Name: "Help", Text: `help\r`}, {Name: "Raw & é", Text: `é\x82\xff`}}
	})
	a.runCommand(cmdMacroBar)
	a.pump()
	if len(a.macros.buttons) != 2 {
		t.Fatalf("%d buttons", len(a.macros.buttons))
	}
	if got := sent(a, tb, func() { a.macros.command(idMacroFirst, 0) }); string(got) != "help\r" {
		t.Errorf("the button sent %q", got)
	}
	if got := sent(a, tb, func() { press(a, tb, win.VK_F1+1, keyCtrl|keyShift) }); string(got) != "\x82\x82\xff" {
		t.Errorf("Ctrl+Shift+F2 sent %q", got)
	}
	if m := macroMenu(a); m[1].text != "&2  Raw && é" || shortcut(m[1].id) != "Ctrl+Shift+F2" {
		t.Errorf("menu line %+v, key %q", m[1], shortcut(m[1].id))
	}
	if ok, _ := a.commands[cmdMacroFirst+2].state(); ok {
		t.Error("a macro that does not exist is enabled")
	}
}

func TestSendDialog(t *testing.T) {
	a, tb := testApp(t)
	a.runCommand(cmdSendText)
	d := a.sendDlg
	if d == nil {
		t.Fatal("no dialog")
	}
	enter(d, idSendText, "a\\x01\r\nb")
	if s := d.Text(idSendInfo); s != "4 bytes:  61 01 0D 62" {
		t.Errorf("info %q", s)
	}
	choose(d, idSendEnd, 2)
	if got := sent(a, tb, func() { click(d, win.IDOK) }); string(got) != "a\x01\rb\r\n" {
		t.Errorf("sent %q", got)
	}
	enter(d, idSendText, `\033[A`)
	if s := d.Text(idSendInfo); s != "5 bytes:  1B 5B 41 0D 0A" {
		t.Errorf("info %q", s)
	}
	enter(d, idSendText, `\x`)
	if d.Enabled(win.IDOK) || !strings.Contains(d.Text(idSendInfo), "Not valid") {
		t.Error("bad input can be sent")
	}
	d.SetChecked(idSendAsText, false)
	setCheck(d, idSendAsHex, true)
	enter(d, idSendText, "1B5B4")
	if s := d.Text(idSendInfo); s != `Not valid: "1B5B4" has an odd number of hex digits` || d.Enabled(win.IDOK) {
		t.Errorf("info %q", s)
	}
	enter(d, idSendText, "41 0x42,43")
	choose(d, idSendEnd, 3)
	d.SetChecked(idSendRepeat, true)
	d.SetInt(idSendMs, 20)
	tx := tb.sess.Status().TX
	got := sent(a, tb, func() {
		click(d, win.IDOK)
		a.wait(t, func() bool { return tb.sess.Status().TX >= tx+3*3 })
		click(d, win.IDOK) // Stop
	})
	if n := strings.Count(string(got), "ABC"); n < 3 || n > 10 || len(got) != n*3 {
		t.Errorf("repeated: %q", got)
	}
	if again := sent(a, tb, func() { a.settle(60 * time.Millisecond) }); len(again) != 0 {
		t.Error("still repeating after Stop")
	}
	click(d, win.IDCANCEL)
	if a.sendDlg != nil || len(a.settings.SendHistory) != 1 || len(a.settings.HexHistory) != 1 || !a.settings.SendDlgHex {
		t.Errorf("settings %+v", a.settings)
	}
}

func TestSendFile(t *testing.T) {
	a, tb := testApp(t)
	path := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(path, []byte("one\r\ntwo\nthree\r"), 0o644)
	answers.file = path
	run := func(cmd int) string {
		return string(sent(a, tb, func() {
			a.runCommand(cmd)
			j := tb.job
			a.longWait(t, func() bool { return j.over })
			click(j.dlg, win.IDOK)
		}))
	}
	if got := run(cmdSendFile); got != "one\r\ntwo\nthree\r" {
		t.Errorf("as it is: %q", got)
	}
	edit(tb, func(p *profile.Profile) { p.EnterSends, p.LineDelayMs = "lf", 30 })
	at := time.Now()
	if got := run(cmdSendTextFile); got != "one\ntwo\nthree\n" {
		t.Errorf("as text: %q", got)
	}
	if time.Since(at) < 90*time.Millisecond {
		t.Error("the line delay was ignored")
	}
}

// TestSendBlocked has a host that takes no data: the window says so, and the
// data can be dropped.
func TestSendBlocked(t *testing.T) {
	a, _ := testApp(t)
	tb, far := a.listener(t, profile.TypeTCP)
	if ok, _ := a.commands[cmdDiscard].state(); ok {
		t.Error("Discard is enabled with nothing to send")
	}
	far.(*net.TCPConn).SetReadBuffer(4096)
	for tb.sess.Status().Unsent < 1<<20 { // more than the system buffers
		tb.sess.Send(make([]byte, 1<<20))
		time.Sleep(50 * time.Millisecond)
	}
	a.longWait(t, func() bool { return tb.sess.Status().Blocked })
	a.tick()
	if s := a.parts[partState]; !strings.HasPrefix(s, "Sending is blocked (") || !a.signals.shown.held {
		t.Errorf("status bar %q, TX marked %v", s, a.signals.shown.held)
	}
	if shots != "" {
		a.showOff(1000, 500)
		a.settle(200 * time.Millisecond)
		shot(t, a.hwnd, "blocked")
	}
	a.runCommand(cmdDiscard)
	a.wait(t, func() bool { return strings.HasPrefix(a.message, "Discarded ") })
	if n := tb.sess.Status().Unsent; n != 0 {
		t.Errorf("%d bytes left", n)
	}
	go io.Copy(io.Discard, far)
	a.longWait(t, func() bool { return !tb.sess.Status().Blocked })
}

// TestSendDialogFocus checks that typing can begin at once in the dialog.
func TestSendDialogFocus(t *testing.T) {
	a, _ := testApp(t)
	a.sendDialog()
	if win.GetFocus() != a.sendDlg.Item(idSendText) {
		t.Error("the Send dialog does not begin in its text box")
	}
	a.sendDlg.End(0)
}
