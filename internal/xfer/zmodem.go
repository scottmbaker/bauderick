package xfer

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"time"
)

// Framing characters.
const (
	zpad   = '*'
	zdle   = can // escape character
	zbin   = 'A' // binary header, CRC-16
	zhex   = 'B' // hex header, CRC-16
	zbin32 = 'C' // binary header, CRC-32
)

// Frame types.
const (
	zrqinit    = 0
	zrinit     = 1
	zsinit     = 2
	zack       = 3
	zfile      = 4
	zskip      = 5
	znak       = 6
	zabort     = 7
	zfin       = 8
	zrpos      = 9
	zdata      = 10
	zeof       = 11
	zferr      = 12
	zcrc       = 13
	zchallenge = 14
	zfreecnt   = 17
	zcommand   = 18
)

// Characters that follow ZDLE at the end of a data subpacket.
const (
	zcrce = 'h' // end of frame, header follows
	zcrcg = 'i' // frame continues
	zcrcq = 'j' // frame continues, ZACK expected
	zcrcw = 'k' // end of frame, ZACK expected
	zrub0 = 'l' // escaped 0x7f
	zrub1 = 'm' // escaped 0xff
)

// Receiver capabilities in ZF0 of ZRINIT.
const (
	canFDX  = 0x01 // full duplex
	canOVIO = 0x02 // can receive while writing to disk
	canFC32 = 0x20 // understands CRC-32
	escCtl  = 0x40 // wants all control characters escaped
)

// zcbin in ZF0 of ZFILE asks for a binary transfer.
const zcbin = 1

const (
	maxZFileSize = math.MaxUint32 // offsets are 32 bits

	zMaxBlock  = 1024      // largest subpacket sent
	zMinBlock  = 128       // smallest subpacket used on a bad line
	zMaxWindow = 32 << 10  // most data sent ahead of acknowledgements
	zMinWindow = 4 << 10   // the same on a bad line
	zGrowAfter = 16 << 10  // good data after which the above grow again
	zMaxSub    = 8 << 10   // largest subpacket accepted
	zGarbage   = 1 << 10   // junk to skip when a header is due
	zInFlight  = 64 << 10  // junk to skip while awaiting a resend
	zRetries   = 20        // failures tolerated without progress
	zStalls    = 6         // consecutive timeouts tolerated
	zPollEvery = maxRead   // interval between checks for replies while sending
	zCancels   = 5         // consecutive CANs that cancel a session
	zAnyJunk   = 256 << 10 // junk to skip when nothing in particular is due
	zAttnLen   = 32        // longest attention string
)

var (
	errZHeader  = errors.New("damaged header")
	errZGarbage = errors.New("no header found")
	errZData    = errors.New("damaged data")
)

// zheader is a frame header. The four bytes hold either a little-endian
// offset or flags, of which ZF0 is the last.
type zheader struct {
	typ byte
	arg [4]byte
	enc byte // zbin, zhex or zbin32: how it was encoded
}

func (h zheader) pos() int64  { return int64(binary.LittleEndian.Uint32(h.arg[:])) }
func (h zheader) flags() byte { return h.arg[3] }

func posArg(pos int64) (arg [4]byte) {
	binary.LittleEndian.PutUint32(arg[:], uint32(pos))
	return arg
}

func flagArg(zf0 byte) [4]byte { return [4]byte{3: zf0} }

// zconn encodes and decodes ZMODEM frames.
type zconn struct {
	p      *port
	tr     *tracker
	crc32  bool // send with CRC-32
	escAll bool // escape all control characters
	out    []byte
	sub    []byte
	joined bool // sub may be two subpackets that ran into one another
}

// escape appends b to z.out, escaped as necessary.
func (z *zconn) escape(b ...byte) {
	for _, c := range b {
		var esc bool
		switch c & 0x7f {
		case zdle, 0x10, xon, xoff, '\r':
			// Flow control, and characters that terminal servers and modems
			// are known to interpret, with or without the high bit.
			esc = true
		case 0x1d: // telnet's escape character
			esc = c == 0x1d || z.escAll
		default:
			esc = z.escAll && c&0x60 == 0
		}
		if esc {
			z.out = append(z.out, zdle, c^0x40)
		} else {
			z.out = append(z.out, c)
		}
	}
}

func (z *zconn) flush() error {
	err := z.p.write(z.out...)
	z.out = z.out[:0]
	return err
}

