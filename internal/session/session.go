// Package session ties one connection to one terminal emulator: it reads
// from the device into the emulator, queues and paces what is sent, keeps
// the capture buffer, counters, control line state and log, and reconnects
// when a port comes back. It has no user interface; a front end is told of
// changes through Notify.
package session

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bauderick/internal/capture"
	"bauderick/internal/conn"
	"bauderick/internal/profile"
	"bauderick/internal/serial"
	"bauderick/internal/term"
)

// State is the connection state.
type State int

const (
	Disconnected State = iota
	Connecting
	Connected
	Reconnecting // the connection was lost and is being retried
)

func (s State) String() string {
	return [...]string{"Disconnected", "Connecting", "Connected", "Reconnecting"}[s]
}

// Event says what changed.
type Event int

const (
	EvOutput  Event = iota // the screen or capture changed
	EvState                // connection state or error
	EvSignals              // control lines, counters or errors
	EvTitle                // the device set the title
	EvBell
	EvResize   // the device changed the grid size
	EvTransfer // a file transfer made progress or ended
	EvZmodem   // the device wants to send files with ZMODEM
)

// Status is a snapshot of a session for display.
type Status struct {
	State    State
	Err      string // why the last connection ended or failed
	Target   string
	HasLines bool // the connection has control lines
	Signals  serial.Signals
	DTR, RTS bool
	Break    bool
	RX, TX   uint64
	Errors   serial.Errors
	LastRX   time.Time
	LastTX   time.Time
	LogPath  string // empty when not logging
	Title    string // title set by the device, if any
	Transfer bool   // a file transfer holds the connection

	PeerClosed bool // the last connection was closed in order by the other end

	Unsent  int    // bytes waiting to be sent, as far as is known
	Blocked bool   // nothing has been sent for a while although bytes are waiting
	HeldBy  string // why, such as "waiting for CTS"; empty if that is not known
}

// Session is one tab's worth of state.
type Session struct {
	mu sync.Mutex // guards everything below, including Term and Cap

	// Term is the emulator and Cap the raw capture; hold the lock (Lock,
	// Unlock) while touching either.
	Term *term.Terminal
	Cap  *capture.Buffer

	prof    profile.Profile
	live    profile.Profile // the profile c was opened with, for where it leads
	c       conn.Conn
	gen     int           // bumped on every connect and disconnect, by nextGen
	over    chan struct{} // closed when gen is bumped
	state   State
	lastErr string
	peer    bool // lastErr says that the other end has closed the connection

	sig           serial.Signals
	dtr, rts, brk bool
	rx, tx        uint64
	errs          serial.Errors
	lastRX        time.Time
	lastTX        time.Time
	title         string
	log           *capture.Logger
	flushDue      bool        // a flush of the log is scheduled
	echoCR        bool        // the last byte echoed locally was a CR
	echoOpen      bool        // the emulator is in a sequence that the local echo began
	held          []localText // waits for the end of a sequence, oldest first
	heldSize      int         // bytes of text in held

	txq     [][]byte
	writing bool       // the head of the queue is on its way to the connection
	txCond  *sync.Cond // the queue, writing, discards or gen changed
	wrMu    sync.Mutex // serialises writes to the connection
	zm      zmodemStart

	unsent    int         // bytes in txq and in the piece taken from it
	discards  int         // times that the user has discarded them
	writeAt   time.Time   // when the write that is under way began, or zero
	writeSize int         // its size
	hold      serial.Hold // what the driver says
	holdAt    time.Time   // since when it has been holding bytes back, or zero

	since   time.Time     // when the connection was made
	brief   int           // connections in a row that did not last
	closing chan struct{} // closed when the last connection has let go of its port

	openMu sync.Mutex // held while opening a serial port, which only one can
	cfgMu  sync.Mutex // held while changing line settings
	sigMu  sync.Mutex // held while reading the control lines, so that sig is the latest

	taps   []*Tap
	divert *Tap // while set, received bytes go here instead of the emulator

	// Notify is called when something changes. It may be called from any
	// goroutine and with the session locked, so it must only signal (post
	// a message) and never call back into the session.
	Notify func(Event)

	// open makes a connection; tests replace it.
	open func(p *profile.Profile, termType string, cols, rows int) (conn.Conn, error)
}

