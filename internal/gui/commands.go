//go:build windows

package gui

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"bauderick/internal/capture"
	"bauderick/internal/profile"
	"bauderick/internal/serial"
	"bauderick/internal/session"
	"bauderick/internal/win"
	"bauderick/internal/xfer"
)

// Command IDs. Controls in dialogs have their own numbering.
const (
	cmdNewSession = 1000 + iota
	cmdNewDemo
	cmdSessions
	cmdSave
	cmdSaveAs
	cmdConnect
	cmdDisconnect
	cmdReconnect
	cmdToggleConnect
	cmdLog
	cmdStopLog
	cmdToggleLog
	cmdSaveScreen
	cmdSaveAll
	cmdSaveRX
	cmdSaveTX
	cmdSaveBoth
	cmdCloseTab
	cmdCloseOthers
	cmdRenameTab
	cmdDuplicateTab
	cmdExit
	cmdNextTab
	cmdPrevTab

	cmdCopy
	cmdCopyASCII
	cmdPaste
	cmdSelectAll
	cmdFind
	cmdFindNext
	cmdFindPrev
	cmdClearScreen
	cmdClearScrollback
	cmdResetTerminal

	cmdViewTerminal
	cmdViewHex
	cmdToggleHex
	cmdHex8
	cmdHex16
	cmdHex32
	cmdHexTime
	cmdHexBoth
	cmdHexRX
	cmdHexTX
	cmdShowControls
	cmdToolbar
	cmdSignalBar
	cmdSendBar
	cmdMacroBar
	cmdConsole
	cmdStatusBar
	cmdZoomIn
	cmdZoomOut
	cmdZoomReset

	cmdSendText
	cmdSendFile
	cmdSendTextFile

	cmdDTR
	cmdRTS
	cmdSendBreak
	cmdPulseDTR
	cmdPulseRTS
	cmdPulseWidth
	cmdResetCounters

	cmdCancelTransfer

	cmdEditMacros

	cmdRunScript
	cmdRunAgain
	cmdStopScript

	cmdOptions
	cmdGlobalOptions

	cmdShortcuts
	cmdScriptHelp
	cmdCommandLine
	cmdAbout

	cmdBaudOther
	cmdDiscard

	cmdNone // a line that only says something

	cmdBaudFirst    = 2000 // one per entry of serial.CommonBauds
	cmdSendFirst    = 2100 // one per protocol
	cmdReceiveFirst = 2110
	cmdSeqFirst     = 2120 // one per entry of lineSequences
	cmdMacroFirst   = 2200
	cmdSavedFirst   = 2400 // saved sessions
	cmdRecentFirst  = 2600 // recent scripts
)

const (
	macroKeys = 12  // macros that have a shortcut
	maxMacros = 100 // macros shown in the menu
	maxSaved  = 60  // saved sessions shown in the menu
	maxRecent = 9   // recent scripts shown in the menu
)

// command is what an ID does. state, if set, is asked whenever a menu
// opens or the command is about to run.
type command struct {
	run   func()
	state func() (enabled, checked bool)
	radio bool
}

// menuItem is a line of a menu: a command, a submenu, or a separator if
// text is empty. "&" marks the mnemonic. The shortcut is added by itself. A
// submenu with a list is filled in each time it opens.
type menuItem struct {
	id   int
	text string
	sub  []menuItem
	list func(a *App) []menuItem
}

var separator = menuItem{}

