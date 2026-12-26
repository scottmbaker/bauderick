package xfer

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The tests in this file check the wire format against the protocol
// documents rather than against our own other side. Reference values are
// computed here bit by bit, sharing nothing with the implementation.

// refCRC16 divides by x^16+x^12+x^5+1, one bit at a time.
func refCRC16(p []byte) uint16 {
	var reg uint32
	for _, b := range append(bytes.Clone(p), 0, 0) {
		for bit := 7; bit >= 0; bit-- {
			reg = reg<<1 | uint32(b>>bit&1)
			if reg&0x10000 != 0 {
				reg ^= 0x11021
			}
		}
	}
	return uint16(reg)
}

// refCRC32 is the reflected CRC-32 with preset and final complement.
func refCRC32(p []byte) uint32 {
	reg := ^uint32(0)
	for _, b := range p {
		reg ^= uint32(b)
		for range 8 {
			if reg&1 != 0 {
				reg = reg>>1 ^ 0xedb88320
			} else {
				reg >>= 1
			}
		}
	}
	return ^reg
}

func TestReferenceCRC(t *testing.T) {
	if got := refCRC16([]byte("123456789")); got != 0x31c3 {
		t.Errorf("CRC-16 %04x", got)
	}
	if got := refCRC32([]byte("123456789")); got != 0xcbf43926 {
		t.Errorf("CRC-32 %08x", got)
	}
}

// peer plays the other side of a transfer by hand.
type peer struct {
	t *testing.T
	l end
}

func (p peer) send(b ...byte) { p.l.Write(b) }

// read returns the next n bytes, or fewer if nothing more comes for a while.
func (p peer) read(n int) []byte {
	b := make([]byte, n)
	got := 0
	for got < n {
		m, err := p.l.Read(b[got:], 2*time.Second)
		if err != nil {
			break
		}
		got += m
	}
	return b[:got]
}

func (p peer) want(what string, want ...byte) {
	p.t.Helper()
	if got := p.read(len(want)); !bytes.Equal(got, want) {
		i := 0
		for i < len(got) && got[i] == want[i] {
			i++
		}
		i = max(i-8, 0)
		p.t.Errorf("%s: from byte %d on\n got %.40x\nwant %.40x", what, i, got[i:], want[i:])
	}
}

// quiet checks that nothing arrives for d.
func (p peer) quiet(what string, d time.Duration) {
	p.t.Helper()
	b := make([]byte, 64)
	if n, err := p.l.Read(b, d); err == nil {
		p.t.Errorf("%s: unexpected % x", what, b[:n])
	}
}

// xblock builds an XMODEM block by hand.
func xblock(num byte, data []byte, size int, pad byte, crc bool) []byte {
	b := []byte{0x01, num, 255 - num}
	if size == 1024 {
		b[0] = 0x02
	}
	b = append(b, data...)
	for len(b) < 3+size {
		b = append(b, pad)
	}
	if crc {
		c := refCRC16(b[3:])
		return append(b, byte(c>>8), byte(c))
	}
	sum := 0
	for _, c := range b[3:] {
		sum += int(c)
	}
	return append(b, byte(sum%256))
}

// startSend runs Send against a receiver played by hand.
func startSend(t *testing.T, proto Protocol, paths ...string) (peer, chan error) {
	a, b := newLink(0, 0)
	errc := make(chan error, 1)
	go func() { errc <- Send(context.Background(), a, proto, paths, nil) }()
	return peer{t, b}, errc
}

// startReceive runs Receive against a sender played by hand.
func startReceive(t *testing.T, proto Protocol) (peer, chan result, string) {
	a, b := newLink(0, 0)
	dir := t.TempDir()
	c := make(chan result, 1)
	go func() {
		paths, err := Receive(context.Background(), a, proto, dir, "out.bin", nil)
		c <- result{paths: paths, recvErr: err}
	}()
	return peer{t, b}, c, dir
}

func waitErr(t *testing.T, errc chan error) error {
	t.Helper()
	select {
	case err := <-errc:
		return err
	case <-time.After(10 * time.Minute):
		t.Fatal("still running")
		return nil
	}
}

func setTime(t *testing.T, path string, unix int64) {
	t.Helper()
	if err := os.Chtimes(path, time.Unix(unix, 0), time.Unix(unix, 0)); err != nil {
		t.Fatal(err)
	}
}

func TestGoldenXModemSend(t *testing.T) {
	data := []byte(strings.Repeat("0123456789abcdef", 10)) // 160 bytes
	run(t, "checksum", func(t *testing.T) {
		p, errc := startSend(t, XModem, writeFile(t, "x", data))
		p.quiet("before the prompt", time.Second)
		p.send(0x15)
		p.want("block 1", xblock(1, data[:128], 128, 0x1a, false)...)
		p.send(0x15) // NAK: the same block again
		p.want("block 1 again", xblock(1, data[:128], 128, 0x1a, false)...)
		p.send(0x06)
		p.want("block 2", xblock(2, data[128:], 128, 0x1a, false)...)
		p.send(0x06)
		p.want("EOT", 0x04)
		p.send(0x15) // many receivers refuse the first EOT to be sure of it
		p.want("EOT again", 0x04)
		p.send(0x06)
		if err := waitErr(t, errc); err != nil {
			t.Error(err)
		}
	})
	run(t, "crc", func(t *testing.T) {
		p, errc := startSend(t, XModemCRC, writeFile(t, "x", data[:128]))
		p.send('C')
		p.want("block 1", xblock(1, data[:128], 128, 0x1a, true)...)
		p.send(0x06)
		p.want("EOT", 0x04)
		p.send(0x06)
		if err := waitErr(t, errc); err != nil {
			t.Error(err)
		}
	})
	run(t, "1k", func(t *testing.T) {
		big := randomBytes(1024+100, 1)
		p, errc := startSend(t, XModem1K, writeFile(t, "x", big))
		p.send('C')
		p.want("block 1", xblock(1, big[:1024], 1024, 0x1a, true)...)
		p.send(0x06)
		p.want("block 2", xblock(2, big[1024:], 128, 0x1a, true)...)
		p.send(0x18, 0x18) // CAN CAN
		if err := waitErr(t, errc); err == nil || !strings.Contains(err.Error(), "remote") {
			t.Errorf("got %v", err)
		}
	})
}

