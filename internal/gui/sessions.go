//go:build windows

package gui

import (
	"errors"
	"fmt"

	"bauderick/internal/profile"
	"bauderick/internal/win"
)

// Controls of the Sessions dialog.
const (
	idSesList = 100 + iota
	idSesOpen
	idSesNew
	idSesEdit
	idSesDup
	idSesRename
	idSesDelete
	idSesReveal
	idSesEmpty
	idSesNote
)

const openOnlyNote = "Open Only shows the session without connecting."

var typeNames = map[string]string{
	profile.TypeSerial: "Serial", profile.TypeTCP: "Raw TCP", profile.TypeTelnet: "Telnet", profile.TypeDemo: "Demo",
}

// openProfile opens a saved profile in a new tab.
func (a *App) openProfile(name string, connect bool) *tab {
	if !a.store.Exists(name) {
		a.errorBox(fmt.Sprintf("There is no saved session named %q.", name))
		return nil
	}
	p, err := a.store.Load(name)
	if err != nil {
		a.errorBox(fmt.Sprintf("The session %q could not be opened.\n\n%v", name, err))
		return nil
	}
	a.settings.LastProfile = p.Name
	t := a.openTab(p, connect)
	if t != nil {
		t.profile, t.saved = p.Name, t.sess.Profile()
	}
	return t
}

// changed reports whether the tab's settings differ from its saved profile.
func (t *tab) changed() bool {
	p := t.sess.Profile()
	p.Name = t.saved.Name
	return t.profile != "" && !p.Equal(t.saved)
}

// saveTab stores the tab's settings as a profile.
func (a *App) saveTab(t *tab, name string) bool {
	p := t.sess.Profile()
	p.Name = name
	if err := a.store.Save(p); err != nil {
		a.errorBox("The session could not be saved.\n\n" + err.Error())
		return false
	}
	t.profile, t.saved = name, p
	a.settings.LastProfile = name
	a.say(fmt.Sprintf("Saved as %q", name))
	return true
}

// checkName refuses names that cannot be used for a new profile.
func (a *App) checkName(name string) error {
	if err := profile.ValidName(name); err != nil {
		return err
	}
	if a.store.Exists(name) {
		return fmt.Errorf("a session named %q already exists", name)
	}
	return nil
}

func (a *App) saveTabAs(t *tab) {
	name, ok := a.askText(a.hwnd, "Save Session As", "&Name of the saved session:", t.name, profile.ValidName)
	if !ok {
		return
	}
	if name != t.profile && a.store.Exists(name) && !a.confirm(a.hwnd, fmt.Sprintf("A session named %q is already saved. Replace it?", name)) {
		return
	}
	if a.saveTab(t, name) {
		a.renameTab(t, name)
	}
}

func (a *App) renameDialog(t *tab) {
	name, ok := a.askText(a.hwnd, "Rename Tab", "&Name shown on the tab:", t.name, func(s string) error {
		if s == "" {
			return errors.New("the tab needs a name")
		}
		return nil
	})
	if ok {
		a.renameTab(t, name)
	}
}

// uniqueName finds a name for a copy.
func (a *App) uniqueName(name string) string {
	for i := 1; ; i++ {
		s := name + " copy"
		if i > 1 {
			s = fmt.Sprintf("%s copy %d", name, i)
		}
		if !a.store.Exists(s) {
			return s
		}
	}
}

