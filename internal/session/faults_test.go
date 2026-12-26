package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"bauderick/internal/capture"
	"bauderick/internal/conn"
	"bauderick/internal/profile"
	"bauderick/internal/serial"
)

// Tests of connections that fail, stall, flood or are cut off, and of sessions
// used from many goroutines at once.

// TestChangedWhileConnecting changes the settings while the port is opening.
func TestChangedWhileConnecting(t *testing.T) {
	p := profile.Default()
	p.Port = "FAKE"
	s := New(p, 80, 24, nil)
	defer s.Close()
	f := newFakePort()
	opening, release := make(chan bool), make(chan bool)
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) {
		opening <- true
		<-release
		return f, nil
	}
	s.Connect()
	<-opening
	if err := s.SetBaud(9600); err != nil {
		t.Fatal(err)
	}
	close(release)
	wait(t, "the connection", connected(s))
	wait(t, "the new speed", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.cfg.Baud == 9600 })
}

// exclusive hands out fake ports of which, like a real one, only one can be
// open at a time, and which are slow to open and close.
type exclusive struct {
	mu   sync.Mutex
	busy bool
	hits int // attempts to open it while open
}

type exclusivePort struct {
	*fakePort
	x    *exclusive
	once sync.Once
}

func (x *exclusive) open(*profile.Profile, string, int, int) (conn.Conn, error) {
	x.mu.Lock()
	if x.busy {
		x.hits++
		x.mu.Unlock()
		return nil, errors.New("in use by another program")
	}
	x.busy = true
	x.mu.Unlock()
	time.Sleep(time.Duration(rand.Intn(5)) * time.Millisecond)
	return &exclusivePort{fakePort: newFakePort(), x: x}, nil
}

func (p *exclusivePort) Close() error {
	p.once.Do(func() {
		time.Sleep(time.Duration(rand.Intn(5)) * time.Millisecond)
		p.fakePort.Close()
		p.x.mu.Lock()
		p.x.busy = false
		p.x.mu.Unlock()
	})
	return nil
}

// TestCycles has several goroutines use a session in every way while it is
// connected and disconnected over and over. Nothing may hang, find its own
// port in use, or be left running.
func TestCycles(t *testing.T) {
	setDelay(t, &retryFirst, 20*time.Millisecond)
	setDelay(t, &retryEvery, 20*time.Millisecond)
	before := runtime.NumGoroutine()
	p := profile.Default()
	p.Port = "FAKE"
	s := New(p, 80, 24, func(Event) {})
	x := &exclusive{}
	s.open = x.open
	stop := make(chan struct{})
	var wg sync.WaitGroup
	loop := func(f func()) {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					f()
				}
			}
		})
	}
	pause := func() { time.Sleep(time.Duration(rand.Intn(8)) * time.Millisecond) }
	loop(func() { s.Connect(); pause() })
	loop(func() { s.Disconnect(); pause() })
	loop(func() { s.Send([]byte("hello\r")); s.WaitSent(time.Millisecond) })
	loop(func() { s.SetBaud(300 + rand.Intn(9000)); s.Status() })
	loop(func() { s.SetDTR(rand.Intn(2) == 0); s.SendBreak(time.Millisecond); s.Resize(80+rand.Intn(10), 24) })
	loop(func() {
		if tap, err := s.Divert(); err == nil {
			tap.Read(make([]byte, 10), time.Millisecond)
			tap.giveBack()
		}
		pause()
	})
	loop(func() { // the port is pulled out
		s.mu.Lock()
		c := s.c
		s.mu.Unlock()
		if f, ok := c.(*exclusivePort); ok && rand.Intn(5) == 0 {
			f.set(func() {
				if f.gone == nil {
					f.gone = errors.New("unplugged")
				}
			})
		}
		pause()
	})
	time.Sleep(2 * time.Second)
	close(stop)
	done := make(chan bool)
	go func() { wg.Wait(); s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(patience):
		buf := make([]byte, 1<<20)
		t.Fatalf("hung:\n%s", buf[:runtime.Stack(buf, true)])
	}
	wait(t, "the goroutines to end", func() bool { return runtime.NumGoroutine() <= before })
	if x.hits > 0 {
		t.Errorf("found its own port in use %d times", x.hits)
	}
	wait(t, "the port to be closed", func() bool { x.mu.Lock(); defer x.mu.Unlock(); return !x.busy })
}