// sendHex sends a hex header.
func (z *zconn) sendHex(typ byte, arg [4]byte) error {
	body := append([]byte{typ}, arg[:]...)
	body = binary.BigEndian.AppendUint16(body, crc16(0, body))
	z.out = append(z.out, zpad, zpad, zdle, zhex)
	z.out = hex.AppendEncode(z.out, body)
	z.out = append(z.out, '\r', '\n'|0x80)
	if typ != zfin && typ != zack {
		z.out = append(z.out, xon)
	}
	return z.flush()
}

// putBin queues a binary header.
func (z *zconn) putBin(typ byte, arg [4]byte) {
	body := append([]byte{typ}, arg[:]...)
	if z.crc32 {
		z.out = append(z.out, zpad, zdle, zbin32)
		body = binary.LittleEndian.AppendUint32(body, crc32.ChecksumIEEE(body))
	} else {
		z.out = append(z.out, zpad, zdle, zbin)
		body = binary.BigEndian.AppendUint16(body, crc16(0, body))
	}
	z.escape(body...)
}

// putData queues a data subpacket. Its CRC matches that of putBin.
func (z *zconn) putData(data []byte, end byte) {
	z.escape(data...)
	z.out = append(z.out, zdle, end)
	var sum []byte
	if z.crc32 {
		c := crc32.Update(crc32.ChecksumIEEE(data), crc32.IEEETable, []byte{end})
		sum = binary.LittleEndian.AppendUint32(nil, c)
	} else {
		sum = binary.BigEndian.AppendUint16(nil, crc16(crc16(0, data), []byte{end}))
	}
	z.escape(sum...)
	if end == zcrcw {
		z.out = append(z.out, xon)
	}
}

// readEscaped reads one byte of binary data. end is set if it is a subpacket
// terminator instead.
func (z *zconn) readEscaped() (b byte, end bool, err error) {
	cans := 0
	for {
		b, err = z.p.readByte(timing.char)
		if err == ErrTimeout {
			err = errZData
		}
		if err != nil {
			return 0, false, err
		}
		if b&0x7f == xon || b&0x7f == xoff {
			continue // inserted by flow control
		}
		if b == zdle {
			if cans++; cans >= zCancels {
				return 0, false, ErrRemoteCancel
			}
			continue
		}
		switch {
		case cans == 0:
			return b, false, nil
		case cans > 1:
			return 0, false, errZData
		case b >= zcrce && b <= zcrcw:
			return b, true, nil
		case b == zrub0:
			return 0x7f, false, nil
		case b == zrub1:
			return 0xff, false, nil
		case b&0x60 == 0x40:
			return b ^ 0x40, false, nil
		}
		return 0, false, errZData
	}
}

// awaitHeader is readHeader for a sender waiting for a reply: it skips
// damaged headers, and every way of not getting one is ErrTimeout.
func (z *zconn) awaitHeader(timeout time.Duration) (zheader, error) {
	deadline := time.Now().Add(timeout)
	for {
		h, err := z.readHeader(time.Until(deadline), zAnyJunk)
		if err == errZGarbage || err == errZHeader && !time.Now().Before(deadline) {
			err = ErrTimeout
		}
		if err != errZHeader {
			return h, err
		}
	}
}

// readHeader finds and reads the next header. timeout is the longest silence
// to accept and junk the number of other bytes to skip. Errors that leave the
// session usable are ErrTimeout, errZGarbage and errZHeader.
func (z *zconn) readHeader(timeout time.Duration, junk int) (zheader, error) {
	cans := 0
	for {
		b, err := z.p.readByte(timeout)
		if err != nil {
			return zheader{}, err
		}
		if junk--; junk < 0 {
			return zheader{}, errZGarbage
		}
		if b == can {
			if cans++; cans >= zCancels {
				return zheader{}, ErrRemoteCancel
			}
			continue
		}
		cans = 0
		if b != zpad {
			continue
		}
		for b == zpad && err == nil && junk > 0 {
			b, err = z.p.readByte(timing.char)
			junk--
		}
		if err == nil && b != zdle {
			z.p.unread()
			continue
		}
		if err == nil {
			b, err = z.p.readByte(timing.char)
		}
		if err == ErrTimeout {
			continue
		}
		if err != nil {
			return zheader{}, err
		}
		switch b {
		case zhex:
			return z.readHexBody()
		case zbin, zbin32:
			return z.readBinBody(b)
		}
		z.p.unread()
		cans = 1
	}
}

