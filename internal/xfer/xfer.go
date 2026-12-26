// Package xfer implements the XMODEM, YMODEM and ZMODEM file transfer
// protocols over an arbitrary byte channel.
//
// Send and Receive own the Link for the duration of the call. Both return
// ErrCancelled when their context is cancelled, after telling the remote side
// to give up.
package xfer

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Link is the byte channel to the remote device. Read blocks up to timeout
// and returns ErrTimeout (with n == 0) if nothing arrived. Read should return
// as soon as any data is available rather than wait to fill p.
type Link interface {
	Read(p []byte, timeout time.Duration) (int, error)
	Write(p []byte) (int, error)
}

// Unreader is implemented by a Link that can take back bytes that were read
// from it. Receive returns text that follows a ZMODEM session this way; with
// a Link that cannot take it back, the text is lost.
type Unreader interface {
	// Unread puts p in front of what is still to be read.
	Unread(p []byte)
}

// ErrTimeout is returned by Link.Read when no data arrived in time.
var ErrTimeout = errors.New("timeout")

// ErrCancelled is returned when a transfer is cancelled through its context.
// ErrRemoteCancel wraps it, so errors.Is tells whether either side cancelled.
var ErrCancelled = errors.New("transfer cancelled")

// ErrRemoteCancel is returned when the remote side cancels a transfer. It
// wraps ErrCancelled.
var ErrRemoteCancel = fmt.Errorf("%w by the remote side", ErrCancelled)

// Protocol identifies a file transfer protocol.
type Protocol int

// The supported protocols.
const (
	XModem    Protocol = iota // 128-byte blocks, checksum
	XModemCRC                 // 128-byte blocks, CRC-16
	XModem1K                  // 1024-byte blocks, CRC-16
	YModem                    // batch, 1K blocks, CRC-16, block 0 with name and size
	ZModem                    // batch, streaming, CRC-16 or CRC-32
)

var protocolNames = [...]string{"XMODEM", "XMODEM-CRC", "XMODEM-1K", "YMODEM", "ZMODEM"}

// String returns the display name of the protocol.
func (p Protocol) String() string {
	if p < 0 || int(p) >= len(protocolNames) {
		return fmt.Sprintf("Protocol(%d)", int(p))
	}
	return protocolNames[p]
}

// ProtocolNames returns the display names of all protocols, indexed by
// Protocol value.
func ProtocolNames() []string {
	return append([]string(nil), protocolNames[:]...)
}

// ParseProtocol converts a name as returned by String to a Protocol. Case,
// spaces, hyphens and underscores are ignored.
func ParseProtocol(s string) (Protocol, bool) {
	norm := func(s string) string {
		return strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToUpper(s))
	}
	for i, n := range protocolNames {
		if norm(n) == norm(s) {
			return Protocol(i), true
		}
	}
	return 0, false
}

// Progress is reported as a transfer runs. Routine updates are limited in
// rate, but the last one of each file always has the final Done. Its Status is
// "done" if the file was transferred. A transfer that does not succeed ends
// with the Status "cancelled" or "failed", and Done tells how far it got.
type Progress struct {
	File   string // name of the file in progress
	Index  int    // 0-based index in the batch
	Count  int    // files in the batch (0 if unknown)
	Done   int64  // bytes transferred of this file
	Total  int64  // size of this file, or -1 if unknown
	Errors int    // retries so far
	Status string // short human-readable state, e.g. "waiting for receiver"
}

// Send sends the named files. XMODEM variants send exactly one file.
//
// The files are checked before anything is transmitted. progress may be nil;
// it is called from the calling goroutine and should return quickly.
//
// XMODEM pads the last block with SUB (0x1A), so the receiver of an XMODEM
// transfer usually ends up with a slightly longer file.
//
// A ZMODEM receiver may refuse a file, usually because it has one of that
// name. The rest of the batch is sent regardless, and the error returned at
// the end names the files refused.
func Send(ctx context.Context, l Link, p Protocol, paths []string, progress func(Progress)) error {
	if p < XModem || p > ZModem {
		return fmt.Errorf("unknown protocol %v", p)
	}
	if len(paths) == 0 {
		return errors.New("no files to send")
	}
	if p <= XModem1K && len(paths) != 1 {
		return fmt.Errorf("%v can send only one file at a time", p)
	}
	for _, path := range paths {
		src, err := openSource(path)
		if err != nil {
			return err
		}
		src.close()
		if p == ZModem && src.size > maxZFileSize {
			return fmt.Errorf("%s is too large for ZMODEM", path)
		}
	}

	pt := &port{ctx: ctx, l: l}
	tr := &tracker{fn: progress}
	var err error
	switch p {
	case YModem:
		err = sendYModem(pt, tr, paths)
	case ZModem:
		err = sendZModem(pt, tr, paths)
	default:
		err = sendXModem(pt, tr, p, paths[0])
	}
	err = pt.finish(err, p)
	tr.end(err)
	return err
}