func menuBar() []menuItem {
	var bauds, sends, receives, resets []menuItem
	for i, b := range serial.CommonBauds {
		bauds = append(bauds, menuItem{id: cmdBaudFirst + i, text: strconv.Itoa(b)})
	}
	bauds = append(bauds, separator, menuItem{id: cmdBaudOther, text: "&Other\u2026"})
	for i, n := range xfer.ProtocolNames() {
		sends = append(sends, menuItem{id: cmdSendFirst + i, text: n + "\u2026"})
		receives = append(receives, menuItem{id: cmdReceiveFirst + i, text: n + "\u2026"})
	}
	for i, s := range lineSequences {
		resets = append(resets, menuItem{id: cmdSeqFirst + i, text: s.name})
	}
	return []menuItem{
		{text: "&File", sub: []menuItem{
			{id: cmdNewSession, text: "&New Session\u2026"},
			{id: cmdNewDemo, text: "New &Demo Session"},
			{id: cmdSessions, text: "&Sessions\u2026"},
			{text: "&Open Session", list: savedMenu},
			separator,
			{id: cmdSave, text: "Sa&ve Session"},
			{id: cmdSaveAs, text: "Save Session &As\u2026"},
			separator,
			{id: cmdConnect, text: "&Connect"},
			{id: cmdDisconnect, text: "D&isconnect"},
			{id: cmdReconnect, text: "&Reconnect"},
			separator,
			{id: cmdLog, text: "&Log Session\u2026"},
			{id: cmdStopLog, text: "Sto&p Logging"},
			{id: cmdSaveScreen, text: "Save Scr&een\u2026"},
			{id: cmdSaveAll, text: "Save Screen and Scroll&back\u2026"},
			{text: "Save Captured B&ytes", sub: []menuItem{
				{id: cmdSaveRX, text: "&Received (RX)\u2026"},
				{id: cmdSaveTX, text: "&Sent (TX)\u2026"},
				{id: cmdSaveBoth, text: "&Both, in the Order They Came\u2026"},
			}},
			separator,
			{id: cmdRenameTab, text: "Rena&me Tab\u2026"},
			{id: cmdDuplicateTab, text: "D&uplicate Tab"},
			{id: cmdCloseTab, text: "Close &Tab"},
			{id: cmdCloseOthers, text: "Close Ot&her Tabs"},
			separator,
			{id: cmdExit, text: "E&xit"},
		}},
		{text: "&Edit", sub: []menuItem{
			{id: cmdCopy, text: "&Copy"},
			{id: cmdCopyASCII, text: "Copy as ASC&II"},
			{id: cmdPaste, text: "&Paste"},
			{id: cmdSelectAll, text: "Select &All"},
			separator,
			{id: cmdFind, text: "&Find\u2026"},
			{id: cmdFindNext, text: "Find &Next\tF3"},
			{id: cmdFindPrev, text: "Find Pre&vious\tShift+F3"},
			separator,
			{id: cmdClearScreen, text: "Clear &Screen"},
			{id: cmdClearScrollback, text: "Clear Scroll&back"},
			{id: cmdResetTerminal, text: "&Reset Terminal"},
		}},
		{text: "&View", sub: []menuItem{
			{id: cmdViewTerminal, text: "&Terminal"},
			{id: cmdViewHex, text: "&Hex"},
			{text: "He&x Options", sub: []menuItem{
				{id: cmdHex8, text: "&8 Bytes per Row"},
				{id: cmdHex16, text: "&16 Bytes per Row"},
				{id: cmdHex32, text: "&32 Bytes per Row"},
				separator,
				{id: cmdHexTime, text: "Show &Times"},
				separator,
				{id: cmdHexBoth, text: "&Both Directions"},
				{id: cmdHexRX, text: "Only &Received (RX)"},
				{id: cmdHexTX, text: "Only &Sent (TX)"},
			}},
			{id: cmdShowControls, text: "Show &Control Codes"},
			separator,
			{id: cmdToolbar, text: "Tool&bar"},
			{id: cmdSignalBar, text: "Si&gnal Bar"},
			{id: cmdSendBar, text: "Sen&d Bar"},
			{id: cmdMacroBar, text: "&Macro Bar"},
			{id: cmdConsole, text: "Script Conso&le"},
			{id: cmdStatusBar, text: "&Status Bar"},
			separator,
			{id: cmdZoomIn, text: "Zoom &In"},
			{id: cmdZoomOut, text: "Zoom &Out"},
			{id: cmdZoomReset, text: "&Reset Zoom"},
		}},
		{text: "&Send", sub: []menuItem{
			{id: cmdSendText, text: "&Text or Hex\u2026"},
			separator,
			{id: cmdSendFile, text: "&File\u2026"},
			{id: cmdSendTextFile, text: "Te&xt File, Converting Line Ends\u2026"},
			separator,
			{id: cmdSendBreak, text: "&Break"},
		}},
		{text: "&Port", sub: []menuItem{
			{text: "&Baud Rate", sub: bauds},
			separator,
			{id: cmdDTR, text: "&DTR"},
			{id: cmdRTS, text: "&RTS"},
			separator,
			{id: cmdPulseDTR, text: "&Pulse DTR"},
			{id: cmdPulseRTS, text: "P&ulse RTS"},
			{id: cmdPulseWidth, text: "Pulse &Width\u2026"},
			{text: "B&oard Reset", sub: resets},
			separator,
			{id: cmdDiscard, text: "Disc&ard Unsent Data"},
			{id: cmdResetCounters, text: "Reset &Counters"},
		}},
		{text: "&Transfer", sub: []menuItem{
			{text: "&Send", sub: sends},
			{text: "&Receive", sub: receives},
			separator,
			{id: cmdCancelTransfer, text: "&Cancel Transfer"},
		}},
		{text: "&Macros", list: macroMenu},
		{text: "S&cript", sub: []menuItem{
			{id: cmdRunScript, text: "&Run Script\u2026"},
			{id: cmdRunAgain, text: "Run A&gain"},
			{id: cmdStopScript, text: "&Stop Script"},
			{text: "R&ecent Scripts", list: recentMenu},
			separator,
			{id: cmdConsole, text: "Script &Console"},
		}},
		{text: "&Options", sub: []menuItem{
			{id: cmdOptions, text: "&Session Options\u2026"},
			{id: cmdGlobalOptions, text: "&Global Options\u2026"},
		}},
		{text: "&Help", sub: []menuItem{
			{id: cmdShortcuts, text: "&Keyboard Shortcuts"},
			{id: cmdScriptHelp, text: "&Script Reference"},
			{id: cmdCommandLine, text: "&Command Line"},
			separator,
			{id: cmdAbout, text: "&About " + appName},
		}},
	}
}

