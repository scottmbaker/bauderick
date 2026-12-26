//go:build windows

package gui

import (
	"fmt"
	"sync/atomic"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/session"
	"bauderick/internal/win"
)

// tab is one session with its view.
type tab struct {
	id   uintptr
	name string
	sess *session.Session
	view *view

	events    atomic.Uint32          // session events not yet handled, a bit each
	clipboard atomic.Pointer[string] // text the device wants on the clipboard
	mark      int                    // image shown on the tab
	fontSize  int                    // the profile's size, for zoom reset
	report    bool                   // tell the user if the pending connect fails

	profile  string          // name of the saved profile it came from, or ""
	saved    profile.Profile // that profile as saved
	con      *console
	job      *job                   // the transfer under way, or nil
	activity atomic.Pointer[string] // progress of a script's transfer
}

func (a *App) tabByID(id uintptr) *tab {
	for _, t := range a.tabs {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (a *App) tabIndex(t *tab) int {
	for i, x := range a.tabs {
		if x == t {
			return i
		}
	}
	return -1
}

// openDemo opens a session with the built-in demo device.
func (a *App) openDemo() *tab {
	p := profile.Default()
	p.Name, p.Type = "Demo", profile.TypeDemo
	return a.openSession(p)
}

// openSession adds a tab for the profile, shows it and connects.
func (a *App) openSession(p profile.Profile) *tab { return a.openTab(p, true) }

// openTab adds a tab for the profile and shows it.
func (a *App) openTab(p profile.Profile, connect bool) *tab {
	p.Normalize()
	a.nextID++
	t := &tab{id: a.nextID, name: p.Name, fontSize: p.FontSize, mark: -1}
	t.view = newView(a, t, p)
	if t.view == nil {
		a.errorBox("The terminal window could not be created.")
		return nil
	}
	a.tabs = append(a.tabs, t)
	win.TabInsert(a.tabBar, len(a.tabs)-1, tabText(t.name), 0)

	// size the view first, so that the session starts with the right grid
	old := a.current
	a.current = t
	a.layout()
	cols, rows := t.view.gridSize()
	t.sess = session.New(p, cols, rows, func(e session.Event) { a.notify(t, e) })
	t.sess.Term.OnClipboard = func(s string) {
		t.clipboard.Store(&s)
		a.notify(t, session.EvOutput)
	}
	t.view.attach(t.sess)
	a.find.watch(t.view)
	t.con = newConsole(a, t)
	a.current = old
	a.activate(t)
	if connect {
		a.connect(t)
	}
	return t
}

// notify is called by sessions on any goroutine, possibly with the session
// locked: it only records the event and wakes the UI.
func (a *App) notify(t *tab, e session.Event) {
	if t.events.Or(1<<e) == 0 {
		if !win.PostMessage(a.hwnd, msgSession, t.id, 0) {
			t.events.Store(0) // the queue is full; the next event tries again
		}
	}
}

// sessionEvents handles what a session has reported since last time.
func (a *App) sessionEvents(t *tab) {
	ev := t.events.Swap(0)
	has := func(e session.Event) bool { return ev&(1<<e) != 0 }
	if has(session.EvOutput) || has(session.EvResize) {
		t.view.changed()
		if s := t.clipboard.Swap(nil); s != nil {
			a.clip.set(a.hwnd, *s)
		}
	}
	if has(session.EvBell) {
		t.view.bell()
	}
	if has(session.EvTitle) && t == a.current {
		a.refreshTitle()
	}
	if has(session.EvZmodem) {
		a.autoReceive(t)
	}
	if has(session.EvState) {
		t.view.applyProfile(t.sess.Profile())
		a.markTab(t)
		if t == a.current {
			a.sendBar.refresh()
			a.tick()
		}
		a.script.stateChanged(t)
		a.reportConnect(t) // last: it may show a message box
	}
}

// connect starts connecting, and has a failure reported.
func (a *App) connect(t *tab) {
	t.report = true
	t.sess.Connect()
}

// reportConnect explains a connection attempt that failed.
func (a *App) reportConnect(t *tab) {
	if !t.report {
		return
	}
	st := t.sess.Status()
	switch st.State {
	case session.Connected, session.Reconnecting:
		t.report = false
	case session.Disconnected:
		t.report = false
		if st.Err != "" {
			a.errorBox(t.name + ": could not connect to " + st.Target + ".\n\n" + plainError(st.Err))
		}
	}
}

// disconnect closes a tab's connection. Closing a port can wait for its
// driver, so it is done in the background.
func (a *App) disconnect(t *tab, reconnect bool) {
	t.report = false
	a.closing.Add(1)
	go func() {
		defer a.closing.Done()
		t.sess.Disconnect()
		if reconnect {
			a.post(func() {
				if a.tabIndex(t) >= 0 {
					a.connect(t)
				}
			})
		}
	}()
}

// tabText protects a "&", which tab controls treat as an underline mark.
func tabText(s string) string {
	var b []rune
	for _, r := range s {
		b = append(b, r)
		if r == '&' {
			b = append(b, r)
		}
	}
	return string(b)
}

// markTab shows the connection state on the tab.
func (a *App) markTab(t *tab) {
	mark := 0
	switch t.sess.Status().State {
	case session.Connecting, session.Reconnecting:
		mark = 1
	case session.Connected:
		mark = 2
	}
	if i := a.tabIndex(t); i >= 0 && mark != t.mark {
		t.mark = mark
		win.TabSet(a.tabBar, i, tabText(t.name), mark)
	}
}

// renameTab changes the name shown on a tab.
func (a *App) renameTab(t *tab, name string) {
	t.name, t.mark = name, -1
	a.markTab(t)
	a.refreshTitle()
}

// activate shows a tab.
func (a *App) activate(t *tab) {
	old := a.current
	a.current = t
	win.SendMessage(a.tabBar, win.TCM_SETCURSEL, uintptr(a.tabIndex(t)), 0)
	a.layout()
	win.ShowWindow(t.view.hwnd, win.SW_SHOW)
	if old != nil && old != t {
		win.ShowWindow(old.view.hwnd, win.SW_HIDE)
		old.view.release()
	}
	t.view.changed()
	a.markTab(t)
	a.refreshTitle()
	a.sendBar.refresh()
	a.tick()
	a.focusView()
}

// cycleTab shows the next (1) or previous (-1) tab.
func (a *App) cycleTab(d int) {
	if n := len(a.tabs); n > 1 {
		a.activate(a.tabs[(a.tabIndex(a.current)+d+n)%n])
	}
}

// atWork says why closing a tab would be a loss, or "".
func (t *tab) atWork() string {
	switch {
	case t.job != nil:
		return "is transferring a file"
	case t.con.running():
		return "is running a script"
	case t.sess.Status().State != session.Disconnected && t.sess.Profile().Type != profile.TypeDemo:
		return "is connected"
	}
	return ""
}

// askClose closes a tab at the user's request, asking first if need be.
func (a *App) askClose(t *tab) bool {
	if a.settings.ConfirmClose && !a.mayClose(t) {
		return false
	}
	a.closeTab(t)
	return true
}

// mayClose asks what there is to ask before a tab is closed, in one question,
// and saves its settings if that is wanted.
func (a *App) mayClose(t *tab) bool {
	why := t.atWork()
	if !t.changed() {
		return why == "" || a.confirm(a.hwnd, t.name+" "+why+". Close it?")
	}
	msg := fmt.Sprintf("Save the changed settings to the session %q before closing it?", t.profile)
	if why != "" {
		msg = t.name + " " + why + ".\n\n" + msg
	}
	switch a.ui.save(a.hwnd, msg, false) {
	case win.IDYES:
		return a.saveTab(t, t.profile)
	case win.IDNO:
		return true
	}
	return false
}

func (a *App) closeOthers(keep *tab) {
	for _, t := range append([]*tab(nil), a.tabs...) {
		if t != keep && !a.askClose(t) {
			return
		}
	}
}

// duplicateTab opens another tab with the same settings.
func (a *App) duplicateTab(t *tab) {
	p := t.sess.Profile()
	p.Name = t.name
	// a port cannot be opened twice, so that is left to the user
	d := a.openTab(p, p.Type != profile.TypeSerial)
	if d != nil {
		d.profile, d.saved = t.profile, t.saved
	}
}

// closeTab closes a session and removes its tab.
func (a *App) closeTab(t *tab) {
	i := a.tabIndex(t)
	if i < 0 {
		return
	}
	a.tabs = append(a.tabs[:i:i], a.tabs[i+1:]...)
	win.SendMessage(a.tabBar, win.TCM_DELETEITEM, uintptr(i), 0)
	if a.current == t {
		a.current = nil
		if len(a.tabs) > 0 {
			a.activate(a.tabs[min(i, len(a.tabs)-1)])
		}
	}
	a.closeSession(t)
	if len(a.tabs) == 0 {
		a.refreshTitle()
		win.SetFocus(a.hwnd)
		a.layout()
		a.tick()
	}
}

// closeSession frees a tab that is no longer in the list.
func (a *App) closeSession(t *tab) {
	win.DestroyWindow(t.view.hwnd)
	if a.console.shown == t.con {
		a.console.shown = nil
	}
	a.script.tabClosed(t)
	t.con.close()
	j := t.job
	if j != nil {
		j.cancel()
	}
	a.closing.Add(1)
	go func() {
		defer a.closing.Done()
		if j != nil { // the other side should hear that it is over
			select {
			case <-j.ended:
			case <-time.After(1500 * time.Millisecond):
			}
		}
		t.sess.Close()
	}()
}

// tabBarProc handles the mouse on the tab strip.
func (a *App) tabBarProc(h win.HWND, msg uint32, wp, lp uintptr) (uintptr, bool) {
	switch msg {
	case win.WM_MBUTTONUP:
		x, y := win.PointParam(lp)
		if i := win.TabHit(h, x, y); i >= 0 && i < len(a.tabs) {
			a.askClose(a.tabs[i])
		}
		return 0, true
	case win.WM_RBUTTONUP:
		x, y := win.PointParam(lp)
		i := win.TabHit(h, x, y)
		if i < 0 || i >= len(a.tabs) {
			return 0, true
		}
		a.activate(a.tabs[i])
		x, y = win.MapPoint(h, 0, x, y)
		a.popup(tabMenu, x, y)
		return 0, true
	}
	return 0, false
}
