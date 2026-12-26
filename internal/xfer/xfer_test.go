package xfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

var allProtocols = []Protocol{XModem, XModemCRC, XModem1K, YModem, ZModem}

// run is t.Run for a parallel subtest on a clock of its own, which moves on
// only when both sides of the link are waiting. The protocols' timeouts thus
// cost no time, and a busy machine cannot make them expire.
func run(t *testing.T, name string, f func(t *testing.T)) {
	t.Run(name, func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, f)
	})
}

// pipe is one direction of a link.
type pipe struct {
	mu     sync.Mutex
	buf    []byte
	notify chan struct{}
	rng    *rand.Rand // nil for a perfect line
	every  int        // damage one byte in this many, on average
	faults int
	delay  time.Duration // time taken by each write
}

func (p *pipe) write(b []byte) {
	time.Sleep(p.delay)
	p.mu.Lock()
	for _, c := range b {
		if p.rng != nil && p.rng.Intn(p.every) == 0 {
			p.faults++
			if p.rng.Intn(2) == 0 {
				continue // dropped
			}
			c ^= byte(1 + p.rng.Intn(255))
		}
		p.buf = append(p.buf, c)
	}
	p.mu.Unlock()
	select {
	case p.notify <- struct{}{}:
	default:
	}
}

func (p *pipe) read(b []byte, timeout time.Duration) (int, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		p.mu.Lock()
		n := copy(b, p.buf)
		p.buf = p.buf[n:]
		p.mu.Unlock()
		if n > 0 {
			return n, nil
		}
		select {
		case <-p.notify:
		case <-timer.C:
			return 0, ErrTimeout
		}
	}
}

// end is one end of a link.
type end struct{ in, out *pipe }

func (e end) Read(b []byte, timeout time.Duration) (int, error) { return e.in.read(b, timeout) }
func (e end) Write(b []byte) (int, error)                       { e.out.write(b); return len(b), nil }

func (e end) Unread(b []byte) {
	e.in.mu.Lock()
	e.in.buf = append(bytes.Clone(b), e.in.buf...)
	e.in.mu.Unlock()
}

// newLink returns two connected ends. If every is not zero, one byte in that
// many is dropped or corrupted.
func newLink(every int, seed int64) (a, b end) {
	mk := func(seed int64) *pipe {
		p := &pipe{notify: make(chan struct{}, 1), every: every}
		if every > 0 {
			p.rng = rand.New(rand.NewSource(seed))
		}
		return p
	}
	x, y := mk(seed), mk(seed+1000)
	return end{x, y}, end{y, x}
}

func randomBytes(n int, seed int64) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(b)
	return b
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o666); err != nil {
		t.Fatal(err)
	}
	return path
}

type result struct {
	paths            []string
	sendErr, recvErr error
}

// transfer runs both sides to completion.
func transfer(a, b end, sp, rp Protocol, dir string, paths []string) result {
	var r result
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.paths, r.recvErr = Receive(context.Background(), b, rp, dir, "out.bin", nil)
	}()
	r.sendErr = Send(context.Background(), a, sp, paths, nil)
	<-done
	return r
}

// checkFile compares a received file. For XMODEM it requires the padding to
// be SUBs completing the last block.
func checkFile(t *testing.T, p Protocol, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if p <= XModem1K {
		if len(got) < len(want) || len(got)%128 != 0 || len(got)-len(want) >= 1024 {
			t.Fatalf("received %d bytes for a file of %d", len(got), len(want))
		}
		if pad := got[len(want):]; len(bytes.Trim(pad, "\x1a")) != 0 {
			t.Fatalf("bad padding % x", pad)
		}
		got = got[:len(want)]
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("contents differ (%d bytes received, %d sent)", len(got), len(want))
	}
}

func checkTransfer(t *testing.T, p Protocol, r result, want ...[]byte) {
	t.Helper()
	if r.sendErr != nil || r.recvErr != nil {
		t.Fatalf("send: %v; receive: %v", r.sendErr, r.recvErr)
	}
	if len(r.paths) != len(want) {
		t.Fatalf("received %d files, want %d", len(r.paths), len(want))
	}
	for i := range want {
		checkFile(t, p, r.paths[i], want[i])
	}
}

