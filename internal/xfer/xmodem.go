package xfer

import (
	"bytes"
	"errors"
	"fmt"
	"time"
)

// crcPrompt is sent by a receiver to ask for CRC-16 blocks.
const crcPrompt = 'C'

// eotTries bounds how often EOT is sent. A receiver may be busy writing the
// file to flash memory, so together they cover most of a minute.
const eotTries = 10

// errNoEOTAck is returned when the receiver never acknowledges EOT. The file
// may have arrived nevertheless, since the ACK itself can be lost.
var errNoEOTAck = errors.New("the receiver did not confirm the end of the file, which may be incomplete")

// xsender sends XMODEM blocks. YMODEM uses it too.
type xsender struct {
	p     *port
	tr    *tracker
	crc   bool // the receiver asked for CRC-16 rather than the checksum
	batch bool // YMODEM: a prompt for the next file may follow an ACK

	last bool // this is the block that ends a YMODEM batch

	silence int // blocks sent since the receiver last answered one
}

func sendXModem(p *port, tr *tracker, proto Protocol, path string) error {
	src, err := openSource(path)
	if err != nil {
		return err
	}
	defer src.close()

	tr.begin(src.name, 0, 1, src.size, "waiting for receiver")
	s := &xsender{p: p, tr: tr}
	if err := s.waitStart(timing.start); err != nil {
		return err
	}
	// A receiver that only knows the checksum will not know 1K blocks either.
	if err := s.sendData(src, proto == XModem1K && s.crc); err != nil {
		return err
	}
	if _, err = s.sendEOT(); err != nil {
		return err
	}
	tr.finish(src.size)
	return nil
}

// waitStart waits for the receiver's prompt and adopts the block check it
// asks for.
//
// A prompt counts only if nothing but prompts follows it for a moment, so
// that a "C" in text the device is still printing is not taken for one.
func (s *xsender) waitStart(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var prompt byte // the last thing received, if it was a prompt
	for seen := 0; seen < 8; {
		wait := time.Until(deadline)
		if prompt != 0 {
			wait = timing.eotQuiet
		}
		b, err := s.p.readReply(wait)
		if err == ErrTimeout && prompt != 0 {
			break
		}
		if err != nil {
			return err
		}
		switch {
		case b == crcPrompt || b == nak:
			prompt = b
			seen++
		case b == 'K' && prompt == crcPrompt:
			// CP/M programs ask for 1K blocks with "CK".
		default:
			prompt, seen = 0, 0
		}
		if prompt == 0 && time.Now().After(deadline) { // nothing but noise
			return ErrTimeout
		}
	}
	s.crc = prompt == crcPrompt
	return nil
}

// sendData sends the contents of src as blocks numbered from 1. Large blocks
// are used if big is set, except for a short remainder.
func (s *xsender) sendData(src *source, big bool) error {
	num := byte(1)
	off := int64(0)
	if src.size > 0 {
		n, err := s.sendFirst(src, big)
		if err != nil {
			return err
		}
		big = big && n != 128
		off, num = int64(n), 2
		s.tr.done(off, "sending")
	}
	for ; off < src.size; num++ {
		size := 128
		if big && src.size-off > 128 {
			size = 1024
		}
		n := int(min(int64(size), src.size-off))
		data, err := src.slice(off, n)
		if err != nil {
			return err
		}
		if err := s.sendBlock(num, data, size, sub, false, maxRetries); err != nil {
			return err
		}
		off += int64(n)
		s.tr.done(off, "sending")
	}
	return nil
}

// sendFirst sends the first data block and returns the number of bytes of
// the file in it. Until it has been acknowledged the choice of block size
// and check is open, so if the receiver keeps refusing the block, it is
// offered in the forms that simpler receivers know. A receiver may, for
// example, have given up asking for CRC just as the block was sent.
func (s *xsender) sendFirst(src *source, big bool) (int, error) {
	const tries = 2 // repeats of each form
	big = big && src.size > 128
	send := func(size, retries int) (int, error) {
		n := int(min(int64(size), src.size))
		data, err := src.slice(0, n)
		if err != nil {
			return 0, err
		}
		return n, s.sendBlock(1, data, size, sub, true, retries)
	}
	if big {
		if n, err := send(1024, tries); err != errTooManyErrors {
			return n, err
		}
		s.tr.status("trying 128-byte blocks")
	}
	if s.crc && !s.batch {
		if n, err := send(128, tries); err != errTooManyErrors {
			return n, err
		}
		s.tr.status("trying the checksum")
		s.crc = false
		if n, err := send(128, tries); err != errTooManyErrors {
			return n, err
		}
		s.crc = true
	}
	return send(128, maxRetries-2*tries)
}