// numbered puts a digit in front of the first lines of a menu, as mnemonic.
func numbered(i int, text string) string {
	text = tabText(text)
	if i < 9 {
		return "&" + strconv.Itoa(i+1) + "  " + text
	}
	return "    " + text
}

func savedMenu(a *App) []menuItem {
	var out []menuItem
	for i, n := range a.store.List() {
		if i == maxSaved {
			break
		}
		out = append(out, menuItem{id: cmdSavedFirst + i, text: numbered(i, n)})
	}
	if len(out) == 0 {
		out = []menuItem{{id: cmdNone, text: "(no saved sessions)"}}
	}
	return out
}

func macroMenu(a *App) []menuItem {
	var out []menuItem
	if t := a.current; t != nil {
		for i, m := range t.sess.Profile().Macros {
			if i == maxMacros {
				break
			}
			out = append(out, menuItem{id: cmdMacroFirst + i, text: numbered(i, m.Name)})
		}
	}
	if len(out) == 0 {
		out = []menuItem{{id: cmdNone, text: "(no macros)"}}
	}
	return append(out, separator, menuItem{id: cmdMacroBar, text: "Macro &Bar"}, menuItem{id: cmdEditMacros, text: "&Edit Macros\u2026"})
}

func recentMenu(a *App) []menuItem {
	var out []menuItem
	for i, p := range a.settings.RecentScripts {
		out = append(out, menuItem{id: cmdRecentFirst + i, text: numbered(i, filepath.Base(p)+"  -  "+filepath.Dir(p))})
	}
	if len(out) == 0 {
		out = []menuItem{{id: cmdNone, text: "(none)"}}
	}
	return out
}

