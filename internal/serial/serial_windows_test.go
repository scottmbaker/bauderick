package serial

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var pipes atomic.Int32

// pipePort is a Port on one end of a named pipe, which does overlapped I/O
// like a serial port but has no line settings, and the pipe's other end.
func pipePort(t testing.TB) (*Port, *os.File) {
	t.Helper()
	name := fmt.Sprintf(`\\.\pipe\bauderick-test-%d-%d`, os.Getpid(), pipes.Add(1))
	p16, _ := windows.UTF16PtrFromString(name)
	h, err := windows.CreateNamedPipe(p16, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED, windows.PIPE_TYPE_BYTE, 1, 4096, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	far, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPort(h, "PIPE")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(); far.Close() })
	return p, far
}

// growStack makes the goroutine's stack move.
func growStack(n int) byte {
	var pad [512]byte
	if n > 0 {
		pad[n%len(pad)] = growStack(n - 1)
	}
	return pad[0]
}

// TestPortData passes data both ways at once while stacks move and memory is
// collected, neither of which may disturb an operation that is under way.
func TestPortData(t *testing.T) {
	p, far := pipePort(t)
	data := make([]byte, 2<<20)
	rand.New(rand.NewSource(1)).Read(data)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
			}
		}
	}()
	send := func(w io.Writer) {
		for b := data; len(b) > 0; {
			n := min(len(b), 1+rand.Intn(9000))
			if _, err := w.Write(b[:n]); err != nil {
				t.Error(err)
				return
			}
			b = b[n:]
			growStack(rand.Intn(100))
		}
	}
	check := func(what string, r io.Reader) {
		got := make([]byte, 0, len(data))
		for len(got) < len(data) {
			n, err := r.Read(got[len(got):min(cap(got), len(got)+5000)])
			if err != nil {
				t.Errorf("%s: %v", what, err)
				return
			}
			got = got[:len(got)+n]
			growStack(rand.Intn(100))
		}
		if !bytes.Equal(got, data) {
			t.Errorf("%s: the data was damaged", what)
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() { send(p) })
	wg.Go(func() { send(far) })
	wg.Go(func() { check("sent", far) })
	wg.Go(func() { check("received", p) })
	wg.Wait()
}

// TestPortClose closes ports with a read waiting, a write held up and other
// calls going on. All must end, and nothing may use the handle afterwards.
func TestPortClose(t *testing.T) {
	for i := 0; i < 300; i++ {
		p, far := pipePort(t)
		var wg sync.WaitGroup
		wg.Go(func() {
			for {
				if _, err := p.Read(make([]byte, 100)); err != nil {
					if err != ErrClosed {
						t.Errorf("Read: %v", err)
					}
					return
				}
			}
		})
		wg.Go(func() { // more than the pipe holds, and nobody reads it
			if _, err := p.Write(make([]byte, 100000)); err != ErrClosed {
				t.Errorf("Write: %v", err)
			}
		})
		wg.Go(func() {
			for {
				if _, err := p.Signals(); err == ErrClosed {
					return
				}
				p.TakeErrors()
			}
		})
		time.Sleep(time.Duration(rand.Intn(1000)) * time.Microsecond)
		start := time.Now()
		wg.Go(func() { p.Close() })
		p.Close()
		wg.Wait()
		if d := time.Since(start); d > time.Second {
			t.Fatalf("closing took %v", d)
		}
		if p.users != 0 {
			t.Fatalf("%d users left", p.users)
		}
		for what, err := range map[string]error{"SetDTR": p.SetDTR(true), "SetRTS": p.SetRTS(true), "SetBreak": p.SetBreak(true), "SetConfig": p.SetConfig(DefaultConfig())} {
			if err != ErrClosed {
				t.Fatalf("%s after Close: %v", what, err)
			}
		}
		far.Close()
	}
}

