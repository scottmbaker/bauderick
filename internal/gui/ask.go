//go:build windows

package gui

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unicode"
	"unicode/utf8"

	"bauderick/internal/win"
)

// userDialogs are the system's own dialogs that the application uses. They
// are in one place so that tests can answer instead of the user.
type userDialogs struct {
	alert   func(owner win.HWND, msg string)
	confirm func(owner win.HWND, msg string) bool
	file    func(owner win.HWND, save bool, title, dir, name, filter, ext string) string
	name    func(owner win.HWND, title, dir, name, filter, ext string) string // a file to write; does not ask before replacing
	files   func(owner win.HWND, title, dir, filter string) []string
	folder  func(owner win.HWND, title, dir string) string
	font    func(owner win.HWND, face string, points int) (string, int, bool)
	color   func(owner win.HWND, rgb uint32) (uint32, bool)
	reveal  func(owner win.HWND, path string)               // shows a file in the Explorer
	open    func(owner win.HWND, path string)               // opens a text file in the user's editor
	save    func(owner win.HWND, msg string, many bool) int // win.IDYES to save, IDNO not to, or IDCANCEL
	popup   func(owner win.HWND, m win.HMENU, x, y int)     // shows a context menu
}

var systemDialogs = userDialogs{
	alert: func(owner win.HWND, msg string) {
		win.MessageBox(owner, msg, appName, win.MB_OK|win.MB_ICONWARNING)
	},
	confirm: func(owner win.HWND, msg string) bool {
		return win.MessageBox(owner, msg, appName, win.MB_YESNO|win.MB_ICONQUESTION) == win.IDYES
	},
	file:   win.FileDialog,
	name:   win.FileNameDialog,
	files:  win.OpenFiles,
	folder: win.FolderDialog,
	font:   win.FontDialog,
	color:  win.ColorDialog,
	reveal: func(owner win.HWND, path string) { win.ShellReveal(owner, path) },
	open: func(owner win.HWND, path string) {
		if !win.ShellOpen(owner, path) { // no program is set for its extension
			exec.Command("notepad.exe", path).Start()
		}
	},
	save:  saveDialog,
	popup: func(owner win.HWND, m win.HMENU, x, y int) { win.TrackPopup(m, owner, x, y) },
}

// saveDialog asks whether to save changes before something is closed.
func saveDialog(owner win.HWND, msg string, many bool) int {
	lines := 0
	for _, l := range strings.Split(msg, "\n") {
		lines += 1 + len(l)/62 // where it may be broken
	}
	h := lines*8 + 4
	t := &win.Dialog{Title: appName, W: 270, H: h + 38}
	t.Para(-1, msg, 10, 10, 250, h)
	yes := "&Save"
	if many {
		yes = "&Save All"
	}
	t.Button(win.IDYES, yes, 92, h+17, 52).Default()
	t.Button(win.IDNO, "Do&n't Save", 150, h+17, 52).Button(win.IDCANCEL, "Cancel", 208, h+17, 52)
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		if (id == win.IDYES || id == win.IDNO) && code == win.BN_CLICKED {
			d.End(id)
			return true
		}
		return false
	}
	return t.Run(owner)
}

func (a *App) alert(owner win.HWND, msg string)        { a.ui.alert(owner, msg) }
func (a *App) confirm(owner win.HWND, msg string) bool { return a.ui.confirm(owner, msg) }

func (a *App) pickOpen(title, dir, filter string) string {
	return a.ui.file(a.hwnd, false, title, dir, "", filter, "")
}

func (a *App) pickMany(title, dir, filter string) []string {
	return a.ui.files(a.hwnd, title, dir, filter)
}

func (a *App) pickSave(title, dir, name, filter, ext string) string {
	return a.ui.file(a.hwnd, true, title, dir, name, filter, ext)
}

func (a *App) pickFolder(title, dir string) string { return a.ui.folder(a.hwnd, title, dir) }

func (a *App) pickFolderFor(owner win.HWND, title, dir string) string {
	return a.ui.folder(owner, title, dir)
}

func (a *App) pickFont(owner win.HWND, face string, points int) (string, int, bool) {
	return a.ui.font(owner, face, points)
}

func (a *App) pickColor(owner win.HWND, rgb uint32) (uint32, bool) { return a.ui.color(owner, rgb) }

// allFiles is the last choice in every file dialog.
const allFiles = "All files (*.*)|*.*"

// folder is a remembered folder if it still exists, or else a default.
func folder(dir, def string) string {
	if fi, err := os.Stat(dir); dir != "" && err == nil && fi.IsDir() {
		return dir
	}
	return def
}

// Controls of small dialogs that ask for one thing.
const idAsk = 100

// askNumber asks for a number from lo to hi, beginning with n.
func (a *App) askNumber(title, label, unit string, n, lo, hi int) (int, bool) {
	t := &win.Dialog{Title: title, W: 190, H: 54}
	t.Label(-1, label, 8, 11, 104).Edit(idAsk, 114, 9, 40, win.ES_NUMBER).Label(-1, unit, 158, 11, 24).OKCancel()
	t.OnInit = func(d *win.Dlg) { d.SetInt(idAsk, n) }
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		if id == win.IDOK && code == win.BN_CLICKED {
			v, ok := d.Int(idAsk)
			if !ok || v < lo || v > hi {
				d.Error(idAsk, fmt.Sprintf("Enter a number from %d to %d.", lo, hi))
				return true
			}
			n = v
		}
		return false
	}
	return n, t.Run(a.hwnd) == win.IDOK
}

// askText asks for a line of text; check may refuse it.
func (a *App) askText(owner win.HWND, title, label, text string, check func(string) error) (string, bool) {
	t := &win.Dialog{Title: title, W: 220, H: 66}
	t.Label(-1, label, 8, 8, 200).Edit(idAsk, 8, 20, 204, 0).OKCancel()
	t.OnInit = func(d *win.Dlg) { d.SetText(idAsk, text) }
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		if id == win.IDOK && code == win.BN_CLICKED {
			text = strings.TrimSpace(d.Text(idAsk))
			if err := check(text); err != nil {
				d.Error(idAsk, sentence(err))
				return true
			}
		}
		return false
	}
	return text, t.Run(owner) == win.IDOK
}

// sentence makes an error text presentable on its own.
func sentence(err error) string {
	s := plainError(err.Error())
	if s == "" {
		return s
	}
	// messages of Windows end with a full stop already
	return capital(strings.TrimSuffix(s, ".")) + "."
}

// capital makes the first letter a capital.
func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}