// TestEOT ends a file with receivers that are slow to acknowledge EOT, or never
// do. Only an acknowledged file counts as sent.
func TestEOT(t *testing.T) {
	const silent = 0
	for _, proto := range []Protocol{XModemCRC, YModem} {
		for _, c := range []struct {
			name    string
			replies []byte // to one EOT after another; the last is repeated
			sent    int
			ok      bool
		}{
			{"NAK then ACK", []byte{0x15, 0x06}, 2, true},
			{"silence then ACK", []byte{silent, silent, 0x06}, 3, true},
			{"ACK at the last moment", append(bytes.Repeat([]byte{silent}, eotTries-1), 0x06), eotTries, true},
			{"silence", []byte{silent}, eotTries, false},
			{"NAK for ever", []byte{0x15}, eotTries, false},
		} {
			run(t, fmt.Sprintf("%v/%s", proto, c.name), func(t *testing.T) {
				data := randomBytes(128, 11)
				path := writeFile(t, "x", data)
				setTime(t, path, 8)
				p, errc := startSend(t, proto, path)
				p.send('C')
				if proto == YModem {
					p.want("block 0", xblock(0, []byte("x\x00128 10 100644"), 128, 0, true)...)
					p.send(0x06, 'C')
				}
				p.want("block 1", xblock(1, data, 128, 0x1a, true)...)
				p.send(0x06)
				for i := range c.sent {
					b := make([]byte, 1)
					if _, err := p.l.Read(b, 2*timing.eot); err != nil || b[0] != 0x04 {
						t.Fatalf("EOT %d: got %02x, %v", i+1, b[0], err)
					}
					if r := c.replies[min(i, len(c.replies)-1)]; r != silent {
						p.send(r)
					}
				}
				if c.ok && proto == YModem {
					p.send('C')
					p.want("end of batch", xblock(0, nil, 128, 0, true)...)
					p.send(0x06)
				}
				err := waitErr(t, errc)
				if c.ok && err != nil || !c.ok && err != errNoEOTAck {
					t.Errorf("Send returned %v", err)
				}
				if !c.ok {
					p.want("cancel sequence", append(bytes.Repeat([]byte{0x18}, 8), bytes.Repeat([]byte{0x08}, 8)...)...)
				}
				p.quiet("after the transfer", time.Minute)
			})
		}
	}
}

// TestYModemEarlyExit sends to receivers that have what they want once the file
// is complete, and do not see the batch to its end.
func TestYModemEarlyExit(t *testing.T) {
	for _, prompt := range []bool{false, true} {
		run(t, fmt.Sprintf("prompt=%v", prompt), func(t *testing.T) {
			path := writeFile(t, "x", nil)
			setTime(t, path, 8)
			p, errc := startSend(t, YModem, path)
			p.send('C')
			p.want("block 0", xblock(0, []byte("x\x000 10 100644"), 128, 0, true)...)
			p.send(0x06, 'C')
			p.want("EOT", 0x04)
			p.send(0x06)
			if prompt {
				p.send('C')
				p.want("end of batch", xblock(0, nil, 128, 0, true)...)
			}
			if err := waitErr(t, errc); err != nil {
				t.Error(err)
			}
		})
	}
}

// TestRepeatedEOT has the sender repeat EOT, and perhaps give up, before the
// receiver gets round to reading any of it.
func TestRepeatedEOT(t *testing.T) {
	for _, gaveUp := range []bool{false, true} {
		run(t, fmt.Sprintf("gave up=%v", gaveUp), func(t *testing.T) {
			p, c, _ := startReceive(t, XModemCRC)
			data := randomBytes(128, 12)
			p.want("prompt", 'C')
			p.send(xblock(1, data, 128, 0, true)...)
			p.want("ACK", 0x06)
			if gaveUp {
				p.send(append(bytes.Repeat([]byte{0x04}, 5), 0x18, 0x18, 0x18)...)
				if r := <-c; r.recvErr != ErrRemoteCancel {
					t.Errorf("got %v", r.recvErr)
				}
				return
			}
			p.send(bytes.Repeat([]byte{0x04}, 5)...)
			p.want("ACK of EOT", 0x06)
			checkTransfer(t, XModemCRC, <-c, data)
		})
	}
}

