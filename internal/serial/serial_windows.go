package serial

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Port is an open serial port.
type Port struct {
	h    windows.Handle
	name string

	rdMu, wrMu sync.Mutex // one Read and one Write at a time
	rd, wr     transfer

	mu      sync.Mutex // guards everything below
	closed  bool
	users   int // calls using the handle, plus one until Close
	writing bool
	writes  int // calls of Write begun
	drops   int // calls of DiscardOutput
	hold    Hold
	brk     bool
	errs    Errors
	cfg     Config

	// how Read notices a port that has gone although reading it succeeds
	statWorks bool // ClearCommError has worked on this port
	statFails int  // times in a row that it has failed since
	mapped    bool // the system's port map had the port when it was opened
	unmapped  int  // times in a row that it was missing since
	mapCheck  time.Time
}

// transfer is what the kernel reads and writes during an overlapped
// operation. It is part of the Port, and so on the heap, because the kernel
// uses it after the call that starts the operation has returned: a goroutine's
// stack can move in the meantime, and with it anything declared locally.
type transfer struct {
	ov  windows.Overlapped
	n   uint32
	buf []byte
}

const (
	dcbBinary       = 0x0001
	dcbParity       = 0x0002
	dcbOutxCts      = 0x0004
	dcbOutxDsr      = 0x0008
	dcbDtrEnable    = 0x0010
	dcbDtrHandshake = 0x0020
	dcbOutX         = 0x0100
	dcbInX          = 0x0200
	dcbRtsEnable    = 0x1000
	dcbRtsHandshake = 0x2000

	ceRxOver  = 0x0001
	ceOverrun = 0x0002
	ceParity  = 0x0004
	ceFrame   = 0x0008
	ceBreak   = 0x0010

	// ComStat flags that say what holds up sending.
	statCtsHold  = 0x0001
	statDsrHold  = 0x0002
	statXoffHold = 0x0008
	statHeld     = 0x000F // any of the above, or DCD

	// modem status bits, as GetCommModemStatus returns them
	msCtsOn  = 0x0010
	msDsrOn  = 0x0020
	msRingOn = 0x0040
	msRlsdOn = 0x0080 // DCD

	readPollMs = 100

	// maxAborted is how many operations in a row may be aborted by someone
	// other than Close before the port counts as lost.
	maxAborted = 10
	// closeWait is how long Close waits for the driver to give up what is
	// under way.
	closeWait = 2 * time.Second

	// openWait is how long Open keeps trying a port that is in use, and
	// openRetry the pause between attempts. Another program may have the port
	// for a moment only. It has been seen that starting a program with the
	// argument COM8 makes something in Windows open that port for 100 ms.
	openWait  = time.Second
	openRetry = 20 * time.Millisecond
)

