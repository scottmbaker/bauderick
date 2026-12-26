package serial

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Port is an open serial port.
type Port struct {
	f      *os.File
	fd     int
	name   string
	mu     sync.Mutex
	closed bool
	writes int // calls of Write under way
	cfg    Config
}

// Open opens the named port ("/dev/ttyUSB0") with the given settings.
func Open(name string, cfg Config) (*Port, error) {
	if err := allowed(); err != nil {
		return nil, err
	}
	fd, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	p := &Port{fd: fd, name: name}
	if err := p.SetConfig(cfg); err != nil {
		unix.Close(fd)
		return nil, err
	}
	// the descriptor stays non-blocking, so that Close unblocks a Read
	p.f = os.NewFile(uintptr(fd), name)
	return p, nil
}

// Name returns the port name it was opened with.
func (p *Port) Name() string { return p.name }

// Config returns the current settings.
func (p *Port) Config() Config {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

// SetConfig changes the line settings of the open port. Linux has no DSR/DTR
// flow control and no setting for 1.5 stop bits, so those are refused.
func (p *Port) SetConfig(cfg Config) error {
	cfg.Normalize()
	if p.isClosed() {
		return ErrClosed
	}
	if cfg.Flow == FlowDSRDTR {
		return fmt.Errorf("%s does not accept %s: Linux has no DSR/DTR flow control", p.name, cfg)
	}
	if cfg.StopBits == StopOneHalf {
		return fmt.Errorf("%s does not accept %s: Linux has no setting for 1.5 stop bits", p.name, cfg)
	}
	t, err := unix.IoctlGetTermios(p.fd, unix.TCGETS2)
	if err != nil {
		return fmt.Errorf("%s: read settings: %w", p.name, err)
	}
	t.Iflag, t.Oflag, t.Lflag = 0, 0, 0
	t.Cflag = unix.CREAD | unix.CLOCAL | unix.BOTHER
	t.Ispeed, t.Ospeed = uint32(cfg.Baud), uint32(cfg.Baud)
	t.Cflag |= map[int]uint32{5: unix.CS5, 6: unix.CS6, 7: unix.CS7, 8: unix.CS8}[cfg.DataBits]
	switch cfg.Parity {
	case ParityOdd:
		t.Cflag |= unix.PARENB | unix.PARODD
	case ParityEven:
		t.Cflag |= unix.PARENB
	case ParityMark:
		t.Cflag |= unix.PARENB | unix.PARODD | unix.CMSPAR
	case ParitySpace:
		t.Cflag |= unix.PARENB | unix.CMSPAR
	}
	if cfg.StopBits == StopTwo {
		t.Cflag |= unix.CSTOPB
	}
	switch cfg.Flow {
	case FlowRTSCTS:
		t.Cflag |= unix.CRTSCTS
	case FlowXONXOFF:
		t.Iflag |= unix.IXON | unix.IXOFF
	}
	t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(p.fd, unix.TCSETS2, t); err != nil {
		return fmt.Errorf("%s does not accept %s: %w", p.name, cfg, err)
	}
	p.setBit(unix.TIOCM_DTR, cfg.DTR)
	if cfg.Flow != FlowRTSCTS {
		p.setBit(unix.TIOCM_RTS, cfg.RTS)
	}
	p.mu.Lock()
	p.cfg = cfg
	p.mu.Unlock()
	return nil
}

func (p *Port) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *Port) setBit(bit int, on bool) error {
	if p.isClosed() {
		return ErrClosed
	}
	req := uint(unix.TIOCMBIC)
	if on {
		req = unix.TIOCMBIS
	}
	return unix.IoctlSetPointerInt(p.fd, req, bit)
}

// Read blocks until at least one byte arrives or the port is closed.
func (p *Port) Read(b []byte) (int, error) {
	n, err := p.f.Read(b)
	if errors.Is(err, os.ErrClosed) {
		err = ErrClosed
	}
	return n, err
}

// Write sends b.
func (p *Port) Write(b []byte) (int, error) {
	p.mu.Lock()
	p.writes++
	p.mu.Unlock()
	n, err := p.f.Write(b)
	p.mu.Lock()
	p.writes--
	p.mu.Unlock()
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded): // set by DiscardOutput
		p.f.SetWriteDeadline(time.Time{})
		err = ErrDiscarded
	case errors.Is(err, os.ErrClosed):
		err = ErrClosed
	}
	return n, err
}

// DiscardOutput drops what has not been sent yet: the bytes in the driver's
// transmit buffer and those of a Write under way, which returns ErrDiscarded.
func (p *Port) DiscardOutput() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrClosed
	}
	if p.writes > 0 {
		p.f.SetWriteDeadline(time.Now())
	}
	return unix.IoctlSetInt(p.fd, unix.TCFLSH, unix.TCOFLUSH)
}

// Held tells what holds up sending. Linux does not say why.
func (p *Port) Held() Hold {
	if p.isClosed() {
		return Hold{}
	}
	n, _ := unix.IoctlGetInt(p.fd, unix.TIOCOUTQ)
	return Hold{Queued: n}
}

// Close closes the port.
func (p *Port) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	return p.f.Close()
}

// SetDTR raises or lowers DTR.
func (p *Port) SetDTR(on bool) error { return p.setBit(unix.TIOCM_DTR, on) }

// SetRTS raises or lowers RTS.
func (p *Port) SetRTS(on bool) error {
	if p.Config().Flow == FlowRTSCTS {
		return errors.New("RTS is controlled by the RTS/CTS flow control")
	}
	return p.setBit(unix.TIOCM_RTS, on)
}

// SetBreak starts or ends a break condition on the transmit line.
func (p *Port) SetBreak(on bool) error {
	if p.isClosed() {
		return ErrClosed
	}
	req := uint(unix.TIOCCBRK)
	if on {
		req = unix.TIOCSBRK
	}
	return unix.IoctlSetInt(p.fd, req, 0)
}

// Signals reads the modem status inputs.
func (p *Port) Signals() (Signals, error) {
	if p.isClosed() {
		return Signals{}, ErrClosed
	}
	st, err := unix.IoctlGetInt(p.fd, unix.TIOCMGET)
	if err != nil {
		return Signals{}, err
	}
	return Signals{
		CTS: st&unix.TIOCM_CTS != 0, DSR: st&unix.TIOCM_DSR != 0,
		DCD: st&unix.TIOCM_CAR != 0, RI: st&unix.TIOCM_RNG != 0,
	}, nil
}

// TakeErrors returns the line errors seen since the last call. Linux does
// not report them through this interface, so the counts are always zero.
func (p *Port) TakeErrors() Errors { return Errors{} }

// List returns the serial ports present on the system.
func List() ([]PortInfo, error) {
	var out []PortInfo
	for _, pat := range []string{"/dev/ttyUSB*", "/dev/ttyACM*", "/dev/ttyS*", "/dev/ttyAMA*", "/dev/rfcomm*"} {
		m, _ := filepath.Glob(pat)
		for _, n := range m {
			out = append(out, PortInfo{Name: n})
		}
	}
	sortPorts(out)
	return out, nil
}