func TestGoldenXModemReceive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 257 blocks take the number past 255 to 0, not to 1.
		p, c, _ := startReceive(t, XModemCRC)
		data := randomBytes(257*128, 2)
		p.want("prompt", 'C')
		for i := range 257 {
			blk := xblock(byte(i+1), data[i*128:(i+1)*128], 128, 0, true)
			switch i {
			case 3: // damaged: NAK once the line is quiet
				bad := bytes.Clone(blk)
				bad[50] ^= 0x10
				p.send(bad...)
				p.want("reply to a damaged block", 0x15)
			case 5: // repeated: ACK and discard
				p.send(blk...)
				p.want("ACK", 0x06)
			}
			p.send(blk...)
			p.want(fmt.Sprintf("ACK of block %d", i+1), 0x06)
		}
		p.send(0x04)
		p.want("ACK of EOT", 0x06)
		checkTransfer(t, XModem, <-c, data)
	})
}

func TestGoldenYModemSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := randomBytes(1500, 3)
		path, empty := writeFile(t, "fw.bin", data), writeFile(t, "empty", nil)
		setTime(t, path, 0o14712345670)
		setTime(t, empty, 8)

		p, errc := startSend(t, YModem, path, empty)
		p.send('C')
		p.want("block 0", xblock(0, []byte("fw.bin\x001500 14712345670 100644"), 128, 0, true)...)
		p.send(0x06)
		p.quiet("between the ACK and C", 2*time.Second)
		p.send('C')
		p.want("block 1", xblock(1, data[:1024], 1024, 0x1a, true)...)
		p.send(0x06)
		p.want("block 2", xblock(2, data[1024:], 1024, 0x1a, true)...)
		p.send(0x06)
		p.want("EOT", 0x04)
		p.send(0x15)
		p.want("second EOT", 0x04)
		p.send(0x06, 'C')
		p.want("block 0 of the empty file", xblock(0, []byte("empty\x000 10 100644"), 128, 0, true)...)
		p.send(0x06, 'C')
		p.want("EOT of the empty file", 0x04)
		p.send(0x06, 'C')
		p.want("end of batch", xblock(0, nil, 128, 0, true)...)
		p.send(0x06)
		if err := waitErr(t, errc); err != nil {
			t.Error(err)
		}
	})
}

// TestGoldenYModemLongName checks that a header too long for 128 bytes goes
// into a block of 1024.
func TestGoldenYModemLongName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		name := strings.Repeat("n", 130)
		path := writeFile(t, name, nil)
		setTime(t, path, 8)
		p, errc := startSend(t, YModem, path)
		p.send('C')
		p.want("block 0", xblock(0, []byte(name+"\x000 10 100644"), 1024, 0, true)...)
		p.send(0x18, 0x18)
		waitErr(t, errc)
	})
}

func TestGoldenYModemReceive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, c, _ := startReceive(t, YModem)
		data := randomBytes(2048, 4)
		p.want("prompt", 'C')
		p.send(xblock(0, []byte("dir/fw.bin\x002048 14712345670 100644 0 1 2048"), 128, 0, true)...)
		p.want("ACK and C", 0x06, 'C')
		p.send(xblock(1, data[:1024], 1024, 0, true)...)
		p.want("ACK", 0x06)
		p.send(xblock(2, data[1024:], 1024, 0, true)...)
		p.want("ACK", 0x06)
		p.send(0x04)
		p.want("ACK of EOT, and C", 0x06, 'C')
		// a second file without a length keeps the padding
		p.send(xblock(0, []byte("nolength"), 128, 0, true)...)
		p.want("ACK and C", 0x06, 'C')
		p.send(xblock(1, []byte("abc"), 128, 0x1a, true)...)
		p.want("ACK", 0x06)
		p.send(0x04)
		p.want("ACK of EOT, and C", 0x06, 'C')
		p.send(xblock(0, nil, 128, 0, true)...)
		p.want("final ACK", 0x06)
		r := <-c
		checkTransfer(t, YModem, r, data, append([]byte("abc"), bytes.Repeat([]byte{0x1a}, 125)...))
		if filepath.Base(r.paths[0]) != "fw.bin" {
			t.Errorf("wrote %s", r.paths[0])
		}
	})
}

// zhexhdr builds a hex header by hand.
func zhexhdr(typ byte, a ...byte) []byte {
	body := append([]byte{typ}, a...)
	s := fmt.Sprintf("**\x18B%x%04x\r\x8a", body, refCRC16(body))
	if typ != 3 && typ != 8 {
		s += "\x11"
	}
	return []byte(s)
}

// zesc escapes the bytes that ZMODEM requires to be escaped, and the few
// more that this implementation chooses to.
func zesc(p []byte) []byte {
	var out []byte
	for _, b := range p {
		switch b {
		case 0x18, 0x98, 0x10, 0x90, 0x11, 0x91, 0x13, 0x93, 0x0d, 0x8d, 0x1d:
			out = append(out, 0x18, b^0x40)
		default:
			out = append(out, b)
		}
	}
	return out
}

func zbinhdr(wide bool, typ byte, a ...byte) []byte {
	body := append([]byte{typ}, a...)
	if wide {
		c := refCRC32(body)
		body = append(body, byte(c), byte(c>>8), byte(c>>16), byte(c>>24))
		return append([]byte("*\x18C"), zesc(body)...)
	}
	c := refCRC16(body)
	return append([]byte("*\x18A"), zesc(append(body, byte(c>>8), byte(c)))...)
}

func zsub(wide bool, data []byte, end byte) []byte {
	out := append(zesc(data), 0x18, end)
	sum := append(bytes.Clone(data), end) // the CRC covers the frame end
	if wide {
		c := refCRC32(sum)
		out = append(out, zesc([]byte{byte(c), byte(c >> 8), byte(c >> 16), byte(c >> 24)})...)
	} else {
		c := refCRC16(sum)
		out = append(out, zesc([]byte{byte(c >> 8), byte(c)})...)
	}
	if end == 'k' {
		out = append(out, 0x11)
	}
	return out
}

