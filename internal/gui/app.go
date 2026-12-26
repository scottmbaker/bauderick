//go:build windows

// Package gui is the Windows front end: one main window with a tab per
// session, the terminal and hex views, the signal bar and the dialogs.
//
// Everything here runs on one locked OS thread, the UI thread. Sessions do
// their work on other goroutines and reach the UI only through
// session.Session.Notify, which posts msgSession to the main window. Other
// goroutines can run code on the UI thread with App.post.
//
// Where to extend it:
//   - a command: an ID in commands.go, a line in menuBar, and App.on
//   - a strip docked under the terminal: App.addPane
//   - a dialog: a win.Dialog, opened with Run (modal) or Open (modeless)
//   - the current session: App.current, which is nil when no tab is open
package gui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"bauderick/internal/appinfo"
	"bauderick/internal/profile"
	"bauderick/internal/session"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

const appName = appinfo.DisplayName

// Options are the command line choices.
type Options struct {
	Demo      bool   // open a demo session
	Profile   string // open this saved profile
	ConfigDir string // settings directory, instead of the user's own
	Script    string // run this script once the session has connected
	Exit      bool   // close the program when the script has ended

	// Stdout and Stderr, if not nil, get what the script prints and why it
	// failed.
	Stdout, Stderr io.Writer
}

// Private messages of the main window.
const (
	msgSession = win.WM_APP + 1 // wParam: tab id; events are waiting in it
	msgPosted  = win.WM_APP + 2 // functions are waiting in App.posted

	msgStopDrag     = win.WM_APP + 3 // to a view: let go of the mouse
	msgPortsChanged = win.WM_APP + 4 // to the serial page of the options
)

const (
	tickTimer = 1
	tickMs    = 50
)

// pane is a strip docked between the terminal and the status bar.
type pane struct {
	hwnd    win.HWND
	height  func() int // in pixels at the current DPI
	visible func() bool
}

// App is the application window and everything in it.
type App struct {
	store    *profile.Store
	settings profile.App

	hwnd     win.HWND
	tabBar   win.HWND
	status   win.HWND
	signals  *signalBar
	toolbar  *toolBar
	find     *findBar
	macros   *macroBar
	sendBar  *sendBar
	console  *consolePane
	sendDlg  *win.Dlg // the Send dialog while it is open
	options  *options // the options dialog while it is open
	panes    []pane
	commands map[int]*command
	accel    uintptr
	mnemonic string // letters that open a menu with Alt

	tabs    []*tab
	current *tab // the one being shown, or nil
	nextID  uintptr

	dpi     int
	uiFont  win.HGDIOBJ
	icons   uintptr // image list of the tab marks
	parts   []string
	title   string
	started bool
	hidden  bool // for tests: do not show the window

	message      string // shown in the status bar for a while
	messageUntil time.Time
	lastFocus    win.HWND // where the keyboard was when another program took over
	dynamic      map[win.HMENU]func() []menuItem

	ui   userDialogs
	clip clipboard

	postMu sync.Mutex
	posted []func()

	closing sync.WaitGroup // sessions being closed in the background

	script   *startScript // the script of the command line, or nil
	exitCode int
}

// theApp receives the messages of the main window class; there is one.
var theApp *App

// Run shows the main window and returns the exit code when it closes.
func Run(opt Options) int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	win.InitCommonControls()

	a := &App{commands: map[int]*command{}, ui: systemDialogs, clip: systemClipboard}
	a.prepare(opt)
	if opt.ConfigDir != "" {
		a.store = &profile.Store{Dir: opt.ConfigDir}
	} else {
		st, err := profile.DefaultStore()
		if err != nil {
			a.alert(0, "The settings folder cannot be found: "+err.Error())
			return 1
		}
		a.store = st
	}
	defer a.crashLog()()
	var damage error
	a.settings, damage = a.store.ReadApp()

	if !a.create() {
		a.alert(0, "The main window could not be created.")
		return 1
	}
	a.reportDamage(damage)
	a.openFirst(opt)
	return a.loop()
}

