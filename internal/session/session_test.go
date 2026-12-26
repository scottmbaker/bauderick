package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bauderick/internal/capture"
	"bauderick/internal/conn"
	"bauderick/internal/profile"
	"bauderick/internal/serial"
	"bauderick/internal/term"
	"bauderick/internal/xfer"
)

// patience is how long to wait for something that should happen soon. Only a
// failing test takes that long.
const patience = 20 * time.Second

func wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(patience); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

// setDelay changes one of the session's delays for the rest of the test.
func setDelay(t *testing.T, delay *time.Duration, d time.Duration) {
	old := *delay
	*delay = d
	t.Cleanup(func() { *delay = old })
}

func connected(s *Session) func() bool {
	return func() bool { return s.Status().State == Connected }
}

// fakePort is a serial port in memory. Writes can be held up, as by flow
// control, and the port can be pulled out.
type fakePort struct {
	mu     sync.Mutex
	cond   *sync.Cond
	in     []byte // to be read by the session
	out    []byte // written by the session
	hold   bool
	refuse error // returned by SetConfig
	noCTS  bool
	drops  int // calls of DiscardOutput
	queue  serial.Hold
	errs   serial.Errors // for the next call of TakeErrors
	gone   error
	log    []string
	cfg    serial.Config
}

func newFakePort() *fakePort {
	f := &fakePort{}
	f.cond = sync.NewCond(&f.mu)
	return f
}

func (f *fakePort) String() string { return "fake" }

func (f *fakePort) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for len(f.in) == 0 && f.gone == nil {
		f.cond.Wait()
	}
	if f.gone != nil {
		return 0, f.gone
	}
	n := copy(p, f.in)
	f.in = f.in[n:]
	return n, nil
}

func (f *fakePort) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for drops := f.drops; f.hold && f.gone == nil; {
		f.cond.Wait()
		if f.drops != drops {
			return 0, conn.ErrDiscarded
		}
	}
	if f.gone != nil {
		return 0, f.gone
	}
	f.out = append(f.out, p...)
	f.log = append(f.log, "write "+string(p))
	return len(p), nil
}

func (f *fakePort) set(change func()) {
	f.mu.Lock()
	change()
	f.mu.Unlock()
	f.cond.Broadcast()
}

func (f *fakePort) Close() error {
	f.set(func() {
		if f.gone == nil {
			f.gone = conn.ErrClosed
		}
	})
	return nil
}

func (f *fakePort) note(s string) error { f.set(func() { f.log = append(f.log, s) }); return nil }

func level(on bool) string {
	if on {
		return " on"
	}
	return " off"
}

func (f *fakePort) SetDTR(on bool) error   { return f.note("dtr" + level(on)) }
func (f *fakePort) SetRTS(on bool) error   { return f.note("rts" + level(on)) }
func (f *fakePort) SetBreak(on bool) error { return f.note("break" + level(on)) }
func (f *fakePort) TakeErrors() serial.Errors {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.errs
	f.errs = serial.Errors{}
	return e
}
func (f *fakePort) Signals() (serial.Signals, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return serial.Signals{CTS: !f.noCTS}, nil
}
func (f *fakePort) Held() serial.Hold {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queue
}
func (f *fakePort) DiscardOutput() error {
	f.set(func() { f.drops++; f.queue = serial.Hold{} })
	return nil
}
func (f *fakePort) SetConfig(c serial.Config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse != nil {
		return f.refuse
	}
	f.cfg = c
	return nil
}

func (f *fakePort) written() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.out)
}

// calls is what was done to the port, in order.
func (f *fakePort) calls() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.log, ",")
}

// fakeSession is a connected session on a fake serial port.
func fakeSession(t *testing.T, edit func(*profile.Profile)) (*Session, *fakePort) {
	t.Helper()
	p := profile.Default()
	p.Port = "FAKE"
	if edit != nil {
		edit(&p)
	}
	s := New(p, 80, 24, nil)
	f := newFakePort()
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) { return f, nil }
	s.Connect()
	wait(t, "the connection", connected(s))
	t.Cleanup(s.Close)
	return s, f
}