// Receive receives into dir and returns the paths written. For XMODEM
// variants (which carry no file name) name is the file name to use inside
// dir; for YMODEM and ZMODEM name is ignored and names come from the sender,
// reduced to a safe base name. Existing files are never overwritten: a
// numeric suffix is added to the new file's name instead.
//
// XMODEM does not convey the length of the file, so the SUB (0x1A) padding of
// the last block is left in place.
//
// A file that is not received completely is deleted. On error the returned
// slice lists the files of the batch that did complete.
func Receive(ctx context.Context, l Link, p Protocol, dir, name string, progress func(Progress)) ([]string, error) {
	if p < XModem || p > ZModem {
		return nil, fmt.Errorf("unknown protocol %v", p)
	}
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, err
	}

	pt := &port{ctx: ctx, l: l}
	tr := &tracker{fn: progress}
	var paths []string
	var err error
	switch p {
	case YModem:
		paths, err = receiveYModem(pt, tr, dir)
	case ZModem:
		paths, err = receiveZModem(pt, tr, dir)
	default:
		paths, err = receiveXModem(pt, tr, p, dir, name)
	}
	err = pt.finish(err, p)
	tr.end(err)
	return paths, err
}

// timings holds every protocol timeout.
type timings struct {
	start     time.Duration // how long to wait for the other side to begin
	startPoll time.Duration // interval between prompts while waiting to begin
	block     time.Duration // X/YMODEM receiver: wait for the next block
	ack       time.Duration // X/YMODEM sender: wait for ACK; must exceed block
	perByte   time.Duration // added to ack for each byte of the block
	eot       time.Duration // X/YMODEM sender: wait for ACK of EOT
	char      time.Duration // longest pause inside a block or header
	quiet     time.Duration // silence that ends a line purge
	eotQuiet  time.Duration // silence that must follow a genuine EOT
	settle    time.Duration // age below which a repeated prompt is taken as stale
	header    time.Duration // ZMODEM: wait for a header in normal operation
	window    time.Duration // ZMODEM sender: wait for the receiver to catch up
	recovery  time.Duration // ZMODEM receiver: silence before repeating ZRPOS
}

var timing = timings{
	start:     60 * time.Second,
	startPoll: 3 * time.Second,
	block:     10 * time.Second,
	ack:       15 * time.Second,
	perByte:   35 * time.Millisecond, // 300 baud, if the driver buffers it all
	eot:       5 * time.Second,
	char:      time.Second,
	quiet:     300 * time.Millisecond,
	eotQuiet:  100 * time.Millisecond,
	settle:    time.Second,
	header:    10 * time.Second,
	window:    45 * time.Second,
	recovery:  2 * time.Second,
}

const (
	// maxRead bounds a single Link.Read so that cancellation is noticed.
	maxRead = 50 * time.Millisecond
	// minRead is the timeout used for a poll. It is not zero because a Link
	// might give zero a special meaning.
	minRead = time.Millisecond
	// maxRetries is the number of consecutive failures tolerated.
	maxRetries = 10
	// maxSilence is the number of blocks in a row that an X/YMODEM sender
	// sends without any reply before it gives up.
	maxSilence = 4
)

// Control characters.
const (
	soh  = 0x01
	stx  = 0x02
	eot  = 0x04
	ack  = 0x06
	bs   = 0x08
	xon  = 0x11
	xoff = 0x13
	nak  = 0x15
	can  = 0x18
	sub  = 0x1a
)

var errTooManyErrors = errors.New("too many errors, giving up")

// skippedError reports files that the receiver refused. The session itself
// ended well, so there is nothing to cancel.
type skippedError struct{ names []string }

func (e *skippedError) Error() string {
	if len(e.names) == 1 {
		return fmt.Sprintf("the receiver skipped %s; it may already have a file of that name", e.names[0])
	}
	return fmt.Sprintf("the receiver skipped %d files, which it may already have: %s", len(e.names), strings.Join(e.names, ", "))
}