// loop handles messages until the window has closed and returns the exit code.
func (a *App) loop() int {
	var m win.MSG
	for win.GetMessage(&m) {
		a.dispatch(&m)
	}

	// let ports close properly, but do not hang on one that will not
	done := make(chan struct{})
	go func() { a.closing.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	return int(m.WParam)
}

// reportDamage tells, at the start, of files that could not be read: settings
// is what was wrong with the application's settings, if anything.
func (a *App) reportDamage(settings error) {
	if settings != nil {
		a.post(func() { a.errorBox(sentence(settings)) })
	}
	if _, bad := a.store.ListAll(); len(bad) == 1 {
		a.sayFor(fmt.Sprintf("The saved session %q is damaged; see File > Sessions", bad[0].Name()), 20*time.Second)
	} else if len(bad) > 1 {
		a.sayFor(fmt.Sprintf("%d saved sessions are damaged; see File > Sessions", len(bad)), 20*time.Second)
	}
}

// dispatch delivers one message, with keyboard shortcuts, dialog keys and
// terminal keys taken out first.
func (a *App) dispatch(m *win.MSG) {
	if win.DialogMessage(m) {
		return
	}
	if s := stripOf(m.Hwnd); s != nil && s.dispatch(m) {
		return
	}
	if a.accelerate(m) {
		return
	}
	if a.current != nil && m.Hwnd == a.current.view.hwnd && a.current.view.preKey(m) {
		return
	}
	win.TranslateMessage(m)
	win.DispatchMessage(m)
}

// accelerate runs the command of a keyboard shortcut.
func (a *App) accelerate(m *win.MSG) bool {
	if a.find.open && m.Message == win.WM_KEYDOWN && m.WParam == win.VK_F1+2 {
		switch mods() {
		case 0:
			a.find.find(1)
			return true
		case term.ModShift:
			a.find.find(-1)
			return true
		}
	}
	return a.accel != 0 && win.TranslateAccelerator(a.hwnd, a.accel, m)
}

// crashLog sends the traceback of a crash to a file, since a window
// program has no console. The returned function removes it if unused.
func (a *App) crashLog() func() {
	path := filepath.Join(a.store.Dir, fmt.Sprintf("crash-%d.log", os.Getpid()))
	if os.MkdirAll(a.store.Dir, 0o755) != nil {
		return func() {}
	}
	f, err := os.Create(path)
	if err != nil {
		return func() {}
	}
	debug.SetCrashOutput(f, debug.CrashOptions{})
	return func() {
		debug.SetCrashOutput(nil, debug.CrashOptions{})
		f.Close()
		os.Remove(path)
	}
}

func (a *App) create() bool {
	icon := win.LoadIcon(1, win.SystemMetric(win.SM_CXICON, win.SystemDPI()))
	arrow := win.LoadCursor(win.IDC_ARROW)
	theApp = a
	win.RegisterClass(classMain, 0, func(h win.HWND, msg uint32, wp, lp uintptr) uintptr {
		return theApp.wndProc(h, msg, wp, lp)
	}, icon, arrow, win.HGDIOBJ(win.COLOR_BTNFACE+1))
	registerView()
	registerSignalBar()
	registerStrip()

	s := &a.settings
	dpi := win.SystemDPI()
	w, h := s.WindowW, s.WindowH
	place, known := startPlace(s)
	if !known {
		w, h = w*dpi/96, h*dpi/96
	}
	a.hwnd = win.CreateWindow(0, classMain, appName, win.WS_OVERLAPPEDWINDOW|win.WS_CLIPCHILDREN,
		win.CW_USEDEFAULT, win.CW_USEDEFAULT, w, h, 0, 0)
	if a.hwnd == 0 {
		return false
	}
	a.dpi = win.WindowDPI(a.hwnd)

	a.tabBar = win.CreateWindow(0, win.WC_TABCONTROL, "", win.WS_CHILD|win.WS_CLIPSIBLINGS|win.TCS_FOCUSNEVER, 0, 0, 0, 0, a.hwnd, 0)
	win.Subclass(a.tabBar, a.tabBarProc)
	a.status = win.CreateWindow(0, win.WC_STATUSBAR, "", win.WS_CHILD|win.WS_CLIPSIBLINGS, 0, 0, 0, 0, a.hwnd, 0)
	a.signals = newSignalBar(a)
	a.uiFont = win.CreateFont(win.MessageFont(a.dpi)) // for the controls of the strips
	a.toolbar = newToolBar(a)
	a.find = newFindBar(a)
	a.macros = newMacroBar(a)
	a.sendBar = newSendBar(a)
	a.console = newConsolePane(a)
	when := func(on *bool) func() bool { return func() bool { return *on && a.current != nil } }
	a.addPane(pane{a.find.hwnd, a.barHeight, when(&a.find.open)})
	a.addPane(pane{a.console.hwnd, a.console.height, when(&s.ShowConsole)})
	a.addPane(pane{a.macros.hwnd, a.barHeight, when(&s.ShowMacros)})
	a.addPane(pane{a.sendBar.hwnd, a.barHeight, when(&s.ShowSendBar)})
	a.addPane(pane{a.signals.hwnd, a.signals.height, when(&s.ShowSignals)})
	a.registerCommands()
	a.buildMenu()
	a.dpiResources()

	if a.hidden {
		win.MoveWindow(a.hwnd, 0, 0, w, h)
	} else if known && win.OnScreen(place.Normal) {
		win.SetPlacement(a.hwnd, place)
	} else {
		win.ShowWindow(a.hwnd, int(place.ShowCmd))
	}
	a.started = true
	a.layout()
	win.SetTimer(a.hwnd, tickTimer, tickMs)
	return true
}

// startPlace is where the window begins. known is false if its position was
// never saved, or is not wanted back.
func startPlace(s *profile.App) (place win.WINDOWPLACEMENT, known bool) {
	place.ShowCmd = win.SW_SHOWNORMAL
	if s.Maximized && s.RestoreWindow {
		place.ShowCmd = win.SW_SHOWMAXIMIZED
	}
	place.Normal = win.Rect(s.WindowX, s.WindowY, s.WindowW, s.WindowH)
	return place, s.RestoreWindow && (s.WindowX != -1 || s.WindowY != -1)
}

// dpiResources makes the fonts and images that depend on the DPI.
func (a *App) dpiResources() {
	oldFont, oldIcons := a.uiFont, a.icons
	a.uiFont = win.CreateFont(win.MessageFont(a.dpi))
	for _, h := range []win.HWND{a.tabBar, a.status} {
		win.SendMessage(h, win.WM_SETFONT, uintptr(a.uiFont), 0)
	}
	a.icons = markIcons(a.scale(12))
	win.SendMessage(a.tabBar, win.TCM_SETIMAGELIST, 0, a.icons)
	win.SendMessage(a.tabBar, win.TCM_SETPADDING, 0, uintptr(a.scale(10)|a.scale(4)<<16))
	small := win.LoadIcon(1, win.SystemMetric(win.SM_CXSMICON, a.dpi))
	win.SendMessage(a.hwnd, win.WM_SETICON, 0, small)
	a.signals.fontChanged()
	a.toolbar.dpiChanged()
	a.find.fontChanged()
	a.sendBar.fontChanged()
	a.console.fontChanged()
	a.macros.refresh(true)
	win.DeleteObject(oldFont)
	win.DestroyImageList(oldIcons)
	a.parts = nil
}

// scale converts a length at 96 DPI to the window's DPI.
func (a *App) scale(n int) int { return (n*a.dpi + 48) / 96 }

// addPane docks a strip under the terminal, below the ones added before.
func (a *App) addPane(p pane) { a.panes = append(a.panes, p) }

// post runs f on the UI thread. It may be called from any goroutine.
func (a *App) post(f func()) {
	a.postMu.Lock()
	a.posted = append(a.posted, f)
	a.postMu.Unlock()
	win.PostMessage(a.hwnd, msgPosted, 0, 0)
}

func (a *App) runPosted() {
	a.postMu.Lock()
	fs := a.posted
	a.posted = nil
	a.postMu.Unlock()
	for _, f := range fs {
		f()
	}
}

// errorBox shows a problem to the user.
func (a *App) errorBox(msg string) { a.alert(a.hwnd, msg) }

// say shows a message in the status bar for a few seconds.
func (a *App) say(msg string) { a.sayFor(msg, 4*time.Second) }

func (a *App) sayFor(msg string, d time.Duration) {
	a.message, a.messageUntil = msg, time.Now().Add(d)
	a.refreshStatus()
}

// clipboard is the way to the clipboard. Tests have one of their own, so that
// they leave the user's alone.
type clipboard struct {
	has func() bool // whether there is text
	get func(owner win.HWND) string
	set func(owner win.HWND, s string) error
}

var systemClipboard = clipboard{has: win.HasClipboardText, get: win.Clipboard, set: win.SetClipboard}

func (a *App) toClipboard(s string) {
	if s == "" {
		return
	}
	if err := a.clip.set(a.hwnd, s); err != nil {
		a.errorBox("The text could not be copied: " + err.Error())
		return
	}
	a.say("Copied " + count(utf8.RuneCountInString(s), "character"))
}

// layout positions the child windows in the client area.
func (a *App) layout() {
	if !a.started {
		return
	}
	r := win.ClientRect(a.hwnd)
	w, h := r.W(), r.H()
	if w == 0 || h == 0 {
		return // minimised
	}
	top, bottom := 0, h
	win.SetVisible(a.toolbar.hwnd, a.settings.ShowToolbar)
	if a.settings.ShowToolbar {
		top = a.toolbar.height()
		win.MoveWindow(a.toolbar.hwnd, a.scale(4), a.scale(3), w-a.scale(4), top-a.scale(3))
	}
	win.SetVisible(a.status, a.settings.ShowStatus)
	if a.settings.ShowStatus {
		win.SendMessage(a.status, win.WM_SIZE, 0, 0) // it sizes itself
		bottom -= win.WindowRect(a.status).H()
		a.statusParts(w)
	}
	win.SetVisible(a.tabBar, len(a.tabs) > 0)
	if len(a.tabs) > 0 {
		// it can tell the height of its strip only when it has a size
		win.MoveWindow(a.tabBar, 0, top, w, a.scale(40))
		th := win.TabStripHeight(a.tabBar)
		win.MoveWindow(a.tabBar, 0, top, w, th)
		top += th
	}
	for i := len(a.panes) - 1; i >= 0; i-- {
		p := a.panes[i]
		on := p.visible()
		if on {
			ph := min(p.height(), max(bottom-top, 0))
			bottom -= ph
			win.MoveWindow(p.hwnd, 0, bottom, w, ph)
		}
		win.SetVisible(p.hwnd, on)
	}
	if a.current != nil {
		win.MoveWindow(a.current.view.hwnd, 0, top, w, max(bottom-top, 0))
	} else {
		win.InvalidateErase(a.hwnd)
	}
}

func (a *App) wndProc(h win.HWND, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case win.WM_SIZE:
		if wp != win.SIZE_MINIMIZED {
			a.layout()
		}
		return 0
	case win.WM_ACTIVATE:
		if win.LoWord(wp) == 0 {
			a.lastFocus = win.GetFocus()
		}
	case win.WM_SETFOCUS:
		if f := a.lastFocus; f != 0 && win.IsVisible(f) && stripOf(f) != nil {
			win.SetFocus(f)
		} else {
			a.focusView()
		}
		a.lastFocus = 0
		return 0
	case win.WM_PAINT:
		a.paintEmpty()
		return 0
	case win.WM_TIMER:
		if wp == tickTimer {
			a.tick()
			return 0
		}
	case msgSession:
		if t := a.tabByID(wp); t != nil {
			a.sessionEvents(t)
		}
		return 0
	case msgPosted:
		a.runPosted()
		return 0
	case win.WM_COMMAND:
		if lp == 0 { // a menu or accelerator, not a control
			a.runCommand(win.LoWord(wp))
			return 0
		}
	case win.WM_INITMENUPOPUP:
		if win.HiWord(lp) == 0 {
			m := win.HMENU(wp)
			if items := a.dynamic[m]; items != nil {
				win.ClearMenu(m)
				a.buildMenuItems(m, items())
			}
			a.updateMenu(m)
			return 0
		}
	case win.WM_NOTIFY:
		n := win.Notification(lp)
		if n.From == a.tabBar && n.Code == win.TCN_SELCHANGE {
			i := int(int32(win.SendMessage(a.tabBar, win.TCM_GETCURSEL, 0, 0)))
			if i >= 0 && i < len(a.tabs) {
				a.activate(a.tabs[i])
			}
			return 0
		}
	case win.WM_DPICHANGED:
		a.dpi = win.LoWord(wp)
		a.dpiResources()
		for _, t := range a.tabs {
			t.view.setDPI(a.dpi) // the grid follows when the window has its new size
		}
		r := *(*win.RECT)(win.Ptr(lp))
		win.SetWindowPos(h, 0, int(r.Left), int(r.Top), r.W(), r.H(), win.SWP_NOZORDER|win.SWP_NOACTIVATE)
		a.layout()
		return 0
	case win.WM_SETTINGCHANGE, win.WM_THEMECHANGED, win.WM_SYSCOLORCHANGE:
		if a.started {
			win.SendMessage(a.status, msg, wp, 0)
			win.SendMessage(a.tabBar, msg, wp, 0)
			win.SendMessage(a.toolbar.hwnd, msg, wp, 0)
			a.signals.fontChanged()
			a.console.fontChanged()
		}
	case win.WM_CLOSE:
		if !a.mayExit() {
			return 0
		}
		a.saveSettings()
		win.DestroyWindow(h)
		return 0
	case win.WM_ENDSESSION:
		if wp != 0 {
			a.saveSettings()
			for _, t := range a.tabs {
				t.sess.StopLog()
			}
		}
		return 0
	case win.WM_DESTROY:
		win.KillTimer(h, tickTimer)
		tabs := a.tabs
		a.tabs, a.current = nil, nil
		for _, t := range tabs {
			a.closeSession(t)
		}
		win.PostQuitMessage(a.exitCode)
		return 0
	}
	return win.DefWindowProc(h, msg, wp, lp)
}

