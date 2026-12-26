package conn

import (
	"net"
	"sync"
	"time"
)

// Telnet command and option codes.
const (
	tnIAC  = 255
	tnDONT = 254
	tnDO   = 253
	tnWONT = 252
	tnWILL = 251
	tnSB   = 250
	tnSE   = 240

	optBinary = 0
	optEcho   = 1
	optSGA    = 3
	optTType  = 24
	optNAWS   = 31
)

// optState is the state of an option on one side. Only changes are answered,
// as RFC 854 asks, or two programs could acknowledge each other for ever.
type optState byte

const (
	optNo optState = iota
	optAsked
	optYes
)

// Where Read is in the incoming stream.
const (
	inData   = iota
	inIAC    // after IAC
	inOption // after IAC and DO, DONT, WILL or WONT
	inSub    // in the data of a subnegotiation
	inSubIAC // after IAC in the data of a subnegotiation
)

// maxSub is the most that is kept of a subnegotiation.
const maxSub = 256

// maxCmds is about how many bytes of commands may wait for a host that takes
// no data. Later ones are dropped.
const maxCmds = 64 << 10

// telnet strips and answers Telnet negotiation on a TCP connection.
type telnet struct {
	c        net.Conn
	addr     string
	termType string

	wmu      sync.Mutex    // held while writing, which may take long; not taken by Read; guards the next three
	owed     bool          // the last byte sent was a CR, whose NUL was not sent
	settle   *time.Timer   // sends that NUL if nothing else does
	nulDelay time.Duration // see Write

	mu         sync.Mutex // guards what follows
	cols, rows int
	us, him    [256]optState // the options in effect here and at the host
	cmds       []byte        // commands to be sent
	sizeDue    bool          // the size is to be sent after cmds
	flushing   bool          // a flush that will send these has been started

	// read state
	raw   [4096]byte
	state int  // inData and so on
	cmd   byte // the DO, DONT, WILL or WONT whose option is awaited
	sb    []byte
	cr    bool // the last byte of data was a CR, which a NUL may follow
}

func newTelnet(c net.Conn, addr, termType string, cols, rows int) *telnet {
	t := &telnet{c: c, addr: addr, termType: termType, cols: cols, rows: rows, nulDelay: 20 * time.Millisecond}
	// offer what a terminal usually does; the host may refuse
	t.us[optTType], t.us[optNAWS], t.us[optSGA], t.him[optSGA] = optAsked, optAsked, optAsked, optAsked
	t.send(tnIAC, tnWILL, optTType, tnIAC, tnWILL, optNAWS, tnIAC, tnDO, optSGA, tnIAC, tnWILL, optSGA)
	return t
}

func (t *telnet) String() string { return t.addr }

func (t *telnet) Close() error { return t.c.Close() }

// send sends a command, without waiting for a host that takes no data.
func (t *telnet) send(b ...byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.queue(b...)
}

// queue is send for a caller that holds mu.
func (t *telnet) queue(b ...byte) {
	if len(t.cmds) < maxCmds {
		t.cmds = append(t.cmds, b...)
	}
	t.startFlush()
}

// startFlush has the commands sent in the background. The caller holds mu.
func (t *telnet) startFlush() {
	if !t.flushing {
		t.flushing = true
		go t.flush()
	}
}

func (t *telnet) flush() {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if b, _ := t.commands(); len(b) > 0 { // else a Write has sent them
		t.c.Write(b)
	}
}

// commands takes the commands to be sent, with the NUL that is owed, if any,
// before them. binary is whether binary transmission is in effect after them.
// The caller holds wmu.
func (t *telnet) commands() (b []byte, binary bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b = t.cmds
	if t.sizeDue && t.us[optNAWS] == optYes {
		b = append(b, sizeCommand(t.cols, t.rows)...)
	}
	t.cmds, t.sizeDue, t.flushing = nil, false, false
	if t.owed && len(b) > 0 {
		t.owed = false
		b = append([]byte{0}, b...)
	}
	return b, t.us[optBinary] == optYes
}

// sendNUL sends the NUL of a CR that nothing has followed.
func (t *telnet) sendNUL() {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if t.owed {
		t.owed = false
		t.c.Write([]byte{0})
	}
}

