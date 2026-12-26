// Package capture keeps the raw bytes a session sent and received, with
// direction and time, for the hex view; and writes session logs.
package capture

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// Dir is the direction of a byte.
type Dir byte

const (
	RX Dir = iota // received from the device
	TX            // sent to the device
)

// chunk marks where a run of bytes with one direction and arrival time begins.
type chunk struct {
	off uint64 // absolute offset of its first byte
	tx  uint64 // bytes sent, of all that came before it
	t   time.Time
	dir Dir
}

// Buffer holds the most recent bytes of a session. Offsets are absolute:
// they keep counting when old data is dropped. It is not safe for
// concurrent use; the session's lock covers it.
type Buffer struct {
	max    int
	runs   int    // most chunks kept, since at low speeds each byte makes one
	base   uint64 // absolute offset of data[0]
	data   []byte
	chunks []chunk
	tx     uint64 // bytes of direction TX ever added
}

// NewBuffer makes a buffer that keeps about max bytes.
func NewBuffer(max int) *Buffer {
	if max < 4096 {
		max = 4096
	}
	return &Buffer{max: max, runs: max/16 + 1024}
}

// Add records bytes.
func (b *Buffer) Add(dir Dir, p []byte, t time.Time) {
	if len(p) == 0 {
		return
	}
	// a new chunk when the direction changes or time has moved on
	if n := len(b.chunks); n == 0 || b.chunks[n-1].dir != dir || t.Sub(b.chunks[n-1].t) > 2*time.Millisecond {
		b.chunks = append(b.chunks, chunk{off: b.base + uint64(len(b.data)), tx: b.tx, t: t, dir: dir})
	}
	if dir == TX {
		b.tx += uint64(len(p))
	}
	b.data = append(b.data, p...)
	drop := 0
	if len(b.data) > b.max+b.max/2 {
		drop = len(b.data) - b.max
	}
	if n := len(b.chunks); n > b.runs+b.runs/2 {
		drop = max(drop, int(b.chunks[n-b.runs].off-b.base))
	}
	if drop > 0 {
		b.data = append(b.data[:0], b.data[drop:]...)
		b.base += uint64(drop)
		// keep the chunk that covers the new start
		i := sort.Search(len(b.chunks), func(i int) bool { return b.chunks[i].off > b.base }) - 1
		if i > 0 {
			b.chunks = append(b.chunks[:0], b.chunks[i:]...)
		}
		if len(b.chunks) > 0 && b.chunks[0].off < b.base {
			if b.chunks[0].dir == TX {
				b.chunks[0].tx += b.base - b.chunks[0].off
			}
			b.chunks[0].off = b.base
		}
	}
}

// Clear discards everything; offsets continue.
func (b *Buffer) Clear() {
	b.base += uint64(len(b.data))
	b.data, b.chunks = b.data[:0], b.chunks[:0]
}

// Start is the absolute offset of the oldest byte kept.
func (b *Buffer) Start() uint64 { return b.base }

// End is the absolute offset one past the newest byte.
func (b *Buffer) End() uint64 { return b.base + uint64(len(b.data)) }

// Bytes returns the bytes in [from, to), clipped to what is kept. The
// slice is only valid until the next Add.
func (b *Buffer) Bytes(from, to uint64) []byte {
	if from < b.base {
		from = b.base
	}
	if to > b.End() {
		to = b.End()
	}
	if from >= to {
		return nil
	}
	return b.data[from-b.base : to-b.base]
}

// At returns the direction and time of the byte at absolute offset off.
func (b *Buffer) At(off uint64) (Dir, time.Time) {
	i := sort.Search(len(b.chunks), func(i int) bool { return b.chunks[i].off > off }) - 1
	if i < 0 {
		return RX, time.Time{}
	}
	return b.chunks[i].dir, b.chunks[i].t
}

// Filter picks the bytes of one direction, or of both.
type Filter int

const (
	Both Filter = iota
	OnlyRX
	OnlyTX
)

// at converts an absolute offset within or at the end of chunk i to a
// position counted in the bytes that f picks.
func (b *Buffer) at(i int, off uint64, f Filter) uint64 {
	c := b.chunks[i]
	tx := c.tx
	if c.dir == TX {
		tx += off - c.off
	}
	switch f {
	case OnlyRX:
		return off - tx
	case OnlyTX:
		return tx
	}
	return off
}

func (b *Buffer) chunkEnd(i int) uint64 {
	if i+1 < len(b.chunks) {
		return b.chunks[i+1].off
	}
	return b.End()
}

