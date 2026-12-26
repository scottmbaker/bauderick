package xfer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func FuzzSafeName(f *testing.F) {
	for _, s := range []string{"a.txt", "../x", "CON.txt", "a:b", "LPT\u00b2", "x. . ", strings.Repeat("\u00e9", 300)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		name := safeName(s)
		if !filepath.IsLocal(name) || filepath.Base(name) != name || !utf8.ValidString(name) ||
			len(name) > 201 || strings.ContainsAny(name, "/\\:\x00") || strings.TrimRight(name, ". ") != name {
			t.Errorf("safeName(%q) = %q", s, name)
		}
		if safeName(name) != name && !strings.HasPrefix(name, "_") {
			t.Errorf("%q became %q and then %q", s, name, safeName(name))
		}
	})
}

// feedLink hands out what a fuzzer made. An 0xFE followed by 0xFD in it
// stands for a silence, and the link breaks at the end.
type feedLink struct {
	in   []byte
	sent int
}

var errFeedEnd = errors.New("end of feed")

func (l *feedLink) Read(p []byte, _ time.Duration) (int, error) {
	if len(l.in) == 0 {
		return 0, errFeedEnd
	}
	i := bytes.Index(l.in, []byte{0xfe, 0xfd})
	if i == 0 {
		l.in = l.in[2:]
		return 0, ErrTimeout
	}
	if i < 0 {
		i = len(l.in)
	}
	n := copy(p, l.in[:i])
	l.in = l.in[n:]
	return n, nil
}

func (l *feedLink) Write(p []byte) (int, error) { l.sent += len(p); return len(p), nil }

// fuzzTiming makes every wait end at the first silence.
func fuzzTiming(f *testing.F) {
	old := timing
	timing = timings{start: 50 * time.Millisecond}
	f.Cleanup(func() { timing = old })
}

func FuzzReceive(f *testing.F) {
	fuzzTiming(f)
	gap := []byte{0xfe, 0xfd}
	join := func(b ...[]byte) []byte { return bytes.Join(b, nil) }
	f.Add(byte(XModem), join(xblock(1, []byte("a"), 128, 0x1a, false), gap, []byte{4}, gap))
	f.Add(byte(XModem1K), join([]byte("text"), xblock(1, []byte("a"), 1024, 0x1a, true), xblock(1, []byte("a"), 1024, 0x1a, true), []byte{4}, gap))
	f.Add(byte(YModem), join(xblock(0, []byte("a\x003 10 0"), 128, 0, true), xblock(1, []byte("abc"), 128, 0, true), []byte{4}, gap, xblock(0, nil, 128, 0, true)))
	z := join([]byte("rz\r"), zhexhdr(0, 0, 0, 0, 0), zbinhdr(true, 2, 0, 0, 0, 0), zsub(true, []byte("\x03\xde\x00"), 'k'),
		zbinhdr(true, 4, 0, 0, 0, 1), zsub(true, []byte("a\x0099999999 10 0 0 1 9\x00"), 'k'),
		zbinhdr(true, 10, 0, 0, 0, 0), zsub(true, []byte("abc"), 'j'), zsub(true, []byte("abc"), 'h'),
		zbinhdr(false, 10, 6, 0, 0, 0), zsub(false, []byte("abc"), 'h'),
		zbinhdr(true, 11, 9, 0, 0, 0), zhexhdr(8, 0, 0, 0, 0), []byte("OO"))
	f.Add(byte(ZModem), z)
	f.Add(byte(ZModem), bytes.Replace(z, []byte("abc"), []byte("abx"), 1))
	f.Add(byte(ZModem), zhexhdr(18, 0, 0, 0, 0))
	f.Fuzz(func(t *testing.T, proto byte, in []byte) {
		p := Protocol(int(proto) % len(protocolNames))
		root := t.TempDir()
		dir := filepath.Join(root, "in")
		l := &feedLink{in: in}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		paths, err := Receive(ctx, l, p, dir, "x", nil)
		if ctx.Err() != nil {
			t.Fatal("stuck")
		}
		if out, _ := os.ReadDir(root); len(out) != 1 {
			t.Fatalf("wrote outside the folder: %v", out)
		}
		left, _ := os.ReadDir(dir)
		if len(left) != len(paths) || err == nil && p < YModem && len(paths) != 1 {
			t.Fatalf("reported %v, left %v, error %v", paths, left, err)
		}
		var total int64
		for _, e := range left {
			fi, _ := e.Info()
			total += fi.Size()
		}
		if total > int64(len(in)) {
			t.Fatalf("%d bytes written from %d received", total, len(in))
		}
		if l.sent > 1000+200*len(in) {
			t.Fatalf("%d bytes sent in answer to %d", l.sent, len(in))
		}
	})
}