// mayExit asks before connected sessions, and those with settings that are not
// saved, are closed with the window. It is one question for all of them.
func (a *App) mayExit() bool {
	if !a.settings.ConfirmClose || a.unattended() {
		return true
	}
	n, last := 0, ""
	var changed []*tab
	var names []string
	for _, t := range a.tabs {
		if why := t.atWork(); why != "" {
			n, last = n+1, t.name+" "+why+"."
		}
		if t.changed() {
			changed = append(changed, t)
			if len(names) < 10 {
				names = append(names, t.profile)
			}
		}
	}
	if n > 1 {
		last = fmt.Sprintf("%d sessions are connected or at work.", n)
	}
	if len(changed) == 0 {
		return n == 0 || a.confirm(a.hwnd, last+" Exit anyway?")
	}
	msg := fmt.Sprintf("Save the changed settings to the session %q before closing it?", changed[0].profile)
	if len(changed) > 1 {
		if more := len(changed) - len(names); more > 0 {
			names = append(names, fmt.Sprintf("and %d more", more))
		}
		msg = "Save the changed settings of these sessions before closing them?\n\n" + strings.Join(names, "\n")
	}
	if n > 0 {
		msg = last + "\n\n" + msg
	}
	switch a.ui.save(a.hwnd, msg, len(changed) > 1) {
	case win.IDYES:
		for _, t := range changed {
			if !a.saveTab(t, t.profile) {
				return false
			}
		}
		return true
	case win.IDNO:
		return true
	}
	return false
}

