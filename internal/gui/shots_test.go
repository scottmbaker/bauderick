//go:build windows

package gui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bauderick/internal/profile"
	"bauderick/internal/win"
	"bauderick/internal/xfer"
)

// TestShots takes pictures of the dialogs and panes for a person to look
// at. Set BAUDERICK_SHOTS to the folder that they should go to.
func TestShots(t *testing.T) {
	if shots == "" {
		t.Skip("BAUDERICK_SHOTS is not set")
	}
	a, tb := testApp(t)
	a.showOff(1000, 700)
	a.settle(200 * time.Millisecond)
	snap := func(name string) {
		t.Helper()
		a.settle(120 * time.Millisecond)
		shot(t, a.hwnd, name)
	}
	dlg := func(name string, open func()) {
		t.Helper()
		a.dialog(open, func(d *win.Dlg) {
			a.settle(80 * time.Millisecond)
			shot(t, d.Hwnd, name)
			d.End(win.IDCANCEL)
		})
	}
	edit(tb, func(p *profile.Profile) {
		p.Macros = []profile.Macro{{Name: "Reboot", Text: `reset\r`}, {Name: "Version", Text: `version\r`}, {Name: "Break in", Text: `\x03`}, {Name: "Load at 80000", Text: `loady 0x80000\r`}}
		p.Highlights = profile.HighlightPresets()
		p.Port, p.LogFile = "COM250", `C:\logs\board.log`
	})
	snap("s-main")

	a.dialog(func() { a.optionsDialog(tb, "") }, func(d *win.Dlg) {
		for i, g := range a.options.pages {
			win.TreeSelect(d.Item(idOptTree), g.item)
			a.settle(60 * time.Millisecond)
			shot(t, d.Hwnd, "s-opt-"+string(rune('a'+i))+"-"+strings.ReplaceAll(strings.ToLower(g.name), " ", "-"))
		}
		d.End(0)
	})
	for _, n := range []string{"Lab power supply", "Router console", "Sensor board"} {
		p := profile.Default()
		p.Name, p.Port = n, "COM7"
		if n[0] == 'R' {
			p.Type, p.Host = profile.TypeTelnet, "192.168.1.1"
		}
		a.store.Save(p)
	}
	os.WriteFile(filepath.Join(a.store.Dir, "profiles", "Old board.json"), []byte(`{"name":"Old board","po`), 0o644)
	dlg("s-sessions", a.sessionsDialog)
	a.dialog(a.sessionsDialog, func(d *win.Dlg) {
		win.ListSelect(d.Item(idSesList), 3)
		a.settle(80 * time.Millisecond)
		shot(t, d.Hwnd, "s-sessions-damaged")
		d.End(0)
	})
	dlg("s-save", func() {
		saveDialog(a.hwnd, "Router console is connected.\n\nSave the changed settings to the session \"Router console\" before closing it?", false)
	})
	dlg("s-save-all", func() {
		saveDialog(a.hwnd, "2 sessions are connected or at work.\n\nSave the changed settings of these sessions before closing them?\n\nLab power supply\nRouter console\nSensor board", true)
	})
	tb.profile, tb.saved = "Sensor board", tb.sess.Profile()
	dlg("s-opt-save", func() { a.optionsDialog(tb, "") })
	tb.profile = ""
	dlg("s-new", a.newSessionDialog)
	dlg("s-log", func() { a.logDialog(tb) })
	dlg("s-global", a.globalOptionsDialog)
	dlg("s-macro", func() { m := tb.sess.Profile().Macros[0]; macroDialog(a.hwnd, &m) })
	dlg("s-keyword", func() { h := profile.HighlightPresets()[0]; keywordDialog(a, a.hwnd, &h) })
	dlg("s-shortcuts", a.shortcutsDialog)
	a.dialog(a.scriptReference, func(d *win.Dlg) {
		win.ListSelect(d.Item(idHelpList), 3)
		a.settle(80 * time.Millisecond)
		shot(t, d.Hwnd, "s-reference")
		d.End(0)
	})
	dlg("s-command-line", a.commandLineDialog)
	dlg("s-about", a.aboutDialog)
	dlg("s-pulse", func() { a.pulseWidthDialog(tb) })
	dlg("s-ask", func() { a.renameDialog(tb) })
	a.sendDialog()
	enter(a.sendDlg, idSendText, "AT+GMR\\r\\n\\x1b[2J")
	a.settle(80 * time.Millisecond)
	shot(t, a.sendDlg.Hwnd, "s-send")
	a.sendDlg.End(0)

	// all the bars, a console with output and an error, and a match
	a.settings.ShowSendBar, a.settings.ShowMacros = true, true
	a.layout()
	bad := filepath.Join(t.TempDir(), "probe.star")
	os.WriteFile(bad, []byte("print('probing', 3, 'devices')\nterm.log('a note')\nprint(undefined_thing + 1)\n"), 0o644)
	tb.con.runFile(bad)
	a.settle(200 * time.Millisecond)
	for _, s := range []string{"def twice(x):", "  return x * 2", "", "twice(21)", "1 / 0"} {
		tb.con.input(s)
		a.settle(60 * time.Millisecond)
	}
	win.SetText(a.sendBar.edit, "status")
	snap("s-bars")
	a.showConsole(false)
	feed(tb, "\x1b[2J\x1b[H12:01 boot ok\r\n12:02 WARNING: clock drift\r\n12:03 sensor 3: read error, retrying\r\n12:04 self test PASSED\r\n12:05 fan 1 FAILED\r\n12:06 waiting for sensor 4\r\n")
	a.find.show(true)
	win.SetText(a.find.edit, "sensor")
	a.find.find(1)
	snap("s-find")
	a.find.show(false)

	// sixel and wrapped text through a narrow window and back
	a.settings.ShowSendBar, a.settings.ShowMacros = false, false
	a.layout()
	a.settle(120 * time.Millisecond)
	feed(tb, "\x1b[2J\x1b[H")
	tb.sess.Send([]byte("sixel 420 160\r"))
	a.settle(100 * time.Millisecond)
	feed(tb, "\r\n"+strings.Repeat("The quick brown fox jumps over the lazy dog. ", 5)+"\r\n")
	snap("s-wide1")
	a.showOff(420, 700)
	a.settle(200 * time.Millisecond)
	snap("s-narrow")
	a.showOff(1000, 700)
	a.settle(200 * time.Millisecond)
	snap("s-wide2")

	// hex view with a selection
	tb.sess.Send([]byte("hello\r"))
	a.settle(100 * time.Millisecond)
	tb.view.setHex(true)
	a.settle(100 * time.Millisecond)
	_, end := tb.sess.Cap.Range(tb.view.hexFilter())
	tb.view.hexSel = hexSelection{from: end - 70, to: end - 30}
	tb.view.changed()
	snap("s-hex")
	a.settings.HexRow, a.settings.HexTime = 32, false
	a.hexChanged(false)
	a.settle(100 * time.Millisecond)
	tb.view.hscroll(win.SB_BOTTOM)
	snap("s-hex32")
	tb.view.setHex(false)

	// a fixed grid wider than the window, in the light scheme
	edit(tb, func(p *profile.Profile) { p.Scheme, p.FitWindow, p.Cols, p.Rows = "Light", false, 160, 24 })
	tb.sess.Send([]byte("banner\r"))
	a.settle(200 * time.Millisecond)
	snap("s-light")
	edit(tb, func(p *profile.Profile) { p.Scheme, p.FitWindow = "Dark", true })

	// 150%
	r := win.WindowRect(a.hwnd)
	r.Right, r.Bottom = r.Left+1500, r.Top+1050
	a.settings.ShowSendBar, a.settings.ShowMacros = true, true
	dpi := a.dpi
	a.wndProc(a.hwnd, win.WM_DPICHANGED, uintptr(144|144<<16), uintptr(unsafe.Pointer(&r)))
	a.showConsole(true)
	a.settle(300 * time.Millisecond)
	snap("s-150")
	a.showConsole(false)
	r.Right, r.Bottom = r.Left+1000, r.Top+700
	a.wndProc(a.hwnd, win.WM_DPICHANGED, uintptr(dpi|dpi<<16), uintptr(unsafe.Pointer(&r)))
	a.settings.ShowSendBar, a.settings.ShowMacros = false, false
	a.layout()

	// a transfer in progress and done
	net, far := a.listener(t, profile.TypeTCP)
	path, _ := randomFile(t, "firmware-image-v2.bin", 400_000)
	slow := make(chan bool)
	go func() {
		<-slow
		xfer.Receive(context.Background(), slowLink{netLink{far}}, xfer.YModem, t.TempDir(), "", nil)
	}()
	answers.files = []string{path, bad}
	a.runCommand(cmdSendFirst + int(xfer.YModem))
	j := net.job
	close(slow)
	a.settle(2 * time.Second)
	shot(t, j.dlg.Hwnd, "s-transfer")
	snap("s-transfer-main")
	j.cancel()
	a.longWait(t, func() bool { return j.over })
	a.settle(100 * time.Millisecond)
	shot(t, j.dlg.Hwnd, "s-transfer-end")
	snap("s-transfer-note")
	j.dlg.End(0)
}

// slowLink is a link with the pace of a serial line.
type slowLink struct{ netLink }

func (l slowLink) Read(p []byte, d time.Duration) (int, error) {
	time.Sleep(3 * time.Millisecond)
	return l.netLink.Read(p[:min(len(p), 256)], d)
}