// demoSession is a session with the demo device, at its first prompt.
func demoSession(t *testing.T, notify func(Event)) *Session {
	t.Helper()
	p := profile.Default()
	p.Type = profile.TypeDemo
	s := New(p, 80, 24, notify)
	t.Cleanup(s.Close)
	if err := s.Send([]byte("x")); err != ErrNotConnected {
		t.Errorf("sending while disconnected: %v", err)
	}
	s.Connect()
	wait(t, "the prompt", shows(s, "demo>"))
	return s
}

func shows(s *Session, text string) func() bool {
	return func() bool { s.Lock(); defer s.Unlock(); return strings.Contains(s.Term.Text(), text) }
}

func TestDemoSession(t *testing.T) {
	s := demoSession(t, nil)
	s.Send([]byte("lines 3\r"))
	wait(t, "the output", shows(s, "     3  the quick"))
	if err := s.WaitSent(patience); err != nil {
		t.Error(err)
	}
	st := s.Status()
	if st.State != Connected || st.TX != 8 || st.RX < 1000 || !st.HasLines || st.Target != "demo" {
		t.Errorf("status %+v", st)
	}
	s.SetRTS(false)
	wait(t, "CTS to follow RTS", func() bool { return !s.Status().Signals.CTS })
}

func TestEvents(t *testing.T) {
	var mu sync.Mutex
	events := map[Event]int{}
	s := demoSession(t, func(e Event) { mu.Lock(); events[e]++; mu.Unlock() })
	s.SetRTS(false)
	for _, e := range []Event{EvOutput, EvState, EvSignals, EvTitle} {
		wait(t, fmt.Sprintf("event %d", e), func() bool { mu.Lock(); defer mu.Unlock(); return events[e] > 0 })
	}
}

// TestCounters has the port report errors, and resets everything counted.
func TestCounters(t *testing.T) {
	p := profile.Default()
	p.Port = "FAKE"
	var signals atomic.Int32
	s := New(p, 80, 24, func(e Event) {
		if e == EvSignals {
			signals.Add(1)
		}
	})
	defer s.Close()
	f := newFakePort()
	f.noCTS = true // so that no line changes, which is an event too
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) { return f, nil }
	s.Connect()
	wait(t, "the connection", connected(s))
	for i, want := range []serial.Errors{{Framing: 1, Break: 2}, {Framing: 2, Parity: 3, Break: 2, Overflow: 1}} {
		before := signals.Load()
		f.set(func() { f.errs = []serial.Errors{{Framing: 1, Break: 2}, {Framing: 1, Parity: 3, Overflow: 1}}[i] })
		wait(t, "the errors", func() bool { return s.Status().Errors == want })
		wait(t, "the event", func() bool { return signals.Load() > before })
	}

	s.Send([]byte("four"))
	s.WaitSent(patience)
	f.set(func() { f.in = []byte("three") })
	wait(t, "the bytes", func() bool { return s.Status().RX == 5 })
	if n := s.Status().TX; n != 4 {
		t.Errorf("%d bytes sent", n)
	}
	before := signals.Load()
	s.ResetCounters()
	if st := s.Status(); st.RX != 0 || st.TX != 0 || st.Errors != (serial.Errors{}) {
		t.Errorf("after the reset: RX %d, TX %d, errors %+v", st.RX, st.TX, st.Errors)
	}
	if signals.Load() == before {
		t.Error("no event for the reset")
	}
}

func TestWaitSent(t *testing.T) {
	s, f := fakeSession(t, nil)
	if err := s.WaitSent(time.Second); err != nil {
		t.Errorf("with nothing queued: %v", err)
	}
	f.set(func() { f.hold = true })
	s.Send([]byte("one "))
	s.Send([]byte("two"))
	if err := s.WaitSent(30 * time.Millisecond); err != ErrTimeout {
		t.Errorf("while held up: %v", err)
	}
	time.AfterFunc(30*time.Millisecond, func() { f.set(func() { f.hold = false }) })
	if err := s.WaitSent(5 * time.Second); err != nil {
		t.Errorf("after release: %v", err)
	}
	if got := f.written(); got != "one two" {
		t.Errorf("WaitSent returned with only %q written", got)
	}
	f.set(func() { f.hold = true })
	s.Send([]byte("three"))
	time.AfterFunc(30*time.Millisecond, s.Disconnect)
	if err := s.WaitSent(5 * time.Second); err != ErrNotConnected {
		t.Errorf("across a disconnect: %v", err)
	}
}

