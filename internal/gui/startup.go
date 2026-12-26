//go:build windows

package gui

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"bauderick/internal/script"
	"bauderick/internal/session"
	"bauderick/internal/win"
)

// Flags adds the command line options to a flag set.
func (o *Options) Flags(fs *flag.FlagSet) {
	fs.BoolVar(&o.Demo, "demo", false, "open a session with the built-in demo device")
	fs.StringVar(&o.Profile, "profile", "", "open the saved session with this `name` and connect")
	fs.StringVar(&o.ConfigDir, "config", "", "keep settings and saved sessions in this `directory`")
	fs.StringVar(&o.Script, "script", "", "run this script `file` when the session has connected; needs -profile or -demo")
	fs.BoolVar(&o.Exit, "exit", false, "close the program when the script has ended; needs -script")
}

// startScript is the script named on the command line. It waits for its tab to
// connect and runs once.
type startScript struct {
	app    *App
	path   string
	exit   bool // close the program afterwards; nobody may be there to answer questions
	stdout io.Writer
	stderr io.Writer
	t      *tab // the tab whose connection it waits for, or nil
}

// errBusy is returned for a script that cannot start because of another.
var errBusy = errors.New("the session is busy with another script or a file transfer")

// lastSend bounds how long closing the program waits for bytes that the script
// left in the send queue. A variable so that tests can shorten it.
var lastSend = 30 * time.Second

// prepare notes what the command line says about a script. It comes before
// anything that could show a message box.
func (a *App) prepare(opt Options) {
	if opt.Script == "" {
		return
	}
	s := &startScript{app: a, path: opt.Script, exit: opt.Exit, stdout: opt.Stdout, stderr: opt.Stderr}
	a.script = s
	if s.exit {
		a.exitCode = 1 // until the script has succeeded
		a.ui.alert = func(_ win.HWND, msg string) {
			s.complain(msg)
			a.say(strings.Join(strings.Fields(msg), " "))
		}
	}
}

// openFirst opens the sessions that the command line asks for, or offers a
// choice of session if it names none.
func (a *App) openFirst(opt Options) {
	var t *tab
	if opt.Demo {
		t = a.openDemo()
	}
	switch {
	case opt.Profile != "":
		t = a.openProfile(opt.Profile, true)
	case opt.Demo || !a.settings.StartSessions:
	case len(a.store.List()) > 0:
		a.post(a.sessionsDialog)
	default:
		a.post(a.newSessionDialog)
	}
	if s := a.script; s != nil {
		if s.t = t; t == nil {
			s.giveUp("the session could not be opened")
		}
	}
}

// unattended reports whether the program closes itself when a script ends.
// Then closing the window asks nothing, and no settings are saved.
func (a *App) unattended() bool { return a.script != nil && a.script.exit }

// stateChanged starts the script once its tab has connected, or reports that
// the tab could not.
func (s *startScript) stateChanged(t *tab) {
	if s == nil || s.t == nil || s.t != t {
		return
	}
	st := t.sess.Status()
	switch st.State {
	case session.Connecting:
		return
	case session.Disconnected:
		t.report = false // the console says it instead of a message box
		why := plainError(st.Err)
		if why == "" {
			why = "the connection was closed"
		}
		msg := s.giveUp("could not connect to " + st.Target + ": " + why)
		s.app.showConsole(true)
		t.con.print(script.Line{Kind: script.Error, Text: msg})
		return
	}
	s.t = nil
	if err := t.con.runScript(s.path, s); err != nil {
		s.giveUp(err.Error())
		if err != errBusy && !s.exit {
			s.app.unreadable(err)
		}
	}
}

// tabClosed ends the wait for a tab that is going away.
func (s *startScript) tabClosed(t *tab) {
	if s != nil && s.t != nil && s.t == t {
		s.giveUp("the session was closed before it had connected")
	}
}

// giveUp ends the wait without running the script, and returns the message.
func (s *startScript) giveUp(why string) string {
	s.t = nil
	msg := filepath.Base(s.path) + " was not run: " + why
	s.complain(msg)
	s.over(false)
	return msg
}

// over closes the program if that is wanted.
func (s *startScript) over(ok bool) {
	if !s.exit {
		return
	}
	if ok {
		s.app.exitCode = 0
	}
	win.PostMessage(s.app.hwnd, win.WM_CLOSE, 0, 0)
}

// printed copies the script's output. Like ended, it is called on the
// goroutine of the script.
func (s *startScript) printed(l script.Line) {
	switch {
	case s == nil:
	case l.Kind == script.Error:
		s.complain(l.Text)
	case l.Kind == script.Print && s.stdout != nil:
		fmt.Fprintln(s.stdout, l.Text)
	}
}

// complain writes a problem to standard error.
func (s *startScript) complain(msg string) {
	if s.stderr != nil {
		fmt.Fprintln(s.stderr, msg)
	}
}

// ended takes the outcome of the script. Its errors have been printed.
func (s *startScript) ended(t *tab, err error) {
	if errors.Is(err, script.ErrStopped) {
		s.complain(filepath.Base(s.path) + " was stopped")
	}
	if err == nil && s.exit {
		// closing the connection drops what is still queued
		if err = t.sess.WaitSent(lastSend); errors.Is(err, session.ErrTimeout) {
			s.complain(filepath.Base(s.path) + ": the last data could not be sent; check flow control")
		} else {
			err = nil // sent, or the script has disconnected
		}
	}
	s.app.post(func() { s.over(err == nil) })
}