func (z *zconn) readHexBody() (zheader, error) {
	var text [14]byte
	for i := range text {
		b, err := z.p.readByte(timing.char)
		if err == ErrTimeout {
			err = errZHeader
		}
		if err != nil {
			return zheader{}, err
		}
		text[i] = b & 0x7f
	}
	var body [7]byte
	if _, err := hex.Decode(body[:], text[:]); err != nil || crc16(0, body[:]) != 0 {
		return zheader{}, errZHeader
	}
	// Consume the line end, since a data subpacket could follow it.
	for _, want := range "\r\n" {
		b, err := z.p.readByte(timing.eotQuiet)
		if err == ErrTimeout {
			break
		}
		if err != nil {
			return zheader{}, err
		}
		if rune(b&0x7f) != want {
			z.p.unread()
			break
		}
	}
	return zheader{typ: body[0], arg: [4]byte(body[1:5]), enc: zhex}, nil
}

func (z *zconn) readBinBody(enc byte) (zheader, error) {
	body := make([]byte, 7, 9)
	if enc == zbin32 {
		body = body[:9]
	}
	for i := range body {
		b, end, err := z.readEscaped()
		if err == errZData || end {
			err = errZHeader
		}
		if err != nil {
			return zheader{}, err
		}
		body[i] = b
	}
	if enc == zbin32 {
		if crc32.ChecksumIEEE(body[:5]) != binary.LittleEndian.Uint32(body[5:]) {
			return zheader{}, errZHeader
		}
	} else if crc16(0, body) != 0 {
		return zheader{}, errZHeader
	}
	return zheader{typ: body[0], arg: [4]byte(body[1:5]), enc: enc}, nil
}

// readData reads the subpacket after header h, returning its contents (valid
// until the next call) and terminator. Damage is reported as errZData.
//
// CRC-16 has a blind spot. If the ZDLE in front of a terminator is lost, the
// terminator and CRC are taken for data. Since the CRC of data followed by
// its CRC is zero, which is also what a CRC starts from, the CRC of the next
// subpacket then vouches for both. z.joined tells of data that looks so.
func (z *zconn) readData(h zheader) ([]byte, byte, error) {
	z.sub = z.sub[:0]
	z.joined = false
	var running uint16
	for {
		b, end, err := z.readEscaped()
		if err != nil {
			return nil, 0, err
		}
		if !end {
			if len(z.sub) >= zMaxSub {
				return nil, 0, errZData
			}
			z.sub = append(z.sub, b)
			if h.enc != zbin32 {
				running = crc16(running, z.sub[len(z.sub)-1:])
				if n := len(z.sub); running == 0 && n >= 3 && z.sub[n-3] >= zcrce && z.sub[n-3] <= zcrcw {
					z.joined = true
				}
			}
			continue
		}
		var sum [4]byte
		n := 2
		if h.enc == zbin32 {
			n = 4
		}
		for i := range n {
			c, end, err := z.readEscaped()
			if err != nil {
				return nil, 0, err
			}
			if end {
				return nil, 0, errZData
			}
			sum[i] = c
		}
		var ok bool
		if n == 4 {
			c := crc32.Update(crc32.ChecksumIEEE(z.sub), crc32.IEEETable, []byte{b})
			ok = c == binary.LittleEndian.Uint32(sum[:])
		} else {
			c := crc16(crc16(0, z.sub), []byte{b})
			ok = c == binary.BigEndian.Uint16(sum[:])
		}
		if !ok {
			return nil, 0, errZData
		}
		return z.sub, b, nil
	}
}

// zsender is the sending side of a session.
type zsender struct {
	zconn
	rxbuf    int       // receiver's buffer size, 0 if it can take a continuous stream
	block    int       // current subpacket size
	window   int       // current limit on unacknowledged data
	good     int       // bytes acknowledged since the last error or adjustment
	total    int64     // bytes acknowledged since began, to know the line's speed
	began    time.Time // when the current stretch of data began
	stalls   int       // consecutive timeouts while sending data
	lastPoll time.Time
	skipped  []string // files the receiver refused
}

