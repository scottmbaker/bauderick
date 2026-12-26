//go:build windows

package gui

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"bauderick/internal/profile"
	"bauderick/internal/serial"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// editMode says what the options dialog is used for.
type editMode struct {
	owner win.HWND
	title string
	check func(name string) error // refuses a name; nil accepts any
	save  string                  // offer to save to this profile as well
	page  string                  // page to begin with
}

// Pages of the options dialog.
const (
	pageConnection = "Connection"
	pageSerial     = "Serial Port"
	pageNetwork    = "Network"
	pageTerminal   = "Terminal"
	pageModes      = "Modes"
	pageAdvanced   = "Graphics and Advanced"
	pageSending    = "Sending"
	pageMacros     = "Macros"
	pageAppearance = "Appearance"
	pageKeywords   = "Keywords"
	pageLogging    = "Logging"
)

const (
	pageW, pageH = 250, 206 // in dialog units
	optTreeW     = 104
	idOptTree    = 100
	idOptTitle   = 101
	idOptSave    = 102
	idOptFirst   = 200 // controls of the pages
)

// field ties a control to a setting.
type field struct {
	id    int
	load  func(d *win.Dlg)
	store func(d *win.Dlg) string // returns what is wrong with the input
}

// optPage is one page of the options dialog, built from a win.Dialog.
type optPage struct {
	name   string
	parent string
	t      *win.Dialog
	d      *win.Dlg // nil until the page is first shown
	item   uintptr  // in the tree
	fields []field
	init   func(d *win.Dlg)
	on     func(d *win.Dlg, id, code int) bool
	notify func(d *win.Dlg, h *win.NMHDR, lp uintptr) uintptr
	msg    func(d *win.Dlg, msg uint32, wp, lp uintptr) (uintptr, bool)
}

// options is the options dialog while it is open. The controls are tied to
// p, a copy of the profile being edited.
type options struct {
	app    *App
	mode   editMode
	p      *profile.Profile
	pages  []*optPage
	d      *win.Dlg
	shown  *optPage
	nextID int
	save   bool
	bold   win.HGDIOBJ

	// controls that a check of several settings can find fault with
	portID, stopBitsID, hostID int
}

func (o *options) id() int { o.nextID++; return o.nextID - 1 }

func (o *options) page(name, parent string) *optPage {
	g := &optPage{name: name, parent: parent, t: &win.Dialog{W: pageW, H: pageH}}
	o.pages = append(o.pages, g)
	return g
}

func (g *optPage) bind(id int, load func(d *win.Dlg), store func(d *win.Dlg) string) int {
	g.fields = append(g.fields, field{id, load, store})
	return id
}

func (o *options) check(g *optPage, text string, x, y, w int, v *bool) int {
	id := o.id()
	g.t.Check(id, text, x, y, w)
	return g.bind(id, func(d *win.Dlg) { d.SetChecked(id, *v) }, func(d *win.Dlg) string { *v = d.Checked(id); return "" })
}

func (o *options) number(g *optPage, x, y, w int, v *int, lo, hi int, what string) int {
	id := o.id()
	g.t.Edit(id, x, y, w, win.ES_NUMBER)
	return g.bind(id, func(d *win.Dlg) { d.SetInt(id, *v) },
		func(d *win.Dlg) string { return readNumber(d, id, v, lo, hi, what) })
}

func (o *options) text(g *optPage, x, y, w int, v *string) int {
	id := o.id()
	g.t.Edit(id, x, y, w, 0)
	return g.bind(id, func(d *win.Dlg) { d.SetText(id, *v) }, func(d *win.Dlg) string { *v = strings.TrimSpace(d.Text(id)); return "" })
}

// choice is a drop-down list; values are what the profile stores for names.
func (o *options) choice(g *optPage, x, y, w int, names, values []string, get func() string, set func(string)) int {
	id := o.id()
	g.t.Combo(id, x, y, w)
	return g.bind(id, func(d *win.Dlg) { d.SetCombo(id, names, indexOf(values, get(), 0)) },
		func(d *win.Dlg) string {
			if i := d.ComboSel(id); i >= 0 {
				set(values[i])
			}
			return ""
		})
}

func (o *options) choiceOf(g *optPage, x, y, w int, names, values []string, v *string) int {
	return o.choice(g, x, y, w, names, values, func() string { return *v }, func(s string) { *v = s })
}

// editProfile shows the options dialog for a copy of p. It returns the
// edited profile, and whether to save it to the profile mode.save.
func (a *App) editProfile(p profile.Profile, mode editMode) (q profile.Profile, save, ok bool) {
	p.Normalize()
	p = p.Clone()
	o := &options{app: a, mode: mode, p: &p, nextID: idOptFirst, save: mode.save != ""}
	o.connectionPage()
	o.serialPage()
	o.networkPage()
	o.terminalPages()
	o.sendingPages()
	o.appearancePages()
	o.loggingPage()
	a.options = o
	defer func() { a.options = nil }()
	if !o.run() {
		return p, false, false
	}
	p.Normalize()
	return p, o.save, true
}

