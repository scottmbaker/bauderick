package script

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"time"
)

const (
	// inputCap bounds received data that a script has not consumed; beyond
	// it the oldest is discarded.
	inputCap = 1 << 20
	// pollSlice is the longest single wait on the reader, and so the longest
	// a blocked script takes to notice Stop.
	pollSlice = 25 * time.Millisecond
)

// deadline is the end of a wait, or never.
type deadline struct {
	at    time.Time
	never bool
	past  bool // it has passed, and what had arrived by then was taken
}

// drainTime bounds the taking of data that is waiting when a deadline has
// passed, as a device may send faster than the data can be looked at.
const drainTime = 200 * time.Millisecond

// input is the received data of one run, buffered from when it started.
type input struct {
	ctx    context.Context
	rd     Reader
	chunk  []byte
	buf    []byte // received and not yet consumed
	off    int64  // stream position of buf[0]
	skipLF bool   // a line ended in CR; an LF arriving next belongs to it
}

func newInput(ctx context.Context, rd Reader) *input {
	return &input{ctx: ctx, rd: rd, chunk: make([]byte, 32<<10)}
}

// fill waits for more data and appends it to buf. It returns false if none
// came before the deadline. Once the deadline has passed, it takes whatever
// is waiting, and after that returns false even if more has come.
func (in *input) fill(dl *deadline) (bool, error) {
	if !dl.never && !time.Now().Before(dl.at) {
		if dl.past {
			return false, nil
		}
		dl.past = true
		got := false
		for end := time.Now().Add(drainTime); ; {
			ok, err := in.fillOnce(&deadline{at: dl.at})
			if err != nil && !got {
				return false, err // else it will show up again
			}
			if !ok || time.Now().After(end) {
				return got || ok, nil
			}
			got = true
		}
	}
	return in.fillOnce(dl)
}

// fillOnce is fill for a single piece of data.
func (in *input) fillOnce(dl *deadline) (bool, error) {
	for {
		if in.ctx.Err() != nil {
			return false, ErrStopped
		}
		wait := pollSlice
		last := false
		if !dl.never {
			if left := time.Until(dl.at); left <= wait {
				wait, last = max(left, 0), true
			}
		}
		n, err := in.rd.Read(in.chunk, wait)
		p := in.chunk[:n]
		if n > 0 && in.skipLF {
			in.skipLF = false
			if p[0] == '\n' {
				p = p[1:]
			}
		}
		if len(p) > 0 {
			in.buf = append(in.buf, p...)
			if over := len(in.buf) - inputCap; over > 0 {
				in.take(over)
			}
			return true, nil
		}
		if err != nil && !errors.Is(err, ErrTimeout) {
			return false, err
		}
		if last && n == 0 && !time.Now().Before(dl.at) {
			return false, nil
		}
	}
}

// take removes and returns the first n bytes of buf.
func (in *input) take(n int) []byte {
	b := in.buf[:n:n]
	in.buf = in.buf[n:]
	in.off += int64(n)
	return b
}

// flush discards everything received so far.
func (in *input) flush() {
	in.take(len(in.buf))
	in.buf = nil
	in.skipLF = false
	in.rd.Flush()
}

// pattern is something expect looks for: a literal, or a regex if re is set.
type pattern struct {
	lit []byte
	re  *regexp.Regexp
}

// find returns submatch indices as regexp does, or nil. Literals are looked
// for only at or after from.
func (p *pattern) find(buf []byte, from int) []int {
	if p.re != nil {
		return p.re.FindSubmatchIndex(buf)
	}
	i := bytes.Index(buf[from:], p.lit)
	if i < 0 {
		return nil
	}
	return []int{from + i, from + i + len(p.lit)}
}

// match is the result of a successful expect.
type match struct {
	index  int // which pattern
	before []byte
	text   []byte
	groups [][]byte // regex submatches; nil entries did not take part
}

// expect waits for the first of pats to appear and consumes the input up to
// the end of it. If several are present the one starting earliest wins, then
// the one listed first. It returns nil at the deadline.
func (in *input) expect(pats []pattern, dl deadline) (*match, error) {
	scanned := in.off // literals are known not to end before this position
	for {
		best, loc := -1, []int(nil)
		for i := range pats {
			from := max(0, int(scanned-in.off)-len(pats[i].lit)+1)
			if m := pats[i].find(in.buf, from); m != nil && (best < 0 || m[0] < loc[0]) {
				best, loc = i, m
			}
		}
		if best >= 0 {
			m := &match{index: best}
			b := in.take(loc[1])
			m.before, m.text = b[:loc[0]], b[loc[0]:]
			for i := 2; i < len(loc); i += 2 {
				var g []byte
				if loc[i] >= 0 {
					g = b[loc[i]:loc[i+1]]
				}
				m.groups = append(m.groups, g)
			}
			return m, nil
		}
		scanned = in.off + int64(len(in.buf))
		if ok, err := in.fill(&dl); err != nil || !ok {
			return nil, err
		}
	}
}

// read collects bytes until limit have arrived or the deadline passes.
func (in *input) read(limit int, dl deadline) ([]byte, error) {
	for len(in.buf) < limit {
		ok, err := in.fill(&dl)
		if err != nil && (errors.Is(err, ErrStopped) || len(in.buf) == 0) {
			return nil, err
		}
		if !ok {
			break
		}
	}
	return in.take(min(limit, len(in.buf))), nil
}

// readLine returns the next line without its end, which may be LF, CR LF or
// a lone CR. At the deadline ok is false and a partial line stays buffered.
func (in *input) readLine(dl deadline) (line []byte, ok bool, err error) {
	scanned := in.off
	for {
		from := max(0, int(scanned-in.off))
		if i := bytes.IndexAny(in.buf[from:], "\r\n"); i >= 0 {
			line = in.take(from + i)
			if end := in.take(1); end[0] == '\r' {
				if len(in.buf) == 0 {
					in.skipLF = true
				} else if in.buf[0] == '\n' {
					in.take(1)
				}
			}
			return line, true, nil
		}
		scanned = in.off + int64(len(in.buf))
		if got, err := in.fill(&dl); err != nil || !got {
			return nil, false, err
		}
	}
}
