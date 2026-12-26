//go:build windows

package gui

import (
	"flag"
	"strconv"
	"strings"

	"bauderick/internal/appinfo"
	"bauderick/internal/script"
	"bauderick/internal/win"
)

// keyName is the name of an accelerator's key.
func keyName(a win.ACCEL) string {
	s := ""
	if a.Virt&win.FCONTROL != 0 {
		s += "Ctrl+"
	}
	if a.Virt&win.FSHIFT != 0 {
		s += "Shift+"
	}
	if a.Virt&win.FALT != 0 {
		s += "Alt+"
	}
	switch k := int(a.Key); {
	case k == win.VK_TAB:
		s += "Tab"
	case k == win.VK_INSERT:
		s += "Insert"
	case k == win.VK_OEM_PLUS:
		s += "="
	case k == win.VK_OEM_MINUS:
		s += "-"
	case k >= win.VK_F1 && k <= win.VK_F12:
		s += "F" + strconv.Itoa(k-win.VK_F1+1)
	default:
		s += string(rune(k))
	}
	return s
}

// shortcut is the first key of a command, or "".
func shortcut(cmd int) string {
	for _, a := range accelerators {
		if int(a.Cmd) == cmd {
			return keyName(a)
		}
	}
	return ""
}

// commandNames finds what the menus call each command.
func commandNames() map[int]string {
	names := map[int]string{cmdNextTab: "Next Tab", cmdPrevTab: "Previous Tab", cmdToggleHex: "Switch between Terminal and Hex"}
	for i := 0; i < macroKeys; i++ {
		names[cmdMacroFirst+i] = "Send Macro " + strconv.Itoa(i+1)
	}
	var walk func(path string, items []menuItem)
	walk = func(path string, items []menuItem) {
		for _, it := range items {
			text, _, _ := strings.Cut(strings.ReplaceAll(it.text, "&", ""), "\t")
			if it.sub != nil {
				walk(path+text+" > ", it.sub)
			} else if it.id != 0 && names[it.id] == "" {
				names[it.id] = path + strings.TrimSuffix(text, "\u2026")
			}
		}
	}
	walk("", menuBar())
	return names
}

// shortcutRows lists every keyboard shortcut with what it does.
func shortcutRows() [][2]string {
	names := commandNames()
	var rows [][2]string
	for _, a := range accelerators {
		rows = append(rows, [2]string{keyName(a), names[int(a.Cmd)]})
	}
	return append(rows,
		[2]string{"F3, Shift+F3", "Find Next, Find Previous, while the find bar is open"},
		[2]string{"Shift+PageUp, Shift+PageDown", "Scroll back and forward"},
		[2]string{"Shift+Home, Shift+End", "Go to the oldest and newest output"},
		[2]string{"Ctrl+wheel", "Zoom"},
		[2]string{"Alt+drag", "Select a rectangle"},
		[2]string{"Shift+click", "Extend the selection; select while the device has the mouse"},
		[2]string{"Esc", "In a bar: back to the terminal"},
	)
}

const idHelpList, idHelpNote = 100, 101

// listDialog shows a table to read.
func (a *App) listDialog(title string, w int, cols [2]string, first int, rows [][2]string, note string) {
	t := &win.Dialog{Title: title, W: w, H: 260}
	t.List(idHelpList, 8, 8, w-16, 214, 0)
	t.Para(idHelpNote, note, 8, 227, w-74, 28)
	t.Button(win.IDCANCEL, "Close", w-58, 238, 50).Default()
	t.OnInit = func(d *win.Dlg) {
		h := d.Item(idHelpList)
		c1, _ := d.Units(first, 0)
		c2, _ := d.Units(w-16-first-14, 0)
		win.ListColumns(h, cols[:], []int{c1, c2})
		for _, r := range rows {
			win.ListAdd(h, r[0], r[1])
		}
	}
	t.OnNotify = func(d *win.Dlg, h *win.NMHDR, lp uintptr) uintptr {
		if h.ID == idHelpList && h.Code == win.LVN_ITEMCHANGED {
			if i := win.ListSelected(h.From); i >= 0 { // the row in full, as the column may cut it
				d.SetText(idHelpNote, rows[i][0]+"\n"+rows[i][1])
			}
		}
		return 0
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		if id == win.IDOK { // Enter in the list
			d.End(id)
			return true
		}
		return false
	}
	t.Run(a.hwnd)
}

func (a *App) shortcutsDialog() {
	a.listDialog("Keyboard Shortcuts", 330, [2]string{"Key", "Command"}, 118, shortcutRows(),
		"All other keys go to the device. In the text box of a bar, Ctrl+key and Shift+key edit the text.")
}

func (a *App) scriptReference() {
	var rows [][2]string
	for _, m := range script.Methods() {
		rows = append(rows, [2]string{m.Signature, m.Doc})
	}
	a.listDialog("Script Reference", 480, [2]string{"Function", "What it does"}, 186, rows,
		"Scripts are written in Starlark, a dialect of Python. math, json, struct(...) and built-ins such as len, range and print are available too. In the console, help() shows this list. Help > Command Line tells how to run a script from a batch file.")
}

// optionRows lists the command line options with what they do.
func optionRows() [][2]string {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	new(Options).Flags(fs)
	var rows [][2]string
	fs.VisitAll(func(f *flag.Flag) {
		arg, usage := flag.UnquoteUsage(f)
		rows = append(rows, [2]string{strings.TrimSpace("-" + f.Name + " " + arg), capital(usage)})
	})
	return rows
}

func (a *App) commandLineDialog() {
	a.listDialog("Command Line", 380, [2]string{"Option", "What it does"}, 80, optionRows(),
		"Example: "+appinfo.Name+" -profile Board -script test.star -exit\n"+
			"Exit codes with -exit: 0 the script succeeded, 1 it did not, 2 wrong options. If standard output is a file or a pipe, print writes there too.")
}

// Controls of the About dialog.
const (
	idAboutIcon = 100 + iota
	idAboutTitle
)

// aboutDialog shows what the program is.
func (a *App) aboutDialog() {
	icon := win.LoadIcon(1, a.scale(48))
	var big win.HGDIOBJ
	t := &win.Dialog{Title: "About " + appName, W: 210, H: 92}
	t.Add(win.Item{Class: win.WC_STATIC, ID: idAboutIcon, X: 12, Y: 12, W: 32, H: 32, Style: win.SS_ICON})
	t.Add(win.Item{Class: win.WC_STATIC, ID: idAboutTitle, Text: appName + " " + appinfo.Version, X: 56, Y: 10, W: 140, H: 16})
	t.Label(-1, "A serial terminal for hardware developers", 56, 28, 148)
	t.Label(-1, "Text, hex and sixel graphics over serial, TCP and Telnet", 56, 40, 150)
	t.Items[len(t.Items)-1].H = 18
	t.Add(win.Item{Class: win.WC_BUTTON, ID: win.IDOK, Text: "OK", X: 153, Y: 71, W: 50, H: 14, Style: win.WS_TABSTOP | win.BS_DEFPUSHBUTTON})
	t.OnInit = func(d *win.Dlg) {
		win.SendMessage(d.Item(idAboutIcon), win.STM_SETICON, icon, 0)
		big = win.CreateFont(win.Font("Segoe UI", 16*win.WindowDPI(d.Hwnd)/72, true, false))
		win.SendMessage(d.Item(idAboutTitle), win.WM_SETFONT, uintptr(big), 1)
	}
	t.Run(a.hwnd)
	win.DeleteObject(big)
	win.DestroyIcon(icon)
}