// linkError wraps an error of the Link itself, after which there is no point
// in talking to the other side.
type linkError struct{ err error }

func (e *linkError) Error() string { return "link: " + e.err.Error() }
func (e *linkError) Unwrap() error { return e.err }

// port adds buffering, cancellation and purging to a Link.
type port struct {
	ctx  context.Context
	l    Link
	buf  [4096]byte
	r, w int
	// single makes the port read one byte at a time. It is set for the last
	// exchange of a transfer, so that whatever the remote prints afterwards
	// (a shell prompt, usually) stays in the Link for the terminal.
	single bool
	// keep makes readByte collect what it returns in kept, for giveBack.
	keep bool
	kept []byte
}

// finish maps the outcome of a transfer to the error returned to the caller,
// telling the remote side to stop if the transfer failed on our side.
func (p *port) finish(err error, proto Protocol) error {
	if err == nil {
		return nil
	}
	var le *linkError
	var skipped *skippedError
	if errors.Is(err, ErrRemoteCancel) || errors.As(err, &le) || errors.As(err, &skipped) {
		return err
	}
	// A run of CANs makes the other side give up, whichever protocol it is
	// in. The backspaces rub them out again if it has already gone back to a
	// command prompt. The ZMODEM specification asks for ten of them.
	n := 8
	if proto == ZModem {
		n = 10
	}
	seq := append(bytes.Repeat([]byte{can}, 8), bytes.Repeat([]byte{bs}, n)...)
	p.l.Write(seq) // best effort: the transfer has failed already
	if p.ctx.Err() != nil {
		return ErrCancelled
	}
	if errors.Is(err, ErrTimeout) {
		return errors.New("no response from the remote side")
	}
	return err
}

// fill replaces the (empty) buffer with new data from the link.
func (p *port) fill(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	size := len(p.buf)
	if p.single {
		size = 1
	}
	for {
		if p.ctx.Err() != nil {
			return ErrCancelled
		}
		d := min(max(time.Until(deadline), minRead), maxRead)
		n, err := p.l.Read(p.buf[:size], d)
		if n > 0 {
			p.r, p.w = 0, n
			return nil // a simultaneous error will show up again
		}
		if err != nil && !errors.Is(err, ErrTimeout) {
			return &linkError{err}
		}
		if !time.Now().Before(deadline) {
			return ErrTimeout
		}
		if err == nil {
			time.Sleep(minRead) // do not spin on a Link that returns 0, nil
		}
	}
}

// readByte returns the next byte, or ErrTimeout.
func (p *port) readByte(timeout time.Duration) (byte, error) {
	if p.r == p.w {
		if err := p.fill(timeout); err != nil {
			return 0, err
		}
	}
	b := p.buf[p.r]
	p.r++
	if p.keep {
		p.kept = append(p.kept, b)
	}
	return b, nil
}

// unread puts back the byte just returned by readByte.
func (p *port) unread() {
	p.r--
	if p.keep {
		p.kept = p.kept[:len(p.kept)-1]
	}
}

// giveBack returns the bytes in kept, and those not read yet, to the link.
func (p *port) giveBack() {
	rest := append(p.kept, p.buf[p.r:p.w]...)
	p.kept, p.r = nil, p.w
	if u, ok := p.l.(Unreader); ok && len(rest) > 0 {
		u.Unread(rest)
	}
}

// readReply is like readByte but returns ErrRemoteCancel for two CANs in a
// row, which is how X/YMODEM peers cancel. A lone CAN is returned as is.
func (p *port) readReply(timeout time.Duration) (byte, error) {
	b, err := p.readByte(timeout)
	if err != nil || b != can {
		return b, err
	}
	b, err = p.readByte(timing.char)
	switch {
	case err == ErrTimeout:
		return can, nil
	case err != nil:
		return 0, err
	case b == can:
		return 0, ErrRemoteCancel
	}
	p.unread()
	return can, nil
}

// write sends all of b. It is not interrupted by cancellation once begun, so
// that a cancel sequence never lands inside an X/YMODEM block.
func (p *port) write(b ...byte) error {
	if p.ctx.Err() != nil {
		return ErrCancelled
	}
	for len(b) > 0 {
		n, err := p.l.Write(b)
		if err != nil {
			return &linkError{err}
		}
		if n <= 0 {
			return &linkError{io.ErrShortWrite}
		}
		b = b[n:]
	}
	return nil
}