func (o *options) run() bool {
	const treeW, h = optTreeW, 254
	t := &win.Dialog{Title: o.mode.title, W: treeW + pageW + 24, H: h}
	t.Add(win.Item{Class: win.WC_TREEVIEW, ID: idOptTree, X: 8, Y: 8, W: treeW, H: h - 36, ExStyle: win.WS_EX_CLIENTEDGE,
		Style: win.WS_TABSTOP | win.TVS_HASBUTTONS | win.TVS_LINESATROOT | win.TVS_SHOWSELALWAYS | win.TVS_FULLROWSELECT})
	t.Add(win.Item{Class: win.WC_STATIC, ID: idOptTitle, X: treeW + 16, Y: 8, W: pageW, H: 11})
	t.Add(win.Item{Class: win.WC_STATIC, ID: -1, X: treeW + 16, Y: 20, W: pageW, H: 1, Style: win.SS_ETCHEDH})
	if o.mode.save != "" {
		t.Check(idOptSave, "Also sa&ve to the session \""+strings.ReplaceAll(o.mode.save, "&", "&&")+"\"", 8, h-19, 230)
	}
	t.OKCancel()
	t.OnInit = func(d *win.Dlg) {
		o.d = d
		o.bold = win.BoldFont(d.Hwnd, 115)
		win.SendMessage(d.Item(idOptTitle), win.WM_SETFONT, uintptr(o.bold), 0)
		d.SetChecked(idOptSave, o.save)
		tree := d.Item(idOptTree)
		start := o.pages[0]
		for i, g := range o.pages {
			root := uintptr(0)
			for _, q := range o.pages {
				if q.name == g.parent {
					root = q.item
				}
			}
			g.item = win.TreeAdd(tree, root, g.name, i)
			if g.name == o.mode.page {
				start = g
			}
		}
		for _, g := range o.pages {
			win.TreeExpand(tree, g.item)
		}
		win.TreeSelect(tree, start.item)
		o.show(start)
	}
	t.OnNotify = func(d *win.Dlg, h *win.NMHDR, lp uintptr) uintptr {
		if h.ID == idOptTree && h.Code == win.TVN_SELCHANGED {
			o.show(o.pages[win.TreeSelected(lp)])
		}
		return 0
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		if id == win.IDOK && code == win.BN_CLICKED {
			if !o.store() {
				return true
			}
			o.save = d.Checked(idOptSave)
		}
		return false
	}
	t.OnMessage = func(d *win.Dlg, msg uint32, wp, lp uintptr) (uintptr, bool) {
		if msg == win.WM_DEVICECHANGE { // only top-level windows are told
			if g := o.find(pageSerial); g.d != nil {
				win.SendMessage(g.d.Hwnd, msgPortsChanged, 0, 0)
			}
			return 1, true
		}
		return 0, false
	}
	t.OnDestroy = func(*win.Dlg) { win.DeleteObject(o.bold) }
	return t.Run(o.mode.owner) == win.IDOK
}

// need makes the window of a page if it has none yet. Making them all at
// once would take most of a second.
func (o *options) need(g *optPage) {
	if g.d != nil {
		return
	}
	g.t.OnInit = func(d *win.Dlg) {
		for _, f := range g.fields {
			f.load(d)
		}
		if g.init != nil {
			g.init(d)
		}
	}
	g.t.OnCommand = g.on
	g.t.OnNotify = g.notify
	g.t.OnMessage = g.msg
	x, y := o.d.Units(optTreeW+16, 25)
	g.d = g.t.Child(o.d.Hwnd, x, y)
	// after the tree in the tab order, before the buttons
	win.SetWindowPos(g.d.Hwnd, o.d.Item(idOptTree), 0, 0, 0, 0, win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOACTIVATE)
}

func (o *options) show(g *optPage) {
	if g == o.shown {
		return
	}
	o.need(g)
	if o.shown != nil {
		o.shown.d.Show(false)
	}
	o.shown = g
	o.d.SetText(idOptTitle, g.name)
	g.d.Show(true)
}

// store reads the pages that were shown into the profile and checks it. If
// something is wrong it goes to the control concerned, says so and returns
// false.
func (o *options) store() bool {
	for _, g := range o.pages {
		if g.d == nil {
			continue
		}
		for _, f := range g.fields {
			if msg := f.store(g.d); msg != "" {
				o.bad(g, f.id, msg)
				return false
			}
		}
	}
	// what depends on more than one control
	page, id, msg := "", 0, ""
	switch o.p.Type {
	case profile.TypeSerial:
		page, id, msg = pageSerial, o.stopBitsID, checkStopBits(o.p.Serial)
		if o.p.Port == "" {
			id, msg = o.portID, noPort
		}
	case profile.TypeTCP, profile.TypeTelnet:
		page, id, msg = pageNetwork, o.hostID, checkHost(o.p.Host)
	}
	if msg != "" {
		o.bad(o.find(page), id, msg)
	}
	return msg == ""
}

func (o *options) bad(g *optPage, id int, msg string) {
	win.TreeSelect(o.d.Item(idOptTree), g.item)
	o.show(g)
	o.app.alert(o.d.Hwnd, msg)
	win.SendMessage(o.d.Hwnd, win.WM_NEXTDLGCTL, uintptr(g.d.Item(id)), 1)
}

