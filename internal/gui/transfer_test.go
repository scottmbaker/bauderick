//go:build windows

package gui

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/session"
	"bauderick/internal/win"
	"bauderick/internal/xfer"
)

// TestTransfers sends and receives with every protocol through the menu
// commands, with the other side played by the xfer package on a socket.
func TestTransfers(t *testing.T) {
	a, _ := testApp(t)
	tb, far := a.listener(t, profile.TypeTCP)
	path, data := randomFile(t, "firmware.bin", 60000)
	path2, data2 := randomFile(t, "second.bin", 3000)
	same := func(name, got string, want []byte, padded bool) {
		t.Helper()
		b, err := os.ReadFile(got)
		if padded {
			b = bytes.TrimRight(b, "\x1a")
		}
		if err != nil || !bytes.Equal(b, want) {
			t.Errorf("%s: %s has %d bytes, want %d (%v)", name, got, len(b), len(want), err)
		}
	}
	// ended checks what the dialog shows once the last file, at path, is done
	ended := func(name string, d *win.Dlg, path string, sized bool) {
		t.Helper()
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		want := byteCount(fi.Size())
		if sized {
			want = thousands(uint64(fi.Size())) + " of " + want + " (100%)"
		}
		if s := d.Text(idJobBytes); s != want {
			t.Errorf("%s: the dialog shows %q, want %q", name, s, want)
		}
		if n := win.SendMessage(d.Item(idJobBar), win.PBM_GETPOS, 0, 0); n != 1000 {
			t.Errorf("%s: the bar is at %d", name, n)
		}
		if s := d.Text(idJobRate); strings.Contains(s, "left") {
			t.Errorf("%s: the rate is %q after the end", name, s)
		}
		if s := d.Text(idJobStatus); !strings.HasPrefix(s, "Done: ") || d.Text(win.IDCANCEL) != "Close" {
			t.Errorf("%s: the status is %q after the end", name, s)
		}
	}
	for proto := xfer.XModem; proto <= xfer.ZModem; proto++ {
		batch, name := proto >= xfer.YModem, proto.String()

		// send
		dir := t.TempDir()
		type result struct {
			paths []string
			err   error
		}
		farDone := make(chan result, 1)
		go func() {
			ps, err := xfer.Receive(context.Background(), netLink{far}, proto, dir, "got.bin", nil)
			far.Write([]byte("\r\nafter " + name + "\r\n"))
			farDone <- result{ps, err}
		}()
		answers.file, answers.files = path, []string{path, path2}
		a.runCommand(cmdSendFirst + int(proto))
		j := tb.job
		if j == nil {
			t.Fatalf("%s did not start; said %q", name, said)
		}
		if ok, _ := a.commands[cmdReceiveFirst].state(); ok {
			t.Error("a second transfer can start")
		}
		a.longWait(t, func() bool { return j.over })
		r := <-farDone
		if j.failed || r.err != nil {
			t.Fatalf("%s send: %s, far end %v", name, j.summary, r.err)
		}
		same(name+" send", r.paths[0], data, !batch)
		if batch {
			same(name+" send", r.paths[1], data2, false)
		}
		if j.dlg == nil || j.dlg.Text(win.IDCANCEL) != "Close" || !strings.HasPrefix(j.dlg.Text(idJobStatus), "Done") {
			t.Errorf("%s: the dialog does not show the end", name)
		}
		last := path
		if batch {
			last = path2
		}
		ended(name+" send", j.dlg, last, true)
		if j.p.Status != "done" {
			t.Errorf("%s send: final progress %+v", name, j.p)
		}
		click(j.dlg, win.IDCANCEL)

		// receive
		dir = t.TempDir()
		answers.file, answers.folder = filepath.Join(dir, "in.bin"), dir
		if !batch { // agreed to replace this one
			os.WriteFile(answers.file, []byte("old"), 0o644)
		}
		sender := make(chan error, 1)
		go func() {
			files := []string{path}
			if batch {
				files = append(files, path2)
			}
			sender <- xfer.Send(context.Background(), netLink{far}, proto, files, nil)
		}()
		if proto == xfer.ZModem {
			a.settings.TransferDir = dir // the sender's announcement starts it by itself
		} else {
			a.runCommand(cmdReceiveFirst + int(proto))
		}
		var d *win.Dlg
		a.longWait(t, func() bool {
			d = win.ActiveDialog()
			return d != nil && d.Text(win.IDCANCEL) == "Close"
		})
		if err, s := <-sender, d.Text(idJobStatus); !strings.HasPrefix(s, "Done") || err != nil {
			t.Fatalf("%s receive: %s, far end %v", name, s, err)
		}
		if batch {
			same(name+" receive", filepath.Join(dir, "firmware.bin"), data, false)
			same(name+" receive", filepath.Join(dir, "second.bin"), data2, false)
			ended(name+" receive", d, filepath.Join(dir, "second.bin"), true)
		} else {
			same(name+" receive", filepath.Join(dir, "in.bin"), data, true)
			ended(name+" receive", d, filepath.Join(dir, "in.bin"), false)
		}
		click(d, win.IDCANCEL)
		a.wait(t, func() bool { return strings.Contains(screen(tb), "after "+name) })
	}
	if s := screen(tb); !strings.Contains(strings.ReplaceAll(s, "\n", " "), "[Receive with ZMODEM done: ") {
		t.Errorf("no note on the screen:\n%s", s)
	}
}