// Write sends data, doubling any IAC byte. Unless binary transmission was
// agreed, RFC 854 wants an LF or a NUL after each CR: CR LF goes out as it is,
// and a CR with anything else after it as CR NUL. A CR at the end of p is sent
// at once. Its NUL is sent before the next byte unless that is an LF, or by
// itself after nulDelay.
func (t *telnet) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	cmds, binary := t.commands()
	out := make([]byte, 0, len(cmds)+len(p)+8)
	out = append(out, cmds...)
	cr := t.owed
	for _, b := range p {
		if cr && b != '\n' {
			out = append(out, 0)
		}
		out = append(out, b)
		if b == tnIAC {
			out = append(out, tnIAC)
		}
		cr = b == '\r' && !binary
	}
	t.owed = cr
	if t.settle != nil {
		t.settle.Stop()
	}
	if cr {
		t.settle = time.AfterFunc(t.nulDelay, t.sendNUL)
	}
	if _, err := t.c.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// SetSize reports a new window size to the host, without waiting for a host
// that takes no data.
func (t *telnet) SetSize(cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cols, t.rows = cols, rows
	if t.us[optNAWS] == optYes {
		t.sizeDue = true
		t.startFlush()
	}
}

func sizeCommand(cols, rows int) []byte {
	msg := []byte{tnIAC, tnSB, optNAWS}
	for _, v := range []byte{byte(cols >> 8), byte(cols), byte(rows >> 8), byte(rows)} {
		if v == tnIAC {
			msg = append(msg, tnIAC)
		}
		msg = append(msg, v)
	}
	return append(msg, tnIAC, tnSE)
}

// Read returns data with the Telnet commands removed and answered.
func (t *telnet) Read(p []byte) (int, error) {
	for {
		n, err := t.c.Read(t.raw[:min(len(p), len(t.raw))])
		out := 0
		for _, b := range t.raw[:n] {
			switch t.state {
			case inData:
				if b == tnIAC {
					t.state = inIAC
					continue
				}
				cr := t.cr
				t.cr = b == '\r' && t.him[optBinary] != optYes // only this goroutine changes him
				if b != 0 || !cr {
					p[out] = b
					out++
				}
			case inIAC:
				switch b {
				case tnIAC:
					p[out] = b
					out++
					t.state, t.cr = inData, false
				case tnDO, tnDONT, tnWILL, tnWONT:
					t.cmd, t.state = b, inOption
				case tnSB:
					t.sb, t.state = t.sb[:0], inSub
				default:
					t.state = inData
				}
			case inOption:
				t.negotiate(t.cmd, b)
				t.state = inData
			case inSub:
				if b == tnIAC {
					t.state = inSubIAC
				} else if len(t.sb) < maxSub {
					t.sb = append(t.sb, b)
				}
			case inSubIAC:
				if b == tnSE {
					t.subneg(t.sb)
					t.state = inData
				} else {
					if len(t.sb) < maxSub {
						t.sb = append(t.sb, b)
					}
					t.state = inSub
				}
			}
		}
		if out > 0 || err != nil {
			return out, err
		}
	}
}

func (t *telnet) negotiate(cmd, opt byte) {
	side, yes, no := &t.us, byte(tnWILL), byte(tnWONT)
	able := opt == optNAWS || opt == optTType || opt == optSGA || opt == optBinary
	if cmd == tnWILL || cmd == tnWONT {
		side, yes, no = &t.him, tnDO, tnDONT
		able = opt == optEcho || opt == optSGA || opt == optBinary
	}
	on := cmd == tnDO || cmd == tnWILL
	t.mu.Lock()
	defer t.mu.Unlock()
	was := side[opt]
	if on && able {
		side[opt] = optYes
	} else {
		side[opt] = optNo
	}
	switch {
	case on && !able, !on && was == optYes:
		t.queue(tnIAC, no, opt)
	case on && was == optNo:
		t.queue(tnIAC, yes, opt)
	}
	if cmd == tnDO && opt == optNAWS && was != optYes {
		t.sizeDue = true
		t.startFlush()
	}
}

func (t *telnet) subneg(b []byte) {
	if len(b) >= 2 && b[0] == optTType && b[1] == 1 { // SEND
		msg := append([]byte{tnIAC, tnSB, optTType, 0}, t.termType...)
		t.send(append(msg, tnIAC, tnSE)...)
	}
}