// tabMenu is the context menu of a tab, and viewMenu and hexMenu those of
// the two views.
var (
	tabMenu = []menuItem{
		{id: cmdConnect, text: "&Connect"},
		{id: cmdDisconnect, text: "&Disconnect"},
		{id: cmdReconnect, text: "&Reconnect"},
		separator,
		{id: cmdRenameTab, text: "Re&name\u2026"},
		{id: cmdDuplicateTab, text: "D&uplicate Tab"},
		{id: cmdOptions, text: "Session &Options\u2026"},
		separator,
		{id: cmdCloseTab, text: "Close &Tab"},
		{id: cmdCloseOthers, text: "Close Ot&hers"},
	}
	viewMenu = []menuItem{
		{id: cmdCopy, text: "&Copy"},
		{id: cmdPaste, text: "&Paste"},
		{id: cmdSelectAll, text: "Select &All"},
		{id: cmdFind, text: "&Find\u2026"},
		separator,
		{id: cmdClearScreen, text: "Clear &Screen"},
		{id: cmdClearScrollback, text: "Clear Scroll&back"},
		separator,
		{id: cmdViewHex, text: "&Hex View"},
		{id: cmdOptions, text: "Session &Options\u2026"},
	}
	hexMenu = []menuItem{
		{id: cmdCopy, text: "&Copy as Hex"},
		{id: cmdCopyASCII, text: "Copy as &ASCII"},
		{id: cmdSelectAll, text: "&Select All"},
		separator,
		{id: cmdHexTime, text: "Show &Times"},
		{id: cmdHexBoth, text: "&Both Directions"},
		{id: cmdHexRX, text: "Only &Received (RX)"},
		{id: cmdHexTX, text: "Only S&ent (TX)"},
		separator,
		{id: cmdViewTerminal, text: "Terminal &View"},
	}
)

// accelerators are the keyboard shortcuts. A key that a device could want
// is left to it, so commands are on Ctrl+Shift, which terminals do not send.
var accelerators = func() []win.ACCEL {
	var out []win.ACCEL
	add := func(mod byte, key int, cmd int) {
		out = append(out, win.ACCEL{Virt: win.FVIRTKEY | mod, Key: uint16(key), Cmd: uint16(cmd)})
	}
	const cs = win.FCONTROL | win.FSHIFT
	add(cs, 'N', cmdNewSession)
	add(cs, 'O', cmdSessions)
	add(cs, 'S', cmdSave)
	add(cs, 'L', cmdLog)
	add(cs, 'W', cmdCloseTab)
	add(win.FCONTROL, win.VK_TAB, cmdNextTab)
	add(cs, win.VK_TAB, cmdPrevTab)
	add(cs, 'C', cmdCopy)
	add(win.FCONTROL, win.VK_INSERT, cmdCopy)
	add(cs, 'V', cmdPaste)
	add(win.FSHIFT, win.VK_INSERT, cmdPaste)
	add(cs, 'A', cmdSelectAll)
	add(cs, 'F', cmdFind)
	add(cs, 'H', cmdToggleHex)
	add(cs, 'B', cmdSendBar)
	add(cs, 'K', cmdConsole)
	add(cs, 'T', cmdSendText)
	add(cs, 'R', cmdRunScript)
	add(cs, 'G', cmdRunAgain)
	add(cs, 'X', cmdStopScript)
	add(cs, 'E', cmdOptions)
	add(win.FCONTROL, win.VK_OEM_PLUS, cmdZoomIn)
	add(win.FCONTROL, win.VK_OEM_MINUS, cmdZoomOut)
	add(win.FCONTROL, '0', cmdZoomReset)
	for i := 0; i < macroKeys; i++ {
		add(cs, win.VK_F1+i, cmdMacroFirst+i)
	}
	return out
}()