func TestPacing(t *testing.T) {
	s, f := fakeSession(t, func(p *profile.Profile) { p.CharDelayMs, p.LineDelayMs = 2, 40 })
	start := time.Now()
	s.Send([]byte("ab\rcd\r"))
	if err := s.WaitSent(5 * time.Second); err != nil || f.written() != "ab\rcd\r" {
		t.Fatalf("%v, wrote %q", err, f.written())
	}
	if d := time.Since(start); d < 85*time.Millisecond {
		t.Errorf("took only %v", d)
	}
}

// TestLinesKept checks that changing line settings leaves DTR and RTS as
// they are now, and that settings the port refuses are not kept.
func TestLinesKept(t *testing.T) {
	s, f := fakeSession(t, nil)
	s.SetDTR(false)
	if err := s.SetBaud(9600); err != nil {
		t.Fatal(err)
	}
	if f.cfg.Baud != 9600 || f.cfg.DTR || !f.cfg.RTS {
		t.Errorf("the port got %+v", f.cfg)
	}
	if st := s.Status(); st.DTR || !st.RTS {
		t.Errorf("DTR %v, RTS %v", st.DTR, st.RTS)
	}
	if p := s.Profile(); !p.Serial.DTR {
		t.Error("the profile's initial DTR was changed")
	}
	f.set(func() { f.refuse = errors.New("no such rate") })
	if err := s.SetBaud(12345); err == nil {
		t.Error("no error for a refused rate")
	}
	if got := s.Profile().Serial.Baud; got != 9600 {
		t.Errorf("the refused rate stayed: %d", got)
	}
}

func TestPlayLines(t *testing.T) {
	s, f := fakeSession(t, nil)
	err := s.PlayLines(LineStep{DTR: Off, RTS: On, Wait: time.Millisecond}, LineStep{DTR: On, RTS: Off}, LineStep{DTR: Off})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.calls(); got != "dtr off,rts on,dtr on,rts off,dtr off" {
		t.Errorf("played %s", got)
	}

	// a sequence ends with its connection
	done := make(chan error, 1)
	go func() { done <- s.PlayLines(LineStep{RTS: On, Wait: time.Hour}, LineStep{RTS: Off}) }()
	wait(t, "the first step", func() bool { return strings.HasSuffix(f.calls(), "rts on") })
	s.Disconnect()
	select {
	case err := <-done:
		if err != ErrNotConnected {
			t.Errorf("cut short: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("still playing after Disconnect")
	}
	if got := f.calls(); !strings.HasSuffix(got, "rts on") {
		t.Errorf("played on: %s", got)
	}
	if err := s.PlayLines(LineStep{DTR: On}); err != ErrNotConnected {
		t.Errorf("while disconnected: %v", err)
	}
}

func TestSendBreak(t *testing.T) {
	before := runtime.NumGoroutine()
	s, f := fakeSession(t, nil)
	const length = 30 * time.Millisecond
	start := time.Now()
	if err := s.SendBreak(length); err != nil {
		t.Fatal(err)
	}
	wait(t, "the end of the break", func() bool { return f.calls() == "break on,break off" })
	if d := time.Since(start); d < length {
		t.Errorf("the break took only %v", d)
	}
	wait(t, "the status", func() bool { return !s.Status().Break })

	// closing the connection ends a break, and the wait for its end
	s.SendBreak(time.Hour)
	if !s.Status().Break {
		t.Error("the status has no break")
	}
	s.Disconnect()
	wait(t, "the goroutines to end", func() bool { return runtime.NumGoroutine() <= before })
	if got := f.calls(); got != "break on,break off,break on" {
		t.Errorf("the port got %s", got)
	}
	if s.Status().Break {
		t.Error("a break without a connection")
	}
	if err := s.SendBreak(length); err != ErrNotConnected {
		t.Errorf("while disconnected: %v", err)
	}
}

// endingPort loses its connection just after a break has begun.
type endingPort struct {
	*fakePort
	end func()
}

func (p endingPort) SetBreak(on bool) error {
	p.fakePort.SetBreak(on)
	p.end()
	return nil
}

func TestBreakAsConnectionEnds(t *testing.T) {
	p := profile.Default()
	p.Port = "FAKE"
	s := New(p, 80, 24, nil)
	defer s.Close()
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) {
		return endingPort{newFakePort(), s.Disconnect}, nil
	}
	s.Connect()
	wait(t, "the connection", connected(s))
	if err := s.SetBreak(true); err != ErrNotConnected {
		t.Errorf("SetBreak returned %v", err)
	}
	if s.Status().Break {
		t.Error("a break without a connection")
	}
}

// TestReadSignals changes a line and reads it at once, more often than the poll
// could have seen it.
func TestReadSignals(t *testing.T) {
	p := profile.Default()
	p.Port = "FAKE"
	var signals atomic.Int32
	s := New(p, 80, 24, func(e Event) {
		if e == EvSignals {
			signals.Add(1)
		}
	})
	defer s.Close()
	if _, err := s.ReadSignals(); err != ErrNotConnected {
		t.Errorf("while disconnected: %v", err)
	}
	f := newFakePort()
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) { return f, nil }
	s.Connect()
	wait(t, "the connection", connected(s))
	s.ReadSignals()
	const changes = 1000
	before := signals.Load()
	for i := range changes {
		cts := i%2 == 1
		f.set(func() { f.noCTS = !cts })
		if g, err := s.ReadSignals(); err != nil || g.CTS != cts {
			t.Fatalf("change %d: CTS %v, %v", i, g.CTS, err)
		}
		if s.Status().Signals.CTS != cts {
			t.Fatalf("change %d is not in the status", i)
		}
	}
	wait(t, "an event for each change", func() bool { return signals.Load()-before == changes })

	s2, _ := tcpSession(t)
	if _, err := s2.ReadSignals(); err == nil || !strings.Contains(err.Error(), "no control lines") {
		t.Errorf("over TCP: %v", err)
	}
}