func TestLoopback(t *testing.T) {
	// The largest size makes the block number wrap even with 1K blocks.
	for _, p := range allProtocols {
		for _, size := range []int{0, 1, 127, 128, 129, 1024, 5000, 200_000, 270_001} {
			run(t, fmt.Sprintf("%v/%d", p, size), func(t *testing.T) {
				data := randomBytes(size, int64(size))
				a, b := newLink(0, 0)
				r := transfer(a, b, p, p, t.TempDir(), []string{writeFile(t, "data.bin", data)})
				checkTransfer(t, p, r, data)
				if p >= YModem && filepath.Base(r.paths[0]) != "data.bin" {
					t.Errorf("file name is %s", r.paths[0])
				}
			})
		}
	}
}

// TestXModemMixed checks that the sender adapts to the receiver's variant.
func TestXModemMixed(t *testing.T) {
	data := randomBytes(3000, 1)
	for _, sp := range allProtocols[:3] {
		for _, rp := range allProtocols[:3] {
			run(t, fmt.Sprintf("%v to %v", sp, rp), func(t *testing.T) {
				a, b := newLink(0, 0)
				r := transfer(a, b, sp, rp, t.TempDir(), []string{writeFile(t, "x", data)})
				checkTransfer(t, XModem, r, data)
			})
		}
	}
}

// TestXModemChecksumFallback receives from a sender that ignores 'C'.
func TestXModemChecksumFallback(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		a, b := newLink(0, 0)
		data := randomBytes(128, 2)
		go func() {
			p := &port{ctx: context.Background(), l: a}
			for {
				if c, err := p.readByte(5 * time.Second); err != nil || c == nak {
					break
				}
			}
			frame := append([]byte{soh, 1, 0xfe}, data...)
			p.write(append(frame, checksum8(data))...)
			p.readByte(time.Second)
			p.write(eot)
		}()
		paths, err := Receive(context.Background(), b, XModemCRC, t.TempDir(), "x", nil)
		checkTransfer(t, XModem, result{paths: paths, recvErr: err}, data)
	})
}

func TestBatch(t *testing.T) {
	files := [][]byte{randomBytes(3000, 1), {}, randomBytes(40_000, 3)}
	names := []string{"one.bin", "two words.txt", "three"}
	for _, p := range []Protocol{YModem, ZModem} {
		for _, every := range []int{0, 5000} {
			run(t, fmt.Sprintf("%v/%d", p, every), func(t *testing.T) {
				var paths []string
				for i, data := range files {
					paths = append(paths, writeFile(t, names[i], data))
				}
				mtime := time.Unix(1_000_000_000, 0)
				if err := os.Chtimes(paths[0], mtime, mtime); err != nil {
					t.Fatal(err)
				}
				a, b := newLink(every, 7)
				r := transfer(a, b, p, p, t.TempDir(), paths)
				checkTransfer(t, p, r, files...)
				for i, name := range names {
					if got := filepath.Base(r.paths[i]); got != name {
						t.Errorf("file %d is named %q, want %q", i, got, name)
					}
				}
				fi, err := os.Stat(r.paths[0])
				if err != nil {
					t.Fatal(err)
				}
				if !fi.ModTime().Equal(mtime) {
					t.Errorf("modification time is %v, want %v", fi.ModTime(), mtime)
				}
			})
		}
	}
}

func TestLossyLink(t *testing.T) {
	data := randomBytes(60_000, 4)
	for _, p := range allProtocols {
		for seed := range int64(4) {
			run(t, fmt.Sprintf("%v/%d", p, seed), func(t *testing.T) {
				a, b := newLink(4000, seed)
				r := transfer(a, b, p, p, t.TempDir(), []string{writeFile(t, "data.bin", data)})
				checkTransfer(t, p, r, data)
				if a.out.faults == 0 {
					t.Error("the link was not lossy")
				}
			})
		}
	}
}

// TestZModemLimitedReceiver covers CRC-16 and segmented transfers, which a
// receiver may ask for but ours normally does not.
func TestZModemLimitedReceiver(t *testing.T) {
	data := randomBytes(30_000, 5)
	for name, init := range map[string][4]byte{
		"crc16":    flagArg(canFDX | canOVIO),
		"escape":   flagArg(canFDX | canOVIO | canFC32 | escCtl),
		"buffered": {0, 8, 0, canFDX | canFC32},
		"simple":   {},
	} {
		for _, every := range []int{0, 4000} {
			run(t, fmt.Sprintf("%s/%d", name, every), func(t *testing.T) {
				a, b := newLink(every, 3)
				dir := t.TempDir()
				var r result
				done := make(chan struct{})
				go func() {
					defer close(done)
					p := &port{ctx: context.Background(), l: b}
					z := &zreceiver{zconn: zconn{p: p, tr: &tracker{}}, init: init}
					r.paths, r.recvErr = z.run(dir)
				}()
				r.sendErr = Send(context.Background(), a, ZModem, []string{writeFile(t, "x", data)}, nil)
				<-done
				checkTransfer(t, ZModem, r, data)
			})
		}
	}
}

