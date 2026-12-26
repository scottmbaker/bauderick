//go:build windows

package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"bauderick/internal/capture"
	"bauderick/internal/term"
)

// deviceNames are names that mean a device to Windows, some versions of it
// even in a folder and with an extension. A session is easily called COM7.
var deviceNames = regexp.MustCompile(`(?i)^(con|prn|aux|nul|(com|lpt)[0-9])$`)

// safeFile makes a file name from a session's name, to put an extension to.
func safeFile(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, s)
	if s = strings.Trim(s, ". "); s == "" {
		return "session"
	}
	if base, _, _ := strings.Cut(s, "."); deviceNames.MatchString(strings.TrimSpace(base)) {
		s = "session " + s
	}
	return s
}

// screenText is the text of the screen, or of the scrollback too, with
// wrapped lines whole.
func screenText(tb *tab, scrollback bool) string {
	tb.sess.Lock()
	defer tb.sess.Unlock()
	t := tb.sess.Term
	cols, rows := t.Size()
	first := int64(t.Pushed())
	last := first + int64(rows) - 1
	if scrollback {
		first -= int64(t.ScrollbackLen())
	}
	for last > first && len(term.LineText(rowAt(t, last), 0, cols)) == 0 {
		last--
	}
	s := selection{from: position{first, 0}, to: position{last, cols}}
	return s.text(func(n int64) *term.Line { return rowAt(t, n) }) + "\r\n"
}

func (a *App) saveText(tb *tab, scrollback bool) {
	title := "Save Screen"
	if scrollback {
		title = "Save Screen and Scrollback"
	}
	path := a.pickSave(title, a.logDir(), safeFile(tb.name)+".txt", "Text files (*.txt)|*.txt|"+allFiles, "txt")
	if path != "" {
		a.save(path, []byte(screenText(tb, scrollback)))
	}
}

// captureBytes copies the raw bytes kept for the hex view.
func captureBytes(tb *tab, f capture.Filter) []byte {
	tb.sess.Lock()
	defer tb.sess.Unlock()
	var out []byte
	from, to := tb.sess.Cap.Range(f)
	tb.sess.Cap.Each(f, from, to, func(_ uint64, p []byte, _ capture.Dir, _ time.Time) { out = append(out, p...) })
	return out
}

func (a *App) saveCapture(tb *tab, f capture.Filter) {
	title := map[capture.Filter]string{capture.OnlyRX: "Save Received Bytes", capture.OnlyTX: "Save Sent Bytes", capture.Both: "Save All Bytes"}[f]
	path := a.pickSave(title, a.logDir(), safeFile(tb.name)+".bin", "Binary files (*.bin)|*.bin|"+allFiles, "bin")
	if path != "" {
		a.save(path, captureBytes(tb, f))
	}
}

func (a *App) save(path string, data []byte) {
	if err := os.WriteFile(path, data, 0o644); err != nil {
		a.errorBox("The file could not be written.\n\n" + err.Error())
		return
	}
	a.settings.LogDir = filepath.Dir(path)
	a.say(fmt.Sprintf("Saved %s to %s", count(len(data), "byte"), path))
}
