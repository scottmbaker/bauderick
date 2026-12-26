// Package script runs user scripts against a terminal session. Scripts are
// written in Starlark, a Python dialect, with the options that make it read
// like an ordinary Python file turned on: while loops, recursion, sets,
// control flow at top level and reassignment of globals.
//
// A script reaches the outside world only through the Device it runs
// against. It has no file, network or system access of its own, apart from
// the paths it hands to the device's file transfer methods.
package script

import (
	"context"
	"errors"
	"time"
)

// ErrTimeout is returned by Reader.Read when nothing arrived in time.
var ErrTimeout = errors.New("timeout")

// Device is the session a script drives. Methods are called from the
// goroutine running the script or from a helper goroutine, one at a time,
// except that a call abandoned by Runner.Stop may still be finishing when
// the next script starts. Those that take a context may block, and must end
// promptly, without doing what they have not yet done, when it is cancelled.
type Device interface {
	// Send queues bytes for transmission exactly as given.
	Send(b []byte) error
	// NewReader starts capturing received bytes.
	NewReader() Reader
	SetDTR(ctx context.Context, on bool) error
	SetRTS(ctx context.Context, on bool) error
	// SendBreak holds a break condition for d and returns when it ends.
	SendBreak(ctx context.Context, d time.Duration) error
	// Signals reads the input lines as they are at the time of the call. The
	// far end may take a moment to answer a line that the script has just set.
	Signals(ctx context.Context) (cts, dsr, dcd, ri bool, err error)
	SetBaud(ctx context.Context, baud int) error
	// Connect blocks until connected or failed.
	Connect(ctx context.Context) error
	Disconnect(ctx context.Context) error
	Connected() bool
	// ScreenText is the text now on the screen, one line per row.
	ScreenText() string
	// Log shows a note from the script to the user.
	Log(text string)
	// SendFile and ReceiveFile run a file transfer to completion, giving up
	// promptly when ctx is cancelled. ReceiveFile returns the paths of the files
	// written, which are not always the one asked for.
	SendFile(ctx context.Context, path, protocol string) error
	ReceiveFile(ctx context.Context, path, protocol string) ([]string, error)
}

// Reader is a capture of the bytes a Device receives.
type Reader interface {
	// Read blocks up to timeout for the first byte and returns ErrTimeout if
	// nothing arrived. A timeout of zero returns only what is waiting.
	Read(p []byte, timeout time.Duration) (int, error)
	// Flush discards bytes that have arrived but not been read.
	Flush()
	// Close stops the capture.
	Close()
}
