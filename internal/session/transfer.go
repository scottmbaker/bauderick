package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"bauderick/internal/conn"
	"bauderick/internal/profile"
	"bauderick/internal/serial"
	"bauderick/internal/xfer"
)

// Transfer describes a file transfer.
type Transfer struct {
	Send     bool // to the device, rather than from it
	Protocol xfer.Protocol
	Paths    []string // files to send
	Dir      string   // folder to receive into
	Name     string   // file name to receive as, for XMODEM, which sends none
}

// Limits on writes during a transfer. Variables so that tests can shorten them.
var (
	// writeStall is how long the connection may refuse data before the
	// transfer fails, on top of the time the data takes at the line's speed.
	writeStall = 30 * time.Second
	// cancelGrace is how long a cancelled transfer waits for a write that is
	// under way, so that the cancel sequence can follow it.
	cancelGrace = time.Second
)

// writeChunk is the most handed to the connection in one write. It bounds
// what still goes out if a transfer is cancelled while the line is held up.
const writeChunk = 1024

// Transfer runs a file transfer to completion and returns the paths of the
// files received. It holds the connection meanwhile: received bytes go to the
// protocol instead of the emulator, and Send fails with ErrTransferring.
// Cancelling ctx ends it promptly even while flow control holds up a write.
// progress may be nil; it is called on the calling goroutine.
//
// The profile's character delay follows every byte sent, for devices that lose
// part of a block sent at full speed. The line delay is for text and has no
// effect here.
//
// XMODEM and YMODEM send every byte value, so they are refused on a serial
// port that uses XON/XOFF flow control, and all protocols are refused with
// fewer than 8 data bits.
func (s *Session) Transfer(ctx context.Context, t Transfer, progress func(xfer.Progress)) ([]string, error) {
	if err := s.canTransfer(t.Protocol); err != nil {
		return nil, err
	}
	tap, err := s.divertSent(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, xfer.ErrCancelled
		}
		return nil, err
	}
	s.notify(EvState)
	l := newLink(ctx, tap)
	report := func(p xfer.Progress) {
		if progress != nil {
			progress(p)
		}
		s.notify(EvTransfer)
	}
	var paths []string
	if t.Send {
		err = xfer.Send(ctx, l, t.Protocol, t.Paths, report)
	} else {
		paths, err = xfer.Receive(ctx, l, t.Protocol, t.Dir, t.Name, report)
	}
	l.close()
	tap.giveBack()
	s.notify(EvState)
	s.notify(EvTransfer)
	switch {
	case ctx.Err() != nil && err != nil:
		err = xfer.ErrCancelled
	case errors.Is(err, ErrTapClosed), errors.Is(err, ErrNotConnected):
		err = errors.New("the connection was closed")
	}
	return paths, err
}

// divertSent waits until everything queued has been sent and starts a diversion
// in one step, so that nothing typed meanwhile and no answer of the emulator
// goes out during it.
func (s *Session) divertSent(ctx context.Context) (tap *Tap, err error) {
	err = s.whenSent(ctx, func() (err error) {
		tap, err = s.divertLocked()
		return err
	})
	return tap, err
}

func (s *Session) canTransfer(p xfer.Protocol) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.c == nil {
		return ErrNotConnected
	}
	if s.live.Type != profile.TypeSerial {
		return nil
	}
	if s.prof.Serial.DataBits != 8 {
		return errors.New("file transfers need 8 data bits")
	}
	if s.prof.Serial.Flow == serial.FlowXONXOFF && p != xfer.ZModem {
		return fmt.Errorf("%v cannot be used with XON/XOFF flow control, because bytes of the file would be taken for XON and XOFF; use ZMODEM or another flow control", p)
	}
	return nil
}

// link is the xfer.Link of a session. Writes are made on a goroutine of
// their own, so that one held up by flow control can be left behind.
type link struct {
	ctx  context.Context
	tap  *Tap
	c    conn.Conn // the connection the transfer began on
	req  chan []byte
	done chan error
	bad  error // set once a write has been left behind
}