func TestSendKey(t *testing.T) {
	for enter, want := range map[string]string{"cr": "\r", "lf": "\n", "crlf": "\r\n"} {
		s, f := fakeSession(t, func(p *profile.Profile) { p.EnterSends = enter })
		s.SendKey(term.KeyEnter, 0)
		s.SendKey(term.KeyEnter, term.ModShift) // as the emulator has it
		s.SendKey(term.KeyUp, 0)
		s.WaitSent(patience)
		if got := f.written(); got != want+"\r\x1b[A" {
			t.Errorf("%s: wrote %q", enter, got)
		}
	}
}

func TestPaste(t *testing.T) {
	s, f := fakeSession(t, nil)
	s.Paste("a\r\nb\n")
	f.set(func() { f.in = []byte("\x1b[?2004h") })
	wait(t, "the mode", func() bool { return s.Status().RX == 8 })
	s.Paste("c\nd")
	s.WaitSent(patience)
	if got := f.written(); got != "a\rb\r\x1b[200~c\rd\x1b[201~" {
		t.Errorf("wrote %q", got)
	}
}

func TestTermType(t *testing.T) {
	types := map[string]string{
		"xterm": "xterm-256color", "VT340": "vt340", "VT220": "vt220", "VT102": "vt102",
		"VT100": "vt100", "VT52": "vt52", "ANSI": "ansi",
	}
	for _, name := range term.EmulationNames() {
		if got := termType(&profile.Profile{Emulation: name}); got != types[name] {
			t.Errorf("%s: %q, want %q", name, got, types[name])
		}
	}
}

// TestReconnect pulls out the port, lets the next attempts fail, and checks
// that the session comes back by itself, or not if told to disconnect.
func TestReconnect(t *testing.T) {
	setDelay(t, &retryFirst, 10*time.Millisecond)
	setDelay(t, &retryEvery, 10*time.Millisecond)
	p := profile.Default()
	p.Port = "FAKE"
	s := New(p, 80, 24, nil)
	defer s.Close()
	var tries atomic.Int32
	var port *fakePort
	result := make(chan error) // what the next attempt comes to
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) {
		tries.Add(1)
		if err := <-result; err != nil {
			return nil, err
		}
		port = newFakePort()
		return port, nil
	}
	attempt := func(n int32) {
		t.Helper()
		wait(t, fmt.Sprintf("attempt %d", n), func() bool { return tries.Load() == n })
	}
	unplug := func() { port.set(func() { port.gone = errors.New("unplugged") }) }
	s.Connect()
	attempt(1)
	result <- nil
	wait(t, "the connection", connected(s))
	unplug()
	attempt(2)
	if st := s.Status(); st.State != Reconnecting || st.Err != "unplugged" {
		t.Errorf("unplugged: %v, %q", st.State, st.Err)
	}
	result <- errors.New("not there")
	attempt(3)
	if st := s.Status(); st.State != Reconnecting || st.Err != "not there" {
		t.Errorf("after a failed attempt: %v, %q", st.State, st.Err)
	}
	result <- nil
	wait(t, "the port to come back", connected(s))
	s.Send([]byte("hi"))
	s.WaitSent(patience)
	if got := port.written(); got != "hi" {
		t.Errorf("the new port got %q", got)
	}

	unplug()
	attempt(4)
	s.Disconnect()
	result <- errors.New("not there")
	time.Sleep(20 * retryEvery)
	if tries.Load() != 4 || s.Status().State != Disconnected {
		t.Error("still reconnecting after Disconnect")
	}
}