// sendBlock sends one block, padded to size (128 or 1024), until it is
// acknowledged. first marks a block sent in response to a prompt, whose loss
// makes the receiver repeat the prompt instead of sending NAK.
func (s *xsender) sendBlock(num byte, data []byte, size int, pad byte, first bool, retries int) error {
	frame := make([]byte, 0, size+5)
	if size == 1024 {
		frame = append(frame, stx)
	} else {
		frame = append(frame, soh)
	}
	frame = append(frame, num, ^num)
	frame = append(frame, data...)
	frame = append(frame, bytes.Repeat([]byte{pad}, size-len(data))...)
	if s.crc {
		c := crc16(0, frame[3:])
		frame = append(frame, byte(c>>8), byte(c))
	} else {
		frame = append(frame, checksum8(frame[3:]))
	}

	if err := s.p.dropBuffered(); err != nil {
		return err
	}
	for try := 0; ; try++ {
		if err := s.p.write(frame...); err != nil {
			return err
		}
		ok, err := s.waitAck(first, len(frame))
		if ok && try > 0 {
			// The receiver may have got the block twice and be about to
			// acknowledge it twice, which must not count for the next one.
			err = s.p.purge()
		}
		if ok || err != nil && err != ErrTimeout {
			return err
		}
		if err == nil {
			s.silence = 0
		} else if s.silence++; s.silence > maxSilence {
			return ErrTimeout
		}
		if try >= retries {
			return errTooManyErrors
		}
		s.tr.retry(fmt.Sprintf("resending block %d", num))
		if err := s.p.drain(); err != nil {
			return err
		}
	}
}

// waitAck waits for the verdict on a block of size bytes: true for ACK,
// false for NAK.
func (s *xsender) waitAck(first bool, size int) (bool, error) {
	sent := time.Now()
	deadline := sent.Add(timing.ack + time.Duration(size)*timing.perByte)
	if s.last { // it matters little, and the receiver may have gone
		deadline = sent.Add(timing.eot)
	}
	for {
		b, err := s.p.readReply(time.Until(deadline))
		if err != nil {
			return false, err
		}
		switch {
		case b == ack:
			s.silence = 0
			return true, nil
		case b == nak:
			return false, nil
		case b == crcPrompt && first && time.Since(sent) > timing.settle:
			// The receiver did not get the block. An earlier prompt was
			// sent before the block got there; the receiver may now be
			// busy, erasing flash memory perhaps, and if it did miss the
			// block it will prompt again.
			return false, nil
		}
		if time.Now().After(deadline) {
			return false, ErrTimeout
		}
	}
}

// sendEOT ends the file, repeating EOT until it is acknowledged. Many receivers
// refuse the first one to be sure of it. prompted is true if the receiver's
// prompt for the next file of a batch was consumed.
func (s *xsender) sendEOT() (prompted bool, err error) {
	s.p.single = !s.batch
	for range eotTries {
		if err := s.p.write(eot); err != nil {
			return false, err
		}
		deadline := time.Now().Add(timing.eot)
		for {
			b, err := s.p.readReply(time.Until(deadline))
			if err == ErrTimeout || err == nil && b == nak {
				break
			}
			if err != nil {
				return false, err
			}
			if b == ack {
				return false, nil
			}
			if b == crcPrompt && s.batch {
				return true, nil // the ACK was lost
			}
			if time.Now().After(deadline) {
				break
			}
		}
	}
	return false, errNoEOTAck
}

// xreceiver receives XMODEM blocks. YMODEM uses it too.
type xreceiver struct {
	p    *port
	tr   *tracker
	crc  bool // blocks carry CRC-16 rather than the checksum
	auto bool // determine crc from the first block
	buf  [1024 + 2]byte
}

// blockEvent is the outcome of xreceiver.readBlock.
type blockEvent int

const (
	evBlock   blockEvent = iota // a valid block
	evEOT                       // end of file
	evTimeout                   // nothing arrived
	evBad                       // damaged data arrived and was purged
	evNoise                     // a byte arrived that does not start a block
)

func receiveXModem(p *port, tr *tracker, proto Protocol, dir, name string) ([]string, error) {
	out, err := createSink(dir, name)
	if err != nil {
		return nil, err
	}
	tr.begin(safeName(name), 0, 1, -1, "waiting for sender")
	r := &xreceiver{p: p, tr: tr, auto: true}

	// Prompt for what was asked for, but give a sender that only knows the
	// checksum a chance. The prompts alternate because the user may be slow to
	// start the sender. The first block shows which prompt it answered.
	prompt := func(try int) byte {
		if proto == XModem || try/4%2 == 1 {
			return nak
		}
		return crcPrompt
	}
	if err := r.receiveData(out, prompt); err != nil {
		out.discard()
		return nil, err
	}
	if err := out.commit(); err != nil {
		return nil, err
	}
	tr.finish(out.n)
	return []string{out.path}, nil
}