// saveSettings stores the window position and view choices. An unattended run
// leaves the user's as they are.
func (a *App) saveSettings() {
	if a.unattended() {
		return
	}
	p := win.Placement(a.hwnd)
	s := &a.settings
	s.WindowX, s.WindowY = int(p.Normal.Left), int(p.Normal.Top)
	if s.WindowX == -1 && s.WindowY == -1 {
		s.WindowX = 0 // (-1, -1) means "never saved"
	}
	s.WindowW, s.WindowH = p.Normal.W(), p.Normal.H()
	// bit 1 of Flags: a minimised window that restores to maximised
	s.Maximized = p.ShowCmd == win.SW_SHOWMAXIMIZED || p.ShowCmd == win.SW_SHOWMINIMIZED && p.Flags&2 != 0
	if err := a.store.SaveApp(*s); err != nil {
		a.errorBox("The settings could not be saved.\n\n" + err.Error())
	}
}

// focusView gives the keyboard to the terminal.
func (a *App) focusView() {
	if a.current != nil {
		win.SetFocus(a.current.view.hwnd)
	}
}

// paintEmpty draws the hint shown while no session is open.
func (a *App) paintEmpty() {
	var ps win.PAINTSTRUCT
	dc := win.BeginPaint(a.hwnd, &ps)
	defer win.EndPaint(a.hwnd, &ps)
	if a.current != nil || a.uiFont == 0 {
		return
	}
	r := win.ClientRect(a.hwnd)
	const l1 = "No session is open"
	l2 := "File > New Session (" + shortcut(cmdNewSession) + "), or File > Sessions (" + shortcut(cmdSessions) + ")"
	c := win.NewCanvas(a.scale(600), a.scale(60))
	if c == nil {
		return
	}
	defer c.Free()
	c.Fill(win.Rect(0, 0, c.W, c.H), win.SysColor(win.COLOR_BTNFACE))
	c.SetFont(a.uiFont)
	w1, h1 := c.TextSize(l1)
	w2, _ := c.TextSize(l2)
	c.Text((c.W-w1)/2, 0, l1, win.SysColor(win.COLOR_BTNTEXT))
	c.Text((c.W-w2)/2, h1*3/2, l2, win.SysColor(win.COLOR_GRAYTEXT))
	win.BitBlt(dc, (r.W()-c.W)/2, r.H()*2/5, c.W, c.H, c.DC, 0, 0, win.SRCCOPY)
}