func (a *App) buildMenuItems(m win.HMENU, items []menuItem) {
	for _, it := range items {
		switch {
		case it.list != nil:
			sub := win.CreatePopupMenu()
			win.AppendMenu(sub, cmdNone, " ") // an empty menu would not open
			a.dynamic[sub] = func() []menuItem { return it.list(a) }
			win.AppendSubMenu(m, sub, it.text)
		case it.sub != nil:
			sub := win.CreatePopupMenu()
			a.buildMenuItems(sub, it.sub)
			win.AppendSubMenu(m, sub, it.text)
		default:
			text := it.text
			if s := shortcut(it.id); s != "" {
				text += "\t" + s
			}
			win.AppendMenu(m, it.id, text)
		}
	}
}

func (a *App) buildMenu() {
	a.dynamic = map[win.HMENU]func() []menuItem{}
	bar := menuBar()
	m := win.CreateMenu()
	a.buildMenuItems(m, bar)
	win.SetMenu(a.hwnd, m)
	for _, it := range bar {
		if _, after, ok := strings.Cut(it.text, "&"); ok {
			a.mnemonic += strings.ToLower(after[:1])
		}
	}
	a.accel = win.CreateAccelerators(accelerators)
}

// popup shows a context menu at a screen position.
func (a *App) popup(items []menuItem, x, y int) {
	m := win.CreatePopupMenu()
	a.buildMenuItems(m, items)
	a.ui.popup(a.hwnd, m, x, y)
	win.DestroyMenu(m)
}

// on says what a command does. state may be nil for one that is always
// available.
func (a *App) on(id int, run func(), state func() (enabled, checked bool)) *command {
	c := &command{run: run, state: state}
	a.commands[id] = c
	return c
}

func (a *App) runCommand(id int) {
	c := a.commands[id]
	if c == nil {
		return
	}
	if c.state != nil {
		if ok, _ := c.state(); !ok {
			return
		}
	}
	c.run()
}

// updateMenu sets the marks of a menu that is about to open.
func (a *App) updateMenu(m win.HMENU) {
	for i := 0; i < win.MenuCount(m); i++ {
		id := win.MenuItemID(m, i)
		if id <= 0 {
			continue
		}
		c := a.commands[id]
		enabled, checked := c != nil, false
		if c != nil && c.state != nil {
			enabled, checked = c.state()
		}
		win.SetMenuItem(m, id, enabled, checked, c != nil && c.radio)
	}
}