func (o *options) find(name string) *optPage {
	for _, g := range o.pages {
		if g.name == name {
			return g
		}
	}
	return nil
}

func (o *options) connectionPage() {
	g, p := o.page(pageConnection, ""), o.p
	g.t.Label(-1, "&Name:", 0, 4, 60)
	nameID := o.id()
	g.t.Edit(nameID, 70, 2, 170, 0)
	g.bind(nameID, func(d *win.Dlg) { d.SetText(nameID, p.Name) }, func(d *win.Dlg) string {
		s := strings.TrimSpace(d.Text(nameID))
		err := profile.ValidName(s)
		if err == nil && o.mode.check != nil {
			err = o.mode.check(s)
		}
		if err != nil {
			return sentence(err)
		}
		p.Name = s
		return ""
	})
	g.t.Label(-1, "Connect &to:", 0, 22, 60)
	o.choiceOf(g, 70, 20, 100, connLabels, connTypes, &p.Type)
	g.t.Para(-1, "The Serial Port and Network pages say where. A change there takes effect the next time the session connects.", 70, 38, 176, 26)
	g.t.Group(-1, "When the connection is lost", 0, 70, 246, 44)
	o.check(g, "&Reconnect by itself when the port or host is back", 8, 84, 230, &p.AutoReconnect)
	g.t.Label(-1, "Not after a network host has closed the connection, as on logout.", 19, 97, 224)
	g.t.Group(-1, "File transfers", 0, 122, 246, 44)
	o.check(g, "Receive when the device starts to send with &ZMODEM", 8, 136, 230, &p.ZmodemAuto)
	g.t.Label(-1, "Files go to the folder that was used last. None is overwritten.", 19, 149, 224)
}

func (o *options) serialPage() {
	g, p := o.page(pageSerial, pageConnection), o.p
	o.portID = o.id()
	refreshID := o.id()
	ports := portBox{id: o.portID}
	g.t.Label(-1, "&Port:", 0, 4, 50).Combo(o.portID, 58, 2, 136).Button(refreshID, "R&efresh", 198, 1, 48)
	g.bind(o.portID, func(d *win.Dlg) { ports.fill(d, p.Port) }, func(d *win.Dlg) string {
		p.Port = ports.chosen(d)
		return ""
	})
	g.on = func(d *win.Dlg, id, code int) bool {
		if id == refreshID {
			ports.fill(d, ports.chosen(d))
			return true
		}
		return false
	}
	g.msg = func(d *win.Dlg, msg uint32, wp, lp uintptr) (uintptr, bool) {
		if msg == msgPortsChanged {
			ports.fill(d, ports.chosen(d))
			return 0, true
		}
		return 0, false
	}

	g.t.Label(-1, "&Baud rate:", 0, 22, 50)
	baudID := o.id()
	g.t.ComboEdit(baudID, 58, 20, 60)
	g.bind(baudID, func(d *win.Dlg) {
		d.SetCombo(baudID, baudStrings(), -1)
		d.SetText(baudID, strconv.Itoa(p.Serial.Baud))
	}, func(d *win.Dlg) string { return readBaud(d, baudID, &p.Serial.Baud) })
	g.t.Label(-1, "&Data bits:", 130, 22, 44)
	o.choice(g, 186, 20, 60, dataBits, dataBits, func() string { return strconv.Itoa(p.Serial.DataBits) }, func(s string) { p.Serial.DataBits, _ = strconv.Atoi(s) })
	g.t.Label(-1, "P&arity:", 0, 40, 50)
	o.choice(g, 58, 38, 60, serial.Parities(), serial.Parities(), func() string { return string(p.Serial.Parity) }, func(s string) { p.Serial.Parity = serial.Parity(s) })
	g.t.Label(-1, "&Stop bits:", 130, 40, 44)
	o.stopBitsID = o.choiceOf(g, 186, 38, 60, serial.StopBitsList(), serial.StopBitsList(), &p.Serial.StopBits)
	g.t.Label(-1, "&Flow control:", 0, 58, 50)
	o.choice(g, 58, 56, 60, serial.Flows(), serial.Flows(), func() string { return string(p.Serial.Flow) }, func(s string) { p.Serial.Flow = serial.Flow(s) })

	g.t.Group(-1, "Lines when the port opens", 0, 78, 246, 44)
	o.check(g, "Raise DT&R", 8, 92, 60, &p.Serial.DTR)
	o.check(g, "Raise RTS", 80, 92, 60, &p.Serial.RTS)
	g.t.Label(-1, "Many boards reset or start their boot loader on these lines.", 8, 107, 230)
	g.t.Label(-1, "Brea&k length:", 0, 134, 64)
	o.number(g, 66, 132, 36, &p.BreakMs, 1, profile.MaxMs, "The break length")
	g.t.Label(-1, "ms", 106, 134, 16)
	g.t.Label(-1, "P&ulse length:", 130, 134, 54)
	o.number(g, 186, 132, 36, &p.PulseMs, 1, profile.MaxMs, "The pulse length")
	g.t.Label(-1, "ms", 226, 134, 16)
}