// captureSize is about how many of the last bytes sent and received a session
// keeps for the hex view and for saving.
const captureSize = 8 << 20

// Delays of a session. Variables so that tests can shorten them.
var (
	// retryFirst is the wait before the first attempt to reconnect. It is
	// longer after several connections in a row that did not last.
	retryFirst = 500 * time.Millisecond
	// retryEvery is the wait between attempts after that.
	retryEvery = time.Second
	// logDelay is how long received bytes may stay in the log's buffer.
	logDelay = time.Second
	// blockedAfter is how long a port may take nothing before sending counts
	// as blocked, on top of the time the bytes take at the line's speed.
	blockedAfter = time.Second
)

// New makes a disconnected session for the profile.
func New(p profile.Profile, cols, rows int, notify func(Event)) *Session {
	p.Normalize()
	s := &Session{prof: p, Notify: notify, Cap: capture.NewBuffer(captureSize), over: make(chan struct{}), open: conn.Open}
	s.txCond = sync.NewCond(&s.mu)
	s.Term = term.New(cols, rows, p.TermOptions())
	s.Term.Out = func(b []byte) { s.enqueue(append([]byte(nil), b...)) }
	s.Term.OnTitle = func(t string) { s.title = t; s.notify(EvTitle) }
	s.Term.OnBell = func() { s.notify(EvBell) }
	s.Term.OnResize = func(int, int) { s.setLogText(); s.notify(EvResize) }
	s.dtr, s.rts = p.Serial.DTR, p.Serial.RTS
	return s
}

func (s *Session) notify(e Event) {
	if s.Notify != nil {
		s.Notify(e)
	}
}

// Lock locks the session for access to Term and Cap.
func (s *Session) Lock() { s.mu.Lock() }

// Unlock releases the lock taken by Lock.
func (s *Session) Unlock() { s.mu.Unlock() }

// Profile returns a copy of the session's profile.
func (s *Session) Profile() profile.Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prof
}

// SetProfile applies changed settings. Emulator and serial line settings
// take effect at once; a different port or host, and the initial state of
// DTR and RTS, take effect on the next connect. If the open port refuses the
// line settings, the old ones stay and the error says why.
func (s *Session) SetProfile(p profile.Profile) error {
	p.Normalize()
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	s.mu.Lock()
	old := s.prof
	s.prof = p
	o := p.TermOptions()
	o.ShowControls = s.Term.Options().ShowControls // a view setting, not part of the profile
	s.Term.SetOptions(o)
	s.release()
	s.setLogText()
	c := s.c
	if c == nil {
		s.dtr, s.rts = p.Serial.DTR, p.Serial.RTS
	}
	// the lines stay as they are now, not as they were on opening
	cfg, was := p.Serial, old.Serial
	cfg.DTR, cfg.RTS = s.dtr, s.rts
	was.DTR, was.RTS = s.dtr, s.rts
	open := s.live.Type == profile.TypeSerial
	s.mu.Unlock()
	var err error
	if lc, ok := c.(conn.LineControl); ok && open && cfg != was {
		if err = lc.SetConfig(cfg); err != nil {
			s.mu.Lock()
			s.prof.Serial = old.Serial
			s.mu.Unlock()
		}
	}
	s.notify(EvState)
	s.notify(EvOutput)
	return err
}

// Status returns a snapshot for display.
func (s *Session) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, lines := s.c.(conn.LineControl)
	where := s.prof
	if s.c != nil { // an edited profile does not move the open connection
		where.Type, where.Port, where.Host, where.TCPPort = s.live.Type, s.live.Port, s.live.Host, s.live.TCPPort
	}
	st := Status{
		State: s.state, Err: s.lastErr, Target: where.Target(), HasLines: lines, Transfer: s.divert != nil,
		Signals: s.sig, DTR: s.dtr, RTS: s.rts, Break: s.brk,
		RX: s.rx, TX: s.tx, Errors: s.errs, LastRX: s.lastRX, LastTX: s.lastTX, Title: s.title,
		PeerClosed: s.peer,
	}
	if s.c != nil {
		st.Unsent = s.unsent + s.hold.Queued
		st.Blocked, st.HeldBy = s.blocked(time.Now())
	}
	if s.log != nil {
		st.LogPath = s.log.Path()
	}
	return st
}