// receiveData prompts the sender and receives blocks from number 1 up to EOT.
// prompt returns the character for the given attempt to start the transfer.
func (r *xreceiver) receiveData(out *sink, prompt func(try int) byte) error {
	var (
		want     = byte(1)
		started  bool
		tries    int // prompts sent
		errs     int // consecutive errors
		now      = time.Now()
		deadline = now.Add(timing.start)
		poll     = now.Add(timing.startPoll) // time for the next prompt
	)
	if err := r.p.write(prompt(0)); err != nil {
		return err
	}
	for {
		timeout := timing.block
		if !started {
			timeout = time.Until(poll)
		}
		ev, num, data, err := r.readBlock(timeout, r.auto && !started)
		if err != nil {
			return err
		}
		if ev == evNoise {
			if !started {
				// Text that the device prints before it starts, or an echo
				// of the prompt. Answering it could go on for ever.
				if time.Now().Before(poll) {
					continue
				}
				ev = evTimeout
			} else if err := r.p.purge(); err != nil {
				return err
			}
		}
		reply := []byte{nak}
		switch ev {
		case evBlock:
			switch num {
			case want:
				if _, err := out.Write(data); err != nil {
					return err
				}
				if err := r.p.write(ack); err != nil {
					return err
				}
				want++
				started, errs = true, 0
				r.tr.done(out.n, "receiving")
				continue
			case want - 1:
				// Our ACK was lost and the sender repeated the block. Before
				// the first data block this is the YMODEM header, after which
				// the sender wants another prompt.
				reply = []byte{ack}
				if !started {
					reply = append(reply, prompt(tries))
				}
			default:
				return fmt.Errorf("lost synchronisation: got block %d, expected %d", num, want)
			}
		case evEOT:
			return r.p.write(ack)
		default:
			if !started {
				if time.Now().After(deadline) {
					return ErrTimeout
				}
				if ev == evTimeout {
					tries++
				}
				reply = []byte{prompt(tries)}
				poll = time.Now().Add(timing.startPoll)
			}
		}
		if started || ev != evTimeout {
			errs++
			r.tr.retry(fmt.Sprintf("retrying block %d", want))
			if errs > maxRetries {
				if ev == evTimeout {
					return ErrTimeout
				}
				return errTooManyErrors
			}
		}
		if err := r.p.write(reply...); err != nil {
			return err
		}
	}
}

var errBlock = errors.New("damaged block")

// readBlock waits up to timeout for a block or EOT. With detect set it works
// out the block check from the block and records it in r.crc. The data
// returned is valid until the next call.
func (r *xreceiver) readBlock(timeout time.Duration, detect bool) (ev blockEvent, num byte, data []byte, err error) {
	b, err := r.p.readReply(timeout)
	if err == ErrTimeout {
		return evTimeout, 0, nil, nil
	}
	if err != nil {
		return 0, 0, nil, err
	}
	switch b {
	case soh:
		num, data, err = r.readBody(128, detect)
	case stx:
		num, data, err = r.readBody(1024, detect)
	case eot:
		// Only repeats follow a genuine EOT, if we were slow to answer. If
		// anything else does, this is a block with a damaged start, and
		// accepting it would truncate the file.
		for n := 0; n < eotTries && err == nil && b == eot; n++ {
			b, err = r.p.readReply(timing.eotQuiet)
		}
		if err == ErrTimeout {
			return evEOT, 0, nil, nil
		} else if err == nil {
			err = errBlock
		}
	default:
		return evNoise, 0, nil, nil
	}
	switch err {
	case nil:
		return evBlock, num, data, nil
	case errBlock, ErrTimeout:
		return evBad, 0, nil, r.p.purge()
	}
	return 0, 0, nil, err
}

// readBody reads and verifies the part of a block after its first byte.
func (r *xreceiver) readBody(size int, detect bool) (num byte, data []byte, err error) {
	var hdr [2]byte
	for i := range hdr {
		if hdr[i], err = r.p.readByte(timing.char); err != nil {
			return 0, nil, err
		}
	}
	if hdr[0] != ^hdr[1] {
		return 0, nil, errBlock
	}
	n := size + 1
	if r.crc && !detect {
		n++
	}
	for i := range n {
		if r.buf[i], err = r.p.readByte(timing.char); err != nil {
			return 0, nil, err
		}
	}
	data = r.buf[:size]
	crc := r.crc
	if detect {
		b, err := r.p.readByte(timing.eotQuiet)
		if err != nil && err != ErrTimeout {
			return 0, nil, err
		}
		crc = err == nil
		r.buf[size+1] = b
	}
	if crc && crc16(0, r.buf[:size+2]) != 0 || !crc && checksum8(data) != r.buf[size] {
		return 0, nil, errBlock
	}
	if detect {
		r.crc = crc
	}
	return hdr[0], data, nil
}