func sendZModem(p *port, tr *tracker, paths []string) error {
	z := &zsender{zconn: zconn{p: p, tr: tr}, block: zMaxBlock, window: zMinWindow}
	tr.status("waiting for receiver")
	if err := z.negotiate(); err != nil {
		return err
	}
	var bytesLeft int64
	for _, path := range paths {
		src, err := openSource(path)
		if err != nil {
			return err
		}
		bytesLeft += src.size
		src.close()
	}
	for i, path := range paths {
		n, err := z.sendFile(path, i, len(paths), bytesLeft)
		if err != nil {
			return err
		}
		bytesLeft = max(bytesLeft-n, 0)
	}
	tr.status("finishing")
	if err := z.finish(); err != nil {
		return err
	}
	if len(z.skipped) > 0 {
		return &skippedError{z.skipped}
	}
	return nil
}

// skip notes that the receiver refused a file.
func (z *zsender) skip(src *source) {
	z.skipped = append(z.skipped, src.name)
	z.tr.close("skipped by receiver")
}

// negotiate waits for the receiver and learns its capabilities.
func (z *zsender) negotiate() error {
	// The text starts the receiver if the remote is at a shell prompt, and
	// one that is already running ignores it.
	if err := z.p.write([]byte("rz\r")...); err != nil {
		return err
	}
	deadline := time.Now().Add(timing.start)
	for try := 0; ; try++ {
		// Some receivers give up after five of these. One that starts later
		// announces itself without being asked.
		if try < 4 {
			if err := z.sendHex(zrqinit, [4]byte{}); err != nil {
				return err
			}
		}
	reply:
		for {
			h, err := z.readHeader(timing.startPoll, zAnyJunk)
			switch {
			case err == ErrTimeout || err == errZGarbage || err == errZHeader:
				break reply
			case err != nil:
				return err
			}
			switch h.typ {
			case zrinit:
				z.crc32 = h.flags()&canFC32 != 0
				z.escAll = h.flags()&escCtl != 0
				z.rxbuf = int(binary.LittleEndian.Uint16(h.arg[:2]))
				if z.rxbuf == 0 && h.flags()&(canFDX|canOVIO) != canFDX|canOVIO {
					z.rxbuf = zMaxBlock
				}
				return nil
			case zchallenge:
				if err := z.sendHex(zack, h.arg); err != nil {
					return err
				}
			case znak:
				break reply
			case zrqinit:
				// Our own header echoed by a shell, or another sender.
			case zabort, zfin, zferr:
				return ErrRemoteCancel
			}
		}
		if time.Now().After(deadline) {
			return ErrTimeout
		}
	}
}

// finish ends the session. Every file has been acknowledged by now, so a
// receiver that does not answer is not an error.
func (z *zsender) finish() error {
	z.p.single = true
	for range 3 {
		if err := z.sendHex(zfin, [4]byte{}); err != nil {
			return err
		}
		for {
			h, err := z.readHeader(timing.startPoll, zAnyJunk)
			if err == ErrTimeout || err == errZGarbage || err == errZHeader ||
				err == nil && h.typ == znak {
				break
			}
			if err != nil {
				return err
			}
			if h.typ == zfin {
				return z.p.write('O', 'O')
			}
		}
	}
	return nil
}

// sendFile offers and sends one file, returning its size.
func (z *zsender) sendFile(path string, index, count int, bytesLeft int64) (int64, error) {
	src, err := openSource(path)
	if err != nil {
		return 0, err
	}
	defer src.close()
	if src.size > maxZFileSize {
		return 0, fmt.Errorf("%s is too large for ZMODEM", path)
	}
	z.tr.begin(src.name, index, count, src.size, "waiting for receiver")

	info := fmt.Appendf(src.info(), " 0 %d %d\x00", count-index, bytesLeft)
	if len(info) > zMaxBlock {
		return 0, fmt.Errorf("%s: name is too long for ZMODEM", src.name)
	}
	pos, done, err := z.offer(src, info)
	var (
		best  = int64(-1) // furthest position the receiver has asked for
		fails int
	)
	for err == nil && !done {
		if pos > src.size {
			return 0, fmt.Errorf("%s: receiver asked for data beyond the end", src.name)
		}
		if pos > best {
			best, fails = pos, 0
		} else if fails++; fails > zRetries {
			return 0, errTooManyErrors
		}
		pos, done, err = z.stream(src, pos)
	}
	return src.size, err
}

