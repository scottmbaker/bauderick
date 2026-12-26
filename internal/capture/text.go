package capture

import (
	"strings"
	"time"
	"unicode/utf8"

	"bauderick/internal/term"
)

// TextOptions tell a text format log how the session reads what it receives,
// so that the log says what the screen shows.
type TextOptions struct {
	Charset term.Charset
	Strip8  bool // clear bit 7 of received bytes
	CREnds  bool // a CR ends a line by itself, as the session adds an LF to it
	Cols    int  // width at which the screen wraps, or 0 if it does not
}

// maxLine is the longest line held back, in cells. What has no end by then is
// written out as it is.
const maxLine = 1 << 16

// cell is a character position of the line being received. The second half of
// a wide character and the rest of a tab have r 0.
type cell struct {
	r    rune
	mark string // combining marks
}

// textLine is the line being received. It is kept until it ends, so that
// the log has it as it stood on the screen after corrections made with
// backspaces, carriage returns and erasing.
type textLine struct {
	opt    TextOptions
	cells  []cell
	col    int       // the cursor, counted from the start of the line
	wrap   bool      // the cursor waits at the end of a full row
	edited bool      // something has been overwritten or erased
	began  time.Time // when the first character came
	cont   bool      // the start of the line has been written already
	skipLF bool      // the line ended with a CR, to which an LF may belong

	// the escape sequence being read
	esc     int
	args    []int
	private bool
	inter   byte

	utf   []byte // an incomplete UTF-8 character
	sets  [4]byte
	shift int // which of sets is in use
	once  int // which of sets is for the next character only, or 0
}

// States of an escape sequence.
const (
	escNone   = iota
	escStart  // after ESC
	escCSI    // in a control sequence
	escInter  // after ESC and an intermediate byte
	escDCS    // in a device control string, such as an image, until ST
	escString // in another string, such as a title, until BEL, ST or the line's end
)

// text adds received bytes to the line, and writes the lines that end. Escape
// sequences other than those that edit the line are dropped. One that noise
// has begun must not swallow the rest of the log, so they end wherever a
// terminal would give up on them, or sooner.
func (l *Logger) text(p []byte, t time.Time) {
	x := &l.line
	for _, b := range p {
		if x.opt.Strip8 {
			b &= 0x7f
		}
		if b >= 0x80 && b < 0xa0 && x.opt.Charset == term.CharsetLatin1 { // the 8-bit controls
			if b == 0x9c {
				x.esc = escNone
				continue
			}
			x.esc = escStart
			b -= 0x40
		}
		switch {
		case b == 0x1b:
			x.cutShort(t)
			x.esc = escStart // also cuts short any sequence it is in
			continue
		case b == 0x18 || b == 0x1a: // CAN and SUB cancel a sequence
			x.esc = escNone
			continue
		case x.esc == escDCS:
			continue
		case b < 0x20: // acted on even within a sequence
			if x.esc == escString && (b == 0x07 || b == '\r' || b == '\n') {
				x.esc = escNone
			}
			x.cutShort(t)
			l.control(b, t)
			continue
		case b >= 0x80 && (x.esc == escStart || x.esc == escCSI || x.esc == escInter):
			x.esc = escNone // not a sequence after all
		case x.esc == escStart:
			l.escape(b)
			continue
		case x.esc == escCSI:
			switch {
			case b >= '0' && b <= '9':
				if n := len(x.args) - 1; x.args[n] < maxLine {
					x.args[n] = x.args[n]*10 + int(b-'0')
				}
			case b == ';' && len(x.args) < 8:
				x.args = append(x.args, 0)
			case b >= '<' && b <= '?':
				x.private = true
			case b >= 0x20 && b <= 0x2f:
				x.private = true // not one of the sequences known here
			case b >= 0x40 && b <= 0x7e:
				x.esc = escNone
				if !x.private {
					l.csi(b)
				}
			}
			continue
		case x.esc == escInter:
			if b >= 0x30 {
				x.esc = escNone
				if i := strings.IndexByte("()*+", x.inter); i >= 0 {
					x.sets[i] = b
				} else if i := strings.IndexByte("-./", x.inter); i >= 0 {
					x.sets[i+1] = 0
				}
			}
			continue
		case x.esc == escString, b == 0x7f:
			continue
		}
		x.decode(b, t)
		if len(x.cells) >= maxLine {
			l.writeLine(false)
		}
	}
}