// TestDisconnectWhileWaiting checks that nothing is left waiting for the next
// attempt to reconnect.
func TestDisconnectWhileWaiting(t *testing.T) {
	setDelay(t, &retryFirst, time.Hour)
	before := runtime.NumGoroutine()
	s, f := fakeSession(t, nil)
	f.set(func() { f.gone = errors.New("unplugged") })
	wait(t, "Reconnecting", func() bool { return s.Status().State == Reconnecting })
	s.Disconnect()
	wait(t, "the goroutines to end", func() bool { return runtime.NumGoroutine() <= before })
}

func TestFirstConnectFails(t *testing.T) {
	p := profile.Default()
	p.Port = "FAKE"
	s := New(p, 80, 24, nil)
	defer s.Close()
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) { return nil, errors.New("busy") }
	s.Connect()
	wait(t, "the failure", func() bool { st := s.Status(); return st.State == Disconnected && st.Err == "busy" })
}

func TestZmodemStart(t *testing.T) {
	for _, tc := range []struct {
		pieces string // separated by |
		want   int
	}{
		{"rz\r**\x18B00000000000000\r\n", 1},
		{"*|*|\x18|B|0|0|0000", 1},
		{"xx**\x18|B00", 1},
		{"**\x18B0|0", 1},
		{"**\x18B01", 0},
		{"**B00|**\x18|x|B00", 0},
		{"**\x18B00|11|22|**\x18B00", 2},
	} {
		var z zmodemStart
		n := 0
		for _, p := range strings.Split(tc.pieces, "|") {
			if z.seen([]byte(p)) {
				n++
			}
		}
		if n != tc.want {
			t.Errorf("%q: seen %d times, want %d", tc.pieces, n, tc.want)
		}
	}

	p := profile.Default()
	p.Port = "FAKE"
	got := make(chan bool, 10)
	s := New(p, 80, 24, func(e Event) {
		if e == EvZmodem {
			got <- true
		}
	})
	defer s.Close()
	f := newFakePort()
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) { return f, nil }
	s.Connect()
	wait(t, "the connection", connected(s))
	f.set(func() { f.in = []byte("**\x18B00") })
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Error("no event")
	}
	p.ZmodemAuto = false
	s.SetProfile(p)
	rx := s.Status().RX
	f.set(func() { f.in = []byte("**\x18B00") })
	wait(t, "the bytes", func() bool { return s.Status().RX > rx })
	if len(got) != 0 {
		t.Error("an event although the profile turns it off")
	}
}

// netLink is the far end of a transfer over a socket.
type netLink struct{ c net.Conn }

func (l netLink) Read(p []byte, d time.Duration) (int, error) {
	l.c.SetReadDeadline(time.Now().Add(d))
	n, err := l.c.Read(p)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = xfer.ErrTimeout
	}
	return n, err
}
func (l netLink) Write(p []byte) (int, error) { return l.c.Write(p) }

// tcpSession is a session connected to a socket of the test.
func tcpSession(t *testing.T) (*Session, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	p := profile.Default()
	p.Type, p.Host, p.TCPPort, p.AutoReconnect = profile.TypeTCP, "127.0.0.1", ln.Addr().(*net.TCPAddr).Port, false
	s := New(p, 80, 24, nil)
	s.Connect()
	far, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	wait(t, "the connection", connected(s))
	t.Cleanup(func() { s.Close(); far.Close() })
	return s, far
}