func TestGoldenZModemSend(t *testing.T) {
	for _, wide := range []bool{false, true} {
		run(t, fmt.Sprintf("crc32=%v", wide), func(t *testing.T) {
			// every byte value, and enough data for a position over 255
			data := make([]byte, 1024+768)
			for i := range data {
				data[i] = byte(i)
			}
			path := writeFile(t, "fw.bin", data)
			setTime(t, path, 8)
			p, errc := startSend(t, ZModem, path)
			p.want("preamble", []byte("rz\r**\x18B00000000000000\r\x8a\x11")...)
			flags := byte(0x03) // CANFDX | CANOVIO, in ZF0, which is sent last
			if wide {
				flags = 0x23
			}
			p.send(zhexhdr(1, 0, 0, 0, flags)...)
			p.want("ZFILE", append(zbinhdr(wide, 4, 0, 0, 0, 1),
				zsub(wide, []byte("fw.bin\x001792 10 100644 0 1 1792\x00"), 'k')...)...)
			// start at 256 to see the byte order of positions
			p.send(zhexhdr(9, 0x00, 0x01, 0, 0)...)
			p.want("ZDATA", zbinhdr(wide, 10, 0x00, 0x01, 0, 0)...)
			// ZCRCQ, as an acknowledgement is asked for early on
			p.want("first subpacket", zsub(wide, data[256:1280], 'j')...)
			p.send(zhexhdr(3, 0x00, 0x05, 0, 0)...)
			p.want("last subpacket", zsub(wide, data[1280:], 'h')...)
			p.want("ZEOF", zbinhdr(wide, 11, 0x00, 0x07, 0, 0)...)
			p.send(zhexhdr(1, 0, 0, 0, flags)...)
			p.want("ZFIN", zhexhdr(8, 0, 0, 0, 0)...)
			p.send(zhexhdr(8, 0, 0, 0, 0)...)
			p.want("sign-off", 'O', 'O')
			if err := waitErr(t, errc); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestGoldenZModemReceive(t *testing.T) {
	for _, wide := range []bool{false, true} {
		run(t, fmt.Sprintf("crc32=%v", wide), func(t *testing.T) {
			data := make([]byte, 512)
			for i := range data {
				data[i] = byte(i)
			}
			p, c, _ := startReceive(t, ZModem)
			p.want("ZRINIT", zhexhdr(1, 0, 0, 0, 0x23)...)
			p.send([]byte("rz\r")...)
			p.send(zhexhdr(0, 0, 0, 0, 0)...)
			p.want("ZRINIT for ZRQINIT", zhexhdr(1, 0, 0, 0, 0x23)...)
			// ZSINIT with an attention string of ^C
			p.send(zbinhdr(wide, 2, 0, 0, 0, 0)...)
			p.send(zsub(wide, []byte("\x03\x00"), 'k')...)
			p.want("ZACK for ZSINIT", zhexhdr(3, 0, 0, 0, 0)...)
			p.send(zbinhdr(wide, 4, 0, 0, 0, 1)...)
			p.send(zsub(wide, []byte("a.bin\x00512 10 100644 0 1 512\x00"), 'k')...)
			p.want("ZRPOS", zhexhdr(9, 0, 0, 0, 0)...)
			p.send(zbinhdr(wide, 10, 0, 0, 0, 0)...)
			p.send(zsub(wide, data[:256], 'j')...) // ZCRCQ
			p.want("ZACK for ZCRCQ", zhexhdr(3, 0, 1, 0, 0)...)
			// a damaged subpacket: attention string, then ZRPOS
			bad := zsub(wide, data[256:], 'h')
			bad[100] ^= 1
			p.send(bad...)
			p.want("attention and ZRPOS", append([]byte{3}, zhexhdr(9, 0, 1, 0, 0)...)...)
			p.send(zbinhdr(wide, 10, 0, 1, 0, 0)...)
			// ZRUB0 stands for DEL and ZRUB1 for FF
			enc := bytes.Replace(zsub(wide, data[256:], 'h'), []byte{0x7e, 0x7f}, []byte{0x7e, 0x18, 'l'}, 1)
			enc = bytes.Replace(enc, []byte{0xfe, 0xff}, []byte{0xfe, 0x18, 'm'}, 1)
			// an XON or XOFF put in by the link does not count
			p.send(enc[:20]...)
			p.send(0x13, 0x11)
			p.send(enc[20:]...)
			p.send(zbinhdr(wide, 11, 0, 2, 0, 0)...)
			p.want("ZRINIT", zhexhdr(1, 0, 0, 0, 0x23)...)
			p.send(zhexhdr(8, 0, 0, 0, 0)...)
			p.want("ZFIN", zhexhdr(8, 0, 0, 0, 0)...)
			p.send('O', 'O')
			checkTransfer(t, ZModem, <-c, data)
		})
	}
}

// TestZModemEscapeAll checks that every control character is escaped for a
// receiver that asks for it: such a receiver discards the bare ones.
func TestZModemEscapeAll(t *testing.T) {
	z := &zconn{escAll: true}
	for i := range 256 {
		z.out = nil
		z.escape(byte(i))
		if ctl := i&0x60 == 0; ctl != (len(z.out) == 2) {
			t.Errorf("%02x was sent as % x", i, z.out)
		} else if ctl && (z.out[0] != 0x18 || z.out[1] != byte(i)^0x40) {
			t.Errorf("%02x was sent as % x", i, z.out)
		}
	}
}

// TestZModemSkipped sends two files to a receiver that has the first already
// and refuses it, as rz does. The user must hear of it.
func TestZModemSkipped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		one, two := writeFile(t, "one.bin", []byte("1")), writeFile(t, "two.bin", []byte("2"))
		a, b := newLink(0, 0)
		errc := make(chan error, 1)
		final := map[string]Progress{}
		go func() {
			errc <- Send(context.Background(), a, ZModem, []string{one, two}, func(pr Progress) { final[pr.File] = pr })
		}()
		z := &zconn{p: &port{ctx: context.Background(), l: b}, tr: &tracker{}}
		var got []string
		ready := flagArg(canFDX | canOVIO)
		z.sendHex(zrinit, ready)
		for done := false; !done; {
			h, err := z.readHeader(5*time.Second, zAnyJunk)
			if err != nil {
				t.Fatal(err)
			}
			switch h.typ {
			case zfile:
				d, _, _ := z.readData(h)
				name := parseFileInfo(d).name
				got = append(got, name)
				if name == "one.bin" {
					z.sendHex(zskip, [4]byte{})
				} else {
					z.sendHex(zrpos, [4]byte{})
				}
			case zeof:
				z.sendHex(zrinit, ready)
			case zfin:
				z.sendHex(zfin, [4]byte{})
				done = true
			}
		}
		err := waitErr(t, errc)
		if err == nil || !strings.Contains(err.Error(), "one.bin") || strings.Contains(err.Error(), "two.bin") {
			t.Errorf("Send returned %v", err)
		}
		if fmt.Sprint(got) != "[one.bin two.bin]" {
			t.Errorf("offered %v", got)
		}
		if one, two := final["one.bin"], final["two.bin"]; one.Status != "skipped by receiver" || one.Done != 0 || two.Status != "done" || two.Done != 1 {
			t.Errorf("final progress %+v and %+v", one, two)
		}
		if s := string(b.in.buf); s != "OO" {
			t.Errorf("the session did not end cleanly: %q", s)
		}
	})
}

// TestZModemTooLarge refuses a file that ZMODEM's offsets cannot reach the
// end of, before four gigabytes have been wasted on it.
func TestZModemTooLarge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, c, dir := startReceive(t, ZModem)
		p.want("ZRINIT", zhexhdr(1, 0, 0, 0, 0x23)...)
		p.send(zbinhdr(true, 4, 0, 0, 0, 1)...)
		p.send(zsub(true, []byte("big.iso\x005000000000 10 100644\x00"), 'k')...)
		select {
		case r := <-c:
			if r.recvErr == nil || !strings.Contains(r.recvErr.Error(), "too large") {
				t.Errorf("got %v", r.recvErr)
			}
		case <-time.After(time.Second):
			t.Error("the file was accepted")
			p.send(bytes.Repeat([]byte{0x18}, 8)...)
			<-c
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("left %v", left)
		}
	})
}