// TestCancel cancels each side in the middle of a transfer and checks that
// both sides stop.
func TestCancel(t *testing.T) {
	data := randomBytes(2_000_000, 6)
	for _, p := range allProtocols {
		for _, side := range []string{"sender", "receiver"} {
			run(t, fmt.Sprintf("%v/%s", p, side), func(t *testing.T) {
				a, b := newLink(0, 0)
				a.out.delay = time.Millisecond // else ZMODEM is done too soon
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var cancelled time.Time
				stop := func(pr Progress) {
					if pr.Done > 10_000 && cancelled.IsZero() {
						cancelled = time.Now()
						cancel()
					}
				}
				sctx, rctx := ctx, context.Background()
				sprog, rprog := stop, func(Progress) {}
				if side == "receiver" {
					sctx, rctx = rctx, sctx
					sprog, rprog = rprog, sprog
				}
				dir := t.TempDir()
				path := writeFile(t, "x", data)
				var paths []string
				var recvErr error
				done := make(chan struct{})
				go func() {
					defer close(done)
					paths, recvErr = Receive(rctx, b, p, dir, "x", rprog)
				}()
				sendErr := Send(sctx, a, p, []string{path}, sprog)
				<-done
				mine, other := sendErr, recvErr
				if side == "receiver" {
					mine, other = other, mine
				}
				if mine != ErrCancelled {
					t.Errorf("cancelled side returned %v", mine)
				}
				if !errors.Is(other, ErrCancelled) {
					t.Errorf("other side returned %v", other)
				}
				if cancelled.IsZero() {
					t.Error("never cancelled")
				} else if d := time.Since(cancelled); d > 2*time.Second {
					t.Errorf("took %v to stop", d)
				}
				if len(paths) != 0 {
					t.Errorf("received %v", paths)
				}
				if left, _ := os.ReadDir(dir); len(left) != 0 {
					t.Errorf("partial file left behind: %v", left)
				}
			})
		}
	}
}

// TestCancelWaiting cancels while there is nobody at the other end, and
// checks the cancel sequence.
func TestCancelWaiting(t *testing.T) {
	for _, p := range allProtocols {
		for _, side := range []string{"send", "receive"} {
			run(t, fmt.Sprintf("%v/%s", p, side), func(t *testing.T) {
				a, b := newLink(0, 0)
				path := writeFile(t, "x", []byte("hello"))
				ctx, cancel := context.WithCancel(context.Background())
				time.AfterFunc(50*time.Millisecond, cancel)
				start := time.Now()
				var err error
				if side == "send" {
					err = Send(ctx, a, p, []string{path}, nil)
				} else {
					_, err = Receive(ctx, a, p, t.TempDir(), "x", nil)
				}
				if err != ErrCancelled {
					t.Errorf("got %v", err)
				}
				if d := time.Since(start); d > time.Second {
					t.Errorf("took %v", d)
				}
				if want := strings.Repeat("\x18", 8) + strings.Repeat("\b", 8); !strings.Contains(string(b.in.buf), want) {
					t.Errorf("no cancel sequence in %q", b.in.buf)
				}
			})
		}
	}
}

func TestNoAnswer(t *testing.T) {
	for _, p := range allProtocols {
		run(t, p.String(), func(t *testing.T) {
			a, _ := newLink(0, 0)
			if err := Send(context.Background(), a, p, []string{writeFile(t, "x", nil)}, nil); err == nil {
				t.Error("Send succeeded")
			}
			a, _ = newLink(0, 0)
			if _, err := Receive(context.Background(), a, p, t.TempDir(), "x", nil); err == nil {
				t.Error("Receive succeeded")
			}
		})
	}
}

// TestKnownFrames compares our encoding with well-known values and frames.
func TestKnownFrames(t *testing.T) {
	if got := crc16(0, []byte("123456789")); got != 0x31c3 {
		t.Errorf("crc16 = %04x", got)
	}
	a, b := newLink(0, 0)
	z := &zconn{p: &port{ctx: context.Background(), l: a}}
	for _, c := range []struct {
		typ  byte
		arg  [4]byte
		want string
	}{
		{zrqinit, [4]byte{}, "**\x18B00000000000000\r\x8a\x11"},
		{zrinit, flagArg(canFDX | canOVIO | canFC32), "**\x18B0100000023be50\r\x8a\x11"},
		{zfin, [4]byte{}, "**\x18B0800000000022d\r\x8a"},
	} {
		if err := z.sendHex(c.typ, c.arg); err != nil {
			t.Fatal(err)
		}
		if string(b.in.buf) != c.want {
			t.Errorf("frame %d is %q, want %q", c.typ, b.in.buf, c.want)
		}
		b.in.buf = nil
	}
}