func testFile(t *testing.T, size int) (path string, data []byte) {
	data = make([]byte, size)
	rand.New(rand.NewSource(int64(size))).Read(data)
	data[size-1] = 'x' // XMODEM pads with SUB, which must not be mistaken for data
	path = filepath.Join(t.TempDir(), "file.bin")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path, data
}

func sameFile(t *testing.T, path string, want []byte, padded bool) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if padded {
		got = bytes.TrimRight(got, "\x1a")
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs: %d bytes, want %d", path, len(got), len(want))
	}
}

func TestTransfer(t *testing.T) {
	for proto := xfer.XModem; proto <= xfer.ZModem; proto++ {
		for _, send := range []bool{true, false} {
			name := proto.String() + " receive"
			if send {
				name = proto.String() + " send"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				s, far := tcpSession(t)
				path, data := testFile(t, 20000)
				dir := t.TempDir()
				padded := proto <= xfer.XModem1K
				type result struct {
					paths []string
					err   error
				}
				farDone := make(chan result, 1)
				go func() {
					var r result
					if send {
						r.paths, r.err = xfer.Receive(context.Background(), netLink{far}, proto, dir, "got.bin", nil)
					} else {
						r.err = xfer.Send(context.Background(), netLink{far}, proto, []string{path}, nil)
					}
					far.Write([]byte("\r\n$ ready"))
					farDone <- r
				}()
				var last xfer.Progress
				sendErr := error(nil)
				paths, err := s.Transfer(context.Background(), Transfer{Send: send, Protocol: proto, Paths: []string{path}, Dir: dir, Name: "got.bin"},
					func(p xfer.Progress) { last = p; sendErr = s.Send([]byte("typed")) })
				if err != nil {
					t.Fatal(err)
				}
				r := <-farDone
				if r.err != nil {
					t.Fatal("far end: ", r.err)
				}
				if send {
					paths = r.paths
				}
				if len(paths) != 1 {
					t.Fatalf("received %q", paths)
				}
				sameFile(t, paths[0], data, padded)
				size := int64(len(data))
				if fi, err := os.Stat(paths[0]); err == nil && !send {
					size = fi.Size() // with the padding of XMODEM
				}
				if last.Done != size || last.Status != "done" || sendErr != ErrTransferring {
					t.Errorf("last progress %+v; typing during it: %v", last, sendErr)
				}
				wait(t, "the prompt on the screen", func() bool {
					s.Lock()
					defer s.Unlock()
					return strings.Contains(s.Term.Text(), "$ ready")
				})
				s.Lock()
				if n := s.Cap.End(); n > 100 {
					t.Errorf("%d bytes of the transfer reached the capture", n)
				}
				s.Unlock()
				if s.Status().Transfer {
					t.Error("the connection is still held")
				}
			})
		}
	}
}

// TestTextAfterZmodem receives from a sender that ends the session without its
// "OO" and goes back to a shell prompt, which has to reach the screen.
func TestTextAfterZmodem(t *testing.T) {
	const zfin = "**\x18B0800000000022d\r\x8a"
	for _, together := range []bool{true, false} {
		s, f := fakeSession(t, nil)
		done := make(chan error, 1)
		go func() {
			_, err := s.Transfer(context.Background(), Transfer{Protocol: xfer.ZModem, Dir: t.TempDir()}, nil)
			done <- err
		}()
		wait(t, "the start", func() bool { return s.Status().Transfer })
		if together {
			f.set(func() { f.in = []byte(zfin + "$ ") })
		} else {
			f.set(func() { f.in = []byte(zfin) })
			wait(t, "the answer", func() bool { return strings.Contains(f.written(), zfin) })
			f.set(func() { f.in = []byte("$ ") })
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
		wait(t, "the prompt", shows(s, "$"))
		s.Lock()
		if text, n := strings.TrimSpace(s.Term.Text()), s.Cap.End(); text != "$" || n != 2 {
			t.Errorf("together %v: the screen shows %q, %d bytes captured", together, text, n)
		}
		s.Unlock()
	}
}

// TestDivertSent types without pause while transfers begin. Nothing may be left
// in the queue then, as it would go out during the transfer.
func TestDivertSent(t *testing.T) {
	s, _ := fakeSession(t, nil)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				s.Send([]byte("x"))
				s.WaitSent(patience)
			}
		}
	})
	defer wg.Wait()
	defer close(stop)
	for range 2000 {
		tap, err := s.divertSent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		s.Lock()
		queued, writing := len(s.txq), s.writing
		s.Unlock()
		tap.giveBack()
		if queued > 0 || writing {
			t.Fatalf("%d pieces queued, writing %v", queued, writing)
		}
	}
}