// TestTransferEnds cancels, disconnects and closes the tab in mid transfer.
func TestTransferEnds(t *testing.T) {
	a, _ := testApp(t)
	path, _ := randomFile(t, "big.bin", 2_000_000)
	start := func(slow bool) (*tab, *job, chan error) {
		tb, far := a.listener(t, profile.TypeTCP)
		done := make(chan error, 1)
		go func() {
			_, err := xfer.Receive(context.Background(), netLink{far}, xfer.XModem, t.TempDir(), "x", nil)
			done <- err
		}()
		answers.file = path
		a.runCommand(cmdSendFirst)
		a.longWait(t, func() bool { tb.job.mu.Lock(); defer tb.job.mu.Unlock(); return tb.job.p.Done > 1000 })
		return tb, tb.job, done
	}
	tb, j, far := start(false)
	click(j.dlg, win.IDCANCEL)
	a.longWait(t, func() bool { return j.over })
	if err := <-far; !errors.Is(err, xfer.ErrCancelled) || j.summary != "Cancelled" {
		t.Errorf("cancelled: %q, far end %v", j.summary, err)
	}
	if st := tb.sess.Status(); st.State != session.Connected || st.Transfer {
		t.Errorf("after cancelling: %+v", st)
	}
	click(j.dlg, win.IDOK)
	if j.dlg != nil {
		t.Error("the dialog did not close")
	}

	tb, j, _ = start(false)
	at := time.Now()
	a.runCommand(cmdDisconnect)
	a.longWait(t, func() bool { return j.over })
	if time.Since(at) > 2*time.Second || !strings.Contains(j.summary, "closed") {
		t.Errorf("disconnected: %q after %v", j.summary, time.Since(at))
	}
	click(j.dlg, win.IDOK)

	tb, j, far = start(false)
	a.closeTab(tb)
	a.longWait(t, func() bool { return j.over })
	if err := <-far; !errors.Is(err, xfer.ErrCancelled) {
		t.Errorf("closed the tab: the far end got %v", err)
	}
	a.pump()
	if j.dlg != nil {
		t.Error("the dialog outlived its tab")
	}
}

// TestTransferKeys cancels a stalled transfer and closes its dialog with the
// keyboard alone.
func TestTransferKeys(t *testing.T) {
	a, _ := testApp(t)
	a.showOff(1000, 700)
	tb, _ := a.listener(t, profile.TypeTCP)
	path, _ := randomFile(t, "x.bin", 1000)
	answers.files = []string{path}
	a.runCommand(cmdSendFirst + int(xfer.YModem))
	j := tb.job
	win.SetFocus(j.dlg.Item(win.IDCANCEL))
	esc := func() { a.key(win.GetFocus(), win.VK_ESCAPE, 0) }
	if s := j.dlg.Text(idJobBytes); strings.Contains(s, "0 of 0") {
		t.Errorf("progress %q before the start", s)
	}
	esc()
	a.longWait(t, func() bool { return j.over })
	if f := win.GetFocus(); f == 0 || !win.IsEnabled(f) {
		t.Fatal("the focus is lost")
	}
	if j.summary != "Cancelled" || j.dlg.Text(win.IDCANCEL) != "Close" {
		t.Errorf("%q, button %q", j.summary, j.dlg.Text(win.IDCANCEL))
	}
	esc()
	a.wait(t, func() bool { return j.dlg == nil })
}

func TestByteCount(t *testing.T) {
	for n, want := range map[int64]string{0: "0 bytes", 1234: "1,234 bytes", 52428800: "52.43 MB", 20_000_000_000: "20.0 GB"} {
		if got := byteCount(n); got != want {
			t.Errorf("%d is %q", n, got)
		}
	}
}

// TestOutcomes checks what the dialog and the note on the screen say of a
// transfer that did not work.
func TestOutcomes(t *testing.T) {
	a, tb := testApp(t)
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, "Done: x.bin"},
		{xfer.ErrCancelled, "Cancelled"},
		{context.Canceled, "Cancelled"},
		{xfer.ErrRemoteCancel, "Cancelled by the device"},
		{errors.New("no reply"), "Failed: no reply"},
	} {
		j := a.startJob(tb, "Test", func(context.Context, *job) (string, error) { return "x.bin", c.err })
		a.wait(t, func() bool { return j.over })
		if j.summary != c.want || j.dlg.Text(idJobStatus) != c.want || a.message != "Test: "+c.want || j.failed != (c.err != nil) {
			t.Errorf("%v: %q, status bar %q, failed %v", c.err, j.summary, a.message, j.failed)
		}
		click(j.dlg, win.IDOK)
	}

	// the device cancels a real one
	path, _ := randomFile(t, "x.bin", 1000)
	net, far := a.listener(t, profile.TypeTCP)
	answers.file = path
	a.runCommand(cmdSendFirst)
	j := net.job
	far.Write([]byte("\x18\x18\x18\x18"))
	a.longWait(t, func() bool { return j.over })
	if j.summary != "Cancelled by the device" {
		t.Errorf("the device cancelled: %q", j.summary)
	}
	if s := screen(net); !strings.Contains(s, "[Send with XMODEM cancelled by the device]") {
		t.Errorf("no note on the screen:\n%s", s)
	}
	click(j.dlg, win.IDOK)
}