// offer sends ZFILE until the receiver either asks for data at some position
// or skips the file.
func (z *zsender) offer(src *source, info []byte) (pos int64, skip bool, err error) {
	for range maxRetries {
		z.putBin(zfile, flagArg(zcbin))
		z.putData(info, zcrcw)
		if err := z.flush(); err != nil {
			return 0, false, err
		}
		sent := time.Now()
	reply:
		for {
			h, err := z.awaitHeader(timing.header)
			if err == ErrTimeout {
				break
			}
			if err != nil {
				return 0, false, err
			}
			switch h.typ {
			case zrpos:
				return h.pos(), false, nil
			case zskip:
				z.skip(src)
				return 0, true, nil
			case zcrc:
				sum, err := fileCRC(src, h.pos())
				if err != nil {
					return 0, false, err
				}
				if err := z.sendHex(zcrc, posArg(int64(sum))); err != nil {
					return 0, false, err
				}
			case zrinit:
				// Commonly a duplicate from before the receiver saw ZFILE.
				if time.Since(sent) > timing.settle {
					break reply
				}
			case znak:
				break reply
			case zabort, zfin, zferr:
				return 0, false, ErrRemoteCancel
			}
		}
		z.tr.retry("offering file again")
	}
	return 0, false, ErrTimeout
}

// fileCRC returns the CRC-32 of the first n bytes of src, or of all of it if
// n is zero.
func fileCRC(src *source, n int64) (uint32, error) {
	if n == 0 || n > src.size {
		n = src.size
	}
	var sum uint32
	for off := int64(0); off < n; {
		b, err := src.slice(off, int(min(n-off, 32<<10)))
		if err != nil {
			return 0, err
		}
		sum = crc32.Update(sum, crc32.IEEETable, b)
		off += int64(len(b))
	}
	return sum, nil
}

// poll returns a header from the receiver if one has arrived. To keep the
// data flowing it looks at the link only every so often.
func (z *zsender) poll() (h zheader, ok bool, err error) {
	if z.p.r == z.p.w {
		if time.Since(z.lastPoll) < zPollEvery {
			return h, false, nil
		}
		z.lastPoll = time.Now()
		if err := z.p.fill(minRead); err == ErrTimeout {
			return h, false, nil
		} else if err != nil {
			return h, false, err
		}
	}
	// Skip line ends and noise here, as readHeader would wait for more.
	for z.p.r < z.p.w {
		b := z.p.buf[z.p.r]
		if b&0x7f == xoff {
			// The receiver's computer cannot keep up, and this side of the
			// line does not act on XOFF. Anything it sends ends the pause.
			z.p.r++
			if _, err := z.p.readByte(timing.header); err == nil {
				z.p.unread()
			} else if err != ErrTimeout {
				return h, false, err
			}
			continue
		}
		if b == zpad || b == can {
			h, err := z.readHeader(timing.char, zGarbage)
			switch err {
			case nil:
				return h, true, nil
			case ErrTimeout, errZGarbage, errZHeader:
				return h, false, nil
			}
			return h, false, err
		}
		z.p.r++
	}
	return h, false, nil
}

// acknowledged notes progress. It undoes some of the effect of earlier errors
// and opens the window as far as the line is fast enough for: what has been
// written may still have to go out at 300 baud, if something on the way to
// the receiver buffers it.
func (z *zsender) acknowledged(n int64) {
	z.stalls = 0
	z.good += int(n)
	z.total += n
	if z.good >= zGrowAfter {
		z.good = 0
		z.block = min(z.block*2, zMaxBlock)
		window := min(z.window*2, zMaxWindow)
		if took := time.Since(z.began); took*time.Duration(window) < timing.header*time.Duration(z.total) {
			z.window = window
		}
	}
}

// trouble counts an error and makes the next errors less expensive.
func (z *zsender) trouble(pos int64) {
	z.good = 0
	z.block = max(z.block/2, zMinBlock)
	z.window = max(z.window/2, zMinWindow)
	z.tr.cur.Done = pos
	z.tr.retry(fmt.Sprintf("resending from %d", pos))
}

// stalled handles silence from the receiver while data is outstanding.
func (z *zsender) stalled(acked int64) error {
	z.trouble(acked)
	if z.stalls++; z.stalls > zStalls {
		return ErrTimeout
	}
	return nil
}