// TestBriefConnections checks that something that connects and at once fails
// is retried after longer and longer waits.
func TestBriefConnections(t *testing.T) {
	setDelay(t, &retryFirst, 10*time.Millisecond)
	p := profile.Default()
	p.Port = "FAKE"
	s := New(p, 80, 24, nil)
	defer s.Close()
	var mu sync.Mutex
	var opened []time.Time
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) {
		mu.Lock()
		opened = append(opened, time.Now())
		mu.Unlock()
		f := newFakePort()
		f.gone = errors.New("no good")
		return f, nil
	}
	s.Connect()
	waits := []time.Duration{1, 2, 4, 8, 8}
	wait(t, "the attempts", func() bool { mu.Lock(); defer mu.Unlock(); return len(opened) > len(waits) })
	mu.Lock()
	defer mu.Unlock()
	for i, n := range waits {
		if d := opened[i+1].Sub(opened[i]); d < n*retryFirst {
			t.Errorf("attempt %d came after %v, want at least %v", i+1, d, n*retryFirst)
		}
	}
}

// TestClosedByOtherEnd checks that a network connection is made again after an
// error, but not after the host has closed it in order; a port always is.
func TestClosedByOtherEnd(t *testing.T) {
	setDelay(t, &retryFirst, time.Hour) // so that Reconnecting lasts
	for _, tc := range []struct {
		typ   string
		err   error
		retry bool
	}{
		{profile.TypeTCP, io.EOF, false},
		{profile.TypeTelnet, io.EOF, false},
		{profile.TypeTCP, errors.New("connection reset"), true},
		{profile.TypeTelnet, errors.New("connection reset"), true},
		{profile.TypeSerial, io.EOF, true},
		{profile.TypeSerial, errors.New("unplugged"), true},
	} {
		s, f := fakeSession(t, func(p *profile.Profile) { p.Type, p.Host = tc.typ, "host" })
		f.set(func() { f.gone = tc.err })
		wait(t, "the end", func() bool { return s.Status().State != Connected })
		st := s.Status()
		if (st.State == Reconnecting) != tc.retry || st.PeerClosed != (tc.err == io.EOF) || st.PeerClosed && st.Err != "closed by the other end" {
			t.Errorf("%s, %v: %v, %q, closed by the peer %v", tc.typ, tc.err, st.State, st.Err, st.PeerClosed)
		}
		s.Close()
	}

	// a real socket, and a user who wants reconnecting
	setDelay(t, &retryFirst, 10*time.Millisecond)
	s, far := tcpSession(t)
	p := s.Profile()
	p.AutoReconnect = true
	s.SetProfile(p)
	far.Close()
	wait(t, "the end", func() bool { return s.Status().State == Disconnected })
	time.Sleep(20 * retryFirst)
	if st := s.Status(); st.State != Disconnected || !st.PeerClosed {
		t.Errorf("after the host closed: %+v", st)
	}
}

// TestInterrupted ends connections in the middle of a sequence. Neither a note
// nor the next connection's output may be taken for the rest of it.
func TestInterrupted(t *testing.T) {
	setDelay(t, &retryFirst, time.Millisecond)
	path := filepath.Join(t.TempDir(), "log.txt")
	p := profile.Default()
	p.Port = "FAKE"
	s := New(p, 80, 24, nil)
	defer s.Close()
	var port *fakePort
	ready := make(chan bool) // lets the next connection be made
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) {
		<-ready
		port = newFakePort()
		return port, nil
	}
	if err := s.StartLog(path, capture.FormatText, false, false); err != nil {
		t.Fatal(err)
	}
	s.Connect()
	ready <- true
	wait(t, "the connection", connected(s))
	want := ""
	for i, part := range []string{"\x1b[3", "\x1b]0;tit", "\x1b_xx", "\xe2\x94", "\x1bPq#1!20~"} {
		for _, lost := range []bool{true, false} {
			rx := s.Status().RX
			port.set(func() { port.in = []byte("x" + part) })
			wait(t, "the bytes", func() bool { return s.Status().RX > rx })
			if old := port; lost {
				old.set(func() { old.gone = errors.New("unplugged") })
			} else {
				s.Disconnect()
			}
			wait(t, "the end", func() bool { return s.Status().State != Connected })
			s.Note("gone")
			if !lost {
				s.Connect()
			}
			ready <- true
			wait(t, "the next connection", connected(s))
			rx = s.Status().RX
			port.set(func() { port.in = []byte("back\r\n") })
			wait(t, "the bytes", func() bool { return s.Status().RX > rx })
			s.Lock()
			text := strings.ReplaceAll(s.Term.Text(), " ", "")
			s.Term.ClearScreen()
			s.Unlock()
			if !strings.Contains(text, "[gone]\nback\n") {
				t.Errorf("case %d, lost %v: the screen shows %q", i, lost, strings.TrimSpace(text))
			}
			want += "x\r\nback\r\n"
		}
	}
	s.StopLog()
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Errorf("logged %q\nwant   %q", got, want)
	}
}