// blockedAfterNet is blockedAfter for a network connection, where the speed of
// what is behind the socket is not known.
const blockedAfterNet = 3 * time.Second

// blocked reports whether bytes are waiting without progress, and the reason
// if there is a way to tell. The session must be locked.
func (s *Session) blocked(now time.Time) (bool, string) {
	isPort := s.live.Type == profile.TypeSerial
	limit := blockedAfterNet
	if isPort {
		limit = blockedAfter + lineTime(s.writeSize, s.prof.Serial.Baud)*3/2
	}
	stuck := !s.writeAt.IsZero() && now.Sub(s.writeAt) > limit
	if !stuck && (s.holdAt.IsZero() || now.Sub(s.holdAt) <= blockedAfter) {
		return false, ""
	}
	if !isPort {
		return true, ""
	}
	flow := s.prof.Serial.Flow
	switch {
	case s.hold.CTS, flow == serial.FlowRTSCTS && !s.sig.CTS:
		return true, "waiting for CTS"
	case s.hold.DSR, flow == serial.FlowDSRDTR && !s.sig.DSR:
		return true, "waiting for DSR"
	case s.hold.XOFF:
		return true, "XOFF received"
	}
	return true, ""
}

// lineTime is how long n bytes take on the line, at 12 bits a byte, the most
// that the line settings allow.
func lineTime(n, baud int) time.Duration {
	return time.Duration(n) * 12 * time.Second / time.Duration(max(baud, 1))
}

// interrupt tells the emulator and the log that the stream of received bytes
// ends or begins here, so that the rest of a sequence is not looked for in what
// comes next. The session must be locked.
func (s *Session) interrupt() {
	s.Term.Interrupt()
	if s.log != nil {
		s.log.Interrupt()
	}
	s.release()
}

// setLogText tells the log how to read what is received. The session must be
// locked.
func (s *Session) setLogText() {
	if s.log == nil {
		return
	}
	o := s.Term.Options()
	t := capture.TextOptions{Charset: o.Charset, Strip8: o.Strip8, CREnds: o.CRImpliesLF}
	if o.AutoWrap {
		t.Cols, _ = s.Term.Size()
	}
	s.log.SetText(t)
}

// ResetCounters zeroes the byte and error counts.
func (s *Session) ResetCounters() {
	s.mu.Lock()
	s.rx, s.tx, s.errs = 0, 0, serial.Errors{}
	s.mu.Unlock()
	s.notify(EvSignals)
}

// nextGen begins a new generation, which ends everything that waits on behalf
// of the old one. The session must be locked.
func (s *Session) nextGen() int {
	s.gen++
	close(s.over)
	s.over = make(chan struct{})
	s.txCond.Broadcast()
	return s.gen
}

// pause waits for d. It returns false, at once, if over is closed.
func pause(over <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-over:
		return false
	}
}

// Connect opens the connection in the background.
func (s *Session) Connect() {
	s.mu.Lock()
	if s.state == Connecting || s.state == Connected {
		s.mu.Unlock()
		return
	}
	gen := s.nextGen()
	s.state, s.lastErr, s.peer = Connecting, "", false
	s.mu.Unlock()
	s.notify(EvState)
	go s.dialOnce(gen, false)
}

// redial tries to open the connection again, first after delay, until it is
// open or over is closed.
func (s *Session) redial(gen int, over <-chan struct{}, delay time.Duration) {
	for pause(over, delay) && !s.dialOnce(gen, true) {
		delay = retryEvery
	}
}