func (o *options) networkPage() {
	g, p := o.page(pageNetwork, pageConnection), o.p
	g.t.Label(-1, "&Host:", 0, 4, 50)
	o.hostID = o.text(g, 58, 2, 188, &p.Host)
	g.t.Label(-1, "TCP &port:", 0, 22, 50)
	o.number(g, 58, 20, 40, &p.TCPPort, 1, 65535, "The TCP port")
	g.t.Para(-1, "Used for raw TCP, as with serial port servers, and for Telnet. Telnet usually is port 23.", 58, 38, 188, 26)
}

func (o *options) terminalPages() {
	g, p := o.page(pageTerminal, ""), o.p
	g.t.Label(-1, "&Emulation:", 0, 4, 60)
	o.choiceOf(g, 70, 2, 80, term.EmulationNames(), term.EmulationNames(), &p.Emulation)
	g.t.Label(-1, "&Character set:", 0, 22, 60)
	o.choiceOf(g, 70, 20, 80, term.CharsetNames(), term.CharsetNames(), &p.Charset)
	g.t.Group(-1, "Size", 0, 42, 246, 44)
	fit := o.check(g, "&Fit the grid to the window", 8, 56, 120, &p.FitWindow)
	g.t.Label(-1, "Co&lumns:", 8, 71, 34)
	cols := o.number(g, 70, 69, 30, &p.Cols, 2, 500, "The number of columns")
	g.t.Label(-1, "Ro&ws:", 112, 71, 24)
	rows := o.number(g, 138, 69, 30, &p.Rows, 1, 300, "The number of rows")
	enable := func(d *win.Dlg) { d.Enable(!d.Checked(fit), cols, rows) }
	g.init = enable
	g.on = func(d *win.Dlg, id, code int) bool {
		if id == fit {
			enable(d)
		}
		return false
	}
	g.t.Label(-1, "&Scrollback lines:", 0, 98, 66)
	o.number(g, 70, 96, 44, &p.Scrollback, 0, 1000000, "The number of scrollback lines")
	g.t.Label(-1, "&Answerback:", 0, 116, 66)
	ansID := o.id()
	g.t.Edit(ansID, 70, 114, 120, 0)
	g.bind(ansID, func(d *win.Dlg) { d.SetText(ansID, p.Answerback) }, func(d *win.Dlg) string { p.Answerback = d.Text(ansID); return "" })
	g.t.Label(-1, "Sent when the device asks who is there (ENQ).", 70, 130, 176)

	g = o.page(pageModes, pageTerminal)
	for i, m := range []struct {
		text string
		v    *bool
	}{
		{"&Wrap long lines", &p.AutoWrap},
		{"&New line mode: Enter sends CR LF, and a received LF starts a new line", &p.NewLineMode},
		{"A received &CR also moves down a line (CR adds LF)", &p.RxCRAddsLF},
		{"A received &LF also returns to the first column (LF adds CR)", &p.RxLFAddsCR},
		{"&Strip the 8th bit of received bytes", &p.Strip8},
		{"Let the device switch &between 80 and 132 columns", &p.ColumnSwitch},
	} {
		o.check(g, m.text, 0, 4+i*15, 246, m.v)
	}

	g = o.page(pageAdvanced, pageTerminal)
	g.t.Group(-1, "Sixel graphics", 0, 0, 246, 60)
	o.check(g, "Show &sixel images", 8, 13, 230, &p.Sixel)
	o.check(g, "Use the &pixel shape of a VT340 (twice as high as wide)", 8, 27, 230, &p.SixelAspect)
	g.t.Label(-1, "Sixel &memory limit:", 8, 43, 66)
	o.number(g, 76, 41, 34, &p.SixelMemoryMB, profile.MinSixelMB, profile.MaxSixelMB, "The sixel memory limit")
	g.t.Label(-1, "MB; the oldest images are dropped first", 114, 43, 130)
	g.t.Group(-1, "The device may", 0, 68, 246, 42)
	o.check(g, "Change the window &title", 8, 81, 230, &p.AllowTitle)
	o.check(g, "Put text on the &clipboard (OSC 52)", 8, 95, 230, &p.AllowClipboard)
	g.t.Group(-1, "Keyboard", 0, 118, 246, 28)
	o.check(g, "&Backspace sends DEL (7F) instead of BS (08)", 8, 131, 230, &p.BackspaceDEL)
}