// Open opens the named port ("COM7") with the given settings. If the port is in
// use, it keeps trying for up to a second.
func Open(name string, cfg Config) (*Port, error) {
	if err := allowed(); err != nil {
		return nil, err
	}
	cfg.Normalize()
	name = strings.TrimSuffix(strings.TrimSpace(name), ":")
	path := name
	if !strings.HasPrefix(path, `\\`) {
		path = `\\.\` + name // needed from COM10 up, and right for all
	}
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var h windows.Handle
	err = whileInUse(func() (err error) {
		h, err = windows.CreateFile(p16, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
		return err
	})
	if err != nil {
		return nil, openError(name, err)
	}
	p, err := newPort(h, name)
	if err != nil {
		return nil, err
	}
	windows.SetupComm(h, 1<<16, 1<<16) // a request; drivers may refuse it
	if err := p.SetConfig(cfg); err != nil {
		p.Close()
		return nil, err
	}
	// A read returns as soon as any bytes are waiting, or empty after
	// readPollMs. Writes have no time limit, as flow control may hold them up
	// for any length of time; Close ends them.
	to := windows.CommTimeouts{
		ReadIntervalTimeout:        0xffffffff,
		ReadTotalTimeoutMultiplier: 0xffffffff,
		ReadTotalTimeoutConstant:   readPollMs,
	}
	if err := windows.SetCommTimeouts(h, &to); err != nil {
		p.Close()
		return nil, fmt.Errorf("%s: set timeouts: %w", name, err)
	}
	windows.PurgeComm(h, windows.PURGE_RXCLEAR|windows.PURGE_TXCLEAR)
	if names, err := mappedPorts(); err == nil {
		p.mapped = containsFold(names, name)
	}
	p.mapCheck = time.Now()
	return p, nil
}

// whileInUse calls open until it returns something other than that the port is
// in use, or openWait is over, and returns its last result.
func whileInUse(open func() error) error {
	for start := time.Now(); ; time.Sleep(openRetry) {
		if err := open(); !inUse(err) || time.Since(start) >= openWait {
			return err
		}
	}
}

func inUse(err error) bool {
	return err == windows.ERROR_ACCESS_DENIED || err == windows.ERROR_SHARING_VIOLATION
}

func openError(name string, err error) error {
	if inUse(err) {
		return fmt.Errorf("%s is in use by another program", name)
	}
	switch err {
	case windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND:
		return fmt.Errorf("%s does not exist", name)
	case windows.ERROR_SEM_TIMEOUT: // a Bluetooth port whose device is away
		return fmt.Errorf("%s: the device did not answer", name)
	}
	return fmt.Errorf("open %s: %w", name, err)
}

// newPort takes over an overlapped handle, and closes it if that fails.
func newPort(h windows.Handle, name string) (*Port, error) {
	p := &Port{h: h, name: name, users: 1}
	p.rd.buf, p.wr.buf = make([]byte, 64<<10), make([]byte, 16<<10)
	for _, t := range []*transfer{&p.rd, &p.wr} {
		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			p.Close()
			return nil, fmt.Errorf("%s: create event: %w", name, err)
		}
		t.ov.HEvent = ev
	}
	return p, nil
}

// enter announces a use of the handle, which stays open until leave.
func (p *Port) enter() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrClosed
	}
	p.users++
	return nil
}

// leave ends a use of the handle. The last one out closes it.
func (p *Port) leave() {
	p.mu.Lock()
	p.users--
	last := p.users == 0
	p.mu.Unlock()
	if !last {
		return
	}
	windows.CloseHandle(p.h)
	for _, t := range []*transfer{&p.rd, &p.wr} {
		if t.ov.HEvent != 0 {
			windows.CloseHandle(t.ov.HEvent)
		}
	}
}

// Name returns the port name it was opened with.
func (p *Port) Name() string { return p.name }

// Config returns the current settings.
func (p *Port) Config() Config {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

// SetConfig changes the line settings of the open port.
func (p *Port) SetConfig(cfg Config) error {
	cfg.Normalize()
	if err := p.enter(); err != nil {
		return err
	}
	defer p.leave()
	var dcb windows.DCB
	dcb.DCBlength = uint32(unsafe.Sizeof(dcb))
	if err := windows.GetCommState(p.h, &dcb); err != nil {
		return fmt.Errorf("%s: read settings: %w", p.name, err)
	}
	fillDCB(&dcb, cfg, rxQueue(p.h))
	if err := windows.SetCommState(p.h, &dcb); err != nil {
		switch {
		case cfg.StopBits == StopOneHalf && cfg.DataBits != 5:
			return fmt.Errorf("%s does not accept %s: 1.5 stop bits need 5 data bits", p.name, cfg)
		case cfg.StopBits == StopTwo && cfg.DataBits == 5:
			return fmt.Errorf("%s does not accept %s: 5 data bits need 1 or 1.5 stop bits", p.name, cfg)
		}
		return fmt.Errorf("%s does not accept %s: %w", p.name, cfg, err)
	}
	p.mu.Lock()
	p.cfg = cfg
	p.mu.Unlock()
	return nil
}

// fillDCB puts settings into a DCB read from the port. queue is the size of
// the driver's receive buffer, or 0 if that is unknown.
func fillDCB(dcb *windows.DCB, cfg Config, queue uint32) {
	dcb.BaudRate = uint32(cfg.Baud)
	dcb.ByteSize = byte(cfg.DataBits)
	flags := uint32(dcbBinary)
	switch cfg.Parity { // the values are NOPARITY, ODDPARITY, EVENPARITY, MARKPARITY and SPACEPARITY
	case ParityOdd:
		dcb.Parity, flags = 1, flags|dcbParity
	case ParityEven:
		dcb.Parity, flags = 2, flags|dcbParity
	case ParityMark:
		dcb.Parity, flags = 3, flags|dcbParity
	case ParitySpace:
		dcb.Parity, flags = 4, flags|dcbParity
	default:
		dcb.Parity = 0
	}
	switch cfg.StopBits { // ONESTOPBIT, ONE5STOPBITS and TWOSTOPBITS
	case StopOneHalf:
		dcb.StopBits = 1
	case StopTwo:
		dcb.StopBits = 2
	default:
		dcb.StopBits = 0
	}
	if cfg.DTR {
		flags |= dcbDtrEnable
	}
	if cfg.RTS {
		flags |= dcbRtsEnable
	}
	switch cfg.Flow {
	case FlowRTSCTS:
		flags = flags&^dcbRtsEnable | dcbRtsHandshake | dcbOutxCts
	case FlowDSRDTR:
		flags = flags&^dcbDtrEnable | dcbDtrHandshake | dcbOutxDsr
	case FlowXONXOFF:
		flags |= dcbOutX | dcbInX
	}
	dcb.Flags = flags
	dcb.XonChar, dcb.XoffChar = 0x11, 0x13
	// Ask the device to pause when the buffer is three quarters full, and to go
	// on when it is down to one quarter. Limits larger than the buffer would be
	// refused, so if its size is unknown the driver's own stay.
	if queue >= 64 {
		lim := uint16(min(queue/4, 16384))
		dcb.XonLim, dcb.XoffLim = lim, lim
	}
}

func (p *Port) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// run waits for the operation that start begins on t. The count of bytes is
// valid even with an error.
func (p *Port) run(t *transfer, b []byte, start func(windows.Handle, []byte, *uint32, *windows.Overlapped) error) (int, error) {
	t.n = 0
	t.ov = windows.Overlapped{HEvent: t.ov.HEvent}
	err := start(p.h, b, &t.n, &t.ov)
	if err == windows.ERROR_IO_PENDING {
		err = windows.GetOverlappedResult(p.h, &t.ov, &t.n, true)
	}
	return int(t.n), err
}

// ioError words the failure of a read or write. The errors listed are those
// that drivers give once their device has been unplugged.
func (p *Port) ioError(what string, err error) error {
	switch err {
	case windows.ERROR_ACCESS_DENIED, windows.ERROR_BAD_COMMAND, windows.ERROR_GEN_FAILURE, windows.ERROR_DEVICE_REMOVED,
		windows.ERROR_DEVICE_NOT_CONNECTED, windows.ERROR_NO_SUCH_DEVICE, windows.ERROR_DEV_NOT_EXIST, windows.ERROR_FILE_NOT_FOUND,
		windows.ERROR_NOT_READY, windows.ERROR_OPERATION_ABORTED:
		return fmt.Errorf("%s was disconnected (%w)", p.name, err)
	}
	return fmt.Errorf("%s: %s: %w", p.name, what, err)
}

// Read blocks until at least one byte arrives or the port is closed.
func (p *Port) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	p.rdMu.Lock()
	defer p.rdMu.Unlock()
	if err := p.enter(); err != nil {
		return 0, err
	}
	defer p.leave()
	for aborted := 0; ; {
		if p.isClosed() {
			return 0, ErrClosed
		}
		start := time.Now()
		n, err := p.run(&p.rd, p.rd.buf[:min(len(b), len(p.rd.buf))], windows.ReadFile)
		switch {
		case n > 0: // an error, if any, will be back on the next read
			return copy(b, p.rd.buf[:n]), nil
		case p.isClosed():
			return 0, ErrClosed
		case err == windows.ERROR_OPERATION_ABORTED && aborted < maxAborted:
			// not by Close: Windows does this when the thread that began the
			// read ends, which says nothing about the port
			aborted++
			time.Sleep(5 * time.Millisecond)
			continue
		case err != nil:
			return 0, p.ioError("read", err)
		}
		aborted = 0
		if err := p.gone(); err != nil {
			return 0, err
		}
		if time.Since(start) < readPollMs/10*time.Millisecond {
			time.Sleep(5 * time.Millisecond) // the driver ignores the timeout; do not spin
		}
	}
}

// gone is asked after each read that brought nothing. Some drivers go on
// reporting success after their device has been unplugged, so it looks for
// other signs of that, and returns an error if it finds them.
func (p *Port) gone() error {
	err := p.pollErrors()
	p.mu.Lock()
	check := p.mapped && time.Since(p.mapCheck) > time.Second
	p.mu.Unlock()
	missing := false
	if check { // without the lock, as the registry may take a while
		names, err := mappedPorts()
		missing = err == nil && !containsFold(names, p.name)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		p.statWorks, p.statFails = true, 0
	} else if p.statWorks { // else the driver does not support it
		if p.statFails++; p.statFails >= 3 {
			return p.ioError("status", err)
		}
	}
	if check {
		p.mapCheck = time.Now()
		if !missing {
			p.unmapped = 0
		} else if p.unmapped++; p.unmapped >= 2 {
			return fmt.Errorf("%s was disconnected", p.name)
		}
	}
	return nil
}

// Write sends b, blocking until the driver has taken all of it.
func (p *Port) Write(b []byte) (int, error) {
	p.wrMu.Lock()
	defer p.wrMu.Unlock()
	if err := p.enter(); err != nil {
		return 0, err
	}
	defer p.leave()
	p.mu.Lock()
	p.writing = true
	p.writes++
	drops := p.drops
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.writing = false
		p.mu.Unlock()
	}()
	total := 0
	for failed := 0; total < len(b); {
		p.mu.Lock()
		closed, dropped := p.closed, p.drops != drops
		p.mu.Unlock()
		if closed {
			return total, ErrClosed
		}
		if dropped {
			return total, ErrDiscarded
		}
		n, err := p.run(&p.wr, p.wr.buf[:copy(p.wr.buf, b[total:])], windows.WriteFile)
		total += n
		switch {
		case n > 0 && err == nil:
			failed = 0
			continue
		case p.isClosed():
			return total, ErrClosed
		case err != nil && err != windows.ERROR_OPERATION_ABORTED:
			return total, p.ioError("write", err)
		}
		// aborted, or nothing taken without a reason given
		if failed++; failed > maxAborted {
			if err == nil {
				err = errors.New("the driver takes no data")
			}
			return total, p.ioError("write", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return total, nil
}

// DiscardOutput drops what has not been sent yet: the bytes in the driver's
// transmit buffer and those of a Write under way, which returns ErrDiscarded.
func (p *Port) DiscardOutput() error {
	if err := p.enter(); err != nil {
		return err
	}
	defer p.leave()
	p.mu.Lock()
	p.drops++
	write := p.writes
	p.mu.Unlock()
	err := windows.PurgeComm(p.h, windows.PURGE_TXABORT|windows.PURGE_TXCLEAR)
	// The Write may have been between two operations just then, so cancel until
	// it has ended. A later one is left alone.
	for end := time.Now().Add(closeWait); time.Now().Before(end); time.Sleep(time.Millisecond) {
		p.mu.Lock()
		busy := p.writing && p.writes == write && !p.closed
		if busy {
			windows.CancelIoEx(p.h, &p.wr.ov)
		}
		p.mu.Unlock()
		if !busy {
			break
		}
	}
	return err
}

// Held tells what holds up sending, as of the last call of Signals.
func (p *Port) Held() Hold {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hold
}

// Close closes the port, unblocking any Read or Write, and returns once
// Windows will let it be opened again. If the driver does not give up what is
// under way in time, the port closes when it does.
func (p *Port) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	brk, writing := p.brk, p.writing
	p.mu.Unlock()
	if brk {
		windows.ClearCommBreak(p.h)
	}
	// A call may have passed its check of closed without having begun its
	// operation yet, so cancel until all have left.
	for end := time.Now().Add(closeWait); ; time.Sleep(time.Millisecond) {
		windows.CancelIoEx(p.h, nil)
		p.mu.Lock()
		users := p.users
		p.mu.Unlock()
		if users == 1 || time.Now().After(end) {
			break
		}
	}
	// Drop output that flow control holds up, which some drivers would wait
	// for when the handle closes. Other output is left to go out.
	var flags uint32
	var cs windows.ComStat
	if writing || windows.ClearCommError(p.h, &flags, &cs) == nil && cs.Flags&statHeld != 0 && cs.CBOutQue > 0 {
		windows.PurgeComm(p.h, windows.PURGE_TXABORT|windows.PURGE_TXCLEAR)
	}
	p.leave()
	return nil
}

func (p *Port) escape(f uint32) error {
	if err := p.enter(); err != nil {
		return err
	}
	defer p.leave()
	return windows.EscapeCommFunction(p.h, f)
}

// SetDTR raises or lowers DTR.
func (p *Port) SetDTR(on bool) error {
	if p.Config().Flow == FlowDSRDTR { // Windows calls this an error too
		return errors.New("DTR is controlled by the DSR/DTR flow control")
	}
	if on {
		return p.escape(windows.SETDTR)
	}
	return p.escape(windows.CLRDTR)
}

// SetRTS raises or lowers RTS.
func (p *Port) SetRTS(on bool) error {
	if p.Config().Flow == FlowRTSCTS {
		return errors.New("RTS is controlled by the RTS/CTS flow control")
	}
	if on {
		return p.escape(windows.SETRTS)
	}
	return p.escape(windows.CLRRTS)
}

// SetBreak starts or ends a break condition on the transmit line.
func (p *Port) SetBreak(on bool) error {
	if err := p.enter(); err != nil {
		return err
	}
	defer p.leave()
	f := windows.ClearCommBreak
	if on {
		f = windows.SetCommBreak
	}
	if err := f(p.h); err != nil {
		return err
	}
	p.mu.Lock()
	p.brk = on
	p.mu.Unlock()
	return nil
}

// Signals reads the modem status inputs. It also collects line errors,
// which TakeErrors returns.
func (p *Port) Signals() (Signals, error) {
	if err := p.enter(); err != nil {
		return Signals{}, err
	}
	defer p.leave()
	p.pollErrors()
	var st uint32
	if err := windows.GetCommModemStatus(p.h, &st); err != nil {
		return Signals{}, err
	}
	return Signals{
		CTS: st&msCtsOn != 0, DSR: st&msDsrOn != 0,
		DCD: st&msRlsdOn != 0, RI: st&msRingOn != 0,
	}, nil
}

// pollErrors fetches and clears the driver's line error flags. The caller
// must have entered.
func (p *Port) pollErrors() error {
	var flags uint32
	var cs windows.ComStat
	if err := windows.ClearCommError(p.h, &flags, &cs); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.errs.Add(countErrors(flags))
	p.hold = holdOf(&cs)
	return nil
}

func holdOf(cs *windows.ComStat) Hold {
	return Hold{
		CTS: cs.Flags&statCtsHold != 0, DSR: cs.Flags&statDsrHold != 0, XOFF: cs.Flags&statXoffHold != 0,
		Queued: int(cs.CBOutQue),
	}
}

func countErrors(flags uint32) (e Errors) {
	bit := func(f uint32) uint32 {
		if flags&f != 0 {
			return 1
		}
		return 0
	}
	return Errors{Framing: bit(ceFrame), Parity: bit(ceParity), Overrun: bit(ceOverrun), Break: bit(ceBreak), Overflow: bit(ceRxOver)}
}

// TakeErrors returns the line errors seen since the last call. Windows
// reports that an error happened between polls, not how many, so each
// count is the number of polls that saw the error.
func (p *Port) TakeErrors() Errors {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.errs
	p.errs = Errors{}
	return e
}

var procGetCommProperties = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCommProperties")

// commProp is the COMMPROP structure.
type commProp struct {
	PacketLength, PacketVersion      uint16
	ServiceMask, Reserved1           uint32
	MaxTxQueue, MaxRxQueue           uint32
	MaxBaud, ProvSubType             uint32
	ProvCapabilities, SettableParams uint32
	SettableBaud                     uint32
	SettableData, SettableStopParity uint16
	CurrentTxQueue, CurrentRxQueue   uint32
	ProvSpec1, ProvSpec2             uint32
	ProvChar                         [1]uint16
}

// rxQueue is the size of the driver's receive buffer, or 0 if it does not say.
func rxQueue(h windows.Handle) uint32 {
	cp := new(commProp)
	if r, _, _ := procGetCommProperties.Call(uintptr(h), uintptr(unsafe.Pointer(cp))); r == 0 {
		return 0
	}
	return cp.CurrentRxQueue
}

// mappedPorts lists every port the system has now, whatever its device class.
func mappedPorts() ([]string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DEVICEMAP\SERIALCOMM`, registry.QUERY_VALUE)
	if err == registry.ErrNotExist {
		return nil, nil // there has been no port since Windows started
	}
	if err != nil {
		return nil, err
	}
	defer k.Close()
	values, err := k.ReadValueNames(0)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range values {
		if v, _, err := k.GetStringValue(n); err == nil && v != "" {
			names = append(names, v)
		}
	}
	return names, nil
}