// tick refreshes what changes without an event: activity lights, the
// cursor position, the lock keys, script output.
func (a *App) tick() {
	a.signals.refresh()
	a.refreshStatus()
	a.toolbar.refresh()
	for _, t := range a.tabs {
		if t.con != nil {
			t.con.flush()
		}
	}
	a.console.refresh()
	a.macros.refresh(false)
}

// statusWidths are the widths, at 96 DPI, of the status bar parts after the
// first, which takes the rest.
var statusWidths = []int{190, 130, 70, 120, 60, 44, 44}

// Parts of the status bar.
const (
	partState = iota
	partTarget
	partLog
	partCursor
	partSize
	partEmulation
	partCaps
	partNum
)

func (a *App) statusParts(w int) {
	edges := make([]int32, len(statusWidths)+1)
	x := w - a.scale(18) // the size grip
	for i := len(statusWidths) - 1; i >= 0; i-- {
		edges[i+1] = int32(x)
		x -= a.scale(statusWidths[i])
	}
	edges[0] = int32(max(x, a.scale(80)))
	for i := 1; i < len(edges); i++ {
		edges[i] = max(edges[i], edges[i-1])
	}
	win.StatusParts(a.status, edges)
	a.parts = nil
}

// plainError turns the usual network errors into something to read, and drops
// the names of system calls from the others.
func plainError(s string) string {
	if i := strings.LastIndex(s, "connectex: "); i >= 0 {
		return s[i+len("connectex: "):]
	}
	if strings.HasPrefix(s, "dial tcp") {
		switch {
		case strings.HasSuffix(s, "i/o timeout"):
			return "The host did not answer."
		case strings.HasSuffix(s, "no such host"):
			return "There is no host of that name."
		}
	}
	return s
}