// dropBuffered discards input that was already read from the link, except
// that a cancel request in it is honoured.
func (p *port) dropBuffered() error {
	cancelled := bytes.Contains(p.buf[p.r:p.w], []byte{can, can})
	p.r = p.w
	if cancelled {
		return ErrRemoteCancel
	}
	return nil
}

// drain discards all input that has arrived so far, honouring cancellation.
func (p *port) drain() error {
	for {
		if err := p.dropBuffered(); err != nil {
			return err
		}
		if err := p.fill(minRead); err == ErrTimeout {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// purge discards input until the line has been quiet for a moment. The data
// is presumed to be the remains of a damaged block and is not interpreted.
func (p *port) purge() error {
	limit := time.Now().Add(timing.block)
	for {
		p.r = p.w
		if err := p.fill(timing.quiet); err == ErrTimeout {
			return nil
		} else if err != nil {
			return err
		}
		if time.Now().After(limit) {
			p.r = p.w
			return nil
		}
	}
}

// tracker maintains and publishes the Progress of a transfer.
type tracker struct {
	fn   func(Progress)
	cur  Progress
	last time.Time
	// outcome is the final status of the last file that was finished.
	outcome string
}

// progressInterval limits how often routine progress is published.
const progressInterval = 50 * time.Millisecond

func (t *tracker) publish() {
	t.last = time.Now()
	if t.fn != nil {
		t.fn(t.cur)
	}
}

// begin starts a new file, with the given state.
func (t *tracker) begin(name string, index, count int, total int64, status string) {
	t.cur.File, t.cur.Index, t.cur.Count = name, index, count
	t.cur.Done, t.cur.Total, t.cur.Status = 0, total, status
	t.publish()
}

// status publishes a change of state.
func (t *tracker) status(s string) {
	if t.cur.Status != s {
		t.cur.Status = s
		t.publish()
	}
}

// done records the position in the file, with the given state.
func (t *tracker) done(n int64, status string) {
	t.cur.Done = n
	if t.cur.Status != status || n == t.cur.Total || time.Since(t.last) >= progressInterval {
		t.cur.Status = status
		t.publish()
	}
}

// finish publishes the end of a file that was transferred, all n bytes of it.
func (t *tracker) finish(n int64) {
	t.cur.Done = n
	if t.cur.Total >= 0 {
		t.cur.Total = n // the sender may have announced another size
	}
	t.close("done")
}

// close publishes the last position in a file and what became of it.
func (t *tracker) close(outcome string) {
	t.cur.Status, t.outcome = outcome, outcome
	t.publish()
}

// end publishes the end of the transfer, given its result.
func (t *tracker) end(err error) {
	var skipped *skippedError
	switch {
	case err == nil || errors.As(err, &skipped):
		// A status published after the last file ended, such as
		// "finishing", is over: show how that file ended.
		if t.outcome != "" {
			t.status(t.outcome)
		} else {
			t.status("done") // there were no files
		}
	case errors.Is(err, ErrCancelled):
		t.close("cancelled")
	default:
		t.close("failed")
	}
}

// retry counts an error and publishes the reason.
func (t *tracker) retry(status string) {
	t.cur.Errors++
	t.cur.Status = status
	t.publish()
}

// source is a file being sent. Its size is fixed when it is opened.
type source struct {
	f     *os.File
	name  string // base name
	size  int64
	mtime time.Time
	buf   []byte // cached part of the file
	off   int64  // offset of buf
}

func openSource(path string) (*source, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return &source{f: f, name: filepath.Base(path), size: fi.Size(), mtime: fi.ModTime()}, nil
}

func (s *source) close() { s.f.Close() }

// slice returns the n bytes at offset off, which must lie within size. The
// result is valid until the next call.
func (s *source) slice(off int64, n int) ([]byte, error) {
	if off < s.off || off+int64(n) > s.off+int64(len(s.buf)) {
		want := int(min(max(int64(n), 64<<10), s.size-off))
		if cap(s.buf) < want {
			s.buf = make([]byte, want)
		}
		s.buf, s.off = s.buf[:want], off
		if got, err := s.f.ReadAt(s.buf, off); got < want {
			s.buf = s.buf[:0]
			if err == io.EOF {
				err = errors.New("file was truncated during the transfer")
			}
			return nil, fmt.Errorf("%s: %w", s.name, err)
		}
	}
	i := int(off - s.off)
	return s.buf[i : i+n], nil
}

// info returns the file information that YMODEM block 0 and the ZMODEM ZFILE
// subpacket have in common: name, NUL, decimal size, octal time, octal mode.
func (s *source) info() []byte {
	return fmt.Appendf(nil, "%s\x00%d %o 100644", s.name, s.size, max(s.mtime.Unix(), 0))
}

// fileInfo is the decoded form of source.info, as sent by the other side.
type fileInfo struct {
	name  string
	size  int64     // -1 if not given
	mtime time.Time // zero if not given
	left  int       // ZMODEM: files remaining including this one, 0 if not given
}

func parseFileInfo(b []byte) fileInfo {
	name, rest, _ := bytes.Cut(b, []byte{0})
	rest, _, _ = bytes.Cut(rest, []byte{0})
	fi := fileInfo{name: string(name), size: -1}
	fields := strings.Fields(string(rest))
	if len(fields) > 0 {
		if n, err := strconv.ParseInt(fields[0], 10, 64); err == nil && n >= 0 {
			fi.size = n
		}
	}
	if len(fields) > 1 {
		if n, err := strconv.ParseInt(fields[1], 8, 64); err == nil && n > 0 {
			fi.mtime = time.Unix(n, 0)
		}
	}
	if len(fields) > 4 {
		if n, err := strconv.Atoi(fields[4]); err == nil && n > 0 {
			fi.left = n
		}
	}
	return fi
}

// safeName reduces a name from the remote side to a base name that is valid
// on every platform and cannot refer to anything outside its directory.
func safeName(name string) string {
	name = strings.ToValidUTF8(name, "_")
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.Map(func(r rune) rune {
		// format characters include those that reverse the direction of the
		// text and so make a name read differently
		if unicode.In(r, unicode.Cc, unicode.Cf) || strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, name)
	for len(name) > 200 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	name = strings.TrimRight(name, ". ") // also disposes of "." and ".."
	if name == "" {
		return "received"
	}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimSpace(stem))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return "_" + name
	}
	// COM1 to COM9 and LPT1 to LPT9, including the superscript digits.
	if s, ok := strings.CutPrefix(stem, "COM"); ok || strings.HasPrefix(stem, "LPT") {
		if !ok {
			s = stem[3:]
		}
		if utf8.RuneCountInString(s) == 1 && strings.Contains("0123456789¹²³", s) {
			return "_" + name
		}
	}
	return name
}

// sink is a file being received.
type sink struct {
	f     *os.File
	w     *bufio.Writer
	path  string
	limit int64 // write no more than this many bytes; -1 for no limit
	n     int64 // bytes written
	mtime time.Time
}

// createSink creates a new file in dir, choosing a name that is not taken.
func createSink(dir, name string) (*sink, error) {
	name = safeName(name)
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" { // a dot file has no extension
		stem, ext = name, ""
	}
	for i := 0; i < 10000; i++ {
		if i > 0 {
			name = fmt.Sprintf("%s-%d%s", stem, i, ext)
		}
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
		if err == nil {
			return &sink{f: f, w: bufio.NewWriterSize(f, 64<<10), path: path, limit: -1}, nil
		}
		// A directory of that name may be reported as something other than
		// "exists", so look for ourselves.
		if _, serr := os.Lstat(path); !errors.Is(err, os.ErrExist) && serr != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("cannot find an unused name for %s in %s", name, dir)
}

// Write appends p, ignoring anything beyond the limit.
func (s *sink) Write(p []byte) (int, error) {
	total := len(p)
	if s.limit >= 0 && int64(len(p)) > s.limit-s.n {
		p = p[:s.limit-s.n]
	}
	n, err := s.w.Write(p)
	s.n += int64(n)
	if err != nil {
		return n, err
	}
	return total, nil
}

// commit completes the file.
func (s *sink) commit() error {
	err := s.w.Flush()
	if cerr := s.f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(s.path)
		return err
	}
	if !s.mtime.IsZero() {
		os.Chtimes(s.path, s.mtime, s.mtime) // cosmetic, so errors do not matter
	}
	return nil
}

// discard abandons an incomplete file.
func (s *sink) discard() {
	s.f.Close()
	os.Remove(s.path)
}