// dialOnce makes one attempt, and reports whether it was the last.
func (s *Session) dialOnce(gen int, retry bool) bool {
	// An earlier attempt that was given up, or a connection being closed, may
	// still have the port, which would then seem to be in use.
	s.mu.Lock()
	closing, isPort := s.closing, s.prof.Type == profile.TypeSerial
	s.mu.Unlock()
	if closing != nil {
		<-closing
	}
	if isPort {
		s.openMu.Lock()
		defer s.openMu.Unlock()
	}
	s.mu.Lock()
	if s.gen != gen {
		s.mu.Unlock()
		return true
	}
	p := s.prof
	cols, rows := s.Term.Size()
	s.mu.Unlock()
	c, err := s.open(&p, termType(&p), cols, rows)
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	s.mu.Lock()
	if s.gen != gen {
		s.mu.Unlock()
		if c != nil {
			c.Close()
		}
		return true
	}
	if err != nil {
		s.lastErr, s.peer = err.Error(), false
		if !retry {
			s.state = Disconnected
		}
		s.mu.Unlock()
		s.notify(EvState)
		return !retry
	}
	s.interrupt()
	s.c, s.live, s.state, s.lastErr, s.peer = c, p, Connected, "", false
	s.txq, s.writing, s.zm, s.echoCR = nil, false, zmodemStart{}, false
	s.unsent, s.hold, s.holdAt = 0, serial.Hold{}, time.Time{}
	s.dtr, s.rts, s.brk = p.Serial.DTR, p.Serial.RTS, false
	s.since = time.Now()
	if p.LogOnConnect && p.LogFile != "" && s.log == nil {
		if l, err := capture.OpenLog(p.LogFile, p.LogFormat, p.LogTimestamps, p.LogAppend); err == nil {
			s.log = l
			s.setLogText()
		} else {
			s.lastErr = "log: " + err.Error()
		}
	}
	// what was changed while the connection was being made
	cfg := s.prof.Serial
	newCols, newRows := s.Term.Size()
	over := s.over
	s.mu.Unlock()
	cfg.DTR, cfg.RTS = p.Serial.DTR, p.Serial.RTS
	lc, ok := c.(conn.LineControl)
	if ok && p.Type == profile.TypeSerial && cfg != p.Serial {
		if err := lc.SetConfig(cfg); err != nil {
			s.mu.Lock()
			s.prof.Serial = p.Serial
			if s.gen == gen {
				s.lastErr = err.Error()
			}
			s.mu.Unlock()
		}
	}
	if r, ok := c.(conn.Resizer); ok && (newCols != cols || newRows != rows) {
		r.SetSize(newCols, newRows)
	}
	s.notify(EvState)
	go s.readLoop(c, gen)
	go s.writeLoop(c, gen)
	if ok {
		go s.pollLines(lc, over)
	}
	return true
}

func termType(p *profile.Profile) string {
	switch term.ParseEmulation(p.Emulation) {
	case term.EmuXterm:
		return "xterm-256color"
	case term.EmuVT340:
		return "vt340"
	case term.EmuVT220:
		return "vt220"
	case term.EmuVT102:
		return "vt102"
	case term.EmuVT100:
		return "vt100"
	case term.EmuVT52:
		return "vt52"
	}
	return "ansi"
}

// Disconnect closes the connection and stops any reconnecting.
func (s *Session) Disconnect() {
	s.mu.Lock()
	s.nextGen()
	c := s.c
	s.c, s.state, s.lastErr, s.peer = nil, Disconnected, "", false
	s.txq, s.unsent = nil, 0
	s.endDivert()
	s.interrupt()
	s.sig, s.brk = serial.Signals{}, false
	closed := s.closeLater(c)
	s.mu.Unlock()
	closed()
	s.notify(EvState)
}

// closeLater returns a function that closes c, which may be nil, and until
// that has run keeps new connections waiting. The session must be locked.
func (s *Session) closeLater(c conn.Conn) func() {
	if c == nil {
		return func() {}
	}
	done := make(chan struct{})
	s.closing = done
	return func() {
		c.Close()
		close(done)
	}
}

// Close disconnects and closes the log; the session is not used again.
func (s *Session) Close() {
	s.Disconnect()
	s.StopLog()
	s.mu.Lock()
	for _, t := range s.taps {
		t.close()
	}
	s.taps = nil
	s.mu.Unlock()
}

// lost handles a connection that failed on its own.
func (s *Session) lost(gen int, err error) {
	s.mu.Lock()
	if s.gen != gen {
		s.mu.Unlock()
		return
	}
	gen = s.nextGen()
	over := s.over
	c := s.c
	s.c = nil
	s.txq, s.unsent = nil, 0
	s.endDivert()
	s.interrupt()
	s.sig, s.brk = serial.Signals{}, false
	s.lastErr, s.peer = err.Error(), errors.Is(err, io.EOF)
	if s.peer {
		s.lastErr = "closed by the other end"
	}
	retry := s.prof.AutoReconnect
	switch s.live.Type {
	case profile.TypeDemo:
		retry = false
	case profile.TypeTCP, profile.TypeTelnet:
		// a host that says goodbye, as after a logout, is not called again
		retry = retry && !s.peer
	}
	// longer and longer waits for something that connects and at once fails,
	// as each time may reset a board
	if s.brief++; time.Since(s.since) > 5*time.Second {
		s.brief = 1
	}
	delay := retryFirst << min(s.brief-1, 3)
	if retry {
		s.state = Reconnecting
	} else {
		s.state = Disconnected
	}
	closed := s.closeLater(c)
	s.mu.Unlock()
	closed()
	s.notify(EvState)
	if retry {
		go s.redial(gen, over, delay)
	}
}

