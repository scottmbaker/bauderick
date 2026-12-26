//go:build windows

package gui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bauderick/internal/session"
	"bauderick/internal/win"
	"bauderick/internal/xfer"
)

// job is a long operation on a tab's connection: a file transfer or the
// sending of a raw file. It has a progress dialog.
type job struct {
	app    *App
	t      *tab
	title  string // such as "Send with ZMODEM"
	cancel context.CancelFunc
	ended  chan struct{} // closed when the operation itself is over
	start  time.Time
	dlg    *win.Dlg

	mu     sync.Mutex
	p      xfer.Progress
	before int64 // bytes of the files already finished
	files  int   // files begun

	// the outcome, set on the UI thread
	over    bool
	failed  bool
	stopped bool // the user has pressed Cancel
	summary string
}

// Controls of the progress dialog.
const (
	idJobFile = 100 + iota
	idJobCount
	idJobBar
	idJobBytes
	idJobRate
	idJobStatus
	idJobErrors
)

// busy reports whether a transfer or script has the tab's session.
func (t *tab) busy() bool { return t.job != nil || t.con.running() }

// startJob runs f in the background with a progress dialog. f returns a
// summary of what it did.
func (a *App) startJob(t *tab, title string, f func(ctx context.Context, j *job) (string, error)) *job {
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{app: a, t: t, title: title, cancel: cancel, ended: make(chan struct{}), start: time.Now()}
	j.p.Total = -1
	t.job = j
	a.closing.Add(1)
	go func() {
		defer a.closing.Done()
		summary, err := f(ctx, j)
		cancel()
		close(j.ended)
		a.post(func() { j.finish(summary, err) })
	}()
	j.open()
	a.tick()
	return j
}

// progress records where the operation is. It is called on its goroutine.
func (j *job) progress(p xfer.Progress) {
	j.mu.Lock()
	if p.File != j.p.File || p.Index != j.p.Index {
		j.before += j.p.Done
		j.files++
	}
	j.p = p
	j.mu.Unlock()
}

// finish shows the outcome.
func (j *job) finish(summary string, err error) {
	j.over = true
	if j.t.job == j {
		j.t.job = nil
	}
	j.failed = err != nil
	j.summary = capital(outcome(summary, err))
	if j.app.tabIndex(j.t) < 0 { // the tab has gone, and its dialog goes too
		if j.dlg != nil {
			j.dlg.End(0)
		}
		return
	}
	j.app.say(j.title + ": " + j.summary)
	if j.dlg != nil {
		j.show(j.dlg)
	}
	j.app.tick()
}

// outcome says how an operation ended; summary is what it did if it worked.
func outcome(summary string, err error) string {
	switch {
	case err == nil:
		return "done: " + summary
	case errors.Is(err, xfer.ErrRemoteCancel): // which is an ErrCancelled too
		return "cancelled by the device"
	case errors.Is(err, xfer.ErrCancelled), errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return "failed: " + plainError(err.Error())
}

// text describes the progress in a few words for the status bar.
func (j *job) text() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return progressText(j.title, j.p)
}

func progressText(title string, p xfer.Progress) string {
	switch {
	case p.File == "":
		return title + "\u2026"
	case p.Total > 0:
		return fmt.Sprintf("%s: %s %d%%", title, p.File, p.Done*100/p.Total)
	}
	return fmt.Sprintf("%s: %s %s", title, p.File, byteCount(p.Done))
}

func byteCount(n int64) string {
	s := thousands(uint64(max(n, 0)))
	if strings.HasSuffix(s, "M") || strings.HasSuffix(s, "G") {
		return s + "B"
	}
	return s + " bytes"
}

// open shows the progress dialog. It stays until the user closes it, so
// that the outcome can be read; closing it earlier cancels.
func (j *job) open() {
	t := &win.Dialog{Title: j.title + " - " + j.t.name, W: 250, H: 116}
	t.Add(win.Item{Class: win.WC_STATIC, ID: idJobFile, X: 8, Y: 8, W: 180, H: 9, Style: win.SS_NOPREFIX | win.SS_ENDELLIPSIS})
	t.Add(win.Item{Class: win.WC_STATIC, ID: idJobCount, X: 190, Y: 8, W: 52, H: 9, Style: win.SS_RIGHT})
	t.Add(win.Item{Class: win.WC_PROGRESS, ID: idJobBar, X: 8, Y: 21, W: 234, H: 10})
	t.Label(idJobBytes, "", 8, 37, 150)
	t.Add(win.Item{Class: win.WC_STATIC, ID: idJobRate, X: 150, Y: 37, W: 92, H: 9, Style: win.SS_RIGHT})
	// SS_EDITCONTROL also breaks a long path that has no blanks
	t.Add(win.Item{Class: win.WC_STATIC, ID: idJobStatus, X: 8, Y: 53, W: 234, H: 38, Style: win.SS_NOPREFIX | win.SS_EDITCONTROL})
	t.Label(idJobErrors, "", 8, 99, 100)
	t.Button(win.IDCANCEL, "Cancel", 192, 96, 50).Default()
	t.OnInit = func(d *win.Dlg) {
		win.SendMessage(d.Item(idJobBar), win.PBM_SETRANGE32, 0, 1000)
		win.SetTimer(d.Hwnd, 1, 100)
		j.show(d)
	}
	t.OnMessage = func(d *win.Dlg, msg uint32, wp, lp uintptr) (uintptr, bool) {
		if msg == win.WM_TIMER && !j.over {
			j.show(d)
			return 0, true
		}
		return 0, false
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		if id != win.IDCANCEL && id != win.IDOK {
			return false
		}
		if !j.over {
			// the button stays enabled, as it has the focus
			j.stopped = true
			j.cancel()
			d.SetText(idJobStatus, "Cancelling\u2026")
			return true
		}
		d.End(id)
		j.app.focusView()
		return true
	}
	t.OnDestroy = func(*win.Dlg) { j.dlg = nil }
	j.dlg = t.Open(j.app.hwnd)
}

