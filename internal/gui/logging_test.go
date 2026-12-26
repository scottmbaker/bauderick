//go:build windows

package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bauderick/internal/win"
)

func TestLogging(t *testing.T) {
	a, tb := testApp(t)
	path := filepath.Join(t.TempDir(), "x.log")
	a.dialog(func() { a.runCommand(cmdLog) }, func(d *win.Dlg) {
		d.SetText(idLogFile, filepath.Join(t.TempDir(), "no", "such", "x.log"))
		click(d, win.IDOK)
		d.SetText(idLogFile, path)
		choose(d, idLogFormat, 1)
		d.SetChecked(idLogStamps, false)
		click(d, win.IDOK)
	})
	if len(said) != 1 || !strings.Contains(said[0], "could not be started") {
		t.Errorf("said %q", said)
	}
	a.tick()
	if a.parts[partLog] != "\u25cf x.log" {
		t.Errorf("status bar %q", a.parts)
	}
	tb.sess.Send([]byte("lines 2\r"))
	a.wait(t, func() bool { return strings.Contains(screen(tb), "     2  the") })
	a.runCommand(cmdStopLog)
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "line      2  the quick brown fox") {
		t.Errorf("log %q", b)
	}
}

func TestSaveScreen(t *testing.T) {
	a, _ := testApp(t)
	answers.file = filepath.Join(t.TempDir(), "out.txt")
	a.runCommand(cmdSaveAll)
	if b, _ := os.ReadFile(answers.file); !strings.Contains(string(b), "Styles") || strings.HasSuffix(string(b), "\r\n\r\n") {
		t.Errorf("saved %q", b)
	}
}

func TestSaveCapture(t *testing.T) {
	a, tb := testApp(t)
	tb.sess.Send([]byte("lines 2\r"))
	answers.file = filepath.Join(t.TempDir(), "out.bin")
	a.runCommand(cmdSaveTX)
	if b, _ := os.ReadFile(answers.file); string(b) != "lines 2\r" {
		t.Errorf("sent bytes %q", b)
	}
}

// TestLogFile checks where a log goes and that nothing is replaced unasked.
func TestLogFile(t *testing.T) {
	a, tb := testApp(t)
	dir := t.TempDir()
	a.settings.LogDir = dir
	start := func(name string, add bool) {
		a.dialog(func() { a.logDialog(tb) }, func(d *win.Dlg) {
			d.SetText(idLogFile, name)
			d.SetChecked(idLogAppend, add)
			click(d, win.IDOK)
			if win.ActiveDialog() == d && tb.sess.Status().LogPath == "" {
				d.End(0)
			}
		})
	}
	path := filepath.Join(dir, "plain.log")
	start("plain.log", true) // a name alone goes to the folder for logs
	if got := tb.sess.Status().LogPath; got != path {
		t.Errorf("logging to %q", got)
	}
	tb.sess.StopLog()
	if a.settings.LogDir != dir {
		t.Errorf("the folder became %q", a.settings.LogDir)
	}
	os.WriteFile(path, []byte("precious"), 0o644)
	answers.yes, said = false, nil
	start("plain.log", false)
	if b, _ := os.ReadFile(path); string(b) != "precious" || len(said) != 1 || !strings.Contains(said[0], "Replace it?") {
		t.Errorf("file %q, said %q", b, said)
	}
	answers.yes = true
	start("plain.log", false)
	tb.sess.StopLog()
	if b, _ := os.ReadFile(path); string(b) == "precious" {
		t.Error("not replaced although agreed to")
	}
}

func TestSafeFile(t *testing.T) {
	for in, want := range map[string]string{"COM7": "session COM7", "com7.old": "session com7.old", "COM104": "COM104", "NUL": "session NUL",
		"a/b:c": "a_b_c", "...": "session", "Console": "Console"} {
		if got := safeFile(in); got != want {
			t.Errorf("safeFile(%q) is %q", in, got)
		}
	}
}