// TestTransferPacing checks that a transfer keeps to the character delay, and
// that cancelling one does not wait for it.
func TestTransferPacing(t *testing.T) {
	path, data := testFile(t, 200)
	spec := Transfer{Send: true, Protocol: xfer.XModemCRC, Paths: []string{path}}

	s, f := fakeSession(t, func(p *profile.Profile) { p.CharDelayMs, p.LineDelayMs = 1, profile.MaxMs })
	receiver := func(answer string) {
		s.Lock()
		diverted := s.divert != nil
		s.Unlock()
		if !diverted {
			t.Error("no transfer is running")
		}
		f.set(func() { f.in = append(f.in, answer...) })
	}
	const block = 3 + 128 + 2
	done := make(chan error, 1)
	start := time.Now()
	go func() { _, err := s.Transfer(context.Background(), spec, nil); done <- err }()
	wait(t, "the start", func() bool { return s.Status().Transfer })
	receiver("C")
	for _, n := range []int{block, 2 * block, 2*block + 1} { // two blocks and EOT
		wait(t, "a block", func() bool { return len(f.written()) == n })
		receiver("\x06")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 2*block*time.Millisecond {
		t.Errorf("took only %v", d)
	}
	if got := f.written(); got[3:3+128] != string(data[:128]) {
		t.Error("the first block differs")
	}
	if n := strings.Count(f.calls(), "write "); n != 2*block+1 {
		t.Errorf("%d writes, want one for each byte", n)
	}

	s, f = fakeSession(t, func(p *profile.Profile) { p.CharDelayMs = profile.MaxMs })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, err := s.Transfer(ctx, spec, nil); done <- err }()
	wait(t, "the start", func() bool { return s.Status().Transfer })
	receiver("C")
	wait(t, "the first byte", func() bool { return len(f.written()) == 1 })
	cancel()
	select {
	case err := <-done:
		if err != xfer.ErrCancelled {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling waited for the delay")
	}
	if got := f.written(); len(got) <= block || got[block] != 0x18 {
		t.Errorf("the cancel sequence does not follow the block: % x", got[min(len(got), block):])
	}
}

func TestTransferEnds(t *testing.T) {
	path, _ := testFile(t, 200000)
	spec := Transfer{Send: true, Protocol: xfer.XModem1K, Paths: []string{path}}
	run := func(s *Session, ctx context.Context, tr Transfer) chan error {
		done := make(chan error, 1)
		go func() { _, err := s.Transfer(ctx, tr, nil); done <- err }()
		wait(t, "the start", func() bool { return s.Status().Transfer })
		return done
	}
	within := func(done chan error, d time.Duration) error {
		t.Helper()
		select {
		case err := <-done:
			return err
		case <-time.After(d):
			t.Fatal("the transfer did not end")
			return nil
		}
	}

	s, _ := tcpSession(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := run(s, ctx, spec)
	if _, err := s.Transfer(ctx, spec, nil); err != ErrTransferring {
		t.Errorf("a second transfer: %v", err)
	}
	cancel()
	if err := within(done, 2*time.Second); err != xfer.ErrCancelled {
		t.Errorf("cancelled: %v", err)
	}
	done = run(s, context.Background(), Transfer{Protocol: xfer.YModem, Dir: t.TempDir()})
	s.Disconnect()
	if err := within(done, time.Second); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("disconnected: %v", err)
	}

	// a write held up by flow control must not hold up cancelling
	s2, f := fakeSession(t, nil)
	f.set(func() { f.hold = true })
	ctx, cancel = context.WithCancel(context.Background())
	done = run(s2, ctx, spec)
	f.set(func() { f.in = []byte("C") })
	wait(t, "the write", writing(s2))
	cancel()
	if err := within(done, 3*time.Second); err != xfer.ErrCancelled {
		t.Errorf("cancelled while held up: %v", err)
	}

	// flow control that would eat file bytes
	p := s2.Profile()
	p.Serial.Flow = serial.FlowXONXOFF
	s2.SetProfile(p)
	if _, err := s2.Transfer(context.Background(), spec, nil); err == nil || !strings.Contains(err.Error(), "XON/XOFF") {
		t.Errorf("XMODEM with XON/XOFF: %v", err)
	}
}

func TestSendStream(t *testing.T) {
	s, f := fakeSession(t, nil)
	data := bytes.Repeat([]byte("0123456789"), 2000)
	var last int64
	if err := s.SendStream(context.Background(), bytes.NewReader(data), func(n int64) { last = n }); err != nil {
		t.Fatal(err)
	}
	if f.written() != string(data) || last != int64(len(data)) {
		t.Errorf("wrote %d bytes, progress %d", len(f.written()), last)
	}
	f.set(func() { f.hold = true })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := s.SendStream(ctx, bytes.NewReader(data), nil); err == nil {
		t.Error("no error when cancelled")
	}
	f.set(func() { f.gone = io.EOF })
}

func TestLogOnConnect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.txt")
	s, f := fakeSession(t, func(p *profile.Profile) {
		p.LogFile, p.LogOnConnect, p.LogFormat = path, true, capture.FormatRaw
	})
	if s.Status().LogPath != path {
		t.Fatal("not logging")
	}
	f.set(func() { f.in = []byte("hello") })
	wait(t, "the bytes", func() bool { return s.Status().RX == 5 })
	s.StopLog()
	if b, _ := os.ReadFile(path); string(b) != "hello" {
		t.Errorf("logged %q", b)
	}
}

func TestLogErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.txt")
	s, _ := fakeSession(t, nil)
	if err := s.StartLog(t.TempDir(), capture.FormatRaw, false, false); err == nil || s.Status().LogPath != "" {
		t.Errorf("logging to a folder: %v, %q", err, s.Status().LogPath)
	}
	if err := s.StartLog(path, capture.FormatRaw, false, false); err != nil {
		t.Fatal(err)
	}
	if err := s.StartLog(t.TempDir(), capture.FormatRaw, false, false); err == nil || s.Status().LogPath != path {
		t.Errorf("logging to a folder instead: %v, %q", err, s.Status().LogPath)
	}
	s.Lock()
	s.log.Close() // so that closing it again fails
	s.Unlock()
	s.StopLog()
	if st := s.Status(); st.LogPath != "" || !strings.HasPrefix(st.Err, "the end of the log was not written: ") {
		t.Errorf("after a failure to close: %q, %q", st.LogPath, st.Err)
	}
}

// TestTextLog checks that the log is told the character set and what a CR does.
func TestTextLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.txt")
	s, f := fakeSession(t, func(p *profile.Profile) { p.Charset, p.RxCRAddsLF = "CP437", true })
	s.StartLog(path, capture.FormatText, false, false)
	f.set(func() { f.in = []byte("\xda\xc4\rtwo\r") })
	wait(t, "the bytes", func() bool { return s.Status().RX == 7 })
	p := s.Profile()
	p.Charset, p.RxCRAddsLF = "UTF-8", false
	s.SetProfile(p)
	f.set(func() { f.in = []byte("é\rthree\r\n") })
	wait(t, "the bytes", func() bool { return s.Status().RX == 17 })
	s.StopLog()
	if got, _ := os.ReadFile(path); string(got) != "┌─\r\ntwo\r\nthree\r\n" {
		t.Errorf("logged %q", got)
	}
}

func TestLocalEcho(t *testing.T) {
	for _, crAddsLF := range []bool{false, true} {
		s, _ := fakeSession(t, func(p *profile.Profile) { p.LocalEcho, p.RxCRAddsLF = true, crAddsLF })
		for _, b := range []string{"cr\r", "crlf\r\n", "lf\n", "split\r", "\n", "end"} {
			s.Send([]byte(b))
		}
		s.Lock()
		lines := strings.Split(strings.TrimRight(s.Term.Text(), "\n "), "\n")
		s.Unlock()
		for i := range lines {
			lines[i] = strings.TrimRight(lines[i], " \r")
		}
		if got := strings.Join(lines, "|"); got != "cr|crlf|lf|split|end" {
			t.Errorf("CR adds LF %v: the screen shows %q", crAddsLF, got)
		}
	}
}
