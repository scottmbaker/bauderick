package xfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// tripLink is a Link that does something once a number of bytes has been
// read from it, and after that is silent if mute is set.
type tripLink struct {
	Link
	left int
	trip func()
	mute bool
}

func (l *tripLink) Read(p []byte, timeout time.Duration) (int, error) {
	if l.left <= 0 {
		if l.trip != nil {
			l.trip()
			l.trip = nil
		}
		if l.mute {
			time.Sleep(timeout)
			return 0, ErrTimeout
		}
		return l.Link.Read(p, timeout)
	}
	n, err := l.Link.Read(p[:min(len(p), l.left)], timeout)
	l.left -= n
	return n, err
}

// everyStage runs a transfer of a small batch once for each of many points
// at which the link of the side under test trips. wrap makes that link, and
// check gets the outcome of that side.
func everyStage(t *testing.T, wrap func(l Link, at int, cancel func()) Link, check func(t *testing.T, err error, paths []string, dir string, took time.Duration)) {
	one, two := writeFile(t, "one", randomBytes(1500, 1)), writeFile(t, "two", randomBytes(300, 2))
	stage := func(t *testing.T, p Protocol, side string, at int) {
		files := []string{one}
		if p >= YModem {
			files = append(files, two)
		}
		a, b := newLink(0, 0)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		dir, other := t.TempDir(), t.TempDir()
		var paths []string
		var err error
		done := make(chan struct{})
		start := time.Now()
		if side == "send" {
			go func() { Receive(ctx, b, p, other, "x", nil); close(done) }()
			err = Send(ctx, wrap(a, at, cancel), p, files, nil)
		} else {
			go func() { Send(ctx, b, p, files, nil); close(done) }()
			paths, err = Receive(ctx, wrap(a, at, cancel), p, dir, "x", nil)
		}
		took := time.Since(start)
		cancel()
		<-done
		check(t, err, paths, dir, took)
	}
	t.Run("stages", func(t *testing.T) { // returns when all of them have ended
		for _, p := range allProtocols {
			for _, side := range []string{"send", "receive"} {
				points := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 15, 20, 21, 22, 23, 25, 30, 40, 42, 43, 50, 63, 64, 70, 84, 90, 100, 110, 126, 130, 150}
				if side == "receive" {
					for n := 200; n < 2600; n += 97 {
						points = append(points, n)
					}
				}
				for _, at := range points {
					run(t, fmt.Sprintf("%v/%s/%d", p, side, at), func(t *testing.T) { stage(t, p, side, at) })
				}
			}
		}
	})
}

// checkComplete checks that a folder holds the files reported and no more.
func checkComplete(t *testing.T, dir string, paths []string) {
	t.Helper()
	left, _ := os.ReadDir(dir)
	if len(left) != len(paths) {
		t.Errorf("the folder holds %v, but %v was reported", left, paths)
	}
}

// TestStall has the other side fall silent at every stage.
func TestStall(t *testing.T) {
	var failed atomic.Int32
	everyStage(t, func(l Link, at int, _ func()) Link {
		return &tripLink{Link: l, left: at, mute: true}
	}, func(t *testing.T, err error, paths []string, dir string, took time.Duration) {
		if took > 5*time.Minute {
			t.Errorf("gave up after %v", took)
		}
		if errors.Is(err, ErrCancelled) {
			t.Error(err)
		}
		if err != nil {
			failed.Add(1)
		}
		checkComplete(t, dir, paths)
	})
	// Transfers that all succeed mean that the link never fell silent.
	if failed.Load() < 100 {
		t.Errorf("only %d transfers failed", failed.Load())
	}
}

// TestCancelAnywhere cancels at every stage.
func TestCancelAnywhere(t *testing.T) {
	everyStage(t, func(l Link, at int, cancel func()) Link {
		return &tripLink{Link: l, left: at, trip: cancel}
	}, func(t *testing.T, err error, paths []string, dir string, took time.Duration) {
		if err != nil && !errors.Is(err, ErrCancelled) {
			t.Error(err)
		}
		checkComplete(t, dir, paths)
	})
}