func (j *job) show(d *win.Dlg) {
	set := func(id int, s string) {
		if d.Text(id) != s { // unchanged text would only flicker
			d.SetText(id, s)
		}
	}
	j.mu.Lock()
	p, all, files := j.p, j.before+j.p.Done, j.files
	j.mu.Unlock()
	set(idJobFile, p.File)
	if p.Count > 1 {
		set(idJobCount, fmt.Sprintf("%d of %d", p.Index+1, p.Count))
	} else if p.Count == 0 && files > 1 {
		set(idJobCount, fmt.Sprintf("file %d", files))
	}
	pos, amount := 0, ""
	if p.File != "" {
		amount = byteCount(p.Done)
	}
	if p.File != "" && p.Total >= 0 {
		amount = fmt.Sprintf("%s of %s", thousands(uint64(p.Done)), byteCount(p.Total))
		if p.Total > 0 {
			pos = int(p.Done * 1000 / p.Total)
			amount += fmt.Sprintf(" (%d%%)", pos/10)
		}
	}
	if j.over && !j.failed {
		pos = 1000
	}
	win.SendMessage(d.Item(idJobBar), win.PBM_SETPOS, uintptr(pos), 0)
	set(idJobBytes, amount)
	if secs := time.Since(j.start).Seconds(); all > 0 && secs > 0.5 {
		rate := float64(all) / secs
		s := byteCount(int64(rate)) + "/s"
		if left := float64(p.Total-p.Done) / rate; !j.over && p.Total > 0 && left >= 1 {
			s += ", " + (time.Duration(left) * time.Second).String() + " left"
		}
		set(idJobRate, s)
	}
	if p.Errors > 0 {
		set(idJobErrors, fmt.Sprintf("Errors and retries: %d", p.Errors))
	}
	if j.over {
		set(idJobStatus, j.summary)
		set(win.IDCANCEL, "Close")
	} else if !j.stopped && p.Status != "" {
		set(idJobStatus, capital(p.Status))
	}
}

func (a *App) transferDir() string {
	return folder(a.settings.TransferDir, win.KnownFolder(win.Downloads))
}

// sendTransfer asks for files and sends them.
func (a *App) sendTransfer(t *tab, proto xfer.Protocol) {
	title := "Send with " + proto.String()
	dir := folder(a.settings.SendDir, "")
	var paths []string
	if proto >= xfer.YModem {
		paths = a.pickMany(title, dir, allFiles)
	} else if p := a.pickOpen(title, dir, allFiles); p != "" {
		paths = []string{p}
	}
	if len(paths) == 0 || t.busy() {
		return
	}
	a.settings.SendDir = filepath.Dir(paths[0])
	a.transfer(t, session.Transfer{Send: true, Protocol: proto, Paths: paths}, "")
}

// receiveTransfer asks where to put files and receives them.
func (a *App) receiveTransfer(t *tab, proto xfer.Protocol) {
	title := "Receive with " + proto.String()
	tr := session.Transfer{Protocol: proto}
	replace := ""
	if proto >= xfer.YModem {
		tr.Dir = a.pickFolder(title+": folder for the files", a.transferDir())
	} else if p := a.pickSave(title+" as", a.transferDir(), "received.bin", allFiles, ""); p != "" {
		tr.Dir, tr.Name = filepath.Split(p)
		if _, err := os.Stat(p); err == nil {
			replace = p // the user has agreed to that
		}
	}
	if tr.Dir == "" || t.busy() {
		return
	}
	a.settings.TransferDir = filepath.Clean(tr.Dir)
	a.transfer(t, tr, replace)
}

// autoReceive answers a device that has started to send with ZMODEM. The
// files go to the folder used last; none is ever overwritten.
func (a *App) autoReceive(t *tab) {
	if t.busy() || t.sess.Status().Transfer {
		return
	}
	a.transfer(t, session.Transfer{Protocol: xfer.ZModem, Dir: a.transferDir()}, "")
}