// stream sends src from pos to the end. It returns done when the receiver has
// the whole file or no longer wants it, and otherwise the position at which
// to start over.
func (z *zsender) stream(src *source, pos int64) (next int64, done bool, err error) {
	var (
		acked = pos // received for certain
		asked = 0   // bytes sent since an acknowledgement was last asked for
		frame = 0   // bytes sent in this frame
	)
	z.putBin(zdata, posArg(pos))
	if z.rxbuf == 0 || z.began.IsZero() {
		z.total, z.began = 0, time.Now()
	}

	// closeFrame ends the frame early, so that a new header can follow.
	closeFrame := func() error {
		z.putData(nil, zcrce)
		return z.flush()
	}
	for {
		// Deal with replies: those that happen to be there while the window
		// is open, or else wait for one.
		for {
			var h zheader
			if full := pos-acked >= int64(z.window) && z.rxbuf == 0; full {
				h, err = z.awaitHeader(timing.window)
				if err == ErrTimeout {
					if err := z.stalled(acked); err != nil {
						return 0, false, err
					}
					return acked, false, closeFrame()
				}
				if err != nil {
					return 0, false, err
				}
			} else {
				var ok bool
				if h, ok, err = z.poll(); err != nil {
					return 0, false, err
				}
				if !ok {
					break
				}
			}
			switch h.typ {
			case zack:
				if p := h.pos(); p > acked && p <= pos {
					z.acknowledged(p - acked)
					acked = p
				}
			case zrpos:
				z.trouble(h.pos())
				return h.pos(), false, closeFrame()
			case znak:
				z.trouble(acked)
				return acked, false, closeFrame()
			case zskip:
				z.skip(src)
				return 0, true, closeFrame()
			case zabort, zfin, zferr:
				return 0, false, ErrRemoteCancel
			}
		}

		n := int(min(int64(z.block), src.size-pos))
		if z.rxbuf > 0 {
			n = min(n, z.rxbuf-frame)
		}
		data, err := src.slice(pos, n)
		if err != nil {
			return 0, false, err
		}
		pos += int64(n)
		asked += n
		frame += n
		end := byte(zcrcg)
		switch {
		case pos == src.size:
			end = zcrce
		case z.rxbuf > 0 && frame >= z.rxbuf:
			end = zcrcw
		case z.rxbuf == 0 && asked >= z.window/4:
			end = zcrcq
			asked = 0
		}
		z.putData(data, end)
		if err := z.flush(); err != nil {
			return 0, false, err
		}
		z.tr.done(pos, "sending")

		switch end {
		case zcrce:
			return z.endFile(src)
		case zcrcw:
			return z.waitAck(src, acked, pos)
		}
	}
}

// waitAck waits for the acknowledgement of a frame that ended with ZCRCW at
// pos, and returns where to continue.
func (z *zsender) waitAck(src *source, acked, pos int64) (next int64, done bool, err error) {
	for {
		h, err := z.awaitHeader(timing.window)
		if err == ErrTimeout {
			return acked, false, z.stalled(acked)
		}
		if err != nil {
			return 0, false, err
		}
		switch h.typ {
		case zack:
			if h.pos() == pos {
				z.acknowledged(pos - acked)
				return pos, false, nil
			}
		case zrpos:
			z.trouble(h.pos())
			return h.pos(), false, nil
		case znak:
			z.trouble(acked)
			return acked, false, nil
		case zskip:
			z.skip(src)
			return 0, true, nil
		case zabort, zfin, zferr:
			return 0, false, ErrRemoteCancel
		}
	}
}

// endFile sends ZEOF until the receiver is ready for the next file. The
// results are as for stream.
func (z *zsender) endFile(src *source) (next int64, done bool, err error) {
	for range zStalls {
		z.putBin(zeof, posArg(src.size))
		if err := z.flush(); err != nil {
			return 0, false, err
		}
	reply:
		for {
			// a window full of data may still be on its way at this point
			h, err := z.awaitHeader(timing.window)
			if err == ErrTimeout {
				break
			}
			if err != nil {
				return 0, false, err
			}
			switch h.typ {
			case zrinit:
				z.tr.finish(src.size)
				return 0, true, nil
			case zskip:
				z.skip(src)
				return 0, true, nil
			case zrpos:
				z.trouble(h.pos())
				return h.pos(), false, nil
			case znak:
				break reply
			case zabort, zfin, zferr:
				return 0, false, ErrRemoteCancel
			}
		}
		z.tr.retry("waiting for receiver")
	}
	return 0, false, ErrTimeout
}

// zreceiver is the receiving side of a session.
type zreceiver struct {
	zconn
	init [4]byte // argument of ZRINIT: capabilities and buffer size
	attn []byte  // what the sender wants to hear before a ZRPOS

	doubted int64 // position of the last data refused because of joined
}