func (o *options) sendingPages() {
	g, p := o.page(pageSending, ""), o.p
	o.check(g, "&Local echo: show what is sent", 0, 4, 200, &p.LocalEcho)
	g.t.Label(-1, "&Enter sends:", 0, 24, 80)
	o.choiceOf(g, 90, 22, 60, lineEndNames[:3], lineEnds[:3], &p.EnterSends)
	g.t.Label(-1, "Send &bar adds:", 0, 42, 80)
	o.choiceOf(g, 90, 40, 60, lineEndNames, lineEnds, &p.SendLineEnd)
	g.t.Group(-1, "Delays, for devices that cannot keep up", 0, 62, 246, 48)
	g.t.Label(-1, "After each &character:", 8, 78, 78)
	o.number(g, 90, 76, 36, &p.CharDelayMs, 0, profile.MaxMs, "The delay after a character")
	g.t.Label(-1, "ms", 130, 78, 16)
	g.t.Label(-1, "After each l&ine:", 8, 95, 78)
	o.number(g, 90, 93, 36, &p.LineDelayMs, 0, profile.MaxMs, "The delay after a line")
	g.t.Label(-1, "ms", 130, 95, 16)

	g = o.page(pageMacros, pageSending)
	g.t.Para(-1, "Texts to send from the Macros menu, the macro bar or, for the first 12, with Ctrl+Shift+F1 to F12.", 0, 0, 246, 18)
	o.listPage(g, []string{"Name", "Text"}, []int{70, 98}, listEditor{
		count: func() int { return len(p.Macros) },
		cells: func(i int) []string { return []string{p.Macros[i].Name, p.Macros[i].Text} },
		edit: func(i int, owner win.HWND) bool {
			m := profile.Macro{}
			if i < len(p.Macros) {
				m = p.Macros[i]
			}
			if !macroDialog(owner, &m) {
				return false
			}
			if i < len(p.Macros) {
				p.Macros[i] = m
			} else {
				p.Macros = append(p.Macros, m)
			}
			return true
		},
		remove: func(i int) { p.Macros = append(p.Macros[:i:i], p.Macros[i+1:]...) },
		swap:   func(i, j int) { p.Macros[i], p.Macros[j] = p.Macros[j], p.Macros[i] },
	})
}

// listEditor is a list of the profile shown on a page.
type listEditor struct {
	count  func() int
	cells  func(i int) []string
	edit   func(i int, owner win.HWND) bool // i == count() adds one
	remove func(i int)
	swap   func(i, j int)
	color  func(i int) uint32 // of a row's text, if set
	preset func()             // adds examples, if set
}

func (o *options) listPage(g *optPage, titles []string, widths []int, e listEditor) {
	list, add, edit, remove, up, down, preset := o.id(), o.id(), o.id(), o.id(), o.id(), o.id(), o.id()
	g.t.List(list, 0, 20, 182, pageH-22, 0)
	const x, w = 188, 58
	g.t.Button(add, "&Add\u2026", x, 20, w).Button(edit, "&Edit\u2026", x, 38, w).Button(remove, "&Remove", x, 56, w)
	g.t.Button(up, "Move &Up", x, 80, w).Button(down, "Move &Down", x, 98, w)
	if e.preset != nil {
		g.t.Button(preset, "Add &Presets", x, 122, w)
	}
	enable := func(d *win.Dlg) {
		i := win.ListSelected(d.Item(list))
		d.Enable(i >= 0, edit, remove)
		d.Enable(i > 0, up)
		d.Enable(i >= 0 && i < e.count()-1, down)
	}
	fill := func(d *win.Dlg, sel int) {
		h := d.Item(list)
		win.ListClear(h)
		for i := 0; i < e.count(); i++ {
			win.ListAdd(h, e.cells(i)...)
		}
		if sel = min(sel, e.count()-1); sel >= 0 {
			win.ListSelect(h, sel)
		}
		enable(d)
	}
	g.init = func(d *win.Dlg) {
		var px []int
		for _, w := range widths {
			x, _ := d.Units(w, 0)
			px = append(px, x)
		}
		win.ListColumns(d.Item(list), titles, px)
		fill(d, 0)
	}
	g.notify = func(d *win.Dlg, h *win.NMHDR, lp uintptr) uintptr {
		if h.ID != uintptr(list) {
			return 0
		}
		switch h.Code {
		case win.LVN_ITEMCHANGED:
			enable(d)
		case win.NM_DBLCLK:
			if i := win.ListSelected(d.Item(list)); i >= 0 && e.edit(i, o.d.Hwnd) {
				fill(d, i)
			}
		case win.NM_CUSTOMDRAW:
			if e.color != nil {
				return win.ListColor(lp, func(i int) uint32 {
					if i < e.count() {
						return e.color(i)
					}
					return win.SysColor(win.COLOR_WINDOWTEXT)
				})
			}
		}
		return 0
	}
	g.on = func(d *win.Dlg, id, code int) bool {
		if code != win.BN_CLICKED {
			return false
		}
		i := win.ListSelected(d.Item(list))
		switch id {
		case add:
			if n := e.count(); e.edit(n, o.d.Hwnd) {
				fill(d, n)
			}
		case edit:
			if i >= 0 && e.edit(i, o.d.Hwnd) {
				fill(d, i)
			}
		case remove:
			if i >= 0 {
				e.remove(i)
				fill(d, i)
			}
		case up:
			if i > 0 {
				e.swap(i, i-1)
				fill(d, i-1)
			}
		case down:
			if i >= 0 && i < e.count()-1 {
				e.swap(i, i+1)
				fill(d, i+1)
			}
		case preset:
			n := e.count()
			e.preset()
			fill(d, n)
		default:
			return false
		}
		return true
	}
}