// Range is the range of positions that Each covers for a filter. Positions
// count only the bytes picked, from the start of the session; for Both they
// are the absolute offsets.
func (b *Buffer) Range(f Filter) (start, end uint64) {
	switch f {
	case OnlyRX:
		end = b.End() - b.tx
	case OnlyTX:
		end = b.tx
	default:
		return b.base, b.End()
	}
	if len(b.chunks) == 0 {
		return end, end
	}
	return b.at(0, b.chunks[0].off, f), end
}

// Each calls fn for the runs of bytes at positions [from, to) of a filter,
// in order. pos is the position of p[0]; p is only valid during the call.
func (b *Buffer) Each(f Filter, from, to uint64, fn func(pos uint64, p []byte, dir Dir, t time.Time)) {
	i := sort.Search(len(b.chunks), func(i int) bool { return b.at(i, b.chunks[i].off, f) > from }) - 1
	for i = max(i, 0); i < len(b.chunks); i++ {
		c := b.chunks[i]
		if f == OnlyRX && c.dir != RX || f == OnlyTX && c.dir != TX {
			continue
		}
		pos, n := b.at(i, c.off, f), b.chunkEnd(i)-c.off
		if pos >= to {
			return
		}
		lo, hi := uint64(0), n
		if from > pos {
			lo = min(from-pos, n)
		}
		if to-pos < hi {
			hi = to - pos
		}
		if lo < hi {
			fn(pos+lo, b.Bytes(c.off+lo, c.off+hi), c.dir, c.t)
		}
	}
}

// Log formats.
const (
	FormatRaw  = "raw"  // received bytes exactly as they arrived
	FormatText = "text" // received text in UTF-8 as the screen shows it, optional line timestamps
	FormatHex  = "hex"  // both directions as a timestamped hex dump
)

// Logger writes a session log.
type Logger struct {
	f          *os.File
	w          *bufio.Writer
	format     string
	timestamps bool
	path       string
	line       textLine // text format: what is not written yet
	lastFlush  time.Time
}

// OpenLog starts a log file.
func OpenLog(path, format string, timestamps, appendTo bool) (*Logger, error) {
	flags := os.O_CREATE | os.O_WRONLY
	if appendTo {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return nil, err
	}
	return &Logger{f: f, w: bufio.NewWriterSize(f, 32<<10), format: format, timestamps: timestamps, path: path}, nil
}

// Path is the file being written.
func (l *Logger) Path() string { return l.path }

// Close writes what is left and closes the log.
func (l *Logger) Close() error {
	if l.format == FormatText {
		l.writeLine(false)
	}
	return errors.Join(l.w.Flush(), l.f.Close())
}

// Err is why writing the file failed, if it did. Nothing is written after that.
func (l *Logger) Err() error {
	_, err := l.w.Write(nil) // the writer keeps its first error
	return err
}

// Flush writes buffered output to the file. In the text format a line that has
// not ended stays behind, as it may still be edited.
func (l *Logger) Flush() { l.w.Flush() }

const stamp = "2006-01-02 15:04:05.000"

// Write records bytes.
func (l *Logger) Write(dir Dir, p []byte, t time.Time) {
	switch l.format {
	case FormatHex:
		l.hex(dir, p, t)
	case FormatText:
		if dir == RX {
			l.text(p, t)
		}
	default:
		if dir == RX {
			l.w.Write(p)
		}
	}
	if t.Sub(l.lastFlush) > time.Second {
		l.w.Flush()
		l.lastFlush = t
	}
}

func (l *Logger) hex(dir Dir, p []byte, t time.Time) {
	tag := "RX"
	if dir == TX {
		tag = "TX"
	}
	for len(p) > 0 {
		n := min(len(p), 16)
		var hx, asc strings.Builder
		for i := 0; i < 16; i++ {
			if i < n {
				fmt.Fprintf(&hx, "%02X ", p[i])
				if p[i] >= 0x20 && p[i] < 0x7f {
					asc.WriteByte(p[i])
				} else {
					asc.WriteByte('.')
				}
			} else {
				hx.WriteString("   ")
			}
			if i == 7 {
				hx.WriteByte(' ')
			}
		}
		if l.timestamps {
			fmt.Fprintf(l.w, "%s ", t.Format(stamp))
		}
		fmt.Fprintf(l.w, "%s  %s %s\r\n", tag, hx.String(), asc.String())
		p = p[n:]
	}
}