func receiveZModem(p *port, tr *tracker, dir string) ([]string, error) {
	z := &zreceiver{zconn: zconn{p: p, tr: tr}, init: flagArg(canFDX | canOVIO | canFC32)}
	tr.cur.Total = -1
	tr.status("waiting for sender")
	return z.run(dir)
}

// run receives files until the sender ends the session.
func (z *zreceiver) run(dir string) ([]string, error) {
	var paths []string
	for {
		fi, err := z.waitFile()
		if err != nil || fi == nil {
			return paths, err
		}
		path, err := z.receiveFile(dir, *fi, len(paths))
		if err != nil {
			return paths, err
		}
		if path != "" {
			paths = append(paths, path)
		}
	}
}

// waitFile announces readiness and waits for the next file. It returns nil at
// the end of the session.
func (z *zreceiver) waitFile() (*fileInfo, error) {
	deadline := time.Now().Add(timing.start)
	reply, arg := byte(zrinit), z.init
	for {
		if err := z.sendHex(reply, arg); err != nil {
			return nil, err
		}
		reply, arg = zrinit, z.init

		h, err := z.readHeader(timing.startPoll, zAnyJunk)
		for err == nil && time.Now().Before(deadline) &&
			(h.typ == zdata || h.typ == zack || h.typ == znak || h.typ == zrinit) {
			// Left over from the previous file, or an echo of our own.
			h, err = z.readHeader(timing.startPoll, zAnyJunk)
		}
		if !time.Now().Before(deadline) {
			return nil, ErrTimeout
		}
		switch {
		case err == errZHeader:
			z.tr.retry("retrying file header")
			if err := z.p.purge(); err != nil {
				return nil, err
			}
			reply, arg = znak, [4]byte{}
			continue
		case err == ErrTimeout || err == errZGarbage:
			continue
		case err != nil:
			return nil, err
		}
		switch h.typ {
		case zfile, zsinit:
			data, _, err := z.readData(h)
			if err == errZData {
				z.tr.retry("retrying file header")
				if err := z.p.purge(); err != nil {
					return nil, err
				}
				reply, arg = znak, [4]byte{}
				continue
			}
			if err != nil {
				return nil, err
			}
			if h.typ == zfile {
				fi := parseFileInfo(data)
				if fi.size > maxZFileSize {
					return nil, fmt.Errorf("%s is too large for ZMODEM", safeName(fi.name))
				}
				return &fi, nil
			}
			attn, _, _ := bytes.Cut(data, []byte{0})
			z.attn = bytes.Clone(attn[:min(len(attn), zAttnLen)])
			reply, arg = zack, posArg(0)
		case zfreecnt:
			reply, arg = zack, posArg(math.MaxUint32)
		case zcommand:
			return nil, errors.New("the sender asked to run a command, which is not allowed")
		case zfin:
			return nil, z.finish()
		case zabort, zferr:
			return nil, ErrRemoteCancel
		}
		// Anything else, such as ZRQINIT or a repeated ZEOF, means that the
		// sender has yet to see our ZRINIT.
	}
}

