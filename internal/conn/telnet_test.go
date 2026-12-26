package conn

import (
	"bytes"
	"testing"
	"testing/iotest"
	"time"

	"bauderick/internal/profile"
)

func TestTelnet(t *testing.T) {
	c, host := dial(t, profile.TypeTelnet, 255, 24) // 255 must be escaped
	expect(t, host, "the opening offers", []byte{tnIAC, tnWILL, optTType, tnIAC, tnWILL, optNAWS, tnIAC, tnDO, optSGA, tnIAC, tnWILL, optSGA})

	// the client reads, and so negotiates, in the background
	data := make(chan byte, 1000)
	go func() {
		buf := make([]byte, 7) // small, to cut sequences in two
		for {
			n, err := c.Read(buf)
			for _, b := range buf[:n] {
				data <- b
			}
			if err != nil {
				close(data)
				return
			}
		}
	}()

	host.Write([]byte{tnIAC, tnDO, optNAWS})
	expect(t, host, "the window size", []byte{tnIAC, tnSB, optNAWS, 0, tnIAC, 255, 0, 24, tnIAC, tnSE})
	host.Write([]byte{tnIAC, tnDO, optTType, tnIAC, tnSB, optTType, 1, tnIAC, tnSE})
	expect(t, host, "the terminal type", append(append([]byte{tnIAC, tnSB, optTType, 0}, "vt220"...), tnIAC, tnSE))
	host.Write([]byte{tnIAC, tnWILL, optEcho, tnIAC, tnWILL, 99, tnIAC, tnDO, 98})
	expect(t, host, "the answers", []byte{tnIAC, tnDO, optEcho, tnIAC, tnDONT, 99, tnIAC, tnWONT, 98})

	c.(Resizer).SetSize(100, 300)
	expect(t, host, "the new size", []byte{tnIAC, tnSB, optNAWS, 0, 100, 1, 44, tnIAC, tnSE})

	if n, err := c.Write([]byte{1, 255, 2}); n != 3 || err != nil {
		t.Errorf("Write: %d, %v", n, err)
	}
	expect(t, host, "sent data", []byte{1, 255, 255, 2})

	host.Write([]byte{'a', tnIAC, tnIAC, 'b', tnIAC, 241, 'c', tnIAC, tnSB, 5, tnIAC, tnIAC, 6, tnIAC, tnSE, 'd'})
	host.Close()
	var got []byte
	for b := range data {
		got = append(got, b)
	}
	if string(got) != "a\xffbcd" {
		t.Errorf("received %q", got)
	}
}

// TestTelnetText checks how a CR is sent and received, with and without
// binary transmission, and that options are answered only when they change.
func TestTelnetText(t *testing.T) {
	c, host := dial(t, profile.TypeTelnet, 80, 24)
	expect(t, host, "the opening offers", []byte{tnIAC, tnWILL, optTType, tnIAC, tnWILL, optNAWS, tnIAC, tnDO, optSGA, tnIAC, tnWILL, optSGA})
	c.Write([]byte("a\r\nb\r"))
	expect(t, host, "text", []byte("a\r\nb\r\x00"))
	host.Write([]byte("x\r\x00y\x00\r\nz\r"))
	expect(t, c, "received text", []byte("x\ry\x00\r\nz\r"))
	host.Write([]byte("\x00!")) // the NUL of the last CR
	expect(t, c, "received text", []byte("!"))

	host.Write([]byte{tnIAC, tnDO, optBinary, tnIAC, tnWILL, optBinary, tnIAC, tnDO, optBinary, tnIAC, tnWILL, optBinary, tnIAC, tnWILL, optSGA, tnIAC, tnDO, optSGA, '\r', 0})
	expect(t, c, "received data", []byte{'\r', 0})
	expect(t, host, "one answer each", []byte{tnIAC, tnWILL, optBinary, tnIAC, tnDO, optBinary})
	c.Write([]byte("\r\n\r"))
	expect(t, host, "binary data", []byte("\r\n\r"))

	host.Write([]byte{tnIAC, tnDONT, optBinary, tnIAC, tnWONT, optBinary, tnIAC, tnDONT, optBinary, tnIAC, tnDONT, optTType, '.'})
	expect(t, c, "received data", []byte{'.'})
	expect(t, host, "one answer each", []byte{tnIAC, tnWONT, optBinary, tnIAC, tnDONT, optBinary})
	c.Write([]byte("\r"))
	expect(t, host, "text", []byte("\r\x00"))
}