// TestZModemCommand refuses to run a command for the sender.
func TestZModemCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, c, dir := startReceive(t, ZModem)
		p.want("ZRINIT", zhexhdr(1, 0, 0, 0, 0x23)...)
		p.send(zbinhdr(true, 18, 0, 0, 0, 0)...)
		p.send(zsub(true, []byte("echo hello > x\x00"), 'k')...)
		p.want("cancel sequence", append(bytes.Repeat([]byte{0x18}, 8), bytes.Repeat([]byte{0x08}, 10)...)...)
		r := <-c
		if r.recvErr == nil || !strings.Contains(r.recvErr.Error(), "run a command") {
			t.Errorf("got %v", r.recvErr)
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 || len(r.paths) != 0 {
			t.Errorf("reported %v, left %v", r.paths, left)
		}
	})
}

// startOffer runs Send with a file named x up to its offer, for a receiver
// whose ZRINIT has the given argument.
func startOffer(t *testing.T, data []byte, init ...byte) (peer, chan error) {
	t.Helper()
	path := writeFile(t, "x", data)
	setTime(t, path, 8)
	p, errc := startSend(t, ZModem, path)
	p.want("preamble", append([]byte("rz\r"), zhexhdr(0, 0, 0, 0, 0)...)...)
	p.send(zhexhdr(1, init...)...)
	p.want("ZFILE", append(zbinhdr(true, 4, 0, 0, 0, 1),
		zsub(true, fmt.Appendf(nil, "x\x00%d 10 100644 0 1 %d\x00", len(data), len(data)), 'k')...)...)
	return p, errc
}

func TestZModemChallenge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, errc := startSend(t, ZModem, writeFile(t, "x", nil))
		p.want("preamble", append([]byte("rz\r"), zhexhdr(0, 0, 0, 0, 0)...)...)
		p.send(zhexhdr(14, 0x12, 0x34, 0x56, 0x78)...)
		p.want("ZACK", zhexhdr(3, 0x12, 0x34, 0x56, 0x78)...)
		p.send(bytes.Repeat([]byte{0x18}, 8)...)
		if err := waitErr(t, errc); err != ErrRemoteCancel {
			t.Errorf("got %v", err)
		}
	})
}