// macroDialog edits one macro.
func macroDialog(owner win.HWND, m *profile.Macro) bool {
	const idName, idText, idInfo = 100, 101, 102
	t := &win.Dialog{Title: "Macro", W: 260, H: 116}
	t.Label(-1, "&Name:", 8, 10, 30).Edit(idName, 40, 8, 212, 0)
	t.Label(-1, "&Text:", 8, 28, 30).Edit(idText, 40, 26, 212, 0)
	t.Para(-1, "Write control characters as \\r (Enter), \\n, \\t, \\e (Esc), any byte as \\xHH or octal \\033, and a backslash as \\\\.", 40, 43, 212, 18)
	t.Add(win.Item{Class: win.WC_STATIC, ID: idInfo, X: 40, Y: 66, W: 212, H: 18, Style: win.SS_NOPREFIX})
	t.OKCancel()
	info := func(d *win.Dlg) {
		b, err := profile.Unescape(d.Text(idText))
		if err != nil {
			d.SetText(idInfo, "Not valid: "+err.Error())
			return
		}
		s := count(len(b), "byte")
		if len(b) > 0 {
			s += fmt.Sprintf(":  % X", b[:min(len(b), 32)])
		}
		d.SetText(idInfo, s)
	}
	t.OnInit = func(d *win.Dlg) {
		d.SetText(idName, m.Name)
		d.SetText(idText, m.Text)
		info(d)
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		if id == idText && code == win.EN_CHANGE {
			info(d)
		}
		if id != win.IDOK || code != win.BN_CLICKED {
			return false
		}
		name, text := strings.TrimSpace(d.Text(idName)), d.Text(idText)
		if name == "" {
			d.Error(idName, "Give the macro a name for its menu line and button.")
			return true
		}
		if _, err := profile.Unescape(text); err != nil || text == "" {
			msg := "The macro has no text to send."
			if err != nil {
				msg = sentence(err)
			}
			d.Error(idText, msg)
			return true
		}
		m.Name, m.Text = name, text
		return false
	}
	return t.Run(owner) == win.IDOK
}

func (o *options) appearancePages() {
	g, p := o.page(pageAppearance, ""), o.p
	fontID, changeID, previewID := o.id(), o.id(), o.id()
	g.t.Label(-1, "Font:", 0, 4, 40).Label(fontID, "", 50, 4, 130).Button(changeID, "Change &Font\u2026", 186, 1, 60)
	showFont := func(d *win.Dlg) { d.SetText(fontID, fmt.Sprintf("%s, %d points", p.FontName, p.FontSize)) }
	g.bind(fontID, showFont, func(*win.Dlg) string { return "" })
	g.t.Label(-1, "&Colours:", 0, 22, 40)
	schemeID := o.choiceOf(g, 50, 20, 100, profile.SchemeNames(), profile.SchemeNames(), &p.Scheme)
	g.t.Drawn(previewID, 50, 38, 196, 40)
	boldID := o.check(g, "&Bold text in the bright colours", 50, 82, 190, &p.BoldBright)
	g.t.Group(-1, "Cursor", 0, 100, 246, 32)
	g.t.Label(-1, "&Shape:", 8, 115, 34)
	o.choiceOf(g, 50, 113, 60, []string{"Block", "Underline", "Bar"}, []string{"block", "underline", "bar"}, &p.CursorStyle)
	o.check(g, "Bl&ink", 124, 115, 50, &p.CursorBlink)
	g.t.Group(-1, "When the device rings the bell", 0, 140, 246, 28)
	o.check(g, "&Play a sound", 8, 153, 70, &p.AudibleBell)
	o.check(g, "F&lash the terminal", 90, 153, 100, &p.VisualBell)
	g.on = func(d *win.Dlg, id, code int) bool {
		switch {
		case id == changeID:
			if face, size, ok := o.app.pickFont(o.d.Hwnd, p.FontName, p.FontSize); ok {
				p.FontName, p.FontSize = face, min(max(size, 5), 72)
				showFont(d)
				win.Invalidate(d.Item(previewID))
			}
			return true
		case id == schemeID && code == win.CBN_SELCHANGE, id == boldID:
			win.Invalidate(d.Item(previewID))
		}
		return false
	}
	g.msg = func(d *win.Dlg, msg uint32, wp, lp uintptr) (uintptr, bool) {
		if msg != win.WM_DRAWITEM {
			return 0, false
		}
		s := profile.Schemes[profile.SchemeNames()[max(d.ComboSel(schemeID), 0)]]
		drawPreview(win.DrawItem(lp), s, p.FontName, p.FontSize*win.WindowDPI(d.Hwnd)/72, d.Checked(boldID))
		return 1, true
	}

	g = o.page(pageKeywords, pageAppearance)
	g.t.Para(-1, "Text to show in a colour of its own. Where several match, the first in the list wins.", 0, 0, 246, 18)
	o.listPage(g, []string{"Pattern", "Kind"}, []int{116, 52}, listEditor{
		count: func() int { return len(p.Highlights) },
		cells: func(i int) []string {
			kind := "Text"
			if p.Highlights[i].Regex {
				kind = "Regex"
			}
			if p.Highlights[i].MatchCase {
				kind += ", case"
			}
			return []string{p.Highlights[i].Pattern, kind}
		},
		edit: func(i int, owner win.HWND) bool {
			h := profile.Highlight{Color: 0xf14c4c}
			if i < len(p.Highlights) {
				h = p.Highlights[i]
			}
			if !keywordDialog(o.app, owner, &h) {
				return false
			}
			if i < len(p.Highlights) {
				p.Highlights[i] = h
			} else {
				p.Highlights = append(p.Highlights, h)
			}
			return true
		},
		remove: func(i int) { p.Highlights = append(p.Highlights[:i:i], p.Highlights[i+1:]...) },
		swap:   func(i, j int) { p.Highlights[i], p.Highlights[j] = p.Highlights[j], p.Highlights[i] },
		color:  func(i int) uint32 { return uint32(p.Highlights[i].Color) },
		preset: func() {
			for _, h := range profile.HighlightPresets() {
				if !hasKeyword(p.Highlights, h.Pattern) {
					p.Highlights = append(p.Highlights, h)
				}
			}
		},
	})
}