// writing reports whether a write is under way.
func writing(s *Session) func() bool {
	return func() bool { s.Lock(); defer s.Unlock(); return !s.writeAt.IsZero() }
}

// seenCtx says when waitSent has found that it has to wait, which is when it
// first asks whether the context has ended.
type seenCtx struct {
	context.Context
	seen chan bool
}

func (c seenCtx) Err() error {
	select {
	case c.seen <- true:
	default:
	}
	return c.Context.Err()
}

// TestBlocked holds up sending and checks that the session says so, and why,
// and that the data can be discarded.
func TestBlocked(t *testing.T) {
	setDelay(t, &blockedAfter, 200*time.Millisecond)
	s, f := fakeSession(t, func(p *profile.Profile) { p.Serial.Flow = serial.FlowRTSCTS })
	f.set(func() { f.hold, f.noCTS = true, true })
	s.Send([]byte("one"))
	s.Send([]byte("two"))
	wait(t, "the write to begin", writing(s))
	s.Lock()
	early, _ := s.blocked(s.writeAt.Add(blockedAfter))
	s.Unlock()
	if n := s.Status().Unsent; early || n != 6 {
		t.Errorf("at first: blocked %v, %d bytes", early, n)
	}
	wait(t, "the session to notice", func() bool { st := s.Status(); return st.Blocked && st.HeldBy == "waiting for CTS" })
	if n := s.Status().Unsent; n != 6 {
		t.Errorf("%d bytes held up", n)
	}
	f.set(func() { f.noCTS = false })
	wait(t, "CTS", func() bool { return s.Status().Signals.CTS })
	if st := s.Status(); !st.Blocked || st.HeldBy != "" {
		t.Errorf("for no known reason: %v, %q", st.Blocked, st.HeldBy)
	}
	f.set(func() { f.queue.XOFF = true })
	wait(t, "XOFF", func() bool { return s.Status().HeldBy == "XOFF received" })
	f.set(func() { f.hold, f.queue.XOFF = false, false })
	wait(t, "the end of it", func() bool { st := s.Status(); return !st.Blocked && st.Unsent == 0 })
	if got := f.written(); got != "onetwo" {
		t.Errorf("wrote %q", got)
	}

	// discarded, including the piece that has been handed over
	f.set(func() { f.hold = true })
	s.Send([]byte("three"))
	s.Send([]byte("four"))
	waited := make(chan error, 1)
	ctx := seenCtx{context.Background(), make(chan bool, 1)}
	go func() { waited <- s.waitSent(ctx) }()
	<-ctx.seen
	if n, err := s.DiscardUnsent(); n != 9 || err != nil {
		t.Errorf("discarded %d bytes, %v", n, err)
	}
	if err := <-waited; !errors.Is(err, conn.ErrDiscarded) {
		t.Errorf("waiting for discarded data: %v", err)
	}
	f.set(func() { f.hold = false })
	s.Send([]byte("!"))
	if err := s.WaitSent(5 * time.Second); err != nil || f.written() != "onetwo!" {
		t.Errorf("afterwards: %v, wrote %q", err, f.written())
	}
	if st := s.Status(); st.State != Connected || st.Unsent != 0 {
		t.Errorf("%+v", st)
	}

	// a driver that takes everything and sits on it
	f.set(func() { f.queue = serial.Hold{CTS: true, Queued: 40} })
	wait(t, "the session to notice", func() bool { return s.Status().Blocked })
	if st := s.Status(); st.HeldBy != "waiting for CTS" || st.Unsent != 40 {
		t.Errorf("held by %q, %d bytes", st.HeldBy, st.Unsent)
	}
	s.DiscardUnsent()
	wait(t, "the end of it", func() bool { st := s.Status(); return !st.Blocked && st.Unsent == 0 })
	s.Disconnect()
	if _, err := s.DiscardUnsent(); err != ErrNotConnected {
		t.Error(err)
	}
}