// TestZModemFileCRC answers a receiver that compares the file with its own
// before it decides.
func TestZModemFileCRC(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := randomBytes(1000, 9)
		p, errc := startOffer(t, data, 0, 0, 0, 0x23)
		answer := func(b []byte) []byte {
			c := refCRC32(b)
			return zhexhdr(13, byte(c), byte(c>>8), byte(c>>16), byte(c>>24))
		}
		p.send(zhexhdr(13, 0, 0, 0, 0)...)
		p.want("CRC of the file", answer(data)...)
		p.send(zhexhdr(13, 0x00, 0x01, 0, 0)...)
		p.want("CRC of the first 256 bytes", answer(data[:256])...)
		p.send(zhexhdr(5, 0, 0, 0, 0)...)
		p.want("ZFIN after ZSKIP", zhexhdr(8, 0, 0, 0, 0)...)
		p.send(zhexhdr(8, 0, 0, 0, 0)...)
		if err := waitErr(t, errc); err == nil || !strings.Contains(err.Error(), "skipped x") {
			t.Errorf("got %v", err)
		}
	})
}

// TestZModemFreeCount reports as much free space as the frame can express.
func TestZModemFreeCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, c, _ := startReceive(t, ZModem)
		p.want("ZRINIT", zhexhdr(1, 0, 0, 0, 0x23)...)
		p.send(zhexhdr(17, 0, 0, 0, 0)...)
		p.want("ZACK", zhexhdr(3, 0xff, 0xff, 0xff, 0xff)...)
		p.send(zhexhdr(8, 0, 0, 0, 0)...)
		if r := <-c; r.recvErr != nil {
			t.Error(r.recvErr)
		}
	})
}

// TestZModemSegmented sends to a receiver with a buffer of 512 bytes that
// does not accept the first segment at once.
func TestZModemSegmented(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := randomBytes(1200, 10)
		p, errc := startOffer(t, data, 0x00, 0x02, 0, 0x21) // buffer size, CANFDX | CANFC32
		p.send(zhexhdr(9, 0, 0, 0, 0)...)

		whole := zsub(true, data[:512], 'k')
		p.want("ZDATA", zbinhdr(true, 10, 0, 0, 0, 0)...)
		p.want("first segment", whole...)
		p.send(zhexhdr(9, 0, 0, 0, 0)...)
		p.want("ZDATA after ZRPOS", zbinhdr(true, 10, 0, 0, 0, 0)...)
		p.want("first segment after ZRPOS", whole...)
		p.send(zhexhdr(6, 0, 0, 0, 0)...)
		p.want("ZDATA after ZNAK", zbinhdr(true, 10, 0, 0, 0, 0)...)
		// each error halves the subpackets
		p.want("first segment after ZNAK, part 1", zsub(true, data[:256], 'i')...)
		p.want("first segment after ZNAK, part 2", zsub(true, data[256:512], 'k')...)
		p.send(zhexhdr(3, 0x00, 0x01, 0, 0)...)
		p.quiet("after ZACK of another position", time.Second)
		p.send(zhexhdr(3, 0x00, 0x02, 0, 0)...)

		p.want("second ZDATA", zbinhdr(true, 10, 0x00, 0x02, 0, 0)...)
		p.want("second segment, part 1", zsub(true, data[512:768], 'i')...)
		p.want("second segment, part 2", zsub(true, data[768:1024], 'k')...)
		p.send(zhexhdr(3, 0x00, 0x04, 0, 0)...)
		p.want("last ZDATA", zbinhdr(true, 10, 0x00, 0x04, 0, 0)...)
		p.want("last segment", zsub(true, data[1024:], 'h')...)
		p.want("ZEOF", zbinhdr(true, 11, 0xb0, 0x04, 0, 0)...)
		p.send(zhexhdr(1, 0x00, 0x02, 0, 0x21)...)
		p.want("ZFIN", zhexhdr(8, 0, 0, 0, 0)...)
		p.send(zhexhdr(8, 0, 0, 0, 0)...)
		p.want("sign-off", 'O', 'O')
		if err := waitErr(t, errc); err != nil {
			t.Error(err)
		}
	})
}

// TestZModemSignOffReceive loses parts of the exchange that ends a session.
// Nothing of it may be left for the terminal, but what follows it must be.
func TestZModemSignOffReceive(t *testing.T) {
	for _, c := range []struct {
		name string
		fins int // how often the sender has to send ZFIN
		end  string
		left string
	}{
		{"complete", 1, "OO$ ", "$ "},
		{"ZFIN lost", 2, "OO$ ", "$ "},
		{"ZFIN lost twice", 3, "OO$ ", "$ "},
		{"no OO", 1, "", ""},
		{"ZFIN lost and no OO", 2, "", ""},
		{"XON before OO", 1, "\x11OO$ ", "$ "},
		{"a prompt and no OO", 1, "$ ", "$ "},
		{"ZFIN lost, a prompt and no OO", 2, "$ ", "$ "},
		{"text like OO", 1, "OK\r\n", "OK\r\n"},
		{"half of OO", 1, "O", "O"},
		{"text like ZFIN", 1, "*** ready ***\r\n", "*** ready ***\r\n"},
		{"a single star", 1, "*", "*"},
		{"another session", 1, "**\x18B00000000000000\r\x8a\x11", "**\x18B00000000000000\r\x8a\x11"},
	} {
		run(t, c.name, func(t *testing.T) {
			p, rc, _ := startReceive(t, ZModem)
			p.want("ZRINIT", zhexhdr(1, 0, 0, 0, 0x23)...)
			for range c.fins {
				p.send(zhexhdr(8, 0, 0, 0, 0)...)
				p.want("ZFIN", zhexhdr(8, 0, 0, 0, 0)...)
			}
			p.send([]byte(c.end)...)
			if r := <-rc; r.recvErr != nil {
				t.Error(r.recvErr)
			}
			if left := string(p.l.out.buf); left != c.left {
				t.Errorf("%q left for the terminal, want %q", left, c.left)
			}
			p.quiet("after the session", time.Second)
		})
	}
}