func hasKeyword(hs []profile.Highlight, pattern string) bool {
	for _, h := range hs {
		if h.Pattern == pattern {
			return true
		}
	}
	return false
}

// drawPreview shows a colour scheme: text in the font and the 16 colours.
func drawPreview(it *win.DRAWITEM, s profile.Scheme, face string, px int, bright bool) {
	f := win.CreateFont(win.Font(face, max(px, 4), false, false))
	b := win.CreateFont(win.Font(face, max(px, 4), true, false))
	it.Paint(func(c *win.Canvas) {
		c.Fill(win.Rect(0, 0, c.W, c.H), s.Bg)
		sw, sh := (c.W-8)/16, c.H/5
		for i, rgb := range s.ANSI {
			c.Fill(win.Rect(4+i*sw, c.H-sh-4, sw-1, sh), rgb)
		}
		c.SetFont(f)
		w, h := c.TextSize("boot: AaBb 0123 ")
		y := max((c.H-sh-4-h)/2, 0)
		c.Text(6, y, "boot: AaBb 0123 ", s.Fg)
		c.SetFont(b)
		red := s.ANSI[1]
		if bright {
			red = s.ANSI[9]
		}
		c.Text(6+w, y, "bold", red)
		bw, _ := c.TextSize("bold ")
		c.Fill(win.Rect(6+w+bw, y, max(px*6/10, 2), h), s.Cursor)
		c.SetFont(win.HGDIOBJ(win.SendMessage(it.Item, win.WM_GETFONT, 0, 0)))
	})
	win.DeleteObject(f)
	win.DeleteObject(b)
}

// keywordDialog edits one highlight.
func keywordDialog(a *App, owner win.HWND, h *profile.Highlight) bool {
	const idPattern, idRegex, idCase, idColor, idSample = 100, 101, 102, 103, 104
	color := uint32(h.Color)
	t := &win.Dialog{Title: "Keyword", W: 240, H: 104}
	t.Label(-1, "&Pattern:", 8, 10, 34).Edit(idPattern, 46, 8, 186, 0)
	t.Check(idRegex, "&Regular expression, such as \\bE\\d+\\b", 46, 26, 180)
	t.Check(idCase, "&Match case", 46, 40, 100)
	t.Label(-1, "Colour:", 8, 58, 34).Drawn(idSample, 46, 56, 70, 13).Button(idColor, "&Choose\u2026", 122, 55, 50)
	t.OKCancel()
	t.OnInit = func(d *win.Dlg) {
		d.SetText(idPattern, h.Pattern)
		d.SetChecked(idRegex, h.Regex)
		d.SetChecked(idCase, h.MatchCase)
	}
	t.OnMessage = func(d *win.Dlg, msg uint32, wp, lp uintptr) (uintptr, bool) {
		if msg != win.WM_DRAWITEM {
			return 0, false
		}
		it := win.DrawItem(lp)
		it.Paint(func(c *win.Canvas) {
			c.Fill(win.Rect(0, 0, c.W, c.H), profile.Schemes["Dark"].Bg)
			c.SetFont(win.HGDIOBJ(win.SendMessage(it.Item, win.WM_GETFONT, 0, 0)))
			w, th := c.TextSize("Sample text")
			c.Text((c.W-w)/2, (c.H-th)/2, "Sample text", color)
		})
		return 1, true
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		switch {
		case id == idColor:
			if rgb, ok := a.pickColor(d.Hwnd, color); ok {
				color = rgb
				win.Invalidate(d.Item(idSample))
			}
			return true
		case id == win.IDOK && code == win.BN_CLICKED:
			x := profile.Highlight{Pattern: d.Text(idPattern), Regex: d.Checked(idRegex), MatchCase: d.Checked(idCase), Color: profile.Color(color)}
			if _, err := x.Compile(); err != nil {
				d.Error(idPattern, sentence(err))
				return true
			}
			*h = x
		}
		return false
	}
	return t.Run(owner) == win.IDOK
}

