//go:build windows

package gui

import (
	"os"
	"path/filepath"
	"strings"

	"bauderick/internal/capture"
	"bauderick/internal/win"
)

// Controls of the Log Session dialog.
const (
	idLogFile = 100 + iota
	idLogBrowse
	idLogFormat
	idLogStamps
	idLogAppend
)

var (
	logFormats     = []string{capture.FormatRaw, capture.FormatText, capture.FormatHex}
	logFormatNames = []string{"Raw: received bytes as they are", "Text: without control codes", "Hex: both directions, as a dump"}
)

const logFilter = "Log files (*.log;*.txt)|*.log;*.txt|" + allFiles

// logDialog asks how to log the session and starts.
func (a *App) logDialog(tb *tab) {
	p := tb.sess.Profile()
	file := p.LogFile
	if file == "" {
		file = filepath.Join(a.logDir(), safeFile(tb.name)+".log")
	}
	t := &win.Dialog{Title: "Log Session", W: 280, H: 94}
	t.Label(-1, "&File:", 8, 11, 34).Edit(idLogFile, 46, 9, 172, 0).Button(idLogBrowse, "&Browse\u2026", 222, 8, 50)
	t.Label(-1, "F&ormat:", 8, 30, 34).Combo(idLogFormat, 46, 28, 172)
	t.Check(idLogStamps, "&Time on each line", 46, 46, 90).Check(idLogAppend, "&Add to the end of an existing file", 140, 46, 134)
	t.OKCancel()
	t.Items[len(t.Items)-2].Text = "Start"
	enable := func(d *win.Dlg) { d.Enable(d.ComboSel(idLogFormat) != 0, idLogStamps) }
	t.OnInit = func(d *win.Dlg) {
		d.SetText(idLogFile, file)
		d.SetCombo(idLogFormat, logFormatNames, indexOf(logFormats, p.LogFormat, 0))
		d.SetChecked(idLogStamps, p.LogTimestamps)
		d.SetChecked(idLogAppend, p.LogAppend)
		enable(d)
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		switch {
		case id == idLogFormat && code == win.CBN_SELCHANGE:
			enable(d)
			return true
		case id == idLogBrowse:
			dir, name := filepath.Split(d.Text(idLogFile))
			// not a save dialog's question, as the log may be added to the file
			if s := a.ui.name(d.Hwnd, "Log File", dir, name, logFilter, "log"); s != "" {
				d.SetText(idLogFile, s)
			}
			return true
		case id == win.IDOK && code == win.BN_CLICKED:
			path := strings.TrimSpace(d.Text(idLogFile))
			if path == "" {
				d.Error(idLogFile, "Choose a file for the log.")
				return true
			}
			path = a.logPath(path)
			if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 && !d.Checked(idLogAppend) &&
				!a.confirm(d.Hwnd, path+" exists. Replace it?") {
				d.Focus(idLogFile)
				return true
			}
			err := tb.sess.StartLog(path, logFormats[max(d.ComboSel(idLogFormat), 0)], d.Checked(idLogStamps), d.Checked(idLogAppend))
			if err != nil {
				d.Error(idLogFile, "The log could not be started.\n\n"+plainError(err.Error()))
				return true
			}
			a.settings.LogDir = filepath.Dir(path)
			a.say("Logging to " + path)
		}
		return false
	}
	t.Run(a.hwnd)
}

// logDir is where logs and saved text go.
func (a *App) logDir() string {
	return folder(a.settings.LogDir, win.KnownFolder(win.Documents))
}

// logPath is where a log goes: a name without a folder is put in the folder
// for logs, not in whatever folder the program was started from.
func (a *App) logPath(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	if s, err := filepath.Abs(filepath.Join(a.logDir(), p)); err == nil {
		return s
	}
	return p
}