// sessionsDialog manages the saved profiles and opens one.
func (a *App) sessionsDialog() {
	var open string
	connect := true
	var names []string
	var problems []profile.Problem // listed after the names

	t := &win.Dialog{Title: "Sessions", W: 340, H: 190}
	t.List(idSesList, 8, 8, 252, 154, 0)
	t.Para(idSesEmpty, "No sessions are saved yet. Press New to make one, or use File > Save Session As in an open session.", 40, 60, 180, 36)
	const x, w = 268, 64
	t.Button(win.IDOK, "&Connect", x, 8, w).Default()
	t.Button(idSesOpen, "&Open Only", x, 26, w)
	t.Button(idSesNew, "&New\u2026", x, 50, w)
	t.Button(idSesEdit, "&Edit\u2026", x, 68, w)
	t.Button(idSesDup, "D&uplicate", x, 86, w)
	t.Button(idSesRename, "&Rename\u2026", x, 104, w)
	t.Button(idSesDelete, "&Delete", x, 122, w)
	t.Button(idSesReveal, "Show &File", x, 140, w)
	t.Para(idSesNote, openOnlyNote, 8, 166, 252, 20)
	t.Button(win.IDCANCEL, "Close", x, 169, w)

	list := func(d *win.Dlg) win.HWND { return d.Item(idSesList) }
	selected := func(d *win.Dlg) string {
		if i := win.ListSelected(list(d)); i >= 0 && i < len(names) {
			return names[i]
		}
		return ""
	}
	damaged := func(d *win.Dlg) *profile.Problem {
		if i := win.ListSelected(list(d)) - len(names); i >= 0 && i < len(problems) {
			return &problems[i]
		}
		return nil
	}
	enable := func(d *win.Dlg) {
		bad := damaged(d)
		d.Enable(selected(d) != "", win.IDOK, idSesOpen, idSesEdit, idSesDup, idSesRename)
		d.Enable(selected(d) != "" || bad != nil, idSesDelete, idSesReveal)
		note := openOnlyNote
		if bad != nil {
			note = bad.File + " cannot be read: " + bad.Err.Error()
		}
		if d.Text(idSesNote) != note {
			d.SetText(idSesNote, note)
		}
	}
	fill := func(d *win.Dlg, sel string) {
		win.ListClear(list(d))
		names, problems = a.store.ListAll()
		at := 0
		for i, n := range names {
			p, _ := a.store.Load(n)
			win.ListAdd(list(d), n, p.Target(), typeNames[p.Type])
			if n == sel {
				at = i
			}
		}
		for _, p := range problems {
			win.ListAdd(list(d), p.Name()+" (damaged: "+p.Err.Error()+")", "", "")
		}
		if len(names)+len(problems) > 0 {
			win.ListSelect(list(d), at)
		}
		win.SetVisible(d.Item(idSesEmpty), len(names)+len(problems) == 0)
		enable(d)
	}
	fail := func(d *win.Dlg, err error) bool {
		if err != nil {
			d.Error(0, sentence(err))
		}
		return err != nil
	}
	t.OnInit = func(d *win.Dlg) {
		c1, _ := d.Units(94, 0)
		c2, _ := d.Units(108, 0)
		c3, _ := d.Units(36, 0)
		win.ListColumns(list(d), []string{"Name", "Target", "Type"}, []int{c1, c2, c3})
		win.SetWindowPos(d.Item(idSesEmpty), 0, 0, 0, 0, 0, win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOACTIVATE) // above the list
		fill(d, a.settings.LastProfile)
	}
	t.OnNotify = func(d *win.Dlg, h *win.NMHDR, lp uintptr) uintptr {
		if h.ID == idSesList {
			switch h.Code {
			case win.LVN_ITEMCHANGED:
				enable(d)
			case win.NM_DBLCLK:
				if selected(d) != "" {
					open = selected(d)
					d.End(win.IDOK)
				}
			case win.LVN_KEYDOWN:
				if win.KeyDown(win.VK_DELETE) && (selected(d) != "" || damaged(d) != nil) {
					win.PostMessage(d.Hwnd, win.WM_COMMAND, idSesDelete, 0)
				}
			case win.NM_CUSTOMDRAW:
				return win.ListColor(lp, func(i int) uint32 {
					if i >= len(names) {
						return win.SysColor(win.COLOR_GRAYTEXT)
					}
					return win.SysColor(win.COLOR_WINDOWTEXT)
				})
			}
		}
		return 0
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		if code != win.BN_CLICKED {
			return false
		}
		name := selected(d)
		switch id {
		case win.IDOK, idSesOpen:
			if name != "" {
				open, connect = name, id == win.IDOK
				d.End(win.IDOK)
			}
		case idSesNew:
			p := profile.Default()
			p.Name = ""
			if q, _, ok := a.editProfile(p, editMode{owner: d.Hwnd, title: "New Session", check: a.checkName}); ok && !fail(d, a.store.Save(q)) {
				fill(d, q.Name)
			}
		case idSesEdit:
			p, err := a.store.Load(name)
			if fail(d, err) {
				return true
			}
			check := func(s string) error {
				if s == name {
					return nil
				}
				return a.checkName(s)
			}
			q, _, ok := a.editProfile(p, editMode{owner: d.Hwnd, title: "Session Options - " + name, check: check})
			if !ok || q.Name != name && fail(d, a.store.Rename(name, q.Name)) || fail(d, a.store.Save(q)) {
				return true
			}
			a.profileRenamed(name, q.Name)
			fill(d, q.Name)
		case idSesDup:
			p, err := a.store.Load(name)
			if fail(d, err) {
				return true
			}
			p.Name = a.uniqueName(name)
			if !fail(d, a.store.Save(p)) {
				fill(d, p.Name)
			}
		case idSesRename:
			if s, ok := a.askText(d.Hwnd, "Rename Session", "&New name:", name, profile.ValidName); ok && s != name && !fail(d, a.store.Rename(name, s)) {
				a.profileRenamed(name, s)
				fill(d, s)
			}
		case idSesReveal:
			if bad := damaged(d); bad != nil {
				a.ui.reveal(d.Hwnd, a.store.ProblemFile(*bad))
			} else if name != "" {
				a.ui.reveal(d.Hwnd, a.store.File(name))
			}
		case idSesDelete:
			if bad := damaged(d); bad != nil {
				if a.confirm(d.Hwnd, fmt.Sprintf("Delete the damaged file %s? This cannot be undone.", bad.File)) && !fail(d, a.store.DeleteProblem(*bad)) {
					fill(d, "")
				}
				return true
			}
			if a.confirm(d.Hwnd, fmt.Sprintf("Delete the saved session %q? This cannot be undone.", name)) && !fail(d, a.store.Delete(name)) {
				a.profileRenamed(name, "")
				fill(d, "")
			}
		default:
			return false
		}
		return true
	}
	if t.Run(a.hwnd) == win.IDOK && open != "" {
		a.openProfile(open, connect)
	}
}

// profileRenamed keeps open tabs tied to their profile; name is empty if
// the profile was deleted.
func (a *App) profileRenamed(old, name string) {
	for _, t := range a.tabs {
		if t.profile == old {
			t.profile = name
		}
	}
	if a.settings.LastProfile == old {
		a.settings.LastProfile = name
	}
}
