package conn

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/serial"
)

// dial opens a connection of a type to a listener of the test.
func dial(t *testing.T, typ string, cols, rows int) (Conn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	p := profile.Default()
	p.Type, p.Host, p.TCPPort = typ, "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
	c, err := Open(&p, "vt220", cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	host, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	host.SetDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() { c.Close(); host.Close() })
	return c, host
}

func expect(t *testing.T, r io.Reader, what string, want []byte) {
	t.Helper()
	got := make([]byte, len(want))
	n, err := io.ReadFull(r, got)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s: got % x (%v), want % x", what, got[:n], err, want)
	}
}

func TestTCP(t *testing.T) {
	c, host := dial(t, profile.TypeTCP, 80, 24)
	c.Write([]byte{0, 255, 13})
	expect(t, host, "sent data", []byte{0, 255, 13})
	host.Write([]byte{255, 255, 251})
	expect(t, c, "received data", []byte{255, 255, 251})
	host.Close()
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("no error after the host closed")
	}
	p := profile.Default()
	p.Type = profile.TypeTCP
	if _, err := Open(&p, "", 80, 24); err == nil {
		t.Error("opened a connection to no host")
	}
	p.Type = profile.TypeSerial
	if _, err := Open(&p, "", 80, 24); err == nil {
		t.Error("opened no port")
	}
	p.Port = "NOSUCHPORT"
	if c, err := Open(&p, "", 80, 24); c != nil || !errors.Is(err, serial.ErrDisabled) {
		t.Errorf("a serial port while they are disabled: %v, %v", c, err)
	}
}

func TestDemo(t *testing.T) {
	p := profile.Default()
	p.Type, p.Serial.DTR = profile.TypeDemo, false
	c, err := Open(&p, "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if g, _ := c.(LineControl).Signals(); g.DSR || !g.CTS {
		t.Errorf("signals %+v", g)
	}
	buf := make([]byte, 1<<20)
	c.Read(buf)
	c.Write([]byte("bell\r\n"))
	n, _ := c.Read(buf)
	if got := bytes.Count(buf[:n], []byte("demo>")); got != 1 {
		t.Errorf("%d prompts after one CR LF: %q", got, buf[:n])
	}
	c.Write([]byte("banner\r"))
	n, _ = c.Read(buf)
	_, after, ok := bytes.Cut(buf[:n], []byte("Sixel     "))
	if !ok || !bytes.HasPrefix(after, []byte("\x1bP")) || !bytes.Contains(after, []byte("\x1b\\\r\n\x1b[32mdemo>")) {
		t.Errorf("no image after the label of the banner: %.60q", after)
	}
}

func TestDemoCommands(t *testing.T) {
	const prompt = "\x1b[32mdemo>\x1b[0m "
	d := newDemo(true, true)
	buf := make([]byte, 1<<20)
	d.Read(buf)
	do := func(input string) string {
		d.Write([]byte(input))
		n, _ := d.Read(buf)
		return string(buf[:n])
	}
	for _, tc := range []struct{ in, want string }{
		{"\r", "\r\n"},
		{"title a b\r", "title a b\r\n\x1b]2;a b\x07"},
		{"clear\r", "clear\r\n\x1b[2J\x1b[H"},
		{"sixel 6 6\r", "sixel 6 6\r\n" + string(TestCardSixel(6, 6)) + "\r\n"},
		{"sixel 1 1\r", "sixel 1 1\r\nsize must be between 6 and 2000\r\n"},
		{"what\r", "what\r\nunknown command; try help\r\n"},
		{"\x08belx\x7fl\r", "belx\b \bl\r\n\a"},
		{"junk\x03bell\r", "junk^C\r\n" + prompt + "bell\r\n\a"},
	} {
		if got := do(tc.in); got != tc.want+prompt {
			t.Errorf("%q: got %q", tc.in, got)
		}
	}
	help := do("help\r")
	for _, name := range []string{"banner", "sixel", "lines", "bytes", "bell", "title", "clear"} {
		if !strings.Contains(help, "\n  "+name+" ") {
			t.Errorf("help does not list %s", name)
		}
	}
	for arg, want := range map[string]int{"3": 3, "x": 200} {
		got := do("lines " + arg + "\r")
		if n := strings.Count(got, "the quick brown fox"); n != want || !strings.Contains(got, fmt.Sprintf("%6d\x1b[0m  the", want)) {
			t.Errorf("lines %s: %d lines", arg, n)
		}
	}
	rows := strings.Split(do("bytes\r"), "\r\n")[1:]
	if len(rows) != 15 || rows[14] != prompt {
		t.Fatalf("bytes: %d rows", len(rows)-1)
	}
	for c := 0x20; c <= 0xff; c++ {
		want := byte(c)
		if c == 0x7f {
			want = ' '
		}
		if got := rows[c>>4-2][4+c&15*2]; got != want {
			t.Errorf("bytes: %02X in the place of %02X", got, c)
		}
	}
}

// TestDemoLines checks the control lines, which are wired as on a loopback plug.
func TestDemoLines(t *testing.T) {
	d := newDemo(true, true)
	d.SetRTS(false)
	if g, _ := d.Signals(); g != (serial.Signals{DSR: true, DCD: true}) {
		t.Errorf("without RTS: %+v", g)
	}
	d.SetRTS(true)
	d.SetDTR(false)
	if g, _ := d.Signals(); g != (serial.Signals{CTS: true}) {
		t.Errorf("without DTR: %+v", g)
	}
	for range 2 {
		d.SetBreak(true)
		d.SetBreak(false)
	}
	if e := d.TakeErrors(); e != (serial.Errors{Break: 2}) {
		t.Errorf("after two breaks: %+v", e)
	}
	if e := d.TakeErrors(); e.Total() != 0 {
		t.Errorf("taken twice: %+v", e)
	}
}
