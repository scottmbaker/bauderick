package xfer

import (
	"errors"
	"fmt"
	"time"
)

func sendYModem(p *port, tr *tracker, paths []string) error {
	s := &xsender{p: p, tr: tr, batch: true}
	prompted := false
	for i, path := range paths {
		var err error
		if prompted, err = s.sendYFile(path, i, len(paths), prompted); err != nil {
			return err
		}
	}

	// An empty block 0 ends the batch. Every file has been acknowledged, so it
	// is not an error if the receiver does not acknowledge this block, nor if
	// it does not ask for it: a boot loader may have started the program by now.
	tr.status("finishing")
	if !prompted {
		if err := s.waitStart(2 * timing.eot); err == ErrTimeout {
			return nil
		} else if err != nil {
			return err
		}
	}
	p.single = true
	s.last = true
	err := s.sendBlock(0, nil, 128, 0, true, 1)
	if err == ErrTimeout || err == errTooManyErrors {
		return nil
	}
	return err
}

// sendYFile sends one file of a batch. prompted says whether the receiver's
// prompt for it has been consumed already, and the result says the same for
// the file after it.
func (s *xsender) sendYFile(path string, index, count int, prompted bool) (bool, error) {
	src, err := openSource(path)
	if err != nil {
		return false, err
	}
	defer src.close()

	s.tr.begin(src.name, index, count, src.size, "waiting for receiver")
	if !prompted {
		if err := s.waitStart(timing.start); err != nil {
			return false, err
		}
	}
	info := src.info()
	size := 128
	if len(info) >= size {
		size = 1024
	}
	if len(info) >= size {
		return false, fmt.Errorf("%s: name is too long for YMODEM", src.name)
	}
	if err := s.sendBlock(0, info, size, 0, true, maxRetries); err != nil {
		return false, err
	}
	// The receiver prompts again for the data, though perhaps not until it
	// has erased its flash memory. Go ahead without the prompt if it seems to
	// have been lost. The kind of block check is settled by now.
	crc := s.crc
	if err := s.waitStart(timing.ack); err != nil && err != ErrTimeout {
		return false, err
	}
	s.crc = crc
	if err := s.sendData(src, s.crc); err != nil {
		return false, err
	}
	if prompted, err = s.sendEOT(); err != nil {
		return false, err
	}
	s.tr.finish(src.size)
	return prompted, nil
}

func receiveYModem(p *port, tr *tracker, dir string) ([]string, error) {
	r := &xreceiver{p: p, tr: tr, crc: true}
	tr.cur.Total = -1
	tr.status("waiting for sender")
	var paths []string
	for {
		block, err := r.readHeader(len(paths) == 0)
		if err != nil {
			return paths, err
		}
		if block[0] == 0 { // end of batch
			return paths, p.write(ack)
		}
		path, err := r.receiveYFile(dir, parseFileInfo(block), len(paths))
		if err != nil {
			return paths, err
		}
		paths = append(paths, path)
	}
}

// readHeader prompts for and returns block 0, leaving it unacknowledged.
func (r *xreceiver) readHeader(first bool) ([]byte, error) {
	deadline := time.Now().Add(timing.start)
	reply := []byte{crcPrompt}
	for {
		if err := r.p.write(reply...); err != nil {
			return nil, err
		}
		reply = []byte{crcPrompt}
		poll := time.Now().Add(timing.startPoll)
		ev, num, data, err := r.readBlock(timing.startPoll, false)
		for err == nil && ev == evNoise && time.Now().Before(poll) {
			// text from the device, or an echo of the prompt
			ev, num, data, err = r.readBlock(time.Until(poll), false)
		}
		switch {
		case err != nil:
			return nil, err
		case ev == evBlock && num == 0:
			return data, nil
		case ev == evBlock && num == 1 && first:
			return nil, errors.New("the sender is using XMODEM, not YMODEM")
		case ev == evEOT:
			// The previous file's EOT again: our ACK was lost.
			reply = []byte{ack, crcPrompt}
		case ev == evBad:
			r.tr.retry("retrying file header")
		}
		if time.Now().After(deadline) {
			return nil, ErrTimeout
		}
	}
}

// receiveYFile acknowledges the header fi and receives the file it announces.
func (r *xreceiver) receiveYFile(dir string, fi fileInfo, index int) (string, error) {
	out, err := createSink(dir, fi.name)
	if err != nil {
		return "", err
	}
	out.limit, out.mtime = fi.size, fi.mtime
	r.tr.begin(safeName(fi.name), index, 0, fi.size, "waiting for sender")

	err = r.p.write(ack)
	if err == nil {
		err = r.receiveData(out, func(int) byte { return crcPrompt })
	}
	if err == nil && out.n < fi.size {
		err = fmt.Errorf("%s: received only %d of %d bytes", fi.name, out.n, fi.size)
	}
	if err != nil {
		out.discard()
		return "", err
	}
	if err := out.commit(); err != nil {
		return "", err
	}
	r.tr.finish(out.n)
	return out.path, nil
}