// TestZModemSignOffSend does the same with the receiver at the other end.
func TestZModemSignOffSend(t *testing.T) {
	for _, c := range []struct {
		name   string
		lost   int // how many times ZFIN gets no answer
		answer bool
	}{
		{"complete", 0, true},
		{"ZFIN lost", 1, true},
		{"ZFIN lost twice", 2, true},
		{"no answer", 3, false},
	} {
		run(t, c.name, func(t *testing.T) {
			p, errc := startOffer(t, nil, 0, 0, 0, 0x23)
			p.send(zhexhdr(9, 0, 0, 0, 0)...)
			p.want("ZDATA", zbinhdr(true, 10, 0, 0, 0, 0)...)
			p.want("no data", zsub(true, nil, 'h')...)
			p.want("ZEOF", zbinhdr(true, 11, 0, 0, 0, 0)...)
			p.send(zhexhdr(1, 0, 0, 0, 0x23)...)
			for range c.lost {
				p.want("ZFIN", zhexhdr(8, 0, 0, 0, 0)...)
				time.Sleep(timing.startPoll)
			}
			left := ""
			if c.answer {
				p.want("ZFIN", zhexhdr(8, 0, 0, 0, 0)...)
				p.send(zhexhdr(8, 0, 0, 0, 0)...)
				p.send([]byte("$ ")...)
				p.want("sign-off", 'O', 'O')
				left = "$ "
			}
			if err := waitErr(t, errc); err != nil {
				t.Error(err)
			}
			if got := string(p.l.out.buf); got != left {
				t.Errorf("%q left for the terminal, want %q", got, left)
			}
			p.quiet("after the session", time.Second)
		})
	}
}

// TestXModemPromptText starts while the device is still printing text with a
// "C" in it, before a receiver that only does the checksum.
func TestXModemPromptText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := randomBytes(128, 5)
		p, errc := startSend(t, XModemCRC, writeFile(t, "x", data))
		p.send([]byte("XMODEM-CRC V5.0\r\nCP/M file receive\r\nREADY\r\n")...)
		p.quiet("before the prompt", 2*time.Second)
		p.send(0x15)
		p.want("block 1", xblock(1, data, 128, 0x1a, false)...)
		p.send(0x06)
		p.want("EOT", 0x04)
		p.send(0x06)
		if err := waitErr(t, errc); err != nil {
			t.Error(err)
		}
	})
}

// TestXModemCK sends to a CP/M receiver that asks for 1K blocks with "CK".
func TestXModemCK(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := randomBytes(1024, 5)
		p, errc := startSend(t, XModem1K, writeFile(t, "x", data))
		p.send('C', 'K')
		p.want("block 1", xblock(1, data, 1024, 0x1a, true)...)
		p.send(0x06)
		p.want("EOT", 0x04)
		p.send(0x06)
		if err := waitErr(t, errc); err != nil {
			t.Error(err)
		}
	})
}

// TestXModemFallback offers 1K blocks with CRC to receivers that know less:
// one that has no 1K blocks, and one that has given up asking for CRC by the
// time the first block gets there.
func TestXModemFallback(t *testing.T) {
	data := randomBytes(1500, 6)
	for _, crc := range []bool{true, false} {
		run(t, fmt.Sprintf("crc=%v", crc), func(t *testing.T) {
			a, b := newLink(0, 0)
			path := writeFile(t, "x", data)
			errc := make(chan error, 1)
			go func() { errc <- Send(context.Background(), a, XModem1K, []string{path}, nil) }()
			b.Write([]byte{'C'})
			rx := &port{ctx: context.Background(), l: b}
			size := 131 // after the SOH: number, complement, data, checksum
			if crc {
				size++
			}
			var got []byte
			for want := byte(1); ; {
				first, err := rx.readByte(5 * time.Second)
				if err != nil {
					t.Fatal("the sender has gone quiet")
				}
				if first == eot {
					b.Write([]byte{ack})
					break
				}
				block := []byte{first}
				for len(block) < 2000 {
					c, err := rx.readByte(10 * time.Millisecond)
					if err != nil {
						break
					}
					block = append(block, c)
				}
				if first != soh || len(block) != 1+size || !bytes.Equal(block, xblock(want, block[3:131], 128, 0, crc)) {
					b.Write([]byte{nak})
					continue
				}
				got = append(got, block[3:131]...)
				want++
				b.Write([]byte{ack})
			}
			if err := waitErr(t, errc); err != nil {
				t.Error(err)
			}
			if len(got) < len(data) || !bytes.Equal(got[:len(data)], data) {
				t.Error("contents differ")
			}
		})
	}
}

