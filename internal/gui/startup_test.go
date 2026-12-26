//go:build windows

package gui

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/session"
	"bauderick/internal/win"
)

// outcomeOf is what a caller of the program gets to see.
type outcomeOf struct {
	code        int
	out, errout string
}

// pipes gives the options pipes for the output. The function returned closes
// them and returns what came through.
func pipes(t *testing.T, opt *Options) (read func() (out, errout string)) {
	t.Helper()
	open := func(w *io.Writer) func() string {
		r, f, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		*w = f
		got := make(chan string)
		go func() {
			b, _ := io.ReadAll(r)
			r.Close()
			got <- string(b)
		}()
		return func() string { f.Close(); return <-got }
	}
	out, errout := open(&opt.Stdout), open(&opt.Stderr)
	return func() (string, string) { return out(), errout() }
}

// runToEnd does what Run does with a command line. during, if not nil, is
// called once the script runs.
func runToEnd(t *testing.T, store *profile.Store, opt Options, during func(a *App)) outcomeOf {
	t.Helper()
	read := pipes(t, &opt)
	a := startApp(t, store)
	a.prepare(opt)
	a.openFirst(opt)
	if during != nil {
		a.wait(t, func() bool { return a.current.con.running() })
		during(a)
	}
	late := time.AfterFunc(30*time.Second, func() { a.post(func() { win.PostQuitMessage(99) }) })
	defer late.Stop()
	code := a.loop()
	out, errout := read()
	return outcomeOf{code, out, errout}
}

const (
	goodScript    = "term.send_line('lines 3')\nprint('saw', term.expect('     3').match.strip())\nterm.log('noted')\n"
	badScript     = "print('begun')\nfail('no board')\n"
	endlessScript = "print('begun')\nwhile True: term.sleep(1)\n"
)