// plainZSend is a scripted sender that streams a file without windowing, in
// a single frame, and leaves a shell prompt behind.
func plainZSend(l Link, name string, data []byte) error {
	z := &zconn{p: &port{ctx: context.Background(), l: l}, tr: &tracker{}, crc32: true}
	expect := func(typ byte) error {
		for {
			h, err := z.readHeader(time.Second, zAnyJunk)
			if err != nil {
				return fmt.Errorf("waiting for frame %d: %w", typ, err)
			}
			if h.typ == typ {
				return nil
			}
		}
	}
	z.p.write([]byte("$ sz x\r\nrz\r")...)
	z.sendHex(zrqinit, [4]byte{})
	if err := expect(zrinit); err != nil {
		return err
	}
	z.putBin(zfile, [4]byte{})
	z.putData(fmt.Appendf(nil, "%s\x00%d 0 100644 0 1 %d\x00", name, len(data), len(data)), zcrcw)
	z.flush()
	if err := expect(zrpos); err != nil {
		return err
	}
	z.putBin(zdata, posArg(0))
	for off := 0; off < len(data); off += 1000 {
		n := min(1000, len(data)-off)
		end := byte(zcrcg)
		if off+n == len(data) {
			end = zcrce
		}
		z.putData(data[off:off+n], end)
	}
	z.putBin(zeof, posArg(int64(len(data))))
	z.flush()
	if err := expect(zrinit); err != nil {
		return err
	}
	z.sendHex(zfin, [4]byte{})
	if err := expect(zfin); err != nil {
		return err
	}
	return z.p.write([]byte("OO$ ")...)
}

// TestZModemPlainStream also checks that a hostile name is made harmless and
// that output following the transfer is left for the terminal.
func TestZModemPlainStream(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		a, b := newLink(0, 0)
		data := randomBytes(100_000, 8)
		errc := make(chan error, 1)
		go func() { errc <- plainZSend(a, "../../etc/evil.bin", data) }()
		dir := t.TempDir()
		paths, err := Receive(context.Background(), b, ZModem, dir, "", nil)
		checkTransfer(t, ZModem, result{paths: paths, recvErr: err, sendErr: <-errc}, data)
		if paths[0] != filepath.Join(dir, "evil.bin") {
			t.Errorf("wrote %s", paths[0])
		}
		if string(b.in.buf) != "$ " {
			t.Errorf("prompt after the transfer: %q left", b.in.buf)
		}
	})
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"a.txt":             "a.txt",
		"/etc/passwd":       "passwd",
		`..\..\x.exe`:       "x.exe",
		"..":                "received",
		"":                  "received",
		"dir/":              "received",
		"C:evil":            "C_evil",
		"file.txt:stream":   "file.txt_stream",
		"trailing. . ":      "trailing",
		"nul.txt":           "_nul.txt",
		"com1":              "_com1",
		"LPT9.x":            "_LPT9.x",
		"command.com":       "command.com",
		".profile":          ".profile",
		"bad\x01\xffname":   "bad__name",
		"caf\u00e9 au lait": "caf\u00e9 au lait",
	} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	for _, want := range []string{"a.txt", "a-1.txt", "a-2.txt"} {
		s, err := createSink(dir, "a.txt")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.commit(); err != nil {
			t.Fatal(err)
		}
		if got := filepath.Base(s.path); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestProtocolNames(t *testing.T) {
	for i, name := range ProtocolNames() {
		p, ok := ParseProtocol(strings.ToLower(name))
		if !ok || p != Protocol(i) || p.String() != name {
			t.Errorf("%s parsed as %v, %v", name, p, ok)
		}
	}
	if _, ok := ParseProtocol("nonesuch"); ok {
		t.Error("parsed an unknown protocol")
	}
}

func TestSendArguments(t *testing.T) {
	a, _ := newLink(0, 0)
	x := writeFile(t, "x", nil)
	for _, paths := range [][]string{nil, {x, x}, {x + ".missing"}, {t.TempDir()}} {
		if err := Send(context.Background(), a, XModem, paths, nil); err == nil {
			t.Errorf("Send(%q) succeeded", paths)
		}
	}
	if len(a.out.buf) != 0 {
		t.Errorf("sent %q", a.out.buf)
	}
}