// TestReceiveThroughText starts receiving while the device is still chatting,
// and the first block follows the text at once.
func TestReceiveThroughText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := randomBytes(128, 7)
		p, c, _ := startReceive(t, XModemCRC)
		p.want("prompt", 'C')
		for range 30 { // text in small pieces, more of them than errors are allowed
			p.send([]byte("log line\r\n")...)
			time.Sleep(60 * time.Millisecond)
		}
		p.send([]byte("Sending now.\r\n")...)
		p.send(xblock(1, data, 128, 0, true)...)
		for { // further prompts may be waiting
			b := p.read(1)
			if len(b) == 0 {
				t.Fatal("no ACK")
			}
			if b[0] == 0x06 {
				break
			}
			if b[0] != 'C' {
				t.Fatalf("got %02x", b[0])
			}
		}
		p.send(0x04)
		p.want("ACK", 0x06)
		checkTransfer(t, XModem, <-c, data)
	})
}

// TestReceiveFromEcho receives from a device that only echoes. The prompts
// must not chase each other round the loop.
func TestReceiveFromEcho(t *testing.T) {
	for _, proto := range allProtocols {
		run(t, proto.String(), func(t *testing.T) {
			a, b := newLink(0, 0)
			stop, total := make(chan struct{}), make(chan int)
			go func() {
				n, buf := 0, make([]byte, 256)
				for {
					select {
					case <-stop:
						total <- n
						return
					default:
					}
					if m, err := b.Read(buf, 10*time.Millisecond); err == nil {
						n += m
						b.Write(buf[:m])
					}
				}
			}()
			_, err := Receive(context.Background(), a, proto, t.TempDir(), "x", nil)
			close(stop)
			if n := <-total; n > 1500 {
				t.Errorf("%d bytes went round", n)
			}
			if err == nil || !strings.Contains(err.Error(), "no response") {
				t.Errorf("got %v", err)
			}
		})
	}
}

// TestZModemXOFF holds the data while the receiver's line says XOFF.
func TestZModemXOFF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		data := randomBytes(3000, 8) // less than the window, which must not be what holds it
		p, errc := startSend(t, ZModem, writeFile(t, "x", data))
		p.l.in.delay = 2 * zPollEvery // so that the sender looks for replies between blocks
		pending := func() int {
			p.l.in.mu.Lock()
			defer p.l.in.mu.Unlock()
			return len(p.l.in.buf)
		}
		p.send(zhexhdr(1, 0, 0, 0, 0x23)...)
		p.send(zhexhdr(9, 0, 0, 0, 0)...)
		for pending() < zMaxBlock {
			time.Sleep(time.Millisecond)
		}
		p.send(0x13)
		time.Sleep(p.l.in.delay * 3 / 2) // a block may be on its way already
		before := pending()
		time.Sleep(timing.header / 2)
		if after := pending(); after != before || after > len(data) {
			t.Errorf("%d bytes sent after XOFF, %d in all", after-before, after)
		}
		p.send(0x11)
		time.Sleep(timing.header / 2)
		if after := pending(); after < len(data) {
			t.Errorf("only %d bytes sent after XON", after-before)
		}
		p.send(bytes.Repeat([]byte{0x18}, 8)...)
		waitErr(t, errc)
	})
}

// TestZModemLostZDLE loses the ZDLE at the end of a subpacket with CRC-16,
// which the CRC does not notice.
func TestZModemLostZDLE(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		one, two := []byte("the first piece, "), []byte("the second piece")
		joined := bytes.Replace(zsub(false, one, 'i'), []byte{0x18, 'i'}, []byte{'i'}, 1)
		joined = append(joined, zsub(false, two, 'h')...)
		p, c, _ := startReceive(t, ZModem)
		p.want("ZRINIT", zhexhdr(1, 0, 0, 0, 0x23)...)
		p.send(zbinhdr(false, 4, 0, 0, 0, 1)...)
		p.send(zsub(false, []byte("a\x0033 10 100644\x00"), 'k')...)
		p.want("ZRPOS", zhexhdr(9, 0, 0, 0, 0)...)
		p.send(zbinhdr(false, 10, 0, 0, 0, 0)...)
		p.send(joined...)
		p.want("ZRPOS for the damage", zhexhdr(9, 0, 0, 0, 0)...)
		p.send(zbinhdr(false, 10, 0, 0, 0, 0)...)
		p.send(zsub(false, one, 'i')...)
		p.send(zsub(false, two, 'h')...)
		p.send(zbinhdr(false, 11, 33, 0, 0, 0)...)
		p.want("ZRINIT", zhexhdr(1, 0, 0, 0, 0x23)...)
		p.send(zhexhdr(8, 0, 0, 0, 0)...)
		checkTransfer(t, ZModem, <-c, append(one, two...))

		// A file may hold just such bytes, as a recording of a transfer does.
		data := []byte("recorded")
		for range 5 {
			sum := refCRC16(append(bytes.Clone(data), 'j'))
			data = append(data, 'j', byte(sum>>8), byte(sum))
			data = append(data, "more"...)
		}
		a, b := newLink(0, 0)
		dir := t.TempDir()
		path := writeFile(t, "x", bytes.Repeat(data, 100))
		done := make(chan result, 1)
		go func() {
			z := &zreceiver{zconn: zconn{p: &port{ctx: context.Background(), l: b}, tr: &tracker{}}, init: flagArg(canFDX | canOVIO)}
			paths, err := z.run(dir)
			done <- result{paths: paths, recvErr: err}
		}()
		err := Send(context.Background(), a, ZModem, []string{path}, nil)
		r := <-done
		r.sendErr = err
		checkTransfer(t, ZModem, r, bytes.Repeat(data, 100))
	})
}