// saveSessions fills a store with sessions to start.
func saveSessions(t *testing.T) *profile.Store {
	t.Helper()
	store := &profile.Store{Dir: t.TempDir()}
	for name, typ := range map[string]string{"Board": profile.TypeDemo, "No host": profile.TypeTCP} {
		p := profile.Default()
		p.Name, p.Type = name, typ
		if err := store.Save(p); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

// TestScriptThenExit runs scripts with -exit, where no dialog may appear.
func TestScriptThenExit(t *testing.T) {
	closeWindow := func(a *App) { win.PostMessage(a.hwnd, win.WM_CLOSE, 0, 0) }
	for _, c := range []struct {
		name, src string // no file if src is empty
		opt       Options
		during    func(a *App)
		code      int
		out       string
		errout    []string // parts of it; nothing at all if empty
	}{
		{name: "demo", src: goodScript, opt: Options{Demo: true}, out: "saw 3\n"},
		{name: "profile", src: goodScript, opt: Options{Profile: "Board"}, out: "saw 3\n"},
		{name: "both", src: goodScript, opt: Options{Demo: true, Profile: "Board"}, out: "saw 3\n"},
		{name: "fails", src: badScript, opt: Options{Demo: true}, code: 1, out: "begun\n",
			errout: []string{"x.star:2:5: in <toplevel>", "Error in fail: no board"}},
		{name: "syntax error", src: "print('a'\n", opt: Options{Demo: true}, code: 1, errout: []string{"x.star:2:1: "}},
		{name: "no file", opt: Options{Demo: true}, code: 1, errout: []string{"x.star was not run: open "}},
		{name: "no session", src: goodScript, opt: Options{Profile: "Nowhere"}, code: 1,
			errout: []string{`There is no saved session named "Nowhere".`, "x.star was not run"}},
		{name: "no session beside the demo", src: goodScript, opt: Options{Demo: true, Profile: "Nowhere"}, code: 1,
			errout: []string{"x.star was not run"}},
		{name: "no connection", src: goodScript, opt: Options{Profile: "No host"}, code: 1,
			errout: []string{"x.star was not run: could not connect to ", "the session has no host name"}},
		{name: "stopped", src: endlessScript, opt: Options{Demo: true}, code: 1, out: "begun\n", errout: []string{"x.star was stopped\n"},
			during: func(a *App) { a.wait(t, a.begun); a.runCommand(cmdStopScript) }},
		{name: "window closed", src: endlessScript, opt: Options{Demo: true}, code: 1, out: "begun\n", errout: []string{"x.star was stopped\n"},
			during: func(a *App) { a.wait(t, a.begun); closeWindow(a) }},
		{name: "tab closed", src: endlessScript, opt: Options{Demo: true}, code: 1, out: "begun\n", errout: []string{"x.star was stopped\n"},
			during: func(a *App) { a.wait(t, a.begun); a.closeTab(a.current) }},
		{name: "changed settings", src: "term.set_baud(4800)\n", opt: Options{Profile: "Board"}},
		{name: "disconnects", src: "term.disconnect()\n", opt: Options{Demo: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := saveSessions(t)
			c.opt.Exit = true
			if c.opt.Script = filepath.Join(t.TempDir(), "x.star"); c.src != "" {
				c.opt.Script = writeScript(t, "x.star", c.src)
			}
			got := runToEnd(t, store, c.opt, c.during)
			if got.code != c.code || got.out != c.out || (got.errout == "") != (len(c.errout) == 0) {
				t.Errorf("got %+v, want code %d and output %q", got, c.code, c.out)
			}
			for _, s := range c.errout {
				if !strings.Contains(got.errout, s) {
					t.Errorf("no %q in %q", s, got.errout)
				}
			}
			if len(said) != 0 {
				t.Errorf("there was a message box: %q", said)
			}
			if _, err := os.Stat(filepath.Join(store.Dir, "settings.json")); err == nil {
				t.Error("the settings were saved")
			}
			if p, _ := store.Load("Board"); p.Serial.Baud != profile.Default().Serial.Baud {
				t.Errorf("the session was saved with %d baud", p.Serial.Baud)
			}
		})
	}
}

// isOpen reports whether the main window exists.
func (a *App) isOpen() bool { return win.ClientRect(a.hwnd).W() > 0 }

// begun reports whether endlessScript has printed its line.
func (a *App) begun() bool { return strings.Contains(consoleText(a, a.current), "begun") }

// TestExitUnderDialog has the script end while the user has a dialog open.
func TestExitUnderDialog(t *testing.T) {
	open := func(a *App) {
		a.dialog(a.aboutDialog, func(*win.Dlg) {})
	}
	opt := Options{Demo: true, Exit: true, Script: writeScript(t, "x.star", "term.sleep(0.5)\n")}
	if got := runToEnd(t, saveSessions(t), opt, open); got.code != 0 {
		t.Errorf("got %+v", got)
	}
}

// TestExitBeforeConnecting closes the tab before the script had its turn, or
// takes the tab for something else.
func TestExitBeforeConnecting(t *testing.T) {
	for want, act := range map[string]func(a *App){
		"the session was closed before": func(a *App) { a.closeTab(a.current) },
		"busy with another script":      func(a *App) { a.current.con.input("term.sleep(20)") },
	} {
		opt := Options{Demo: true, Exit: true, Script: writeScript(t, "x.star", goodScript)}
		read := pipes(t, &opt)
		a := startApp(t, saveSessions(t))
		a.prepare(opt)
		a.openFirst(opt)
		act(a)
		code := a.loop()
		if out, errout := read(); code != 1 || out != "" || !strings.Contains(errout, want) {
			t.Errorf("%s: code %d, output %q and %q", want, code, out, errout)
		}
	}
}

// TestScriptStays runs scripts without -exit: the window stays open and shows
// the outcome.
func TestScriptStays(t *testing.T) {
	for _, c := range []struct {
		name, src       string
		profile         string
		console         string // what the console shows
		box             string // what the message box says, if there is one
		out, errout     string
		noTab, noScript bool
	}{
		{name: "works", src: goodScript, profile: "Board", console: "x.star has ended", out: "saw 3\n"},
		{name: "fails", src: badScript, profile: "Board", console: "Error in fail: no board", out: "begun\n", errout: "Error in fail: no board\n"},
		{name: "no connection", src: goodScript, profile: "No host", console: "x.star was not run: could not connect to ", errout: "the session has no host name\n", noScript: true},
		{name: "no file", profile: "Board", box: "The script could not be read.", errout: "x.star was not run: open ", noScript: true},
		{name: "no session", src: goodScript, profile: "Nowhere", box: "There is no saved session", errout: "x.star was not run: the session could not be opened\n", noTab: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			opt := Options{Profile: c.profile, Script: filepath.Join(t.TempDir(), "x.star")}
			if c.src != "" {
				opt.Script = writeScript(t, "x.star", c.src)
			}
			read := pipes(t, &opt)
			a := startApp(t, saveSessions(t))
			a.prepare(opt)
			a.openFirst(opt)
			if c.noTab {
				a.pump()
			} else {
				a.wait(t, func() bool { return a.script.t == nil && !a.current.con.running() })
				a.pump()
				if s := consoleText(a, a.current); c.console != "" && (!a.settings.ShowConsole || !strings.Contains(s, c.console)) {
					t.Errorf("console shown %v:\n%s", a.settings.ShowConsole, s)
				}
				if ran := a.current.con.path != ""; ran == c.noScript {
					t.Errorf("the script ran: %v", ran)
				}
				// what the user runs later is not copied
				a.current.con.runFile(writeScript(t, "later.star", "print('later')\nfail('later')\n"))
				a.scriptEnd(t, a.current)
			}
			if c.box == "" && len(said) != 0 || c.box != "" && (len(said) != 1 || !strings.Contains(said[0], c.box)) {
				t.Errorf("message boxes %q, want %q", said, c.box)
			}
			if !a.isOpen() || a.exitCode != 0 {
				t.Errorf("the window has closed, or the exit code is %d", a.exitCode)
			}
			out, errout := read()
			if out != c.out || !strings.Contains(errout, c.errout) || c.errout == "" && errout != "" || strings.Contains(errout, "later") {
				t.Errorf("output %q and %q, want %q and %q", out, errout, c.out, c.errout)
			}
		})
	}
}

// TestScriptStaysAsks closes the window under a script without -exit, which
// asks as it always does.
func TestScriptStaysAsks(t *testing.T) {
	opt := Options{Demo: true, Script: writeScript(t, "x.star", endlessScript)}
	a := startApp(t, saveSessions(t))
	a.prepare(opt)
	a.openFirst(opt)
	a.wait(t, func() bool { return a.current.con.running() })
	answers.yes = false
	win.SendMessage(a.hwnd, win.WM_CLOSE, 0, 0)
	if !a.isOpen() || len(said) != 1 || !strings.Contains(said[0], "is running a script") {
		t.Errorf("said %q", said)
	}
}

// TestAllOutputCopied prints more than the console takes.
func TestAllOutputCopied(t *testing.T) {
	opt := Options{Demo: true, Exit: true, Script: writeScript(t, "x.star",
		"for i in range(30000): print('line', i)\nprint('y' * 100000)\n")}
	got := runToEnd(t, saveSessions(t), opt, nil)
	if n := strings.Count(got.out, "line "); got.code != 0 || n != 30000 || !strings.HasSuffix(got.out, "\n"+strings.Repeat("y", 100000)+"\n") {
		t.Errorf("code %d, %d lines", got.code, n)
	}
}

// slowSession saves a network session, and returns its far end once the
// session has connected.
func slowSession(t *testing.T, store *profile.Store, charDelay int) (far func() net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	p := profile.Default()
	p.Name, p.Type, p.Host, p.TCPPort, p.CharDelayMs = "Net", profile.TypeTCP, "127.0.0.1", ln.Addr().(*net.TCPAddr).Port, charDelay
	if err := store.Save(p); err != nil {
		t.Fatal(err)
	}
	return func() net.Conn {
		c, err := ln.Accept()
		if err != nil {
			t.Error(err)
			return nil
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
}

// TestExitAfterSending ends a script right after a send that takes a while:
// the program must not close before all of it has gone.
func TestExitAfterSending(t *testing.T) {
	store := saveSessions(t)
	far := slowSession(t, store, 2)
	got := make(chan []byte, 1)
	go func() {
		if c := far(); c != nil {
			b, _ := io.ReadAll(c)
			got <- b
		}
	}()
	opt := Options{Profile: "Net", Exit: true, Script: writeScript(t, "x.star", "term.send('z' * 300)\n")}
	if o := runToEnd(t, store, opt, nil); o.code != 0 {
		t.Errorf("got %+v", o)
	}
	if b := <-got; !bytes.Equal(b, bytes.Repeat([]byte("z"), 300)) {
		t.Errorf("%d bytes arrived", len(b))
	}
}

// TestExitWithUnsent has the far end take nothing. The script has succeeded,
// but the run has not.
func TestExitWithUnsent(t *testing.T) {
	defer func(d time.Duration) { lastSend = d }(lastSend)
	lastSend = 300 * time.Millisecond
	store := saveSessions(t)
	far := slowSession(t, store, 0)
	go far()
	opt := Options{Profile: "Net", Exit: true, Script: writeScript(t, "x.star", "term.send('z' * 60000000)\n")}
	if o := runToEnd(t, store, opt, nil); o.code != 1 || !strings.Contains(o.errout, "the last data could not be sent") {
		t.Errorf("got %+v", o)
	}
}

// TestScriptWaits checks that the script does not begin while the connection
// is being made.
func TestScriptWaits(t *testing.T) {
	a := startApp(t, saveSessions(t))
	opt := Options{Demo: true, Script: writeScript(t, "x.star", "print(term.connected())\n")}
	a.prepare(opt)
	a.openFirst(opt)
	if a.current.con.running() {
		t.Error("the script runs before the session has reported a connection")
	}
	a.wait(t, func() bool { return a.script.t == nil && !a.current.con.running() })
	if s := consoleText(a, a.current); a.current.sess.Status().State != session.Connected || !strings.Contains(s, "\nTrue\n") {
		t.Errorf("console:\n%s", s)
	}
}