// slowPort takes as long for a write as a line of 1200 baud.
type slowPort struct{ *fakePort }

func (p slowPort) Write(b []byte) (int, error) {
	time.Sleep(time.Duration(len(b)) * time.Second / 120)
	return p.fakePort.Write(b)
}

// TestSlowIsNotBlocked sends for longer than the limit at a low speed, and with
// long delays between lines.
func TestSlowIsNotBlocked(t *testing.T) {
	for _, delay := range []int{0, 1500} {
		t.Run(fmt.Sprintf("line delay %d", delay), func(t *testing.T) {
			t.Parallel()
			p := profile.Default()
			p.Port, p.Serial.Baud, p.LineDelayMs = "FAKE", 1200, delay
			s := New(p, 80, 24, nil)
			defer s.Close()
			f := newFakePort()
			s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) { return slowPort{f}, nil }
			s.Connect()
			wait(t, "the connection", connected(s))
			s.Send([]byte(strings.Repeat("x", 100) + "\r\n" + strings.Repeat("x", 200)))
			for s.WaitSent(20*time.Millisecond) != nil {
				if st := s.Status(); st.Blocked {
					t.Fatalf("blocked with %d bytes left", st.Unsent)
				}
			}
			if n := len(f.written()); n != 302 {
				t.Errorf("wrote %d bytes", n)
			}
		})
	}
}

func TestLogKept(t *testing.T) {
	setDelay(t, &logDelay, 50*time.Millisecond)
	path := filepath.Join(t.TempDir(), "log.txt")
	s, f := fakeSession(t, nil)
	read := func() string { b, _ := os.ReadFile(path); return string(b) }
	if err := s.StartLog(path, capture.FormatRaw, false, false); err != nil {
		t.Fatal(err)
	}
	f.set(func() { f.in = []byte("one ") })
	wait(t, "the first bytes", func() bool { return read() != "" })
	f.set(func() { f.in = []byte("two") })
	wait(t, "the last bytes of a device gone quiet", func() bool { return read() == "one two" })

	// starting afresh on the same file
	f.set(func() { f.in = []byte("old") })
	wait(t, "the bytes", func() bool { return s.Status().RX == 10 })
	if err := s.StartLog(path, capture.FormatRaw, false, false); err != nil {
		t.Fatal(err)
	}
	f.set(func() { f.in = []byte("new") })
	wait(t, "the new log to have only the new bytes", func() bool { return read() == "new" })

	// a log that can no longer be written
	s.Lock()
	s.log.Close()
	s.Unlock()
	f.set(func() { f.in = []byte("lost") })
	wait(t, "logging to stop", func() bool { st := s.Status(); return st.LogPath == "" && strings.HasPrefix(st.Err, "logging stopped") })
	if s.Status().State != Connected {
		t.Error("the connection was lost with it")
	}
}

// floodPort sends without end, as fast as it is read.
type floodPort struct{ *fakePort }

func (f floodPort) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone != nil {
		return 0, f.gone
	}
	return copy(p, strings.Repeat("the quick brown fox \x1b[31mjumps\x1b[0m\r\n", 2000)), nil
}

// TestFlood checks that a session stays usable while data floods in.
func TestFlood(t *testing.T) {
	p := profile.Default()
	p.Port = "FAKE"
	s := New(p, 80, 24, nil)
	defer s.Close()
	f := newFakePort()
	s.open = func(*profile.Profile, string, int, int) (conn.Conn, error) { return floodPort{f}, nil }
	s.Connect()
	wait(t, "the connection", connected(s))
	var took []time.Duration
	for i := 0; i < 100; i++ {
		start := time.Now()
		s.Status()
		s.Send([]byte("x"))
		took = append(took, time.Since(start))
	}
	if err := s.WaitSent(patience); err != nil {
		t.Error(err)
	}
	start := time.Now()
	s.Disconnect()
	took = append(took, time.Since(start))
	// on a busy machine a single call may be slow through no fault of the session
	slices.Sort(took)
	if usual, worst := took[len(took)/2], took[len(took)-1]; usual > 50*time.Millisecond || worst > 5*time.Second {
		t.Errorf("calls took %v, and up to %v", usual, worst)
	}
	if s.Status().RX == 0 {
		t.Error("nothing arrived")
	}
}