func (s *Session) readLoop(c conn.Conn, gen int) {
	buf := make([]byte, 64<<10)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			s.receive(buf[:n], gen)
		}
		if err != nil {
			s.lost(gen, err)
			return
		}
	}
}

func (s *Session) receive(p []byte, gen int) {
	now := time.Now()
	s.mu.Lock()
	if s.gen != gen {
		s.mu.Unlock()
		return
	}
	s.rx += uint64(len(p))
	s.lastRX = now
	zmodem := false
	if s.divert != nil {
		s.divert.push(p)
	} else {
		s.deliver(p, now)
		zmodem = s.zm.seen(p) && s.prof.ZmodemAuto
	}
	s.mu.Unlock()
	s.notify(EvOutput)
	if zmodem {
		s.notify(EvZmodem)
	}
}

// deliver hands received bytes to everything that shows or records them.
// The session must be locked.
func (s *Session) deliver(p []byte, now time.Time) {
	s.record(capture.RX, p, now)
	s.showOutput(p)
	for _, t := range s.taps {
		t.push(p)
	}
}

// record adds bytes to the capture and the log. The session must be locked.
func (s *Session) record(dir capture.Dir, p []byte, now time.Time) {
	s.Cap.Add(dir, p, now)
	if s.log == nil {
		return
	}
	s.log.Write(dir, p, now)
	s.checkLog()
	if s.log != nil && !s.flushDue {
		// so that the file is complete soon after the device goes quiet
		s.flushDue = true
		time.AfterFunc(logDelay, func() {
			s.mu.Lock()
			s.flushDue = false
			s.mu.Unlock()
			s.FlushLog()
		})
	}
}

// checkLog stops logging, and says so, if the log can no longer be written.
// The session must be locked.
func (s *Session) checkLog() {
	if err := s.log.Err(); err != nil {
		s.log.Close()
		s.log, s.lastErr = nil, "logging stopped: "+err.Error()
		s.notify(EvState)
	}
}

// enqueue queues bytes for sending. The session must be locked.
func (s *Session) enqueue(b []byte) {
	if s.c == nil || len(b) == 0 || s.divert != nil {
		return // anything sent during a file transfer would damage it
	}
	s.record(capture.TX, b, time.Now())
	s.txq = append(s.txq, b)
	s.unsent += len(b)
	s.txCond.Broadcast()
}

// pieceSize is the most that is given to the connection in one write. With
// small pieces it can be seen whether the data moves, and little is left to
// discard, but too small ones would leave gaps on a fast line. The session
// must be locked.
func (s *Session) pieceSize() int {
	if s.live.Type == profile.TypeSerial {
		return min(max(s.prof.Serial.Baud/10/4, 16), 16<<10) // a quarter of a second
	}
	return 1024
}