func FuzzSend(f *testing.F) {
	fuzzTiming(f)
	path := filepath.Join(f.TempDir(), "a.bin")
	if err := os.WriteFile(path, randomBytes(3000, 1), 0o666); err != nil {
		f.Fatal(err)
	}
	gap := []byte{0xfe, 0xfd}
	join := func(b ...[]byte) []byte { return bytes.Join(b, nil) }
	f.Add(byte(XModem), join([]byte{0x15}, gap, bytes.Repeat([]byte{6}, 30)))
	f.Add(byte(XModem1K), join([]byte("C"), gap, []byte{0x15, 6, 6, 'C', 6, 0x18, 6, 0x18, 0x18}))
	f.Add(byte(YModem), join([]byte("C"), gap, []byte("\x06C"), gap, []byte("\x06\x06\x06\x15\x06C"), gap, []byte{6}))
	f.Add(byte(ZModem), join(zhexhdr(1, 0, 0, 0, 0x23), zhexhdr(9, 0, 0, 0, 0), zhexhdr(3, 0, 1, 0, 0), zhexhdr(9, 0, 1, 0, 0), zhexhdr(1, 0, 0, 0, 0x23), zhexhdr(8, 0, 0, 0, 0)))
	f.Add(byte(ZModem), join(zhexhdr(1, 0, 4, 0, 0x01), zhexhdr(13, 0, 0, 0, 0), zhexhdr(9, 0, 0, 0, 0), zhexhdr(3, 0, 4, 0, 0), zhexhdr(5, 0, 0, 0, 0), zhexhdr(8, 0, 0, 0, 0)))
	f.Add(byte(ZModem), join(zhexhdr(1, 1, 0, 0, 0x01), zhexhdr(9, 0xff, 0xff, 0xff, 0xff)))
	f.Fuzz(func(t *testing.T, proto byte, in []byte) {
		l := &feedLink{in: in}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		Send(ctx, l, Protocol(int(proto)%len(protocolNames)), []string{path}, nil)
		if ctx.Err() != nil {
			t.Fatal("stuck")
		}
		if l.sent > 1<<20+8000*len(in) {
			t.Fatalf("%d bytes sent in answer to %d", l.sent, len(in))
		}
	})
}

// FuzzZModemFrame sends data through the encoder and the decoder.
func FuzzZModemFrame(f *testing.F) {
	f.Add([]byte("abc\x18\x11\x7f\xff\r@\r"), byte('h'), true, true)
	f.Fuzz(func(t *testing.T, data []byte, end byte, wide, all bool) {
		data = data[:min(len(data), zMaxSub)]
		end = zcrce + end%4
		l := &feedLink{}
		z := &zconn{p: &port{ctx: context.Background(), l: l}, crc32: wide, escAll: all}
		z.putBin(zdata, posArg(int64(len(data))))
		z.putData(data, end)
		in := z.out
		for i, c := range in[:len(in)-1] { // the last may be the XON after ZCRCW
			if c&0x7f == xon || c&0x7f == xoff || c == zdle && in[i+1] == zdle {
				t.Fatalf("% x is not safe to send", in)
			}
		}
		z.p.buf, z.out = [4096]byte{}, nil
		l.in = bytes.ReplaceAll(in, []byte{0xfe, 0xfd}, []byte{0xfe, 0x11, 0xfd}) // 0xFE 0xFD is special to feedLink
		h, err := z.readHeader(time.Second, zGarbage)
		if err != nil || h.typ != zdata || h.pos() != int64(len(data)) {
			t.Fatalf("header %+v, %v", h, err)
		}
		got, e, err := z.readData(h)
		if err != nil || e != end || !bytes.Equal(got, data) {
			t.Fatalf("data %q, %c, %v", got, e, err)
		}
	})
}
