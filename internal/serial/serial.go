// Package serial opens and controls serial ports: configuration, modem
// control lines, break, line error counts and port enumeration.
package serial

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Parity is the parity setting.
type Parity string

const (
	ParityNone  Parity = "none"
	ParityOdd   Parity = "odd"
	ParityEven  Parity = "even"
	ParityMark  Parity = "mark"
	ParitySpace Parity = "space"
)

// Parities lists the parity settings in menu order.
func Parities() []string {
	return texts(ParityNone, ParityOdd, ParityEven, ParityMark, ParitySpace)
}

// Flow is the flow control method.
type Flow string

const (
	FlowNone    Flow = "none"
	FlowRTSCTS  Flow = "rts/cts"
	FlowXONXOFF Flow = "xon/xoff"
	FlowDSRDTR  Flow = "dsr/dtr"
)

// Flows lists the flow control methods in menu order.
func Flows() []string { return texts(FlowNone, FlowRTSCTS, FlowXONXOFF, FlowDSRDTR) }

// The stop bit settings.
const (
	StopOne     = "1"
	StopOneHalf = "1.5"
	StopTwo     = "2"
)

// StopBitsList lists the stop bit settings in menu order.
func StopBitsList() []string { return []string{StopOne, StopOneHalf, StopTwo} }

func texts[T ~string](values ...T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}

// CommonBauds are the rates offered in menus; any rate may be typed.
var CommonBauds = []int{110, 300, 600, 1200, 2400, 4800, 9600, 14400, 19200, 28800, 31250, 38400,
	57600, 74880, 115200, 230400, 250000, 460800, 500000, 921600, 1000000, 1500000, 2000000, 3000000}

// Config is a port's line settings.
type Config struct {
	Baud     int    `json:"baud"`
	DataBits int    `json:"data_bits"` // 5 to 8
	Parity   Parity `json:"parity"`
	StopBits string `json:"stop_bits"` // StopOne, StopOneHalf or StopTwo
	Flow     Flow   `json:"flow"`
	DTR      bool   `json:"dtr"` // state of DTR on open (unless flow control drives it)
	RTS      bool   `json:"rts"` // state of RTS on open (unless flow control drives it)
}

const maxBaud = 1 << 30 // more than any port can do, and fits every use of it

// DefaultConfig is 115200 8N1 with no flow control and DTR and RTS raised.
func DefaultConfig() Config {
	return Config{Baud: 115200, DataBits: 8, Parity: ParityNone, StopBits: StopOne, Flow: FlowNone, DTR: true, RTS: true}
}

// Normalize fills in missing or invalid fields with defaults.
func (c *Config) Normalize() {
	if c.Baud <= 0 || c.Baud > maxBaud {
		c.Baud = 115200
	}
	if c.DataBits < 5 || c.DataBits > 8 {
		c.DataBits = 8
	}
	switch c.Parity {
	case ParityNone, ParityOdd, ParityEven, ParityMark, ParitySpace:
	default:
		c.Parity = ParityNone
	}
	switch c.StopBits {
	case StopOne, StopOneHalf, StopTwo:
	default:
		c.StopBits = StopOne
	}
	switch c.Flow {
	case FlowNone, FlowRTSCTS, FlowXONXOFF, FlowDSRDTR:
	default:
		c.Flow = FlowNone
	}
}

// String is the short form shown in the status bar, such as "115200 8N1".
func (c Config) String() string {
	p := "N"
	if c.Parity != "" && c.Parity != ParityNone {
		p = strings.ToUpper(string(c.Parity[:1]))
	}
	s := fmt.Sprintf("%d %d%s%s", c.Baud, c.DataBits, p, c.StopBits)
	switch c.Flow {
	case FlowRTSCTS:
		s += " RTS/CTS"
	case FlowXONXOFF:
		s += " XON/XOFF"
	case FlowDSRDTR:
		s += " DSR/DTR"
	}
	return s
}

// Signals are the modem status inputs.
type Signals struct {
	CTS, DSR, DCD, RI bool
}

// Errors counts line errors seen since the last call to TakeErrors.
type Errors struct {
	Framing, Parity, Overrun, Break, Overflow uint32
}

// Add accumulates e2 into e.
func (e *Errors) Add(e2 Errors) {
	e.Framing += e2.Framing
	e.Parity += e2.Parity
	e.Overrun += e2.Overrun
	e.Break += e2.Break
	e.Overflow += e2.Overflow
}

// Total is the sum of all error counts.
func (e Errors) Total() uint32 { return e.Framing + e.Parity + e.Overrun + e.Break + e.Overflow }

// PortInfo describes a serial port on the system.
type PortInfo struct {
	Name        string // "COM7", "/dev/ttyUSB0"
	Description string // friendly name, if known
	HardwareID  string // such as "USB\VID_0403&PID_6001", if known
}

// Label is the name with its description, for lists.
func (p PortInfo) Label() string {
	d := p.Description
	// Windows friendly names end in "(COMn)", which only repeats the name
	if i := strings.LastIndex(d, " ("+p.Name+")"); i >= 0 {
		d = d[:i]
	}
	if d == "" {
		return p.Name
	}
	return p.Name + " - " + d
}

// Hold says what keeps the driver from sending the bytes it has, as far as it
// knows.
type Hold struct {
	CTS, DSR, XOFF bool // waiting for CTS or DSR, or an XOFF was received
	Queued         int  // bytes in the driver's transmit buffer
}

// ErrDiscarded is returned by a Write that DiscardOutput has cut short.
var ErrDiscarded = errors.New("the unsent data was discarded")

// ErrClosed is returned by operations on a closed port.
var ErrClosed = errors.New("port closed")

// NoSerialEnv is the environment variable that, when set to anything, keeps
// every serial port closed. Tests and automated runs set it so that they cannot
// reach equipment that happens to be attached.
const NoSerialEnv = "BAUDERICK_NO_SERIAL"

// ErrDisabled is returned by Open while NoSerialEnv is set.
var ErrDisabled = errors.New("serial ports are disabled by " + NoSerialEnv)

// allowed is asked by Open before it touches a device.
func allowed() error {
	if os.Getenv(NoSerialEnv) != "" {
		return ErrDisabled
	}
	return nil
}

// sortPorts orders ports by name, with numbered names in numeric order.
func sortPorts(ps []PortInfo) {
	key := func(s string) (string, int) {
		i := len(s)
		for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
			i--
		}
		n, _ := strconv.Atoi(s[i:])
		return s[:i], n
	}
	sort.Slice(ps, func(a, b int) bool {
		pa, na := key(ps[a].Name)
		pb, nb := key(ps[b].Name)
		if pa != pb {
			return pa < pb
		}
		return na < nb
	})
}