func (a *App) registerCommands() {
	// when wraps a condition on the current tab as a command state
	when := func(f func(t *tab) (enabled, checked bool)) func() (bool, bool) {
		return func() (bool, bool) {
			if t := a.current; t != nil && t.sess != nil {
				return f(t)
			}
			return false, false
		}
	}
	open := when(func(*tab) (bool, bool) { return true, false })
	terminal := when(func(t *tab) (bool, bool) { return !t.view.hex, false })
	connected := func(t *tab) bool { return t.sess.Status().State == session.Connected }
	idle := when(func(t *tab) (bool, bool) { return connected(t) && !t.busy(), false })
	lines := func(checked func(st *session.Status) bool) func() (bool, bool) {
		return when(func(t *tab) (bool, bool) {
			st := t.sess.Status()
			return st.HasLines, checked != nil && checked(&st)
		})
	}
	try := func(f func(t *tab) error) func() {
		return func() {
			if err := f(a.current); err != nil {
				a.errorBox(plainError(err.Error()))
			}
		}
	}
	// toggle is a command that shows or hides a part of the window
	toggle := func(id int, v *bool, after func()) {
		a.on(id, func() {
			*v = !*v
			a.layout()
			a.tick()
			if after != nil {
				after()
			}
		}, func() (bool, bool) { return true, *v })
	}

	a.on(cmdNewSession, a.newSessionDialog, nil)
	a.on(cmdNewDemo, func() { a.openDemo() }, nil)
	a.on(cmdSessions, a.sessionsDialog, nil)
	for i := 0; i < maxSaved; i++ {
		a.on(cmdSavedFirst+i, func() {
			if l := a.store.List(); i < len(l) {
				a.openProfile(l[i], true)
			}
		}, nil)
	}
	a.on(cmdSave, func() {
		if t := a.current; t.profile == "" {
			a.saveTabAs(t)
		} else {
			a.saveTab(t, t.profile)
		}
	}, when(func(t *tab) (bool, bool) { return t.profile == "" || t.changed(), false }))
	a.on(cmdSaveAs, func() { a.saveTabAs(a.current) }, open)
	a.on(cmdConnect, func() { a.connect(a.current) }, when(func(t *tab) (bool, bool) {
		return t.sess.Status().State == session.Disconnected, false
	}))
	a.on(cmdDisconnect, func() { a.disconnect(a.current, false) }, when(func(t *tab) (bool, bool) {
		return t.sess.Status().State != session.Disconnected, false
	}))
	a.on(cmdReconnect, func() { a.disconnect(a.current, true) }, open)
	a.on(cmdToggleConnect, func() {
		if t := a.current; t.sess.Status().State == session.Disconnected {
			a.connect(t)
		} else {
			a.disconnect(t, false)
		}
		a.focusView()
	}, open)
	logging := func(t *tab) bool { return t.sess.Status().LogPath != "" }
	a.on(cmdLog, func() { a.logDialog(a.current) }, when(func(t *tab) (bool, bool) { return !logging(t), logging(t) }))
	a.on(cmdStopLog, func() {
		path := a.current.sess.Status().LogPath
		a.current.sess.StopLog()
		a.say("Stopped logging to " + path)
	}, when(func(t *tab) (bool, bool) { return logging(t), false }))
	a.on(cmdToggleLog, func() {
		if logging(a.current) {
			a.runCommand(cmdStopLog)
		} else {
			a.runCommand(cmdLog)
		}
	}, when(func(t *tab) (bool, bool) { return true, logging(t) }))
	a.on(cmdSaveScreen, func() { a.saveText(a.current, false) }, open)
	a.on(cmdSaveAll, func() { a.saveText(a.current, true) }, open)
	a.on(cmdSaveRX, func() { a.saveCapture(a.current, capture.OnlyRX) }, open)
	a.on(cmdSaveTX, func() { a.saveCapture(a.current, capture.OnlyTX) }, open)
	a.on(cmdSaveBoth, func() { a.saveCapture(a.current, capture.Both) }, open)
	a.on(cmdCloseTab, func() { a.askClose(a.current) }, open)
	a.on(cmdCloseOthers, func() { a.closeOthers(a.current) }, func() (bool, bool) { return len(a.tabs) > 1, false })
	a.on(cmdRenameTab, func() { a.renameDialog(a.current) }, open)
	a.on(cmdDuplicateTab, func() { a.duplicateTab(a.current) }, open)
	a.on(cmdExit, func() { win.PostMessage(a.hwnd, win.WM_CLOSE, 0, 0) }, nil)
	a.on(cmdNextTab, func() { a.cycleTab(1) }, open)
	a.on(cmdPrevTab, func() { a.cycleTab(-1) }, open)

	a.on(cmdCopy, func() { a.current.view.copy() }, when(func(t *tab) (bool, bool) { return t.view.hasSel(), false }))
	a.on(cmdCopyASCII, func() { a.toClipboard(a.current.view.hexText(true)) }, when(func(t *tab) (bool, bool) {
		return t.view.hex && t.view.hasSel(), false
	}))
	a.on(cmdPaste, func() { a.current.view.paste() }, when(func(t *tab) (bool, bool) {
		return a.clip.has() && connected(t), false
	}))
	a.on(cmdSelectAll, func() { a.current.view.selectAll() }, open)
	a.on(cmdFind, func() { a.find.show(true) }, open)
	finding := func() (bool, bool) { return a.current != nil && a.find.open, false }
	a.on(cmdFindNext, func() { a.find.find(1) }, finding)
	a.on(cmdFindPrev, func() { a.find.find(-1) }, finding)
	a.on(cmdClearScreen, func() { a.current.view.clearScreen() }, terminal)
	a.on(cmdClearScrollback, func() { a.current.view.clearScrollback() }, terminal)
	a.on(cmdResetTerminal, func() { a.current.view.resetTerminal() }, open)

	a.on(cmdViewTerminal, func() { a.current.view.setHex(false) }, when(func(t *tab) (bool, bool) {
		return true, !t.view.hex
	})).radio = true
	a.on(cmdViewHex, func() { a.current.view.setHex(true) }, when(func(t *tab) (bool, bool) {
		return true, t.view.hex
	})).radio = true
	a.on(cmdToggleHex, func() { a.current.view.setHex(!a.current.view.hex) }, when(func(t *tab) (bool, bool) {
		return true, t.view.hex
	}))
	for id, n := range map[int]int{cmdHex8: 8, cmdHex16: 16, cmdHex32: 32} {
		a.on(id, func() { a.settings.HexRow = n; a.hexChanged(true) }, func() (bool, bool) { return true, a.settings.HexRow == n }).radio = true
	}
	for id, f := range map[int]string{cmdHexBoth: "both", cmdHexRX: "rx", cmdHexTX: "tx"} {
		a.on(id, func() { a.settings.HexFilter = f; a.hexChanged(false) }, func() (bool, bool) { return true, a.settings.HexFilter == f }).radio = true
	}
	a.on(cmdHexTime, func() { a.settings.HexTime = !a.settings.HexTime; a.hexChanged(true) }, func() (bool, bool) { return true, a.settings.HexTime })
	a.on(cmdShowControls, func() { a.current.view.toggleControls() }, when(func(t *tab) (bool, bool) {
		t.sess.Lock()
		defer t.sess.Unlock()
		return true, t.sess.Term.Options().ShowControls
	}))
	s := &a.settings
	toggle(cmdToolbar, &s.ShowToolbar, nil)
	toggle(cmdSignalBar, &s.ShowSignals, nil)
	toggle(cmdStatusBar, &s.ShowStatus, nil)
	toggle(cmdMacroBar, &s.ShowMacros, nil)
	toggle(cmdSendBar, &s.ShowSendBar, func() {
		if s.ShowSendBar && a.current != nil {
			win.SetFocus(a.sendBar.edit)
		} else {
			a.focusView()
		}
	})
	a.on(cmdConsole, func() { a.showConsole(!s.ShowConsole) }, func() (bool, bool) { return a.current != nil, s.ShowConsole })
	a.on(cmdZoomIn, func() { a.zoom(1) }, open)
	a.on(cmdZoomOut, func() { a.zoom(-1) }, open)
	a.on(cmdZoomReset, func() { a.zoom(0) }, open)

	a.on(cmdSendText, a.sendDialog, open)
	a.on(cmdSendFile, func() { a.sendFile(a.current, false) }, idle)
	a.on(cmdSendTextFile, func() { a.sendFile(a.current, true) }, idle)

	for i, b := range serial.CommonBauds {
		a.on(cmdBaudFirst+i, try(func(t *tab) error { return t.sess.SetBaud(b) }), when(func(t *tab) (bool, bool) {
			p := t.sess.Profile()
			// the demo device takes it too, though it changes nothing there
			return p.Type == profile.TypeSerial || p.Type == profile.TypeDemo, p.Serial.Baud == b
		})).radio = true
	}
	a.on(cmdBaudOther, func() { a.baudDialog(a.current) }, when(func(t *tab) (bool, bool) {
		p := t.sess.Profile()
		return p.Type == profile.TypeSerial || p.Type == profile.TypeDemo, !slices.Contains(serial.CommonBauds, p.Serial.Baud)
	})).radio = true
	a.on(cmdDTR, try(func(t *tab) error { return t.sess.SetDTR(!t.sess.Status().DTR) }),
		lines(func(st *session.Status) bool { return st.DTR }))
	a.on(cmdRTS, try(func(t *tab) error { return t.sess.SetRTS(!t.sess.Status().RTS) }),
		lines(func(st *session.Status) bool { return st.RTS }))
	a.on(cmdSendBreak, try(func(t *tab) error {
		return t.sess.SendBreak(time.Duration(t.sess.Profile().BreakMs) * time.Millisecond)
	}), lines(nil))
	a.on(cmdPulseDTR, func() { a.pulse(a.current, true) }, lines(nil))
	a.on(cmdPulseRTS, func() { a.pulse(a.current, false) }, lines(nil))
	a.on(cmdPulseWidth, func() { a.pulseWidthDialog(a.current) }, open)
	for i, q := range lineSequences {
		a.on(cmdSeqFirst+i, func() {
			t := a.current
			a.playLines(t, strings.ReplaceAll(q.name, "&", ""), q.steps(time.Duration(t.sess.Profile().PulseMs)*time.Millisecond)...)
		}, lines(nil))
	}
	a.on(cmdDiscard, func() {
		sess := a.current.sess
		go func() { // the driver may take a moment
			n, err := sess.DiscardUnsent()
			a.post(func() {
				if err != nil {
					a.say("The unsent data was not all discarded: " + err.Error())
				} else {
					a.say("Discarded " + count(n, "byte") + " that had not been sent")
				}
			})
		}()
	}, when(func(t *tab) (bool, bool) {
		st := t.sess.Status()
		return st.Unsent > 0 && !st.Transfer, false
	}))
	a.on(cmdResetCounters, func() { a.current.sess.ResetCounters() }, open)

	for i := range xfer.ProtocolNames() {
		a.on(cmdSendFirst+i, func() { a.sendTransfer(a.current, xfer.Protocol(i)) }, idle)
		a.on(cmdReceiveFirst+i, func() { a.receiveTransfer(a.current, xfer.Protocol(i)) }, idle)
	}
	a.on(cmdCancelTransfer, func() { a.current.job.cancel() }, when(func(t *tab) (bool, bool) { return t.job != nil, false }))

	for i := 0; i < maxMacros; i++ {
		a.on(cmdMacroFirst+i, func() { a.sendMacro(i) }, when(func(t *tab) (bool, bool) {
			return connected(t) && i < len(t.sess.Profile().Macros), false
		}))
	}
	a.on(cmdEditMacros, func() { a.optionsDialog(a.current, pageMacros) }, open)

	free := when(func(t *tab) (bool, bool) { return !t.busy(), false })
	a.on(cmdRunScript, a.runScriptDialog, free)
	a.on(cmdRunAgain, func() { c := a.current.con; c.runFile(c.path) }, when(func(t *tab) (bool, bool) {
		return !t.busy() && t.con.path != "", false
	}))
	a.on(cmdStopScript, func() { a.current.con.stop() }, when(func(t *tab) (bool, bool) { return t.con.running(), false }))
	for i := 0; i < maxRecent; i++ {
		a.on(cmdRecentFirst+i, func() {
			if l := a.settings.RecentScripts; i < len(l) {
				a.current.con.runFile(l[i])
			}
		}, free)
	}

	a.on(cmdOptions, func() { a.optionsDialog(a.current, "") }, open)
	a.on(cmdGlobalOptions, a.globalOptionsDialog, nil)
	a.on(cmdShortcuts, a.shortcutsDialog, nil)
	a.on(cmdScriptHelp, a.scriptReference, nil)
	a.on(cmdCommandLine, a.commandLineDialog, nil)
	a.on(cmdAbout, a.aboutDialog, nil)
}

// zoom changes the font size of the current session by d points, or back
// to the size it was opened with for 0.
func (a *App) zoom(d int) {
	t := a.current
	if t == nil {
		return
	}
	p := t.sess.Profile()
	size := t.fontSize
	if d != 0 {
		size = min(max(p.FontSize+d, 5), 72)
	}
	if size != p.FontSize {
		p.FontSize = size
		t.sess.SetProfile(p) // the view follows on EvState
	}
}