// stateText describes a session's connection for the status bar.
func stateText(st *session.Status) string {
	err := plainError(st.Err)
	switch st.State {
	case session.Connecting:
		return "Connecting\u2026"
	case session.Connected:
		if err != "" {
			return "Connected (" + err + ")"
		}
		return "Connected"
	case session.Reconnecting:
		if err != "" && !st.PeerClosed {
			return "Connection lost; reconnecting\u2026 (" + err + ")"
		}
		return "Connection lost; reconnecting\u2026"
	}
	if st.PeerClosed {
		return "Closed by the other end"
	}
	if err != "" {
		return "Disconnected: " + err
	}
	return "Disconnected"
}

// heldText says that sending does not get on, and why if that is known.
func heldText(st *session.Status) string {
	switch {
	case st.HeldBy != "" && st.Unsent > 0:
		return "Sending held: " + st.HeldBy + " (" + count(st.Unsent, "byte") + ")"
	case st.HeldBy != "":
		return "Sending held: " + st.HeldBy
	case st.Unsent > 0:
		return "Sending is blocked (" + count(st.Unsent, "byte") + " waiting)"
	}
	return "Sending is blocked"
}

// refreshStatus updates the parts of the status bar that changed.
func (a *App) refreshStatus() {
	if !a.settings.ShowStatus {
		return
	}
	texts := make([]string, len(statusWidths)+1)
	if t := a.current; t != nil {
		st := t.sess.Status()
		t.sess.Lock()
		x, y, _ := t.sess.Term.Cursor()
		cols, rows := t.sess.Term.Size()
		emu := t.sess.Term.Options().Emulation.String()
		t.sess.Unlock()
		texts[partState], texts[partTarget] = stateText(&st), st.Target
		if t.job != nil {
			texts[partState] = t.job.text()
		} else if s := t.activity.Load(); s != nil {
			texts[partState] = *s
		} else if t.con.running() {
			texts[partState] += ", script running"
		}
		if st.Blocked && t.job == nil {
			texts[partState] = heldText(&st)
		} else if st.Blocked {
			texts[partState] = heldText(&st) + ". " + texts[partState]
		}
		if st.LogPath != "" {
			texts[partLog] = "\u25cf " + filepath.Base(st.LogPath)
		}
		texts[partCursor] = fmt.Sprintf("%d, %d", y+1, x+1)
		texts[partSize] = fmt.Sprintf("%d Rows, %d Cols", rows, cols)
		texts[partEmulation] = emu
	} else {
		texts[partState] = "Ready"
	}
	if a.message != "" {
		if time.Now().Before(a.messageUntil) {
			texts[partState] = a.message
		} else {
			a.message = ""
		}
	}
	if win.KeyToggled(win.VK_CAPITAL) {
		texts[partCaps] = "CAPS"
	}
	if win.KeyToggled(win.VK_NUMLOCK) {
		texts[partNum] = "NUM"
	}
	for i, s := range texts {
		if a.parts == nil || a.parts[i] != s {
			win.SendString(a.status, win.SB_SETTEXT, uintptr(i), " "+s)
		}
	}
	a.parts = texts
}

// refreshTitle puts the session name, and any title the device set, in the
// caption.
func (a *App) refreshTitle() {
	title := appName
	if t := a.current; t != nil {
		title = t.name + " - " + appName
		if s := t.sess.Status().Title; s != "" {
			title = s + " - " + title
		}
	}
	if title != a.title {
		a.title = title
		win.SetText(a.hwnd, title)
	}
}

// markIcons are the tab marks: disconnected, connecting and connected.
func markIcons(size int) uintptr {
	var imgs [][]uint32
	for _, rgb := range []uint32{0xa0a0a0, 0xe8a010, 0x22a645} {
		c := win.NewCanvas(size, size)
		if c == nil {
			break
		}
		// draw white on black to get coverage, then colour it
		c.Disc(float64(size)/2, float64(size)/2, float64(size)*0.36, 0xffffff, 0xffffff)
		px := make([]uint32, len(c.Pix))
		for i, p := range c.Pix {
			cov := p & 0xff
			px[i] = cov<<24 | win.Mix(0, rgb, float64(cov)/255)
		}
		imgs = append(imgs, px)
		c.Free()
	}
	return win.NewImageList(size, imgs)
}
