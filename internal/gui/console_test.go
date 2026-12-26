//go:build windows

package gui

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/session"
	"bauderick/internal/win"
	"bauderick/internal/xfer"
)

// typeLine enters a line at the console's prompt and waits for its result.
func typeLine(t *testing.T, a *App, s string) {
	t.Helper()
	win.SetText(a.console.edit, s)
	a.key(a.console.edit, win.VK_RETURN, 0)
	a.scriptEnd(t, a.console.shown.t)
}

// scriptEnd waits until a tab's script has ended.
func (a *App) scriptEnd(t *testing.T, tb *tab) {
	t.Helper()
	a.wait(t, func() bool { return !tb.con.running() })
}

func writeScript(t *testing.T, name, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPrompt(t *testing.T) {
	a, tb := testApp(t)
	a.runCommand(cmdConsole)
	typeLine(t, a, "x = 20 + 1")
	typeLine(t, a, "def f():")
	if win.Text(a.console.prompt) != "..." {
		t.Error("no continuation prompt")
	}
	typeLine(t, a, "  return x * 2")
	typeLine(t, a, "")
	typeLine(t, a, "f()")
	typeLine(t, a, "help()")
	s := consoleText(a, tb)
	if !strings.Contains(s, "\n42\n") || !strings.Contains(s, ">>> f()") || !strings.Contains(s, "... ") || !strings.Contains(s, "term.set_baud(n)") {
		t.Errorf("console:\n%s", s)
	}
}

// TestRunFile runs a script that works, and one with an error, whose place
// in the file is kept for a double click.
func TestRunFile(t *testing.T) {
	a, tb := testApp(t)
	answers.file = writeScript(t, "ok.star", "term.send_line('lines 3')\nprint('saw', term.expect('     3').match.strip())\nterm.log('noted')\n")
	a.runCommand(cmdRunScript)
	a.scriptEnd(t, tb)
	if s := consoleText(a, tb); !strings.Contains(s, "saw 3") || !strings.Contains(s, "noted") || !strings.Contains(s, "ok.star has ended") {
		t.Errorf("console:\n%s", s)
	}
	bad := writeScript(t, "bad.star", "x = 1\nprint(x + 'a')\n")
	tb.con.runFile(bad)
	a.scriptEnd(t, tb)
	a.pump()
	s := consoleText(a, tb)
	e := tb.con.errs
	if len(e) != 1 || e[0].line != 2 || e[0].path != bad {
		t.Fatalf("errors %+v", e)
	}
	if msg := s[e[0].from:e[0].to]; !strings.Contains(msg, "unknown binary op: int + string") || !strings.HasSuffix(s, msg) {
		t.Errorf("the place of the error has %q", msg)
	}
	if tb.con.openError(e[0].from-1) || tb.con.openError(e[0].to) || len(said) != 0 {
		t.Errorf("opened beside the error: %q", said)
	}
	if !tb.con.openError(e[0].from) || !tb.con.openError(e[0].to-1) || len(said) != 2 || said[0] != "open "+bad {
		t.Errorf("said %q", said)
	}
	if a.message != bad+", line 2" {
		t.Errorf("status bar %q", a.message)
	}
}

func TestRecentScripts(t *testing.T) {
	a, tb := testApp(t)
	one := writeScript(t, "one.star", "x = 1\n")
	for _, path := range []string{one, writeScript(t, "two.star", "x = 2\n"), writeScript(t, "three.star", "x = 3\n"), one} {
		tb.con.runFile(path)
		a.scriptEnd(t, tb)
	}
	if m := recentMenu(a); len(m) != 3 || !strings.HasPrefix(m[0].text, "&1  one.star") {
		t.Errorf("recent scripts %+v", m)
	}
}

// TestTransferDuringScript checks that the two cannot run at once.
func TestTransferDuringScript(t *testing.T) {
	a, tb := testApp(t)
	tb.con.runFile(writeScript(t, "wait.star", "while True: term.sleep(1)\n"))
	allowed, _ := a.commands[cmdSendFirst].state()
	if !tb.con.running() {
		t.Fatal("the script does not run")
	}
	if allowed {
		t.Error("a transfer can start while a script runs")
	}
	a.runCommand(cmdStopScript)
	a.scriptEnd(t, tb)
	if ok, _ := a.commands[cmdSendFirst].state(); !ok {
		t.Error("no transfer can start after the script")
	}
}

// TestScriptFlood runs a script that prints without end. It must not hold up
// the window: its output has to come in a few large pieces, on the ticks of
// the timer, whatever the speed of the machine. The time that takes says
// little when others keep the machine busy, so there is only a generous limit
// on it.
func TestScriptFlood(t *testing.T) {
	a, tb := testApp(t)
	tb.con.runFile(writeScript(t, "loop.star", "n = 0\nwhile True:\n  print('line', n)\n  n += 1\n"))
	var worst time.Duration
	began, pieces, length := time.Now(), tb.con.appends, tb.con.length
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		start := time.Now()
		var m win.MSG
		for time.Now().Before(end) && win.PeekMessage(&m, 0, 0, 0) { // output without batches would keep it here for ever
			a.dispatch(&m)
		}
		worst = max(worst, time.Since(start))
	}
	if !tb.con.running() {
		t.Error("the loop ended by itself")
	}
	ticks := int(time.Since(began)/(tickMs*time.Millisecond)) + 5
	pieces = tb.con.appends - pieces
	if pieces > 3*ticks { // "left out", the lines, and a note
		tb.con.stop()
		t.Fatalf("the output came in %d pieces in %d ticks", pieces, ticks)
	}
	start := time.Now()
	a.runCommand(cmdStopScript)
	a.scriptEnd(t, tb)
	stopped := time.Since(start)
	t.Logf("%d pieces in %d ticks, longest pause %v, stopped after %v, %d characters kept", pieces, ticks, worst, stopped, tb.con.length)
	if tb.con.length == length {
		t.Error("no output was shown")
	}
	if worst > 4*time.Second || stopped > 4*time.Second || tb.con.length > maxConsole+2*maxPending {
		t.Errorf("longest pause %v, stopped after %v, %d characters kept", worst, stopped, tb.con.length)
	}
	if s := consoleText(a, tb); !strings.Contains(s, "Stopped") || !strings.Contains(s, "left out") {
		t.Errorf("the end of the console: %q", s[max(len(s)-300, 0):])
	}
}

