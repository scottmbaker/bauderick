package script

import (
	"context"
	"errors"
	"fmt"
	"time"

	"bauderick/internal/session"
)

// connectTimeout bounds how long a script's connect() waits.
const connectTimeout = 15 * time.Second

// TransferFuncs are the parts of a session device that the host supplies,
// because they need more than the session itself. Any may be nil.
type TransferFuncs struct {
	// Send and Receive run a file transfer to completion or until ctx ends.
	// Receive returns the paths of the files written.
	Send    func(ctx context.Context, path, protocol string) error
	Receive func(ctx context.Context, path, protocol string) ([]string, error)
	// Log shows a line written by a script's term.log.
	Log func(text string)
}

// sessionDevice is a Device over a terminal session.
type sessionDevice struct {
	s    *session.Session
	xfer TransferFuncs
}

// NewSessionDevice returns a Device that drives s.
func NewSessionDevice(s *session.Session, xfer TransferFuncs) Device {
	return &sessionDevice{s: s, xfer: xfer}
}

// tapReader is a Reader over a session tap.
type tapReader struct{ *session.Tap }

func (r tapReader) Read(p []byte, timeout time.Duration) (int, error) {
	n, err := r.Tap.Read(p, timeout)
	switch {
	case errors.Is(err, session.ErrTimeout):
		err = ErrTimeout
	case errors.Is(err, session.ErrTapClosed):
		err = errors.New("the session has been closed")
	}
	return n, err
}

// sentTimeout bounds how long an operation waits for bytes that a script
// queued before it: the other side may be holding them up with flow control.
const sentTimeout = 30 * time.Second

func (d *sessionDevice) Send(b []byte) error { return d.s.Send(b) }
func (d *sessionDevice) NewReader() Reader   { return tapReader{d.s.NewTap()} }

// afterSend does something to the connection once everything sent before it
// has been written, so that the order of a script's calls is kept.
func (d *sessionDevice) afterSend(ctx context.Context, f func() error) error {
	if err := d.waitSent(ctx); ctx.Err() != nil {
		return ctx.Err()
	} else if errors.Is(err, session.ErrTimeout) {
		return errors.New("the data sent before this is still waiting; check flow control")
	}
	return f() // which reports a missing connection itself
}

// waitSent is the session's WaitSent, except that it heeds ctx.
func (d *sessionDevice) waitSent(ctx context.Context) error {
	for end := time.Now().Add(sentTimeout); ; {
		err := d.s.WaitSent(50 * time.Millisecond)
		if !errors.Is(err, session.ErrTimeout) || ctx.Err() != nil || time.Now().After(end) {
			return err
		}
	}
}

func (d *sessionDevice) SetDTR(ctx context.Context, on bool) error {
	return d.afterSend(ctx, func() error { return d.s.SetDTR(on) })
}

func (d *sessionDevice) SetRTS(ctx context.Context, on bool) error {
	return d.afterSend(ctx, func() error { return d.s.SetRTS(on) })
}

// SendBreak times the break itself, since the session's own SendBreak
// returns at once and a script expects what it sends next to follow the
// break.
func (d *sessionDevice) SendBreak(ctx context.Context, dur time.Duration) error {
	return d.afterSend(ctx, func() error {
		if err := d.s.SetBreak(true); err != nil {
			return err
		}
		pause(ctx, dur) // the break must end even if the script is stopped
		return d.s.SetBreak(false)
	})
}

func (d *sessionDevice) Signals(context.Context) (cts, dsr, dcd, ri bool, err error) {
	g, err := d.s.ReadSignals()
	return g.CTS, g.DSR, g.DCD, g.RI, err
}

func (d *sessionDevice) SetBaud(ctx context.Context, baud int) error {
	return d.afterSend(ctx, func() error { return d.s.SetBaud(baud) })
}

// Connect starts the connection and waits for the outcome. After a timeout
// or a stop the session is left trying.
func (d *sessionDevice) Connect(ctx context.Context) error {
	if d.s.Status().State == session.Connected {
		return nil
	}
	d.s.Connect()
	deadline := time.Now().Add(connectTimeout)
	for {
		st := d.s.Status()
		switch st.State {
		case session.Connected:
			return nil
		case session.Disconnected:
			if st.Err == "" {
				return errors.New("the connection was closed")
			}
			return errors.New(st.Err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no connection to %s after %v", st.Target, connectTimeout)
		}
		if err := pause(ctx, 10*time.Millisecond); err != nil {
			return err
		}
	}
}

func (d *sessionDevice) Disconnect(ctx context.Context) error {
	// closing drops what is still queued; a held-up line must not prevent it
	d.waitSent(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	d.s.Disconnect()
	return nil
}

func (d *sessionDevice) Connected() bool { return d.s.Status().State == session.Connected }

func (d *sessionDevice) ScreenText() string {
	d.s.Lock()
	defer d.s.Unlock()
	return d.s.Term.Text()
}

func (d *sessionDevice) Log(text string) {
	if d.xfer.Log != nil {
		d.xfer.Log(text)
	}
}

func (d *sessionDevice) SendFile(ctx context.Context, path, protocol string) error {
	if d.xfer.Send == nil {
		return errors.New("sending files is not available")
	}
	return d.xfer.Send(ctx, path, protocol)
}

func (d *sessionDevice) ReceiveFile(ctx context.Context, path, protocol string) ([]string, error) {
	if d.xfer.Receive == nil {
		return nil, errors.New("receiving files is not available")
	}
	return d.xfer.Receive(ctx, path, protocol)
}