func newLink(ctx context.Context, tap *Tap) *link {
	s := tap.s
	s.mu.Lock()
	c := s.c
	s.mu.Unlock()
	l := &link{ctx: ctx, tap: tap, c: c, req: make(chan []byte), done: make(chan error, 1)}
	go func() {
		for b := range l.req {
			if l.c == nil {
				l.done <- ErrNotConnected
				continue
			}
			l.done <- s.write(l.c, b)
		}
	}()
	return l
}

func (l *link) close() { close(l.req) }

func (l *link) Read(p []byte, timeout time.Duration) (int, error) {
	n, err := l.tap.Read(p, timeout)
	if errors.Is(err, ErrTimeout) {
		err = xfer.ErrTimeout
	}
	return n, err
}

// Unread makes link an xfer.Unreader.
func (l *link) Unread(p []byte) { l.tap.unread(p) }

func (l *link) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		if l.bad != nil {
			return total, l.bad
		}
		size, delay := writeChunk, l.charDelay()
		if delay > 0 {
			size = 1
		}
		b := bytes.Clone(p[:min(len(p), size)]) // a write left behind outlives p
		l.req <- b
		if err := l.wait(len(b)); err != nil {
			return total, err
		}
		total += len(b)
		p = p[len(b):]
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-l.ctx.Done():
			}
		}
	}
	return total, nil
}

// charDelay is the pause to make after each byte. There is none once the
// transfer is cancelled: the block under way has to be completed before the
// cancel sequence, and that should not take long.
func (l *link) charDelay() time.Duration {
	if l.ctx.Err() != nil {
		return 0
	}
	return time.Duration(l.tap.s.Profile().CharDelayMs) * time.Millisecond
}

// wait waits for the write of n bytes to end.
func (l *link) wait(n int) error {
	limit := writeStall
	if pr := l.tap.s.Profile(); pr.Type == profile.TypeSerial {
		limit += lineTime(n, pr.Serial.Baud)
	}
	stall := time.NewTimer(limit)
	defer stall.Stop()
	select {
	case err := <-l.done:
		return err
	case <-stall.C:
		l.bad = errors.New("the device is not accepting data; check flow control")
		return l.bad
	case <-l.ctx.Done():
	}
	grace := time.NewTimer(cancelGrace)
	defer grace.Stop()
	select {
	case err := <-l.done:
		return err
	case <-grace.C:
		l.bad = xfer.ErrCancelled
		return l.bad
	}
}

// SendStream sends everything from r through the send queue, so with the
// profile's character and line delays, and returns when it has been written.
// progress, which may be nil, is told the bytes written so far.
func (s *Session) SendStream(ctx context.Context, r io.Reader, progress func(done int64)) error {
	var done int64
	for {
		// a small piece when paced, as what is queued is sent even if cancelled
		size := 4096
		if p := s.Profile(); p.CharDelayMs > 0 || p.LineDelayMs > 0 {
			size = 64
		}
		b := make([]byte, size)
		n, rerr := io.ReadFull(r, b)
		if n > 0 {
			if err := s.Send(b[:n]); err != nil {
				return err
			}
			if err := s.waitSent(ctx); err != nil {
				return err
			}
			done += int64(n)
			if progress != nil {
				progress(done)
			}
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// zmodemMark is how a ZMODEM sender announces itself: the start of a
// ZRQINIT header in hex.
const zmodemMark = "**\x18B00"

// zmodemStart looks for zmodemMark in a stream that arrives in pieces.
type zmodemStart struct {
	tail [len(zmodemMark) - 1]byte // the end of what came before
	n    int
}

func (z *zmodemStart) seen(p []byte) bool {
	const keep = len(zmodemMark) - 1
	found := bytes.Contains(p, []byte(zmodemMark))
	edge := append(z.tail[:z.n:z.n], p[:min(len(p), keep)]...)
	if !found {
		found = bytes.Contains(edge, []byte(zmodemMark))
	}
	if len(p) >= keep {
		z.n = copy(z.tail[:], p[len(p)-keep:])
	} else { // edge is all there is
		z.n = copy(z.tail[:], edge[max(len(edge)-keep, 0):])
	}
	return found
}