// TestConsolePerTab checks that each tab has its own variables, and its own
// unfinished input.
func TestConsolePerTab(t *testing.T) {
	a, tb := testApp(t)
	a.runCommand(cmdConsole)
	p := a.console
	typeLine(t, a, "x = 21")
	win.SetText(p.edit, "unfinished")
	second := a.openDemo()
	if win.Text(p.edit) != "" || p.shown != second.con {
		t.Error("the second tab shows the first one's input")
	}
	typeLine(t, a, "x")
	if s := consoleText(a, second); !strings.Contains(s, "undefined: x") {
		t.Errorf("second console: %q", s)
	}
	a.activate(tb)
	if win.Text(p.edit) != "unfinished" {
		t.Errorf("back on the first tab: %q", win.Text(p.edit))
	}
}

// TestCloseRunning closes a tab whose script is running, which ends it.
func TestCloseRunning(t *testing.T) {
	a, tb := testApp(t)
	tb.con.runFile(writeScript(t, "loop.star", "while True: term.sleep(1)\n"))
	if a.settings.ConfirmClose = true; tb.atWork() != "is running a script" {
		t.Errorf("at work: %q", tb.atWork())
	}
	answers.yes = false
	a.runCommand(cmdCloseTab)
	if a.tabIndex(tb) < 0 {
		t.Fatal("closed without consent")
	}
	a.closeTab(tb)
	a.scriptEnd(t, tb)
}

// TestStopFocus stops a script with the Stop button, which then turns itself
// off: the keyboard must not stay with it.
func TestStopFocus(t *testing.T) {
	a, tb := testApp(t)
	a.showOff(1000, 700)
	a.showConsole(true)
	tb.con.input("while True: pass")
	tb.con.input("")
	a.wait(t, func() bool { return win.IsEnabled(a.console.stop) })
	win.SetFocus(a.console.stop)
	a.console.command(idConStop, win.BN_CLICKED)
	a.wait(t, func() bool { return !win.IsEnabled(a.console.stop) })
	if win.GetFocus() != a.console.edit {
		t.Error("the focus did not go to the prompt")
	}
}

// TestTypeOverOutput types with the focus in the output, which goes to the
// prompt.
func TestTypeOverOutput(t *testing.T) {
	a, tb := testApp(t)
	a.showOff(1000, 700)
	a.showConsole(true)
	win.SetFocus(tb.con.out)
	win.PostMessage(tb.con.out, win.WM_CHAR, 'x', 1)
	a.pump()
	if s := win.Text(a.console.edit); s != "x" || win.GetFocus() != a.console.edit {
		t.Errorf("the prompt has %q", s)
	}
}

// TestScriptDisconnect closes the connection under a running script, and
// again with a dialog open.
func TestScriptDisconnect(t *testing.T) {
	a, tb := testApp(t)
	path := filepath.Join(t.TempDir(), "read.star")
	os.WriteFile(path, []byte("while True:\n  term.read(timeout=0.05)\n  term.send('x')\n"), 0o644)
	tb.con.runFile(path)
	a.settle(200 * time.Millisecond)
	a.runCommand(cmdDisconnect)
	a.wait(t, func() bool { return !tb.con.running() })
	if s := consoleText(a, tb); !strings.Contains(s, "not connected") {
		t.Errorf("console:\n%s", s)
	}
	a.connect(tb)
	a.wait(t, func() bool { return tb.sess.Status().State == session.Connected })
	a.dialog(func() { a.optionsDialog(tb, "") }, func(d *win.Dlg) {
		a.disconnect(tb, false)
		a.wait(t, func() bool { return tb.mark == 0 })
		click(d, win.IDOK)
	})
	if tb.sess.Status().State != session.Disconnected || len(said) > 0 {
		t.Errorf("said %q", said)
	}
}