func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, s) })
}

// List returns the serial ports present on the system.
func List() ([]PortInfo, error) {
	names, err := mappedPorts()
	if err != nil {
		return nil, err
	}
	var out []PortInfo
	byName := map[string]int{} // index in out, by name in capitals
	for _, n := range names {
		if _, ok := byName[strings.ToUpper(n)]; !ok {
			byName[strings.ToUpper(n)] = len(out)
			out = append(out, PortInfo{Name: n})
		}
	}
	// friendly names and hardware ids from the device manager
	for _, class := range []windows.GUID{guidPorts, guidModem} {
		set, err := windows.SetupDiGetClassDevsEx(&class, "", 0, windows.DIGCF_PRESENT, 0, "")
		if err != nil {
			continue
		}
		for i := 0; ; i++ {
			dev, err := set.EnumDeviceInfo(i)
			if err != nil {
				break
			}
			key, err := set.OpenDevRegKey(dev, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DEV, windows.KEY_QUERY_VALUE)
			if err != nil {
				continue
			}
			rk := registry.Key(key)
			name, _, err := rk.GetStringValue("PortName")
			rk.Close()
			if err != nil {
				continue
			}
			at, ok := byName[strings.ToUpper(name)]
			if !ok {
				continue // present in the device tree but not usable now, or not serial
			}
			pi := &out[at]
			if v, err := set.DeviceRegistryProperty(dev, windows.SPDRP_FRIENDLYNAME); err == nil {
				if s, ok := v.(string); ok {
					pi.Description = s
				}
			}
			if v, err := set.DeviceRegistryProperty(dev, windows.SPDRP_HARDWAREID); err == nil {
				switch s := v.(type) {
				case []string:
					if len(s) > 0 {
						pi.HardwareID = s[0]
					}
				case string:
					pi.HardwareID = s
				}
			}
		}
		set.Close()
	}
	sortPorts(out)
	return out, nil
}

var (
	guidPorts = windows.GUID{Data1: 0x4d36e978, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}}
	guidModem = windows.GUID{Data1: 0x4d36e96d, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}}
)
