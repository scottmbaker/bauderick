//go:build windows

package gui

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bauderick/internal/profile"
	"bauderick/internal/serial"
	"bauderick/internal/win"
)

// oddProfile differs from the default in every field.
func oddProfile(t *testing.T) profile.Profile {
	p := profile.Profile{
		Name: "Odd one", Type: profile.TypeTelnet, Port: "COM250", Host: "host.example", TCPPort: 2323,
		Serial:        serial.Config{Baud: 12345, DataBits: 5, Parity: serial.ParityMark, StopBits: "1.5", Flow: serial.FlowDSRDTR},
		AutoReconnect: false, BreakMs: 77, PulseMs: 33,
		Emulation: "VT220", Charset: "CP437", Cols: 132, Rows: 43, Scrollback: 555, SixelMemoryMB: 77, Answerback: " me ",
		NewLineMode: true, RxCRAddsLF: true, RxLFAddsCR: true, Strip8: true, SixelAspect: true, AllowClipboard: true, BackspaceDEL: true,
		LocalEcho: true, EnterSends: "crlf", CharDelayMs: 3, LineDelayMs: 4, SendLineEnd: "none",
		FontName: "Courier New", FontSize: 17, Scheme: "Amber", CursorStyle: "bar", VisualBell: true,
		LogFile: `C:\logs\x.log`, LogFormat: "hex", LogOnConnect: true,
		Macros:     []profile.Macro{{Name: "Reset", Text: `reset\r`}, {Name: "Break", Text: `\x03`}},
		Highlights: profile.HighlightPresets(),
	}
	v, d := reflect.ValueOf(p), reflect.ValueOf(profile.Default())
	for i := 0; i < v.NumField(); i++ {
		if reflect.DeepEqual(v.Field(i).Interface(), d.Field(i).Interface()) {
			t.Errorf("the test does not cover the field %s", v.Type().Field(i).Name)
		}
	}
	return p
}

