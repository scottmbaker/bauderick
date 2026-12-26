package session

import (
	"bytes"
	"errors"
	"sync"
	"time"
)

// ErrTimeout is returned by Tap.Read when nothing arrived in time.
var ErrTimeout = errors.New("timeout")

// ErrTapClosed is returned by Tap.Read after the tap or session closes.
var ErrTapClosed = errors.New("closed")

// Tap is a reader of the bytes a session receives, for scripts and file
// transfers. A plain tap sees a copy of everything the emulator sees; a
// diverting tap takes the bytes instead of the emulator.
type Tap struct {
	s      *Session
	mu     sync.Mutex
	buf    []byte
	wake   chan struct{}
	closed bool
	limit  int // most bytes kept, if not 0
}

// Limit makes the tap keep only about the last n unread bytes, for a reader
// that may not read for a long time.
func (t *Tap) Limit(n int) {
	t.mu.Lock()
	t.limit = n
	t.mu.Unlock()
}

func newTap(s *Session) *Tap { return &Tap{s: s, wake: make(chan struct{}, 1)} }

// NewTap starts copying received bytes to a new tap.
func (s *Session) NewTap() *Tap {
	t := newTap(s)
	s.mu.Lock()
	s.taps = append(s.taps, t)
	s.mu.Unlock()
	return t
}

// Divert sends received bytes to a new tap instead of the emulator, until
// the tap is closed. Only one diversion can be active.
func (s *Session) Divert() (*Tap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.divertLocked()
}

// divertLocked is Divert for a caller that has locked the session.
func (s *Session) divertLocked() (*Tap, error) {
	if s.divert != nil {
		return nil, ErrTransferring
	}
	if s.c == nil {
		return nil, ErrNotConnected
	}
	s.divert = newTap(s)
	return s.divert, nil
}

// tapMax is the size at which a tap that nobody reads stops taking bytes.
const tapMax = 64 << 20

func (t *Tap) push(p []byte) {
	t.mu.Lock()
	if !t.closed && len(t.buf) < tapMax {
		t.buf = append(t.buf, p...)
		if t.limit > 0 && len(t.buf) > 2*t.limit { // not each time, as it moves them
			t.buf = append([]byte(nil), t.buf[len(t.buf)-t.limit:]...)
		}
	}
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *Tap) close() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// endDivert ends a diversion whose connection has gone, so that its reader
// notices at once. The session must be locked.
func (s *Session) endDivert() {
	if s.divert != nil {
		s.divert.close()
		s.divert = nil
	}
}

// unread puts p, which the reader has taken but has no use for, back in front of
// what is waiting.
func (t *Tap) unread(p []byte) {
	t.mu.Lock()
	t.buf = append(bytes.Clone(p), t.buf...)
	t.mu.Unlock()
}

// giveBack ends a diversion and passes what the reader left unread, such as
// the prompt after a file transfer, on to the emulator.
func (t *Tap) giveBack() {
	s := t.s
	s.mu.Lock()
	ours := s.divert == t
	if ours {
		s.divert = nil
	}
	t.mu.Lock()
	rest := t.buf
	t.buf, t.closed = nil, true
	t.mu.Unlock()
	if ours && len(rest) > 0 {
		s.deliver(rest, time.Now())
	}
	s.mu.Unlock()
	if len(rest) > 0 {
		s.notify(EvOutput)
	}
}

// Close stops the tap.
func (t *Tap) Close() {
	s := t.s
	s.mu.Lock()
	if s.divert == t {
		s.divert = nil
	}
	for i, x := range s.taps {
		if x == t {
			s.taps = append(s.taps[:i], s.taps[i+1:]...)
			break
		}
	}
	s.mu.Unlock()
	t.close()
}

// Read copies waiting bytes into p, blocking up to timeout for the first.
func (t *Tap) Read(p []byte, timeout time.Duration) (int, error) {
	var timer <-chan time.Time
	for {
		t.mu.Lock()
		if len(t.buf) > 0 {
			n := copy(p, t.buf)
			t.buf = t.buf[n:]
			if len(t.buf) == 0 {
				t.buf = nil
			}
			t.mu.Unlock()
			return n, nil
		}
		closed := t.closed
		t.mu.Unlock()
		if closed {
			return 0, ErrTapClosed
		}
		if timer == nil {
			if timeout <= 0 {
				return 0, ErrTimeout
			}
			tm := time.NewTimer(timeout)
			defer tm.Stop()
			timer = tm.C
		}
		select {
		case <-t.wake:
		case <-timer:
			return 0, ErrTimeout
		}
	}
}

// Flush discards waiting bytes.
func (t *Tap) Flush() {
	t.mu.Lock()
	t.buf = nil
	t.mu.Unlock()
}