func (l *Logger) control(b byte, t time.Time) {
	x := &l.line
	skipLF := x.skipLF
	x.skipLF = false
	switch b {
	case '\n':
		if !skipLF {
			l.writeLine(true)
		}
	case '\r':
		if x.opt.CREnds {
			l.writeLine(true)
			x.skipLF = true // CR LF is one line end
		} else {
			x.col, x.wrap = x.rowStart(), false
		}
	case '\b':
		if x.wrap {
			x.wrap = false
			x.col--
		}
		if x.col > x.rowStart() {
			x.col--
		}
	case '\t':
		x.tab(t)
	case 0x0b, 0x0c:
		l.leaveLine()
	case 0x0e:
		x.shift = 1
	case 0x0f:
		x.shift = 0
	}
}

func (l *Logger) escape(b byte) {
	x := &l.line
	x.esc = escNone
	switch {
	case b == '[':
		x.esc, x.args, x.private = escCSI, append(x.args[:0], 0), false
	case b == 'P':
		x.esc = escDCS
	case b == ']' || b == 'X' || b == '^' || b == '_':
		x.esc = escString
	case b >= 0x20 && b <= 0x2f:
		x.esc, x.inter = escInter, b
	case b == 'E':
		l.writeLine(true)
	case b == 'D' || b == 'M': // to another row
		l.leaveLine()
	case b == 'N':
		x.once = 2
	case b == 'O':
		x.once = 3
	case b == 'n':
		x.shift = 2
	case b == 'o':
		x.shift = 3
	case b == 'c':
		x.sets, x.shift = [4]byte{}, 0
	}
}

// csi obeys the control sequences that shells and the like use to edit the
// line. One that moves to another line ends this one, as what follows is not
// part of it.
func (l *Logger) csi(b byte) {
	x := &l.line
	n := max(x.args[0], 1)
	start := x.rowStart()
	end := maxLine // of the row
	if x.opt.Cols > 0 {
		end = start + x.opt.Cols
	}
	if x.wrap && strings.IndexByte("KPX@CDGJAB", b) >= 0 {
		x.wrap = false // the cursor is on the last character of the row
		x.col--
	}
	switch b {
	case 'K':
		switch x.args[0] {
		case 0:
			x.erase(x.col, end)
		case 1:
			x.erase(start, x.col+1)
		case 2:
			x.erase(start, end)
		}
	case 'J':
		if x.args[0] == 0 {
			x.erase(x.col, len(x.cells))
		} else {
			l.leaveLine()
		}
	case 'X':
		x.erase(x.col, min(x.col+n, end))
	case 'P':
		if to := min(x.col+n, len(x.cells)); x.col < to {
			x.split(x.col)
			x.split(to)
			x.cells = append(x.cells[:x.col], x.cells[to:]...)
			x.edited = true
		}
	case '@':
		if n = min(n, end-x.col); x.col < len(x.cells) {
			x.split(x.col)
			gap := make([]cell, n)
			for i := range gap {
				gap[i].r = ' '
			}
			x.cells = append(x.cells[:x.col], append(gap, x.cells[x.col:]...)...)
			x.cells = x.cells[:min(len(x.cells), maxLine)]
		}
	case 'C':
		x.col = min(x.col+n, end-1)
	case 'D':
		x.col = max(x.col-n, start)
	case 'G':
		x.col = min(start+n-1, end-1)
	case 'A':
		if c := x.opt.Cols; c > 0 && n*c <= start { // within a line that has wrapped
			x.col -= n * c
		} else {
			l.leaveLine()
		}
	case 'B':
		if c := x.opt.Cols; c > 0 && start+n*c < len(x.cells) {
			x.col += n * c
		} else {
			l.leaveLine()
		}
	case 'E', 'F', 'H', 'd', 'e', 'f':
		l.leaveLine()
	}
}

// rowStart is where the row of the screen that the cursor is in begins.
func (x *textLine) rowStart() int {
	c := x.opt.Cols
	switch {
	case c <= 0:
		return 0
	case x.wrap:
		return (x.col - 1) / c * c
	}
	return x.col / c * c
}

// decode adds a byte that is not a control or part of a sequence.
func (x *textLine) decode(b byte, t time.Time) {
	if b < 0x80 {
		x.cutShort(t)
		set := x.sets[x.shift]
		if x.once != 0 {
			set, x.once = x.sets[x.once], 0
		}
		x.put(term.Translate(set, b), t)
		return
	}
	x.once = 0
	if x.opt.Charset != term.CharsetUTF8 {
		if r := x.opt.Charset.Decode(b); r != 0 {
			x.put(r, t)
		}
		return
	}
	if len(x.utf) > 0 && b&0xc0 != 0x80 {
		x.cutShort(t)
	}
	x.utf = append(x.utf, b)
	if utf8.FullRune(x.utf) {
		r, _ := utf8.DecodeRune(x.utf)
		x.utf = x.utf[:0]
		if r >= 0xa0 {
			x.put(r, t)
		}
	}
}

// cutShort ends a character of which only a part has come.
func (x *textLine) cutShort(t time.Time) {
	if len(x.utf) > 0 {
		x.utf = x.utf[:0]
		x.put(utf8.RuneError, t)
	}
}