// TestOptionsRoundTrip checks that every setting goes to a control and
// comes back from it: the copy being edited is reset behind the dialog's
// back, so only the controls still know the values.
func TestOptionsRoundTrip(t *testing.T) {
	a, _ := testApp(t)
	want := oddProfile(t)
	var got profile.Profile
	var ok bool
	a.dialog(func() {
		got, _, ok = a.editProfile(want, editMode{owner: a.hwnd, title: "Test"})
	}, func(d *win.Dlg) {
		for _, g := range a.options.pages {
			a.options.need(g)
		}
		p := profile.Default()
		// these are kept in lists, or chosen in the font dialog
		p.Macros, p.Highlights, p.FontName, p.FontSize = want.Macros, want.Highlights, want.FontName, want.FontSize
		*a.options.p = p
		click(d, win.IDOK)
	})
	if !ok || len(said) > 0 {
		t.Fatalf("not accepted: %q", said)
	}
	if !got.Equal(want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestOptionsInput(t *testing.T) {
	a, tb := testApp(t)
	tb.profile, tb.saved = "Demo", tb.sess.Profile()
	a.dialog(func() { a.optionsDialog(tb, pageMacros) }, func(d *win.Dlg) {
		o := a.options
		if o.shown.name != pageMacros {
			t.Errorf("began at %s", o.shown.name)
		}
		// something wrong on a page that is not shown
		ser := o.find(pageSerial)
		for _, g := range o.pages {
			o.need(g)
		}
		ser.d.SetText(ser.fields[1].id, "fast")
		click(d, win.IDOK)
		if len(said) != 1 || !strings.Contains(said[0], "baud rate") || o.shown != ser {
			t.Errorf("said %q, showing %s", said, o.shown.name)
		}
		ser.d.SetText(ser.fields[1].id, "9600")

		// lists: add, edit, move, remove
		m := o.find(pageMacros)
		id := func(text string) int {
			for _, it := range m.t.Items {
				if strings.ReplaceAll(it.Text, "&", "") == text {
					return it.ID
				}
			}
			t.Fatalf("no button %q", text)
			return 0
		}
		add := func(name, text string) {
			a.dialog(func() { click(m.d, id("Add\u2026")) }, func(d *win.Dlg) {
				d.SetText(100, name)
				d.SetText(101, `bad \q`)
				if s := d.Text(102); !strings.Contains(s, "Not valid") {
					t.Errorf("info %q", s)
				}
				d.SetText(101, text)
				if s := d.Text(102); !strings.HasPrefix(s, "2 bytes") {
					t.Errorf("info %q", s)
				}
				click(d, win.IDOK)
			})
		}
		add("One", `1\r`)
		add("Two", `2\r`)
		add("Three", `3\r`)
		click(m.d, id("Move Up")) // Three, Two
		click(m.d, id("Move Up"))
		click(m.d, id("Move Down"))
		click(m.d, id("Remove")) // One, Three, Two -> without Three
		ap := o.find(pageAppearance)
		for _, it := range ap.t.Items {
			if strings.Contains(it.Text, "Change") {
				click(ap.d, it.ID)
			}
		}
		k := o.find(pageKeywords)
		for _, it := range k.t.Items {
			if strings.Contains(it.Text, "Presets") {
				click(k.d, it.ID)
				click(k.d, it.ID) // not twice
			}
		}
		click(d, win.IDOK)
	})
	p := tb.sess.Profile()
	if len(p.Macros) != 2 || p.Macros[0].Name != "One" || p.Macros[1].Name != "Two" {
		t.Errorf("macros %+v", p.Macros)
	}
	if p.Serial.Baud != 9600 || p.FontName != "Consolas" || p.FontSize != 14 || len(p.Highlights) != 3 {
		t.Errorf("baud %d, font %s %d, %d keywords", p.Serial.Baud, p.FontName, p.FontSize, len(p.Highlights))
	}
	if q, err := a.store.Load("Demo"); err != nil || len(q.Macros) != 2 || tb.changed() {
		t.Errorf("saved profile: %v, %+v", err, q.Macros)
	}

	// Cancel changes nothing
	a.dialog(func() { a.optionsDialog(tb, "") }, func(d *win.Dlg) {
		s := a.options.find(pageSending)
		a.options.need(s)
		setCheck(s.d, s.fields[0].id, true)
		click(d, win.IDCANCEL)
	})
	if tb.sess.Profile().LocalEcho {
		t.Error("Cancel kept a change")
	}
}

// TestMacroListFocus uses buttons of the macro list that turn themselves off:
// the keyboard must keep working.
func TestMacroListFocus(t *testing.T) {
	a, tb := testApp(t)
	edit(tb, func(p *profile.Profile) { p.Macros = []profile.Macro{{Name: "a", Text: "a"}, {Name: "b", Text: "b"}} })
	a.dialog(func() { a.optionsDialog(tb, pageMacros) }, func(d *win.Dlg) {
		page := a.options.find(pageMacros).d
		var remove, down int
		for _, it := range a.options.find(pageMacros).t.Items {
			switch it.Text {
			case "&Remove":
				remove = it.ID
			case "Move &Down":
				down = it.ID
			}
		}
		win.SetFocus(page.Item(down))
		click(page, down)
		focusInside(t, "Move Down to the end", d)
		win.SetFocus(page.Item(remove))
		click(page, remove)
		click(page, remove)
		focusInside(t, "last macro removed", d)
		d.End(0)
	})
}

func TestCheckStopBits(t *testing.T) {
	for _, c := range []struct {
		stop string
		data int
		ok   bool
	}{{"1", 5, true}, {"1", 8, true}, {"1.5", 5, true}, {"1.5", 8, false}, {"2", 5, false}, {"2", 8, true}} {
		if msg := checkStopBits(serial.Config{StopBits: c.stop, DataBits: c.data}); (msg == "") != c.ok {
			t.Errorf("%s stop bits with %d data bits: %q", c.stop, c.data, msg)
		}
	}
}

// TestOptionsErrors has something wrong on a page that is not showing: OK goes
// to that page and the control concerned.
func TestOptionsErrors(t *testing.T) {
	a, _ := testApp(t)
	for name, c := range map[string]struct {
		change func(p *profile.Profile)
		page   string
		id     func(o *options) int
		msg    string
	}{
		"no port":       {func(p *profile.Profile) { p.Port = "" }, pageSerial, func(o *options) int { return o.portID }, noPort},
		"stop bits":     {func(p *profile.Profile) { p.Serial.StopBits = "1.5" }, pageSerial, func(o *options) int { return o.stopBitsID }, "1.5 stop bits can only be used with 5 data bits."},
		"space in host": {func(p *profile.Profile) { p.Type, p.Host = profile.TypeTelnet, "two words" }, pageNetwork, func(o *options) int { return o.hostID }, "Enter the host's name or address, such as 192.168.1.20."},
	} {
		p := profile.Default()
		p.Name, p.Port = "Board", "COM251"
		c.change(&p)
		said = nil
		_, ok := a.editOptions(p, pageMacros, func(o *options, d *win.Dlg) {
			click(d, win.IDOK)
			if o.shown.name != c.page || win.GetFocus() != o.shown.d.Item(c.id(o)) {
				t.Errorf("%s: at the page %s, or not on the control", name, o.shown.name)
			}
			click(d, win.IDCANCEL)
		})
		if ok || len(said) != 1 || said[0] != c.msg {
			t.Errorf("%s: accepted %v, said %q", name, ok, said)
		}
	}
}

// TestOptionsNumber leaves a page with a number that is out of range.
func TestOptionsNumber(t *testing.T) {
	a, _ := testApp(t)
	p := profile.Default()
	p.Name, p.Port, p.FitWindow = "Board", "COM251", false
	q, ok := a.editOptions(p, pageTerminal, func(o *options, d *win.Dlg) {
		g := o.shown
		cols := 0
		for _, f := range g.fields {
			if g.d.Text(f.id) == "80" {
				cols = f.id
			}
		}
		g.d.SetText(cols, "1000")
		win.TreeSelect(d.Item(idOptTree), o.find(pageLogging).item)
		click(d, win.IDOK)
		if len(said) != 1 || said[0] != "The number of columns must be a number from 2 to 500." {
			t.Errorf("said %q", said)
		}
		if o.shown != g || win.GetFocus() != g.d.Item(cols) {
			t.Errorf("at the page %s, or not on the control", o.shown.name)
		}
		g.d.SetText(cols, "100")
		click(d, win.IDOK)
	})
	if !ok || q.Cols != 100 {
		t.Errorf("accepted %v with %d columns", ok, q.Cols)
	}
}

func TestKeyword(t *testing.T) {
	a, _ := testApp(t)
	const idPattern, idRegex, idCase, idColor = 100, 101, 102, 103
	h := profile.Highlight{Pattern: "old", Color: 0xff0000}
	ok := false
	a.dialog(func() { ok = keywordDialog(a, a.hwnd, &h) }, func(d *win.Dlg) {
		setCheck(d, idRegex, true)
		d.SetText(idPattern, "E(")
		click(d, win.IDOK)
		if len(said) != 1 || said[0] != "Missing closing ): E(." || win.GetFocus() != d.Item(idPattern) {
			t.Errorf("said %q", said)
		}
		if h.Pattern != "old" {
			t.Errorf("the pattern became %q", h.Pattern)
		}
		d.SetText(idPattern, `E\d+`)
		setCheck(d, idCase, true)
		click(d, idColor)
		click(d, win.IDOK)
	})
	if want := (profile.Highlight{Pattern: `E\d+`, Regex: true, MatchCase: true, Color: 0x123456}); !ok || h != want {
		t.Errorf("accepted %v: %+v", ok, h)
	}
}

func TestGlobalOptions(t *testing.T) {
	a, _ := testApp(t)
	const received, scripts, logs = idGlobDirs, idGlobDirs + 2, idGlobDirs + 4
	gone := filepath.Join(t.TempDir(), "gone")
	a.settings.TransferDir, a.settings.ScriptDir, a.settings.LogDir = "", gone, ""
	a.dialog(a.globalOptionsDialog, func(d *win.Dlg) {
		if s := d.Text(received); s != win.KnownFolder(win.Downloads) {
			t.Errorf("the default shown for received files is %q", s)
		}
		d.SetText(logs, gone)
		click(d, win.IDOK)
		if len(said) != 1 || said[0] != "There is no such folder." || win.GetFocus() != d.Item(logs) {
			t.Errorf("said %q", said)
		}
		answers.folder = "" // cancelled
		click(d, logs+1)
		if s := d.Text(logs); s != gone {
			t.Errorf("the folder is %q after cancelling Browse", s)
		}
		answers.folder = t.TempDir()
		click(d, logs+1)
		d.SetChecked(idGlobConfirm, false)
		click(d, win.IDOK)
	})
	for _, s := range []profile.App{a.settings, a.store.LoadApp()} {
		if s.TransferDir != "" || s.ScriptDir != gone {
			t.Errorf("folders that were not touched became %q and %q", s.TransferDir, s.ScriptDir)
		}
		if s.LogDir != answers.folder || s.ConfirmClose {
			t.Errorf("the folder for logs is %q, asking %v", s.LogDir, s.ConfirmClose)
		}
	}
	a.dialog(a.globalOptionsDialog, func(d *win.Dlg) {
		d.SetText(logs, "")
		click(d, win.IDOK)
	})
	if a.settings.LogDir != "" {
		t.Errorf("the folder for logs is %q after clearing it", a.settings.LogDir)
	}
}