func (s *Session) writeLoop(c conn.Conn, gen int) {
	for {
		s.mu.Lock()
		for len(s.txq) == 0 && s.gen == gen {
			s.txCond.Wait()
		}
		if s.gen != gen {
			s.mu.Unlock()
			return
		}
		b := s.txq[0]
		s.txq = s.txq[1:]
		s.writing = true
		charDelay := time.Duration(s.prof.CharDelayMs) * time.Millisecond
		lineDelay := time.Duration(s.prof.LineDelayMs) * time.Millisecond
		size, discards, telnet := s.pieceSize(), s.discards, s.live.Type == profile.TypeTelnet
		s.mu.Unlock()

		// put writes p in pieces. It returns false if the rest of b must not
		// follow, because the connection has gone or the data was discarded.
		var err error
		put := func(p []byte) bool {
			for len(p) > 0 {
				n := min(len(p), size)
				err = s.write(c, p[:n])
				if errors.Is(err, conn.ErrDiscarded) {
					err = nil
				}
				s.mu.Lock()
				ok := err == nil && s.gen == gen && s.discards == discards
				if ok {
					s.unsent -= n
				}
				s.mu.Unlock()
				if !ok {
					return false
				}
				p = p[n:]
			}
			return true
		}
		if charDelay == 0 && lineDelay == 0 {
			put(b)
		} else {
			// paced: for devices with no flow control and a slow input loop
			for i := 0; i < len(b); {
				j := i + 1
				if charDelay == 0 {
					for j < len(b) && b[j-1] != '\r' && b[j-1] != '\n' {
						j++
					}
				}
				// CR LF is one line end, and on Telnet one character
				if j < len(b) && b[j-1] == '\r' && b[j] == '\n' && (charDelay == 0 || telnet) {
					j++
				}
				if !put(b[i:j]) {
					break
				}
				if last := b[j-1]; lineDelay > 0 && (last == '\r' || last == '\n') {
					time.Sleep(lineDelay)
				} else if charDelay > 0 {
					time.Sleep(charDelay)
				}
				i = j
			}
		}
		if err != nil {
			s.lost(gen, err)
			return
		}
		s.mu.Lock()
		if s.gen == gen {
			s.writing = false
			s.txCond.Broadcast()
		}
		s.mu.Unlock()
	}
}

// WaitSent blocks until everything queued by Send has been written to the
// connection. It returns ErrTimeout if that takes longer than timeout,
// ErrNotConnected if the connection closes first and conn.ErrDiscarded if the
// data is discarded. A serial adapter may still hold the last few bytes in its
// own transmit buffer when WaitSent returns.
func (s *Session) WaitSent(timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := s.waitSent(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrTimeout
	}
	return err
}

func (s *Session) waitSent(ctx context.Context) error {
	return s.whenSent(ctx, func() error { return nil })
}

// whenSent waits until everything queued has been written and then calls f with
// the session still locked, so before anything else can be queued.
func (s *Session) whenSent(ctx context.Context, f func() error) error {
	stop := context.AfterFunc(ctx, func() {
		s.mu.Lock()
		s.txCond.Broadcast()
		s.mu.Unlock()
	})
	defer stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	gen, discards := s.gen, s.discards
	for {
		switch {
		case s.c == nil || s.gen != gen:
			return ErrNotConnected
		case s.discards != discards:
			return conn.ErrDiscarded
		case len(s.txq) == 0 && !s.writing:
			return f()
		case ctx.Err() != nil:
			return ctx.Err()
		}
		s.txCond.Wait()
	}
}

// DiscardUnsent drops the bytes that are waiting to be sent, and returns how
// many there were. On a network connection a piece of up to 1 KB that has been
// handed over already cannot be taken back.
func (s *Session) DiscardUnsent() (int, error) {
	s.mu.Lock()
	if s.c == nil || s.divert != nil {
		defer s.mu.Unlock()
		if s.c == nil {
			return 0, ErrNotConnected
		}
		return 0, ErrTransferring // which has to be cancelled instead
	}
	c, n := s.c, s.unsent+s.hold.Queued
	s.discards++
	s.txq, s.unsent = nil, 0
	s.txCond.Broadcast()
	s.mu.Unlock()
	var err error
	if d, ok := c.(conn.Discarder); ok {
		err = d.DiscardOutput()
	}
	s.mu.Lock()
	if err == nil && s.c == c {
		s.hold, s.holdAt = serial.Hold{}, time.Time{}
	}
	s.mu.Unlock()
	s.notify(EvSignals)
	return n, err
}

func (s *Session) write(c conn.Conn, b []byte) error {
	s.wrMu.Lock()
	defer s.wrMu.Unlock()
	s.mu.Lock()
	s.writeAt, s.writeSize = time.Now(), len(b)
	s.mu.Unlock()
	n, err := c.Write(b)
	s.mu.Lock()
	s.writeAt = time.Time{}
	s.tx += uint64(n)
	if n > 0 {
		s.lastTX = time.Now()
	}
	s.mu.Unlock()
	s.notify(EvSignals)
	return err
}