// fill makes the line at least n cells long.
func (x *textLine) fill(n int, t time.Time) {
	if len(x.cells) == 0 && !x.cont {
		x.began = t
	}
	for len(x.cells) < n {
		x.cells = append(x.cells, cell{r: ' '})
	}
}

func (x *textLine) put(r rune, t time.Time) {
	x.skipLF = false
	w := term.RuneWidth(r)
	if w == 0 {
		at := x.col - 1
		for at > 0 && at < len(x.cells) && x.cells[at].r == 0 {
			at--
		}
		if at >= 0 && at < len(x.cells) && len(x.cells[at].mark) < 32 {
			x.cells[at].mark += string(r)
		}
		return
	}
	x.wrap = false                                          // the text goes on in the next row, which is where col is
	if c := x.opt.Cols; w == 2 && c > 1 && x.col%c == c-1 { // no room for it in this row
		x.col++
		if x.col > len(x.cells) {
			x.fill(x.col, t)
			x.cells[x.col-1].r = 0 // a gap that is not part of the text
		}
	}
	x.fill(x.col, t)
	if x.col < len(x.cells) {
		x.edited = true
	}
	x.split(x.col)
	x.split(x.col + w)
	x.fill(x.col+w, t)
	x.cells[x.col] = cell{r: r}
	if w == 2 {
		x.cells[x.col+1] = cell{}
	}
	x.col += w
	x.wrap = x.opt.Cols > 0 && x.col%x.opt.Cols == 0
}

// tab moves to the next multiple of 8. At the end of the line it stays a tab.
func (x *textLine) tab(t time.Time) {
	start := x.rowStart()
	to := start + (x.col-start)/8*8 + 8
	if c := x.opt.Cols; c > 0 {
		if x.wrap {
			return
		}
		to = min(to, start+c-1)
	}
	if at := x.col; at >= len(x.cells) && at < to {
		x.fill(to, t)
		x.cells[at].r = '\t'
		for i := at + 1; i < to; i++ {
			x.cells[i].r = 0
		}
	}
	x.col = max(x.col, to)
}

// split makes cell at the start of a character: if it is in the middle of a
// wide one or of a tab, that becomes blanks.
func (x *textLine) split(at int) {
	if at <= 0 || at >= len(x.cells) || x.cells[at].r != 0 {
		return
	}
	from := at
	for from > 0 && x.cells[from].r == 0 {
		from--
	}
	for i := from; i == from || i < len(x.cells) && x.cells[i].r == 0; i++ {
		x.cells[i] = cell{r: ' '}
	}
}

// erase blanks cells [from, to), or cuts them off if they are the last.
func (x *textLine) erase(from, to int) {
	if from >= len(x.cells) {
		return
	}
	x.edited = true
	x.split(from)
	x.split(to)
	if to >= len(x.cells) {
		x.cells = x.cells[:from]
		return
	}
	for i := from; i < to; i++ {
		x.cells[i] = cell{r: ' '}
	}
}

// leaveLine is for when the cursor goes to another line: what this one has is
// written, if anything.
func (l *Logger) leaveLine() {
	x := &l.line
	if len(x.cells) > 0 || x.cont {
		l.writeLine(true)
	}
	x.col, x.wrap = 0, false
}

// writeLine writes the line received so far and begins a new one, or if it has
// not ended, goes on with it.
func (l *Logger) writeLine(ended bool) {
	x := &l.line
	n := len(x.cells)
	for x.edited && n > 0 && x.cells[n-1] == (cell{r: ' '}) { // the traces of erasing
		n--
	}
	if n > 0 && !x.cont && l.timestamps {
		l.w.WriteString("[" + x.began.Format(stamp) + "] ")
	}
	for _, c := range x.cells[:n] {
		if c.r != 0 {
			l.w.WriteRune(c.r)
			l.w.WriteString(c.mark)
		}
	}
	x.cont = !ended && (x.cont || n > 0)
	if ended {
		l.w.WriteString("\r\n")
	}
	x.cells, x.col, x.wrap, x.edited = x.cells[:0], 0, false, false
}

// SetText changes how the text format reads what comes from now on.
func (l *Logger) SetText(o TextOptions) {
	if x := &l.line; o != x.opt {
		if o.Cols != x.opt.Cols {
			x.wrap = false
		}
		x.opt = o
	}
}

// Interrupt tells the log that the connection has ended or a new one has
// begun: a sequence or line that was cut short does not go on.
func (l *Logger) Interrupt() {
	if l.format != FormatText {
		return
	}
	x := &l.line
	x.utf = x.utf[:0]
	x.esc, x.once, x.skipLF = escNone, 0, false
	l.leaveLine()
}