// attention sends the string that makes the sender listen, if it asked for
// one. In it 0xDE stands for a pause of a second and 0xDD for a break, which
// a Link cannot send.
func (z *zreceiver) attention() error {
	for _, b := range z.attn {
		var err error
		switch b {
		case 0xdd:
		case 0xde:
			for end := time.Now().Add(timing.char); err == nil && time.Now().Before(end); {
				err = z.p.ctx.Err()
				time.Sleep(minRead)
			}
		default:
			err = z.p.write(b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// finish answers ZFIN and waits briefly for the sender's "OO" sign-off, so
// that it does not show up on the terminal. Some senders leave it out, and what
// comes instead, such as a shell prompt, goes back to the link.
func (z *zreceiver) finish() error {
	z.p.single, z.p.keep = true, true
	for range 3 {
		if err := z.sendHex(zfin, [4]byte{}); err != nil {
			return err
		}
		again, err := z.signOff()
		if err != nil {
			return err
		}
		if !again {
			break
		}
	}
	z.p.giveBack()
	return nil
}

// signOff reads what follows our ZFIN, and leaves it in kept if it is not part
// of the session. again is true if it is another ZFIN, because ours was lost.
func (z *zreceiver) signOff() (again bool, err error) {
	b, err := z.p.readByte(timing.char)
	if err == nil && b == xon { // some senders end every hex header with it
		b, err = z.p.readByte(timing.char)
	}
	switch {
	case err != nil:
	case b == 'O':
		if b, err = z.p.readByte(timing.char); err == nil && b == 'O' {
			z.p.kept = nil
		}
	case b == zpad:
		z.p.unread()
		var h zheader
		h, err = z.readHeader(timing.char, len("**\x18B"))
		if err == errZHeader || err == nil && h.typ == zfin {
			z.p.kept = nil
			return true, nil
		}
	}
	if err == ErrTimeout || err == errZGarbage {
		err = nil
	}
	return false, err
}

// receiveFile receives the file described by fi. It returns an empty path if
// the sender decided to skip it.
func (z *zreceiver) receiveFile(dir string, fi fileInfo, index int) (string, error) {
	out, err := createSink(dir, fi.name)
	if err != nil {
		return "", err
	}
	out.mtime = fi.mtime
	count := 0
	if fi.left > 0 {
		count = index + fi.left
	}
	z.tr.begin(safeName(fi.name), index, count, fi.size, "waiting for sender")

	skipped, err := z.receiveData(out)
	if err != nil || skipped {
		out.discard()
		if skipped {
			z.tr.close("skipped by sender")
		}
		return "", err
	}
	if err := out.commit(); err != nil {
		return "", err
	}
	z.tr.finish(out.n)
	return out.path, nil
}

// receiveData receives the contents of a file up to a valid ZEOF.
func (z *zreceiver) receiveData(out *sink) (skipped bool, err error) {
	var (
		fails      int  // errors since the last progress
		recovering bool // ZRPOS sent, waiting for the sender to react
	)
	// resync asks the sender to continue from what we have.
	resync := func() error {
		if fails++; fails > zRetries {
			return errTooManyErrors
		}
		recovering = true
		z.tr.retry(fmt.Sprintf("recovering at %d", out.n))
		if err := z.attention(); err != nil {
			return err
		}
		return z.sendHex(zrpos, posArg(out.n))
	}
	z.doubted = -1
	if err := z.sendHex(zrpos, posArg(0)); err != nil {
		return false, err
	}
	for {
		timeout, junk := timing.header, zGarbage
		if recovering {
			// Everything sent before the sender saw ZRPOS must be skipped.
			timeout, junk = timing.recovery, zInFlight
		}
		h, err := z.readHeader(timeout, junk)
		if err == errZHeader && recovering {
			continue // may well be a look-alike within the skipped data
		}
		if err == ErrTimeout || err == errZGarbage || err == errZHeader {
			if err := resync(); err != nil {
				return false, err
			}
			continue
		}
		if err != nil {
			return false, err
		}

		switch h.typ {
		case zdata:
			if h.pos() > out.n {
				err = resync()
				break
			}
			recovering = false
			before := out.n
			err = z.receiveFrame(out, h)
			if out.n > before {
				fails = 0
			}
			if err == errZData {
				err = resync()
			}
		case zeof:
			if h.pos() == out.n {
				return false, nil // waitFile sends the ZRINIT that confirms it
			}
			if !recovering { // else it was sent before our ZRPOS arrived
				err = resync()
			}
		case zfile, znak:
			err = resync() // our ZRPOS was lost
		case zskip:
			return true, nil
		case zabort, zfin, zferr:
			return false, ErrRemoteCancel
		}
		if err != nil {
			return false, err
		}
	}
}

// receiveFrame receives the subpackets of the ZDATA frame h. The frame may
// start before the end of what we have, in which case the overlap is ignored.
func (z *zreceiver) receiveFrame(out *sink, h zheader) error {
	pos := h.pos()
	for {
		data, end, err := z.readData(h)
		if err != nil {
			return err
		}
		if z.joined && z.doubted != pos {
			// If it comes again just the same, it is what the file holds.
			z.doubted = pos
			return errZData
		}
		if pos += int64(len(data)); pos > maxZFileSize {
			return errors.New("the file is too large for ZMODEM")
		}
		if fresh := pos - out.n; fresh > 0 {
			if _, err := out.Write(data[int64(len(data))-fresh:]); err != nil {
				return err
			}
		}
		z.tr.done(out.n, "receiving")
		if end == zcrcq || end == zcrcw {
			if err := z.sendHex(zack, posArg(pos)); err != nil {
				return err
			}
		}
		if end == zcrce || end == zcrcw {
			return nil
		}
	}
}