// transfer runs a file transfer as a job. replace, if set, is a file that
// the received one takes the place of.
func (a *App) transfer(t *tab, tr session.Transfer, replace string) *job {
	title, what := "Receive with ", "into "+tr.Dir
	if tr.Send {
		title, what = "Send with ", baseNames(tr.Paths)
	}
	title += tr.Protocol.String()
	t.sess.Note(title + ": " + what)
	return a.startJob(t, title, func(ctx context.Context, j *job) (string, error) {
		paths, err := t.sess.Transfer(ctx, tr, j.progress)
		if err == nil && replace != "" && len(paths) == 1 && paths[0] != replace {
			if err = os.Rename(paths[0], replace); err == nil {
				paths[0] = replace
			}
		}
		summary := transferSummary(tr, paths)
		t.sess.Note(title + " " + outcome(summary, err))
		return summary, err
	})
}

func baseNames(paths []string) string {
	var names []string
	for _, p := range paths {
		if len(names) == 3 && len(paths) > 4 {
			names = append(names, fmt.Sprintf("and %d more", len(paths)-3))
			break
		}
		names = append(names, filepath.Base(p))
	}
	return strings.Join(names, ", ")
}

// transferSummary names the files transferred and their size.
func transferSummary(tr session.Transfer, received []string) string {
	paths := received
	if tr.Send {
		paths = tr.Paths
	}
	var size int64
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			size += fi.Size()
		}
	}
	s := fmt.Sprintf("%s, %s", baseNames(paths), byteCount(size))
	if len(paths) == 0 {
		s = "no files"
	}
	if !tr.Send {
		s += ", in " + filepath.Clean(tr.Dir)
	}
	return s
}

// sendFile sends a file as it is through the send queue, so at the pace of
// the profile's delays. As text, its line ends become what Enter sends.
func (a *App) sendFile(t *tab, text bool) {
	title, filter := "Send File", allFiles
	if text {
		title, filter = "Send Text File", "Text files (*.txt;*.cfg;*.hex;*.bas)|*.txt;*.cfg;*.hex;*.bas|"+allFiles
	}
	path := a.pickOpen(title, folder(a.settings.SendDir, ""), filter)
	if path == "" || t.busy() {
		return
	}
	a.settings.SendDir = filepath.Dir(path)
	a.streamFile(t, title, path, text)
}

func (a *App) streamFile(t *tab, title, path string, text bool) *job {
	return a.startJob(t, title, func(ctx context.Context, j *job) (string, error) {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return "", err
		}
		p := xfer.Progress{File: filepath.Base(path), Count: 1, Total: fi.Size(), Status: "sending"}
		var r io.Reader = f
		if text {
			b, err := io.ReadAll(f)
			if err != nil {
				return "", err
			}
			b = convertLines(b, lineEndBytes[t.sess.Profile().EnterSends])
			r, p.Total = bytes.NewReader(b), int64(len(b))
		}
		j.progress(p)
		err = t.sess.SendStream(ctx, r, func(n int64) { p.Done = n; j.progress(p) })
		if err == nil {
			p.Status = "done"
			j.progress(p)
		}
		return fmt.Sprintf("%s, %s", p.File, byteCount(p.Done)), err
	})
}

// convertLines gives every line of a text the same end.
func convertLines(b []byte, end string) []byte {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	b = bytes.ReplaceAll(b, []byte("\r"), []byte("\n"))
	return bytes.ReplaceAll(b, []byte("\n"), []byte(end))
}

// scriptTransfer runs a file transfer for a script; its progress shows in
// the status bar. It returns the paths of the files received.
func (a *App) scriptTransfer(ctx context.Context, t *tab, send bool, path, protocol string) ([]string, error) {
	proto, ok := xfer.ParseProtocol(protocol)
	if !ok {
		return nil, fmt.Errorf("unknown protocol %q; use one of %s", protocol, strings.ToLower(strings.Join(xfer.ProtocolNames(), ", ")))
	}
	tr := session.Transfer{Send: send, Protocol: proto, Paths: []string{path}}
	want := ""
	if !send {
		tr.Dir, tr.Name = filepath.Split(path)
		if fi, err := os.Stat(path); proto >= xfer.YModem && err == nil && fi.IsDir() {
			tr.Dir = path
		} else if proto >= xfer.YModem {
			want = path // the sender's name gives way to the script's
		}
	}
	title := "Receive with " + proto.String()
	if send {
		title = "Send with " + proto.String()
	}
	defer t.activity.Store(nil)
	paths, err := t.sess.Transfer(ctx, tr, func(p xfer.Progress) {
		s := progressText(title, p)
		t.activity.Store(&s)
	})
	if err == nil && want != "" && len(paths) == 1 && paths[0] != want {
		if _, serr := os.Stat(want); serr != nil {
			if err = os.Rename(paths[0], want); err == nil {
				paths[0] = want
			}
		}
	}
	return paths, err
}