// TestTelnetSplit has every byte of a sequence arrive in a read of its own.
func TestTelnetSplit(t *testing.T) {
	c, host := dial(t, profile.TypeTelnet, 80, 24)
	expect(t, host, "the opening offers", []byte{tnIAC, tnWILL, optTType, tnIAC, tnWILL, optNAWS, tnIAC, tnDO, optSGA, tnIAC, tnWILL, optSGA})
	host.Write([]byte{
		'a', tnIAC, tnIAC, 'b', tnIAC, tnDO, 98, 'c', '\r', 0, 'd', tnIAC, 241, 'e',
		tnIAC, tnSB, optTType, 1, tnIAC, tnSE, 'f', tnIAC, tnSB, 5, tnIAC, tnIAC, tnSE, tnIAC, tnSE, 'g',
	})
	expect(t, iotest.OneByteReader(c), "received data", []byte("a\xffbc\rdefg"))
	expect(t, host, "the answers", append(append([]byte{tnIAC, tnWONT, 98, tnIAC, tnSB, optTType, 0}, "vt220"...), tnIAC, tnSE))
}

// TestTelnetLongSub has the host send more in a subnegotiation than is kept.
func TestTelnetLongSub(t *testing.T) {
	c, host := dial(t, profile.TypeTelnet, 80, 24)
	expect(t, host, "the opening offers", []byte{tnIAC, tnWILL, optTType, tnIAC, tnWILL, optNAWS, tnIAC, tnDO, optSGA, tnIAC, tnWILL, optSGA})
	long := append([]byte{tnIAC, tnSB, 5}, bytes.Repeat([]byte{'x', tnIAC, tnIAC}, maxSub)...)
	host.Write(append(long, tnIAC, tnSE, '.'))
	expect(t, c, "received data", []byte{'.'})
	if n := len(c.(*telnet).sb); n != maxSub {
		t.Errorf("kept %d bytes", n)
	}
	host.Write([]byte{tnIAC, tnSB, optTType, 1, tnIAC, tnSE, '.'})
	expect(t, c, "received data", []byte{'.'})
	expect(t, host, "the terminal type", append(append([]byte{tnIAC, tnSB, optTType, 0}, "vt220"...), tnIAC, tnSE))
}

// TestTelnetStuck resizes the window and reads while the host takes no data.
func TestTelnetStuck(t *testing.T) {
	c, host := dial(t, profile.TypeTelnet, 80, 24)
	host.Write([]byte{tnIAC, tnDO, optNAWS, '.'})
	expect(t, c, "received data", []byte{'.'})
	go func() {
		for { // until the buffers are full, and then until c is closed
			if _, err := c.Write(make([]byte, 1<<20)); err != nil {
				return
			}
		}
	}()
	time.Sleep(300 * time.Millisecond)
	done := make(chan bool)
	go func() { c.(Resizer).SetSize(100, 30); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("SetSize waits for the host")
	}

	// what the host asks meanwhile is answered later, in order
	host.Write([]byte{tnIAC, tnDO, 97, tnIAC, tnDO, 98, '!'})
	got := make(chan byte, 1)
	go func() {
		b := make([]byte, 1)
		c.Read(b)
		got <- b[0]
	}()
	select {
	case b := <-got:
		if b != '!' {
			t.Errorf("received %q", b)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read waits for the host")
	}
	want := []byte{tnIAC, tnWONT, 97, tnIAC, tnWONT, 98, tnIAC, tnSB, optNAWS, 0, 100, 0, 30, tnIAC, tnSE}
	var seen []byte
	for buf := make([]byte, 1<<20); !bytes.Contains(seen, want); {
		n, err := host.Read(buf)
		if err != nil {
			t.Fatal("no answers: ", err)
		}
		seen = append(seen[max(len(seen)-len(want), 0):], buf[:n]...)
	}
}

// TestTelnetSplitCR sends CR LF in two writes, and a CR that nothing follows.
func TestTelnetSplitCR(t *testing.T) {
	c, host := dial(t, profile.TypeTelnet, 80, 24)
	expect(t, host, "the opening offers", []byte{tnIAC, tnWILL, optTType, tnIAC, tnWILL, optNAWS, tnIAC, tnDO, optSGA, tnIAC, tnWILL, optSGA})
	c.(*telnet).nulDelay = time.Hour
	c.Write([]byte("a\r"))
	c.Write([]byte("\nb\r"))
	c.Write([]byte("c"))
	expect(t, host, "a CR LF cut in two, and a CR before a letter", []byte("a\r\nb\r\x00c"))

	// a command must not come between the CR and its NUL
	c.Write([]byte("\r"))
	c.(*telnet).send(tnIAC, 241)
	expect(t, host, "a command after a CR", []byte{'\r', 0, tnIAC, 241})

	c.(*telnet).nulDelay = 20 * time.Millisecond
	c.Write([]byte("\r"))
	expect(t, host, "a CR that nothing follows", []byte("\r\x00"))
	c.Write([]byte("\n"))
	expect(t, host, "an LF much later", []byte("\n"))
}