// TestZModemSenderStall sends more than a window to a receiver that asks for
// the file and never acknowledges any of it.
func TestZModemSenderStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := newLink(0, 0)
		b.Write(zhexhdr(1, 0, 0, 0, 0x23))
		b.Write(zhexhdr(9, 0, 0, 0, 0))
		path := writeFile(t, "x", randomBytes(2*zMaxWindow, 1))
		resent := 0
		start := time.Now()
		err := Send(context.Background(), a, ZModem, []string{path}, func(p Progress) {
			if p.Status == "resending from 0" {
				resent++
			}
		})
		if err == nil || err.Error() != "no response from the remote side" {
			t.Errorf("got %v", err)
		}
		if resent != zStalls+1 {
			t.Errorf("resending was reported %d times, want %d", resent, zStalls+1)
		}
		if took, limit := time.Since(start), (zStalls+1)*timing.window+timing.header; took > limit {
			t.Errorf("gave up after %v, want at most %v", took, limit)
		}
		if n := bytes.Count(b.in.buf, zbinhdr(true, 10, 0, 0, 0, 0)); n != zStalls+1 {
			t.Errorf("sent ZDATA for position 0 %d times, want %d", n, zStalls+1)
		}
	})
}

// TestTruncatedSource shortens the file while it is being sent.
func TestTruncatedSource(t *testing.T) {
	for _, p := range allProtocols {
		run(t, p.String(), func(t *testing.T) {
			a, b := newLink(0, 0)
			path, dir := writeFile(t, "x", randomBytes(300_000, 1)), t.TempDir()
			var paths []string
			var rerr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				paths, rerr = Receive(context.Background(), b, p, dir, "x", nil)
			}()
			err := Send(context.Background(), a, p, []string{path}, func(pr Progress) {
				if pr.Done > 0 {
					if err := os.Truncate(path, 1000); err != nil {
						t.Error(err)
					}
				}
			})
			<-done
			if err == nil || !strings.Contains(err.Error(), "truncated") {
				t.Errorf("Send returned %v", err)
			}
			if rerr != ErrRemoteCancel { // it saw our cancel sequence
				t.Errorf("Receive returned %v", rerr)
			}
			checkComplete(t, dir, paths)
		})
	}
}

// deadLink is a Link that fails to read, write or both.
type deadLink struct {
	Link
	readErr, writeErr error
}

func (l *deadLink) Read(p []byte, timeout time.Duration) (int, error) {
	if l.readErr != nil {
		return 0, l.readErr
	}
	return l.Link.Read(p, timeout)
}

func (l *deadLink) Write(p []byte) (int, error) {
	if l.writeErr != nil {
		return 0, l.writeErr
	}
	return l.Link.Write(p)
}

// TestBrokenLink checks that a failure of the link is reported as such.
func TestBrokenLink(t *testing.T) {
	broken := errors.New("unplugged")
	for _, p := range allProtocols {
		for name, l := range map[string]deadLink{
			"read":  {readErr: broken},
			"write": {writeErr: broken},
		} {
			run(t, fmt.Sprintf("%v/%s", p, name), func(t *testing.T) {
				a, b := newLink(0, 0)
				l.Link = a
				b.Write([]byte{nak}) // X/YMODEM senders write only when prompted
				path, dir := writeFile(t, "x", []byte("hello")), t.TempDir()
				serr := Send(context.Background(), &l, p, []string{path}, nil)
				paths, rerr := Receive(context.Background(), &l, p, dir, "x", nil)
				for _, err := range []error{serr, rerr} {
					if !errors.Is(err, broken) || !strings.HasPrefix(err.Error(), "link: ") {
						t.Errorf("got %v", err)
					}
				}
				checkComplete(t, dir, paths)
			})
		}
	}
}

