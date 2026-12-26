//go:build windows

package gui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bauderick/internal/profile"
	"bauderick/internal/win"
)

func TestSessionsDialog(t *testing.T) {
	a, _ := testApp(t)
	list := func(d *win.Dlg) (out []string) {
		h := d.Item(idSesList)
		for i := 0; i < win.ListCount(h); i++ {
			out = append(out, win.ListText(h, i, 0)+"|"+win.ListText(h, i, 1)+"|"+win.ListText(h, i, 2))
		}
		return out
	}
	expect := func(d *win.Dlg, when string, want ...string) {
		t.Helper()
		if got := list(d); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	a.dialog(a.sessionsDialog, func(d *win.Dlg) {
		if d.Enabled(win.IDOK) || !win.IsVisible(d.Item(idSesEmpty)) {
			t.Error("an empty list offers to connect")
		}
		a.dialog(func() { click(d, idSesNew) }, func(e *win.Dlg) {
			o := a.options
			c, n := o.find(pageConnection), o.find(pageNetwork)
			o.need(n)
			click(e, win.IDOK) // it has no name yet
			c.d.SetText(c.fields[0].id, "Lab box")
			choose(c.d, c.fields[1].id, 1)
			n.d.SetText(o.hostID, "10.0.0.5")
			click(e, win.IDOK)
		})
		if len(said) != 1 || !strings.Contains(said[0], "name") {
			t.Errorf("said %q", said)
		}
		expect(d, "new", "Lab box|tcp 10.0.0.5:23|Raw TCP")
		click(d, idSesDup)
		expect(d, "duplicate", "Lab box|tcp 10.0.0.5:23|Raw TCP", "Lab box copy|tcp 10.0.0.5:23|Raw TCP")
		a.dialog(func() { click(d, idSesRename) }, func(e *win.Dlg) { e.SetText(idAsk, "Demo box"); click(e, win.IDOK) })
		a.dialog(func() { click(d, idSesEdit) }, func(e *win.Dlg) {
			c := a.options.find(pageConnection)
			choose(c.d, c.fields[1].id, 3)
			c.d.SetText(c.fields[0].id, "lab BOX") // taken, but for the case
			click(e, win.IDOK)
			c.d.SetText(c.fields[0].id, "A demo")
			click(e, win.IDOK)
		})
		expect(d, "edit", "A demo|demo|Demo", "Lab box|tcp 10.0.0.5:23|Raw TCP")
		win.ListSelect(d.Item(idSesList), 1)
		answers.yes = false
		click(d, idSesDelete)
		answers.yes = true
		if len(list(d)) != 2 {
			t.Error("deleted without consent")
		}
		click(d, idSesDelete)
		expect(d, "delete", "A demo|demo|Demo")
		click(d, win.IDOK)
	})
	tb := a.current
	if len(a.tabs) != 2 || tb.name != "A demo" || tb.profile != "A demo" || tb.changed() {
		t.Fatalf("%d tabs, current %q of %q", len(a.tabs), tb.name, tb.profile)
	}
}

// saveDemo saves a session with the demo device.
func saveDemo(a *App, name string) {
	p := profile.Default()
	p.Name, p.Type = name, profile.TypeDemo
	a.store.Save(p)
}

func TestSave(t *testing.T) {
	a, _ := testApp(t)
	saveDemo(a, "A demo")
	tb := a.openProfile("A demo", true)
	a.runCommand(cmdZoomIn)
	if ok, _ := a.commands[cmdSave].state(); !ok || !tb.changed() {
		t.Error("a change is not noticed")
	}
	a.runCommand(cmdSave)
	if p, _ := a.store.Load("A demo"); p.FontSize != 12 || tb.changed() {
		t.Errorf("saved font size %d", p.FontSize)
	}
}

func TestSaveAs(t *testing.T) {
	a, tb := testApp(t)
	a.dialog(func() { a.runCommand(cmdSaveAs) }, func(d *win.Dlg) { d.SetText(idAsk, "Other"); click(d, win.IDOK) })
	if tb.profile != "Other" || tb.name != "Other" || !a.store.Exists("Other") {
		t.Errorf("after Save As: %q", tb.profile)
	}
}

func TestSavedMenu(t *testing.T) {
	a, _ := testApp(t)
	saveDemo(a, "A demo")
	saveDemo(a, "Other")
	if m := savedMenu(a); len(m) != 2 || m[1].text != "&2  Other" {
		t.Errorf("menu %+v", m)
	}
}

// TestOpenOnly opens a session from the list without connecting it.
func TestOpenOnly(t *testing.T) {
	a, _ := testApp(t)
	saveDemo(a, "Other")
	a.dialog(a.sessionsDialog, func(d *win.Dlg) { click(d, idSesOpen) })
	if st := a.current.sess.Status(); a.current.name != "Other" || st.State != 0 {
		t.Errorf("%s is %v", a.current.name, st.State)
	}
}

// TestDamagedFiles checks that the user hears of files that cannot be read,
// and can get rid of them.
func TestDamagedFiles(t *testing.T) {
	a, _ := testApp(t)
	saveDemo(a, "Good")
	bad := filepath.Join(a.store.Dir, "profiles", "Bad board.json")
	os.WriteFile(bad, []byte(`{"name":"Bad bo`), 0o644)
	a.reportDamage(errors.New("the settings file was damaged"))
	a.pump()
	if len(said) != 1 || said[0] != "The settings file was damaged." || a.parts[partState] != "The saved session \"Bad board\" is damaged; see File > Sessions" {
		t.Errorf("said %q, status bar %q", said, a.parts[partState])
	}
	said = nil
	a.dialog(a.sessionsDialog, func(d *win.Dlg) {
		h := d.Item(idSesList)
		if n, s := win.ListCount(h), win.ListText(h, 1, 0); n != 2 || s != "Bad board (damaged: the file is not valid JSON near line 1)" {
			t.Errorf("%d rows, the last %q", n, s)
		}
		click(d, idSesReveal)
		win.ListSelect(h, 1)
		if d.Enabled(win.IDOK) || d.Enabled(idSesOpen) || d.Enabled(idSesEdit) || d.Enabled(idSesRename) || !d.Enabled(idSesDelete) || !d.Enabled(idSesReveal) {
			t.Error("the wrong buttons are enabled for a damaged file")
		}
		if s := d.Text(idSesNote); !strings.Contains(s, "Bad board.json cannot be read") {
			t.Errorf("note %q", s)
		}
		click(d, idSesReveal)
		click(d, win.IDOK) // does nothing
		answers.yes = false
		click(d, idSesDelete)
		if win.ListCount(h) != 2 {
			t.Error("deleted without consent")
		}
		answers.yes = true
		win.ListSelect(h, 1)
		click(d, idSesDelete)
		if _, err := os.Stat(bad); err == nil || win.ListCount(h) != 1 {
			t.Error("not deleted")
		}
		d.End(0)
	})
	if len(said) != 4 || said[0] != "reveal "+a.store.File("Good") || said[1] != "reveal "+bad {
		t.Errorf("said %q", said)
	}
	if len(a.tabs) != 1 {
		t.Error("something was opened")
	}
}

func TestMissingProfile(t *testing.T) {
	a, _ := testApp(t)
	if a.openProfile("nowhere", true) != nil || len(said) != 1 || said[0] != `There is no saved session named "nowhere".` {
		t.Errorf("said %q", said)
	}
}

// TestPortGone opens the New Session dialog when the port used last is not
// plugged in: another one must not be chosen in its place.
func TestPortGone(t *testing.T) {
	a, _ := testApp(t)
	p := profile.Default()
	p.Port = "COM251"
	a.settings.LastNew = &p
	a.dialog(a.newSessionDialog, func(d *win.Dlg) {
		if s := d.Text(idPort); s != "COM251 - not present" {
			t.Errorf("port %q", s)
		}
		click(d, idRefresh)
		if s := d.Text(idPort); s != "COM251 - not present" {
			t.Errorf("port %q after Refresh", s)
		}
		d.End(0) // never OK: this would open a port
	})
}

// TestPortsChanged tells the dialogs that a device came or went.
func TestPortsChanged(t *testing.T) {
	a, tb := testApp(t)
	a.dialog(a.newSessionDialog, func(d *win.Dlg) {
		n := win.SendMessage(d.Item(idPort), win.CB_GETCOUNT, 0, 0)
		win.SendMessage(d.Item(idPort), win.CB_RESETCONTENT, 0, 0)
		win.SendMessage(d.Hwnd, win.WM_DEVICECHANGE, 7, 0)
		if m := win.SendMessage(d.Item(idPort), win.CB_GETCOUNT, 0, 0); m != n || m == 0 {
			t.Errorf("%d ports listed again, %d before", m, n)
		}
		d.End(0)
	})
	edit(tb, func(p *profile.Profile) { p.Port = "COM251" })
	a.dialog(func() { a.optionsDialog(tb, pageSerial) }, func(d *win.Dlg) {
		g := a.options.find(pageSerial)
		win.SendMessage(d.Hwnd, win.WM_DEVICECHANGE, 7, 0)
		if s := g.d.Text(a.options.portID); s != "COM251 - not present" {
			t.Errorf("chosen port %q", s)
		}
		d.End(0)
	})
}

// TestDeleteFocus deletes the last session, which turns the Delete button off:
// the keyboard must keep working.
func TestDeleteFocus(t *testing.T) {
	a, _ := testApp(t)
	saveDemo(a, "only")
	a.dialog(a.sessionsDialog, func(d *win.Dlg) {
		win.SetFocus(d.Item(idSesDelete))
		click(d, idSesDelete)
		focusInside(t, "last session deleted", d)
		d.End(0)
	})
}

// TestNewSessionInput enters what cannot be used: the dialog stays open, with
// the focus on the control concerned.
func TestNewSessionInput(t *testing.T) {
	a, _ := testApp(t)
	p := profile.Default()
	p.Port = "COM251"
	a.settings.LastNew = &p
	a.dialog(a.newSessionDialog, func(d *win.Dlg) {
		refused := func(id int, want string) {
			t.Helper()
			said = nil
			click(d, win.IDOK)
			if len(said) != 1 || said[0] != want {
				t.Errorf("said %q, want %q", said, want)
			}
			if f := win.GetFocus(); f != d.Item(id) && !win.IsChild(d.Item(id), f) {
				t.Errorf("%s: the focus is not on the control", want)
			}
		}
		d.SetText(idBaud, "fast")
		refused(idBaud, "The baud rate must be a whole number, such as 115200.")
		d.SetText(idBaud, "9,600")
		choose(d, idStopBits, 1)
		refused(idStopBits, "1.5 stop bits can only be used with 5 data bits.")
		choose(d, idDataBits, 0)
		choose(d, idStopBits, 2)
		refused(idStopBits, "2 stop bits cannot be used with 5 data bits; choose 1 or 1.5.")
		choose(d, idType, 1)
		d.SetText(idHost, "two words")
		refused(idHost, "Enter the host's name or address, such as 192.168.1.20.")
		d.SetText(idHost, "localhost")
		d.SetText(idTCPPort, "65536")
		refused(idTCPPort, "The TCP port must be a number from 1 to 65535.")
		d.End(0)
	})
	if len(a.tabs) != 1 {
		t.Error("a session was opened")
	}
}

func TestRenameTab(t *testing.T) {
	a, tb := testApp(t)
	a.dialog(func() { a.runCommand(cmdRenameTab) }, func(d *win.Dlg) {
		d.SetText(idAsk, "  ")
		click(d, win.IDOK)
		if len(said) != 1 || said[0] != "The tab needs a name." || tb.name != "Demo" {
			t.Errorf("said %q, the tab is %q", said, tb.name)
		}
		d.SetText(idAsk, " Board 7 ")
		click(d, win.IDOK)
	})
	if tb.name != "Board 7" || !strings.Contains(win.Text(a.hwnd), "Board 7") {
		t.Errorf("the tab is %q, the window %q", tb.name, win.Text(a.hwnd))
	}
}