func (o *options) loggingPage() {
	g, p := o.page(pageLogging, ""), o.p
	browse := o.id()
	g.t.Label(-1, "&File:", 0, 4, 40)
	file := o.text(g, 46, 2, 148, &p.LogFile)
	g.t.Button(browse, "&Browse\u2026", 198, 1, 48)
	g.t.Label(-1, "F&ormat:", 0, 22, 40)
	o.choiceOf(g, 46, 20, 148, logFormatNames, logFormats, &p.LogFormat)
	o.check(g, "&Time on each line (text and hex)", 46, 40, 190, &p.LogTimestamps)
	o.check(g, "&Add to the end of an existing file", 46, 54, 190, &p.LogAppend)
	start := o.check(g, "&Start logging whenever the session connects", 46, 68, 190, &p.LogOnConnect)
	last := len(g.fields) - 1
	store := g.fields[last].store
	g.fields[last].store = func(d *win.Dlg) string {
		store(d)
		p.LogFile = o.app.logPath(p.LogFile)
		if d.Checked(start) && p.LogFile == "" {
			return "Choose a file for the log, or do not start logging on connect."
		}
		return ""
	}
	g.on = func(d *win.Dlg, id, code int) bool {
		if id != browse {
			return false
		}
		dir, name := filepath.Split(d.Text(file))
		if s := o.app.ui.name(o.d.Hwnd, "Log File", dir, name, logFilter, "log"); s != "" {
			d.SetText(file, s)
		}
		return true
	}
}

// optionsDialog edits the settings of a tab, beginning at a page.
func (a *App) optionsDialog(t *tab, page string) {
	p := t.sess.Profile()
	p.Name = t.name
	q, save, ok := a.editProfile(p, editMode{owner: a.hwnd, title: "Session Options - " + t.name, save: t.profile, page: page})
	if !ok || a.tabIndex(t) < 0 {
		return
	}
	name := q.Name
	q.Name = t.sess.Profile().Name
	if err := t.sess.SetProfile(q); err != nil {
		a.errorBox("The port did not accept the new settings, so the old ones stay.\n\n" + plainError(err.Error()))
	}
	t.fontSize = q.FontSize
	if name != t.name {
		a.renameTab(t, name)
	}
	if save && t.profile != "" {
		a.saveTab(t, t.profile)
	}
}

// Controls of the Global Options dialog.
const (
	idGlobConfirm = 100 + iota
	idGlobStart
	idGlobRestore
	idGlobDirs // three groups of a text and a button
)

// globalOptionsDialog edits what belongs to no session.
func (a *App) globalOptionsDialog() {
	s := &a.settings
	dirs := []struct {
		label string
		v     *string
		shown string // the folder in use: a default if *v is empty or gone
	}{
		{"&Received files:", &s.TransferDir, a.transferDir()},
		{"S&cripts:", &s.ScriptDir, a.scriptDir()},
		{"&Logs and saved text:", &s.LogDir, a.logDir()},
	}
	t := &win.Dialog{Title: "Global Options", W: 300, H: 152}
	t.Check(idGlobConfirm, "&Ask before closing a session that is connected or has unsaved changes", 8, 8, 284)
	t.Check(idGlobStart, "&Begin with the list of saved sessions", 8, 22, 280)
	t.Check(idGlobRestore, "Put the &window where it was last time", 8, 36, 280)
	t.Group(-1, "Folders to begin in", 8, 54, 284, 66)
	for i, x := range dirs {
		y := 68 + i*16
		t.Label(-1, x.label, 16, y+2, 74).Edit(idGlobDirs+i*2, 92, y, 142, 0).Button(idGlobDirs+i*2+1, "Browse\u2026", 238, y-1, 48)
	}
	t.OKCancel()
	t.OnInit = func(d *win.Dlg) {
		d.SetChecked(idGlobConfirm, s.ConfirmClose)
		d.SetChecked(idGlobStart, s.StartSessions)
		d.SetChecked(idGlobRestore, s.RestoreWindow)
		for i, x := range dirs {
			d.SetText(idGlobDirs+i*2, x.shown)
		}
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		if i := (id - idGlobDirs) / 2; id > idGlobDirs && i < len(dirs) && (id-idGlobDirs)%2 == 1 {
			if f := a.pickFolderFor(d.Hwnd, "Choose a folder", d.Text(id-1)); f != "" {
				d.SetText(id-1, f)
			}
			return true
		}
		if id != win.IDOK || code != win.BN_CLICKED {
			return false
		}
		for i, x := range dirs {
			if dir := strings.TrimSpace(d.Text(idGlobDirs + i*2)); dir != "" && dir != x.shown && folder(dir, "") == "" {
				d.Error(idGlobDirs+i*2, "There is no such folder.")
				return true
			}
		}
		for i, x := range dirs {
			// a default that was only shown must not become a setting
			if dir := strings.TrimSpace(d.Text(idGlobDirs + i*2)); dir != x.shown {
				*x.v = dir
			}
		}
		s.ConfirmClose, s.StartSessions, s.RestoreWindow = d.Checked(idGlobConfirm), d.Checked(idGlobStart), d.Checked(idGlobRestore)
		return false
	}
	if t.Run(a.hwnd) == win.IDOK {
		a.saveSettings()
	}
}
