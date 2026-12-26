// Package conn is what a session talks through: a serial port, a TCP
// socket, a Telnet host, or the built-in demo device.
package conn

import (
	"errors"
	"io"
	"net"
	"strconv"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/serial"
)

// Conn is an open connection.
type Conn interface {
	io.ReadWriteCloser
	// String describes the far end, such as "COM7" or "host:23".
	String() string
}

// LineControl is implemented by connections that have serial control lines.
type LineControl interface {
	SetDTR(on bool) error
	SetRTS(on bool) error
	SetBreak(on bool) error
	Signals() (serial.Signals, error)
	TakeErrors() serial.Errors
	SetConfig(serial.Config) error
}

// Resizer is implemented by connections that tell the far end the
// terminal's size.
type Resizer interface {
	SetSize(cols, rows int)
}

// Discarder is implemented by connections that can take back what they have
// been given but not sent. A Write under way then returns ErrDiscarded.
type Discarder interface {
	DiscardOutput() error
}

// Holder is implemented by connections that may know why nothing is sent.
type Holder interface {
	Held() serial.Hold
}

// Open connects as the profile describes. termType, cols and rows are
// what a Telnet host is told about the terminal.
func Open(p *profile.Profile, termType string, cols, rows int) (Conn, error) {
	switch p.Type {
	case profile.TypeDemo:
		return newDemo(p.Serial.DTR, p.Serial.RTS), nil
	case profile.TypeTCP, profile.TypeTelnet:
		if p.Host == "" {
			return nil, errors.New("the session has no host name")
		}
		addr := net.JoinHostPort(p.Host, strconv.Itoa(p.TCPPort))
		c, err := net.DialTimeout("tcp", addr, 10*time.Second)
		if err != nil {
			return nil, err
		}
		if tc, ok := c.(*net.TCPConn); ok {
			tc.SetNoDelay(true)
			tc.SetKeepAlive(true)
		}
		if p.Type == profile.TypeTelnet {
			return newTelnet(c, addr, termType, cols, rows), nil
		}
		return &tcpConn{Conn: c, addr: addr}, nil
	}
	if p.Port == "" {
		return nil, errors.New("the session has no port selected")
	}
	sp, err := serial.Open(p.Port, p.Serial)
	if err != nil {
		return nil, err
	}
	return &serialConn{sp}, nil
}

type serialConn struct{ *serial.Port }

func (s *serialConn) String() string { return s.Name() }

type tcpConn struct {
	net.Conn
	addr string
}

func (t *tcpConn) String() string { return t.addr }

// ErrClosed is returned by a connection that has been closed.
var ErrClosed = errors.New("connection closed")

// ErrDiscarded is returned by a Write that DiscardOutput has cut short.
var ErrDiscarded = serial.ErrDiscarded