// TestDiscard drops the output of a port whose far end takes nothing.
func TestDiscard(t *testing.T) {
	p, far := pipePort(t)
	p.DiscardOutput() // with nothing to discard, it has no effect on what follows
	for i := 0; i < 20; i++ {
		done := make(chan error, 1)
		go func() { _, err := p.Write(make([]byte, 100000)); done <- err }()
		for begun := false; !begun; {
			time.Sleep(time.Duration(rand.Intn(1000)) * time.Microsecond)
			p.mu.Lock()
			begun = p.writes > i
			p.mu.Unlock()
		}
		p.DiscardOutput() // a pipe returns an error for the purge, but the Write is still cancelled
		select {
		case err := <-done:
			if err != ErrDiscarded {
				t.Fatalf("Write: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Write goes on")
		}
	}
	go io.Copy(io.Discard, far)
	if n, err := p.Write([]byte("after")); n != 5 || err != nil {
		t.Errorf("writing afterwards: %d, %v", n, err)
	}
}

func TestHold(t *testing.T) {
	if h := holdOf(&windows.ComStat{Flags: 0x0b, CBOutQue: 7}); h != (Hold{CTS: true, DSR: true, XOFF: true, Queued: 7}) {
		t.Errorf("hold %+v", h)
	}
}

func TestPortLost(t *testing.T) {
	p, far := pipePort(t)
	time.AfterFunc(20*time.Millisecond, func() { far.Close() })
	if _, err := p.Read(make([]byte, 10)); err == nil || err == ErrClosed {
		t.Errorf("reading after the far end went: %v", err)
	}
	if _, err := p.Write([]byte("x")); err == nil {
		t.Error("no error from writing")
	}
	for _, err := range []error{windows.ERROR_ACCESS_DENIED, windows.ERROR_BAD_COMMAND, windows.ERROR_GEN_FAILURE, windows.ERROR_DEVICE_REMOVED} {
		if got := p.ioError("read", err); !strings.Contains(got.Error(), "PIPE was disconnected") || !errors.Is(got, err) {
			t.Error(got)
		}
	}
}

// TestGone has a port vanish from the system's map while reads still succeed.
func TestGone(t *testing.T) {
	p, _ := pipePort(t)
	p.name, p.mapped = "NOSUCHPORT", true
	if err := p.gone(); err != nil {
		t.Fatalf("missing once: %v", err)
	}
	p.mapCheck = time.Time{}
	if err := p.gone(); err == nil {
		t.Error("missing twice was not noticed")
	}
	// a pipe does not support ClearCommError, which alone means nothing
	p.mapped = false
	for i := 0; i < 5; i++ {
		if err := p.gone(); err != nil {
			t.Fatal(err)
		}
	}
	p.statWorks = true
	p.gone()
	p.gone()
	if err := p.gone(); err == nil {
		t.Error("a status that stopped working was not noticed")
	}
}

func TestDCB(t *testing.T) {
	if n := unsafe.Sizeof(windows.DCB{}); n != 28 {
		t.Errorf("a DCB has %d bytes", n)
	}
	if n := unsafe.Sizeof(commProp{}); n != 64 {
		t.Errorf("a COMMPROP has %d bytes", n)
	}
	for _, tc := range []struct {
		cfg                Config
		flags              uint32
		size, parity, stop byte
	}{
		{Config{Baud: 115200, DTR: true, RTS: true}, 0x1011, 8, 0, 0},
		{Config{Baud: 9600, DataBits: 7, Parity: ParityEven, StopBits: "2"}, 0x0003, 7, 2, 2},
		{Config{Baud: 45, DataBits: 5, Parity: ParityOdd, StopBits: "1.5"}, 0x0003, 5, 1, 1},
		{Config{Baud: 1, Parity: ParityMark, Flow: FlowRTSCTS, DTR: true, RTS: true}, 0x2017, 8, 3, 0},
		{Config{Baud: 1, Parity: ParitySpace, Flow: FlowDSRDTR, DTR: true, RTS: true}, 0x102b, 8, 4, 0},
		{Config{Baud: 1, Flow: FlowXONXOFF}, 0x0301, 8, 0, 0},
	} {
		tc.cfg.Normalize()
		d := windows.DCB{Flags: 0xffffffff, XonLim: 7, XoffLim: 8}
		fillDCB(&d, tc.cfg, 0)
		if d.BaudRate != uint32(tc.cfg.Baud) || d.Flags != tc.flags || d.ByteSize != tc.size || d.Parity != tc.parity || d.StopBits != tc.stop {
			t.Errorf("%v: %+v", tc.cfg, d)
		}
		if d.XonLim != 7 || d.XoffLim != 8 {
			t.Errorf("limits %d, %d without a known buffer size", d.XonLim, d.XoffLim)
		}
		for q, want := range map[uint32]uint16{4096: 1024, 1 << 16: 16384, 1 << 30: 16384} {
			if fillDCB(&d, tc.cfg, q); d.XonLim != want || d.XoffLim != want {
				t.Errorf("limits %d, %d for a buffer of %d", d.XonLim, d.XoffLim, q)
			}
		}
	}
	if e := countErrors(ceFrame | ceBreak); e != (Errors{Framing: 1, Break: 1}) {
		t.Errorf("errors %+v", e)
	}
}

func TestOpenErrors(t *testing.T) {
	if err := openError("NOSUCHPORT", windows.ERROR_FILE_NOT_FOUND); err.Error() != "NOSUCHPORT does not exist" {
		t.Error(err)
	}
	if err := openError("COM9", windows.ERROR_ACCESS_DENIED); err.Error() != "COM9 is in use by another program" {
		t.Error(err)
	}
	if err := openError("COM9", windows.ERROR_SEM_TIMEOUT); err.Error() != "COM9: the device did not answer" {
		t.Error(err)
	}
	if err := openError("COM9", windows.ERROR_GEN_FAILURE); !strings.HasPrefix(err.Error(), "open COM9: ") || !errors.Is(err, windows.ERROR_GEN_FAILURE) {
		t.Error(err)
	}
	// controlling a line that belongs to flow control
	p, _ := pipePort(t)
	p.cfg.Flow = FlowRTSCTS
	if err := p.SetRTS(true); err == nil || !strings.Contains(err.Error(), "flow control") {
		t.Error(err)
	}
	p.cfg.Flow = FlowDSRDTR
	if err := p.SetDTR(true); err == nil || !strings.Contains(err.Error(), "flow control") {
		t.Error(err)
	}
}

func TestWhileInUse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		refusals int // before the last result
		refusal  error
		last     error
		calls    int
	}{
		{"free", 0, nil, nil, 1},
		{"refused for a moment", 3, windows.ERROR_ACCESS_DENIED, nil, 4},
		{"shared for a moment", 3, windows.ERROR_SHARING_VIOLATION, nil, 4},
		{"no such port", 0, nil, windows.ERROR_FILE_NOT_FOUND, 1},
		{"gone meanwhile", 2, windows.ERROR_ACCESS_DENIED, windows.ERROR_FILE_NOT_FOUND, 3},
	} {
		calls := 0
		err := whileInUse(func() error {
			calls++
			if calls <= tc.refusals {
				return tc.refusal
			}
			return tc.last
		})
		if err != tc.last || calls != tc.calls {
			t.Errorf("%s: %v after %d calls, want %v after %d", tc.name, err, calls, tc.last, tc.calls)
		}
	}
	start := time.Now()
	err := whileInUse(func() error { return windows.ERROR_ACCESS_DENIED })
	if d := time.Since(start); err != windows.ERROR_ACCESS_DENIED || d < openWait || d > openWait+5*time.Second {
		t.Errorf("a port that stays in use: %v after %v", err, d)
	}
}

// TestList only enumerates; it opens nothing.
func TestList(t *testing.T) {
	ports, err := List()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, p := range ports {
		t.Logf("%q %q %q", p.Name, p.Label(), p.HardwareID)
		if p.Name == "" || seen[p.Name] {
			t.Errorf("the name %q is empty or listed twice", p.Name)
		}
		seen[p.Name] = true
	}
	sorted := slices.Clone(ports)
	sortPorts(sorted)
	if !slices.Equal(ports, sorted) {
		t.Error("the list is not in order")
	}
}