// TestHostileNames receives files with names that try to get out of the
// folder, by both protocols that carry a name.
func TestHostileNames(t *testing.T) {
	names := []string{
		`..\..\up.txt`, "../../up.txt", "/etc/passwd", `C:\Windows\x.ini`, "C:x", `\\server\share\x`, `\\?\C:\x`,
		"CON", "nul", "COM1", "com9.txt", "LPT1.", "AUX.c", "a.txt:stream", "a::$DATA", "dots...", "space   ",
		".", "..", "...", " ", "a\x01\x1b[2Jb", "\u202egnp.exe", strings.Repeat("n", 300) + ".bin",
		strings.Repeat("é", 200), "\xff\xfe", "q?*<>|\"", "CONIN$", "a/", "~", "-rf", "COM\u00b9.txt",
	}
	for _, p := range []Protocol{YModem, ZModem} {
		for _, name := range names {
			run(t, fmt.Sprintf("%v/%.20q", p, name), func(t *testing.T) {
				peer, c, dir := startReceive(t, p)
				info := []byte(name + "\x003 10 100644")
				if p == YModem {
					peer.want("C", 'C')
					peer.send(xblock(0, info, 1024, 0, true)...)
					peer.want("ACK C", 6, 'C')
					peer.send(xblock(1, []byte("abc"), 128, 0x1a, true)...)
					peer.want("ACK", 6)
					peer.send(4)
					peer.want("ACK C", 6, 'C')
					peer.send(xblock(0, nil, 128, 0, true)...)
				} else {
					peer.send(zbinhdr(true, 4, 0, 0, 0, 0)...)
					peer.send(zsub(true, append(info, 0), 'k')...)
					peer.send(zbinhdr(true, 10, 0, 0, 0, 0)...)
					peer.send(zsub(true, []byte("abc"), 'h')...)
					peer.send(zbinhdr(true, 11, 3, 0, 0, 0)...)
					peer.send(zhexhdr(8, 0, 0, 0, 0)...)
				}
				r := <-c
				if r.recvErr != nil || len(r.paths) != 1 {
					t.Fatalf("got %v, %v", r.paths, r.recvErr)
				}
				left, _ := os.ReadDir(dir)
				if filepath.Dir(r.paths[0]) != dir || len(left) != 1 || left[0].Name() != filepath.Base(r.paths[0]) {
					t.Errorf("wrote %q; the folder holds %v", r.paths[0], left)
				}
				if got, err := os.ReadFile(r.paths[0]); string(got) != "abc" {
					t.Errorf("read back %q, %v", got, err)
				}
			})
		}
	}
}

// slowLink is a link whose writes return at once although the bytes arrive
// at the speed of a slow line, as through a serial server on the network.
type slowLink struct {
	Link
	q chan []byte
}

func newSlowLink(l Link, bytesPerSec int) *slowLink {
	s := &slowLink{l, make(chan []byte, 10000)}
	go func() {
		for b := range s.q {
			for i := range b {
				time.Sleep(time.Second / time.Duration(bytesPerSec))
				l.Write(b[i : i+1])
			}
		}
	}()
	return s
}

func (s *slowLink) Write(b []byte) (int, error) { s.q <- bytes.Clone(b); return len(b), nil }

// TestSlowLine checks that slowness alone is not taken for an error.
func TestSlowLine(t *testing.T) {
	for _, baud := range []int{300, 1200, 9600} {
		for _, p := range allProtocols {
			run(t, fmt.Sprintf("%v/%d", p, baud), func(t *testing.T) {
				a, b := newLink(0, 0)
				rate := baud / 10
				sa, sb := newSlowLink(a, rate), newSlowLink(b, rate)
				defer close(sa.q)
				defer close(sb.q)
				data := randomBytes(rate*80+100, 1)
				path, dir := writeFile(t, "x", data), t.TempDir()
				var paths []string
				var rerr error
				var errs [2]int
				done := make(chan struct{})
				go func() {
					defer close(done)
					paths, rerr = Receive(context.Background(), sb, p, dir, "x", func(p Progress) { errs[0] = p.Errors })
				}()
				err := Send(context.Background(), sa, p, []string{path}, func(p Progress) { errs[1] = p.Errors })
				<-done
				checkTransfer(t, p, result{paths, err, rerr}, data)
				if errs != [2]int{} {
					t.Errorf("%d retries by the receiver and %d by the sender", errs[0], errs[1])
				}
			})
		}
	}
}