// linePoll is how often the control lines, the error counts and what the
// driver holds back are read. It is short enough for a lamp to follow a line.
const linePoll = 40 * time.Millisecond

func (s *Session) pollLines(lc conn.LineControl, over <-chan struct{}) {
	tick := time.NewTicker(linePoll)
	defer tick.Stop()
	for range tick.C {
		s.readSignals(lc, over)
		e := lc.TakeErrors()
		var hold serial.Hold
		if h, ok := lc.(conn.Holder); ok {
			hold = h.Held()
		}
		s.mu.Lock()
		if s.over != over {
			s.mu.Unlock()
			return
		}
		if s.hold = hold; hold.Queued == 0 || !hold.CTS && !hold.DSR && !hold.XOFF {
			s.holdAt = time.Time{}
		} else if s.holdAt.IsZero() {
			s.holdAt = time.Now()
		}
		s.errs.Add(e)
		s.mu.Unlock()
		if e.Total() > 0 {
			s.notify(EvSignals)
		}
	}
}

// readSignals reads the control lines of lc and notes their state. over is the
// channel that is closed when that connection ends.
func (s *Session) readSignals(lc conn.LineControl, over <-chan struct{}) (serial.Signals, error) {
	s.sigMu.Lock()
	defer s.sigMu.Unlock()
	sig, err := lc.Signals()
	s.mu.Lock()
	if s.over != over {
		s.mu.Unlock()
		return serial.Signals{}, ErrNotConnected
	}
	changed := err == nil && sig != s.sig
	if changed {
		s.sig = sig
	}
	s.mu.Unlock()
	if changed {
		s.notify(EvSignals)
	}
	return sig, err
}

// ReadSignals asks the connection for the state of the control lines now, where
// Status has it as of the last poll. It returns ErrNotConnected if there is no
// connection, and another error if the connection has no control lines or cannot
// read them.
func (s *Session) ReadSignals() (serial.Signals, error) {
	lc, over, err := s.lines()
	if err != nil {
		return serial.Signals{}, err
	}
	return s.readSignals(lc, over)
}

// ErrNotConnected is returned when an operation needs an open connection.
var ErrNotConnected = errors.New("not connected")

// ErrTransferring is returned when a file transfer holds the connection.
var ErrTransferring = errors.New("a file transfer is running")

// Send queues bytes typed, pasted or chosen by the user, echoing them
// locally if the profile says so.
func (s *Session) Send(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	s.mu.Lock()
	if s.c == nil {
		s.mu.Unlock()
		return ErrNotConnected
	}
	if s.divert != nil {
		s.mu.Unlock()
		return ErrTransferring
	}
	if s.prof.LocalEcho {
		s.showLocal(localText{text: string(b)})
	}
	s.enqueue(append([]byte(nil), b...))
	s.mu.Unlock()
	s.notify(EvOutput)
	return nil
}

// SendKey sends a non-character key.
func (s *Session) SendKey(k term.Key, m term.Mods) error {
	s.mu.Lock()
	b := s.Term.EncodeKey(k, m)
	if k == term.KeyEnter && m == 0 {
		switch s.prof.EnterSends {
		case "lf":
			b = []byte("\n")
		case "crlf":
			b = []byte("\r\n")
		}
	}
	s.mu.Unlock()
	return s.Send(b)
}

// Paste sends clipboard text as a paste.
func (s *Session) Paste(text string) error {
	s.mu.Lock()
	b := s.Term.EncodePaste(text)
	s.mu.Unlock()
	return s.Send(b)
}

// Resize changes the grid size and tells the far end if it can be told.
func (s *Session) Resize(cols, rows int) {
	s.mu.Lock()
	s.Term.Resize(cols, rows)
	s.setLogText()
	c := s.c
	s.mu.Unlock()
	if r, ok := c.(conn.Resizer); ok {
		r.SetSize(cols, rows)
	}
}