// TestScriptTransfer sends a file from a script.
func TestScriptTransfer(t *testing.T) {
	a, _ := testApp(t)
	tb, far := a.listener(t, profile.TypeTCP)
	path, data := randomFile(t, "fw.bin", 9000)
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() {
		if _, err := xfer.Receive(context.Background(), netLink{far}, xfer.YModem, dir, "", nil); err != nil {
			done <- err
			return
		}
		back := []string{filepath.Join(dir, "fw.bin")}
		if err := xfer.Send(context.Background(), netLink{far}, xfer.YModem, back, nil); err != nil {
			done <- err
			return
		}
		done <- xfer.Send(context.Background(), netLink{far}, xfer.YModem, back, nil)
	}()
	src := filepath.Join(filepath.Dir(path), "t.star")
	os.WriteFile(src, []byte("term.send_file('fw.bin', protocol='ymodem')\n"+
		"print('first', term.receive_file('back.bin', protocol='ymodem'))\n"+
		"print('second', term.receive_file('back.bin', protocol='ymodem'))\nprint('all done')\n"), 0o644)
	tb.con.runFile(src)
	a.longWait(t, func() bool { return !tb.con.running() })
	if err := <-done; err != nil || !strings.Contains(consoleText(a, tb), "all done") {
		t.Fatalf("far end %v, console:\n%s", err, consoleText(a, tb))
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(path), "back.bin")); !bytes.Equal(b, data) {
		t.Error("the file came back different")
	}
	// the second time the name is taken, and the script is told where it went
	out := consoleText(a, tb)
	if want := "first [" + strconv.Quote(filepath.Join(filepath.Dir(path), "back.bin")) + "]"; !strings.Contains(out, want) {
		t.Errorf("no %s in\n%s", want, out)
	}
	_, s, _ := strings.Cut(out, "second [")
	s, _, _ = strings.Cut(s, "]")
	second, err := strconv.Unquote(s)
	if b, _ := os.ReadFile(second); err != nil || filepath.Base(second) == "back.bin" || !bytes.Equal(b, data) {
		t.Errorf("the second file is said to be %q", second)
	}
}

// TestExamples checks that every example parses, and runs those that can
// end on the demo device.
func TestExamples(t *testing.T) {
	a, tb := testApp(t)
	files, _ := filepath.Glob("../../examples/*.star")
	want := map[string]string{
		"boot_login.star":  "This is the demo device",
		"at_probe.star":    "Model: FAILED unknown command",
		"baud_scan.star":   "The device talks at 115200 baud.",
		"reset_board.star": "The board sent nothing",
		"checksums.star":   "0x29b1 (0x29b1 is right)",
		"send_xmodem.star": "The device said: unknown command",

		"capture_output.star":  "12 lines",
		"production_test.star": "RESULT: PASS",
	}
	if len(files) != len(want) {
		t.Fatalf("%d examples, and results for %d", len(files), len(want))
	}
	for _, f := range files {
		name := filepath.Base(f)
		abs, _ := filepath.Abs(f)
		tb.con.clear()
		tb.con.runFile(abs)
		a.longWait(t, func() bool { return !tb.con.running() })
		s := consoleText(a, tb)
		if want[name] == "" || !strings.Contains(s, want[name]) || !strings.Contains(s, "has ended") {
			t.Errorf("%s wrote:\n%s", name, s)
		}
	}
}

// TestConsoleDrag drags the upper edge of the console.
func TestConsoleDrag(t *testing.T) {
	a, _ := testApp(t)
	a.showConsole(true)
	p := a.console
	mouse := func(msg uint32, y int) { win.SendMessage(p.hwnd, msg, 0, pointParam(50, y)) }
	check := func(when string, want int) {
		t.Helper()
		// the height is kept in units of 96 DPI
		if h := win.ClientRect(p.hwnd).H(); h < want-1 || h > want+1 {
			t.Errorf("%s: %d high, want %d", when, h, want)
		}
	}
	start := win.ClientRect(p.hwnd).H()
	mouse(win.WM_LBUTTONDOWN, a.scale(6)) // below the edge
	mouse(win.WM_MOUSEMOVE, -50)
	mouse(win.WM_LBUTTONUP, -50)
	check("not on the edge", start)
	mouse(win.WM_LBUTTONDOWN, 2)
	mouse(win.WM_MOUSEMOVE, 2-40)
	check("up by 40", start+40)
	mouse(win.WM_MOUSEMOVE, 5000)
	check("far down", a.scale(110))
	mouse(win.WM_MOUSEMOVE, -5000)
	most := win.ClientRect(a.hwnd).H() * 3 / 4
	if h := p.height(); h < most-1 || h > most+1 {
		t.Errorf("far up: %d high, want %d", h, most)
	}
	mouse(win.WM_MOUSEMOVE, 200)
	at := win.ClientRect(p.hwnd).H()
	mouse(win.WM_LBUTTONUP, 200)
	mouse(win.WM_MOUSEMOVE, 100)
	check("after letting go", at)
}