// lines returns the control lines of the connection, and a channel that is
// closed when the connection ends.
func (s *Session) lines() (conn.LineControl, <-chan struct{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lc, ok := s.c.(conn.LineControl)
	if !ok {
		if s.c == nil {
			return nil, nil, ErrNotConnected
		}
		return nil, nil, errors.New("this connection has no control lines")
	}
	return lc, s.over, nil
}

// setLine calls set, which changes a control line, and notes the new state
// unless the connection has ended meanwhile, which closes over.
func (s *Session) setLine(over <-chan struct{}, set func(on bool) error, state *bool, on bool) error {
	if err := set(on); err != nil {
		return err
	}
	s.mu.Lock()
	if s.over != over {
		s.mu.Unlock()
		return ErrNotConnected
	}
	*state = on
	s.mu.Unlock()
	s.notify(EvSignals)
	return nil
}

// SetDTR raises or lowers DTR.
func (s *Session) SetDTR(on bool) error {
	lc, over, err := s.lines()
	if err != nil {
		return err
	}
	return s.setLine(over, lc.SetDTR, &s.dtr, on)
}

// SetRTS raises or lowers RTS.
func (s *Session) SetRTS(on bool) error {
	lc, over, err := s.lines()
	if err != nil {
		return err
	}
	return s.setLine(over, lc.SetRTS, &s.rts, on)
}

// SetBreak starts or ends a break condition.
func (s *Session) SetBreak(on bool) error {
	lc, over, err := s.lines()
	if err != nil {
		return err
	}
	return s.setLine(over, lc.SetBreak, &s.brk, on)
}

// SendBreak holds a break for d, or until the connection closes, in the
// background.
func (s *Session) SendBreak(d time.Duration) error {
	lc, over, err := s.lines()
	if err != nil {
		return err
	}
	if err := s.setLine(over, lc.SetBreak, &s.brk, true); err != nil {
		return err
	}
	go func() {
		if pause(over, d) { // else closing ended it
			s.setLine(over, lc.SetBreak, &s.brk, false)
		}
	}()
	return nil
}

// LineStep is one step of a timed control line sequence.
type LineStep struct {
	DTR, RTS Level
	Wait     time.Duration // pause after setting the lines
}

// Level says what a LineStep does to a line.
type Level int8

const (
	Keep Level = iota
	On
	Off
)

// PlayLines runs a control line sequence, such as one that resets a board,
// and returns when it ends or fails. If the connection closes before the end, it
// returns ErrNotConnected at once.
func (s *Session) PlayLines(steps ...LineStep) error {
	lc, over, err := s.lines()
	if err != nil {
		return err
	}
	for _, st := range steps {
		if st.DTR != Keep {
			if err := s.setLine(over, lc.SetDTR, &s.dtr, st.DTR == On); err != nil {
				return err
			}
		}
		if st.RTS != Keep {
			if err := s.setLine(over, lc.SetRTS, &s.rts, st.RTS == On); err != nil {
				return err
			}
		}
		if !pause(over, st.Wait) {
			return ErrNotConnected
		}
	}
	return nil
}

// SetBaud changes the baud rate of an open serial connection and of the profile.
func (s *Session) SetBaud(baud int) error {
	p := s.Profile()
	p.Serial.Baud = baud
	return s.SetProfile(p)
}

// StartLog begins logging to path.
func (s *Session) StartLog(path, format string, timestamps, appendTo bool) error {
	s.mu.Lock()
	same := s.log != nil && samePath(s.log.Path(), path)
	s.mu.Unlock()
	if same { // what it has buffered must not land in the new log
		s.StopLog()
	}
	l, err := capture.OpenLog(path, format, timestamps, appendTo)
	if err != nil {
		return err
	}
	s.mu.Lock()
	old := s.log
	s.log = l
	s.setLogText()
	s.mu.Unlock()
	if old != nil {
		old.Close()
	}
	s.notify(EvState)
	return nil
}

func samePath(a, b string) bool {
	a, err1 := filepath.Abs(a)
	b, err2 := filepath.Abs(b)
	return err1 == nil && err2 == nil && strings.EqualFold(a, b)
}

// StopLog ends logging.
func (s *Session) StopLog() {
	s.mu.Lock()
	l := s.log
	s.log = nil
	s.mu.Unlock()
	if l != nil {
		if err := l.Close(); err != nil {
			s.mu.Lock()
			s.lastErr = "the end of the log was not written: " + err.Error()
			s.mu.Unlock()
		}
		s.notify(EvState)
	}
}

// FlushLog writes buffered log output to disk.
func (s *Session) FlushLog() {
	s.mu.Lock()
	if s.log != nil {
		s.log.Flush()
		s.checkLog()
	}
	s.mu.Unlock()
}
