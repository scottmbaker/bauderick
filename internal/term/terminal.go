package term

// Terminal is the emulator state. It is not safe for concurrent use: the
// owner serialises Write, Resize, key encoding and reads of the grid.
type Terminal struct {
	opt        Options
	cols, rows int

	scr       []*Line // the visible buffer (primary or alternate)
	other     []*Line // the buffer not shown
	onAlt     bool
	sb        []*Line // scrollback, oldest first
	sbDropped uint64  // lines discarded from the front of sb
	pushed    uint64  // lines ever pushed to scrollback
	free      []*Line // lines dropped from the scrollback, to be used again
	imgTotal  int     // pixels of the images placed since dropImages counted them

	cx, cy   int
	wrapNext bool // the cursor sits past the last column, waiting to wrap
	pen      Cell // colours and attributes for new text
	top, bot int  // scroll region, inclusive
	tabs     []bool
	saved    [2]savedCursor // primary, alternate
	lastRune rune           // for REP

	// modes
	autoWrap, origin, insert, newLine bool
	appCursor, appKeypad              bool
	cursorVisible, reverseVideo       bool
	bracketedPaste, vt52              bool
	mouseMode                         int // 0, 9, 1000, 1002, 1003
	mouseSGR                          bool
	focusEvents                       bool
	sixelDisplayMode                  bool // DECSDM: draw at the top left, no scrolling
	sixelPrivate                      bool // each image starts with the default palette
	cursorStyle                       CursorStyle
	cursorBlink                       bool
	cursorStyleSet                    bool        // the device chose the style (DECSCUSR)
	g                                 [4]byte     // designated character sets
	gl                                int         // which of g is in use
	ss                                int         // set for the next character only (SS2, SS3), or 0
	ansiSet                           savedCursor // what VT52 mode suspends
	cellW, cellH                      int         // pixels per cell, for sixel placement
	sixelPal                          [256]uint32

	// parser
	state   int
	utf     [4]byte
	utfLen  int
	params  []int
	extra   bool   // there were more parameters than are kept
	sub     []bool // params[i] was joined to the previous one by ':'
	private byte
	inter   []byte
	str     []byte // OSC or DCS string being collected
	strEsc  bool   // ESC seen inside a string
	strLen  int    // bytes received of an ignored string
	junk    int    // evidence that a sixel string is really text; see junkByte
	quote   byte   // the quote that ends a string inside CSI (ANSI.SYS)
	music   bool   // the ignored string is ANSI music
	dcsKind int
	sx      *sixelDec
	vt52pos int // bytes of ESC Y still expected
	vt52row int

	// Out receives bytes the terminal sends back to the device (reports).
	Out func([]byte)
	// OnTitle is called when the device sets the window title.
	OnTitle func(string)
	// OnBell is called for BEL.
	OnBell func()
	// OnClipboard is called when OSC 52 sets the clipboard.
	OnClipboard func(string)
	// OnResize is called when the device changes the size (DECCOLM).
	OnResize func(cols, rows int)
}

type savedCursor struct {
	cx, cy int
	pen    Cell
	origin bool
	insert bool // only used by VT52 mode
	g      [4]byte
	gl     int
	set    bool
	wrap   bool // wrapNext
}

// New makes a terminal of the given size.
func New(cols, rows int, opt Options) *Terminal {
	if cols < 1 {
		cols = 80
	}
	cols = max(cols, 2) // room for a wide character, as in Resize
	if rows < 1 {
		rows = 24
	}
	t := &Terminal{opt: opt, cols: cols, rows: rows, cellW: 10, cellH: 20}
	t.scr = t.blankScreen()
	t.other = t.blankScreen()
	t.hardReset()
	return t
}

func (t *Terminal) blankScreen() []*Line {
	s := make([]*Line, t.rows)
	for i := range s {
		s[i] = newLine(t.cols, Cell{R: ' '})
	}
	return s
}

// Options returns the current options.
func (t *Terminal) Options() Options { return t.opt }

// SetOptions applies new options without clearing the screen.
func (t *Terminal) SetOptions(o Options) {
	t.sx.forget()
	old := t.opt
	t.opt = o
	if o.Emulation != old.Emulation {
		t.vt52 = o.Emulation == EmuVT52
	}
	if o.AutoWrap != old.AutoWrap {
		t.autoWrap = o.AutoWrap
	}
	if o.NewLine != old.NewLine {
		t.newLine = o.NewLine
	}
	if o.Charset != old.Charset || o.ShowControls != old.ShowControls {
		t.Interrupt()
	}
	t.trimScrollback()
	t.limitImages()
}

// Size returns the grid size.
func (t *Terminal) Size() (cols, rows int) { return t.cols, t.rows }

// Cursor returns the cursor position and whether it should be drawn.
func (t *Terminal) Cursor() (x, y int, visible bool) {
	y = t.cy
	if p, ok := t.partial(); ok {
		y = p.cy
	}
	return t.cx, y, t.cursorVisible
}

// CursorShape returns the cursor style and whether it blinks.
func (t *Terminal) CursorShape() (CursorStyle, bool) { return t.cursorStyle, t.cursorBlink }

// CursorStyleSet reports whether CursorShape is what the device asked for
// with DECSCUSR. It is false until then, after a reset, and once the device
// goes back to the default (DECSCUSR 0): the user's preference applies.
func (t *Terminal) CursorStyleSet() bool { return t.cursorStyleSet }

// ScrollbackLen is the number of lines above the screen.
func (t *Terminal) ScrollbackLen() int {
	p, _ := t.partial()
	return t.scrollbackLen(p.pushed)
}

// scrollbackLen is the length of the scrollback after n more lines.
func (t *Terminal) scrollbackLen(n int) int {
	n += len(t.sb)
	keep := max(t.opt.Scrollback, 0)
	if over := n - keep - scrollbackSlack; over > 0 {
		n = keep + (over-1)%(scrollbackSlack+1)
	}
	return n
}

// Pushed numbers the rows of the session: it is the number of the screen's
// top row, so row n is Line(int(int64(n) - int64(Pushed()))). It goes up by
// one for each line scrolled into the scrollback, and a view that is
// scrolled back adds the difference to its distance from the bottom to stay
// on the same text.
//
// Resize changes it by the net number of rows added above the screen, which
// is NEGATIVE when a wider grid joins rows or a taller one takes them back.
// Take the difference as a signed number, and keep the resulting distance
// within 0 and ScrollbackLen. After a change of height alone each row keeps
// its number. After a change of width it does not: the view stays at the same
// row number, whose text has moved by as many rows as were added or removed
// above it, and row numbers kept from before (a selection) are meaningless.
// Pushed is never less than ScrollbackLen.
//
// It can also go down while an image is being received: if a late change of
// the pixel aspect makes the image lower, or if the user clears the screen.
func (t *Terminal) Pushed() uint64 {
	p, _ := t.partial()
	return t.pushed + uint64(p.pushed)
}

// Line returns row y of the screen, or of the scrollback for y < 0
// (-1 is the line just above the screen). It returns nil out of range.
//
// The line has at least as many cells as the grid has columns, but may have
// MORE: those from column cols on are hidden, kept for when the grid widens
// (see reflow.go). Do not draw them. Img, if not nil, is as long as Cells.
//
// An image that is still being received is shown as far as it came, here and
// in the other methods that tell what is on the screen; see partial.go.
func (t *Terminal) Line(y int) *Line {
	if p, ok := t.partial(); ok {
		return t.partialLine(p, y)
	}
	return t.line(y)
}

// line is Line without the image being received.
func (t *Terminal) line(y int) *Line {
	if y >= 0 {
		if y < len(t.scr) {
			return t.scr[y]
		}
		return nil
	}
	if i := len(t.sb) + y; i >= 0 {
		t.sb[i].pad(t.cols)
		return t.sb[i]
	}
	return nil
}

// ReverseVideo reports DECSCNM (whole screen reversed).
func (t *Terminal) ReverseVideo() bool { return t.reverseVideo }

// AltScreen reports whether the alternate buffer is shown.
func (t *Terminal) AltScreen() bool { return t.onAlt }

// MouseMode returns the mouse reporting mode (0 for none).
func (t *Terminal) MouseMode() int { return t.mouseMode }

// SetCellSize tells the emulator the size of a character cell in pixels,
// which sixel placement and size reports need.
func (t *Terminal) SetCellSize(w, h int) {
	if w > 0 && h > 0 {
		t.cellW, t.cellH = w, h
	}
}

// Interrupt forgets a control sequence, string or character of which only a
// part has been received. An image is shown as far as it came. It is meant
// for when the connection is lost or opened, so that what follows is not
// taken for the rest.
func (t *Terminal) Interrupt() {
	t.utfLen, t.ss = 0, 0
	t.abortString()
}

// MidSequence reports whether only a part of a control sequence, string or
// character has been received, so that text written at this point would be taken
// for the rest of it. A single shift lasts until the character that it is for.
func (t *Terminal) MidSequence() bool {
	return t.state != stGround || t.utfLen > 0 || t.ss != 0
}

// Reset is a hard reset (RIS); the scrollback is kept.
func (t *Terminal) Reset() { t.hardReset() }

// ClearScrollback discards the scrollback.
func (t *Terminal) ClearScrollback() {
	t.sbDropped += uint64(len(t.sb))
	t.sb = nil
}

// ClearScreen erases the screen and homes the cursor, as the user's
// "clear screen" command (not a device request). In origin mode home is the
// top margin, as it is for the device.
func (t *Terminal) ClearScreen() {
	t.sx.forget()
	t.unwrapAbove(0)
	for _, l := range t.scr {
		l.clear(0, len(l.Cells), Cell{R: ' '})
		l.Wrapped = false
	}
	t.moveTo(0, 0)
}

func (t *Terminal) hardReset() {
	t.sx.forget()
	if t.onAlt {
		t.scr, t.other = t.other, t.scr
		t.onAlt = false
	}
	t.unwrapAbove(0)
	for _, s := range [][]*Line{t.scr, t.other} {
		for _, l := range s {
			l.clear(0, len(l.Cells), Cell{R: ' '})
			l.Wrapped = false
		}
	}
	t.saved = [2]savedCursor{}
	t.softReset()
	t.newLine = t.opt.NewLine
	t.wrapNext = false
	t.cx, t.cy = 0, 0
	t.resetTabs()
	t.reverseVideo = false
	t.mouseMode, t.mouseSGR, t.focusEvents, t.bracketedPaste = 0, false, false, false
	t.sixelDisplayMode, t.sixelPrivate = false, true
	t.sixelPal = defaultSixelPalette()
	t.state, t.utfLen, t.quote, t.sx, t.lastRune = stGround, 0, 0, nil, 0
	t.vt52 = t.opt.Emulation == EmuVT52
}

// softReset is DECSTR. The cursor stays, but the saved cursor goes home.
func (t *Terminal) softReset() {
	t.saved[t.savedIndex()] = savedCursor{}
	t.pen = Cell{R: ' '}
	t.top, t.bot = 0, t.rows-1
	t.autoWrap = t.opt.AutoWrap
	t.origin, t.insert = false, false
	t.appCursor, t.appKeypad = false, false
	t.cursorVisible = true
	t.cursorStyle, t.cursorBlink, t.cursorStyleSet = CursorBlock, true, false
	t.resetCharsets()
}

func (t *Terminal) resetCharsets() {
	t.g = [4]byte{'B', 'B', 'B', 'B'}
	t.gl, t.ss = 0, 0
}

func (t *Terminal) resetTabs() {
	t.tabs = make([]bool, t.cols)
	for i := 8; i < t.cols; i += 8 {
		t.tabs[i] = true
	}
}

func (t *Terminal) clampCursor() {
	if t.cx < 0 {
		t.cx = 0
	}
	if t.cx >= t.cols {
		t.cx = t.cols - 1
	}
	if t.cy < 0 {
		t.cy = 0
	}
	if t.cy >= t.rows {
		t.cy = t.rows - 1
	}
}

// scrollbackSlack is how many lines too many there may be in the scrollback
// before it is trimmed.
const scrollbackSlack = 256

func (t *Terminal) pushScrollback(l *Line) {
	if t.opt.Scrollback <= 0 {
		return
	}
	t.sb = append(t.sb, l)
	t.pushed++
	if len(t.sb) > t.opt.Scrollback+scrollbackSlack {
		t.trimScrollback()
	}
}

func (t *Terminal) trimScrollback() {
	n := len(t.sb) - max(t.opt.Scrollback, 0)
	if n <= 0 {
		return
	}
	t.sbDropped += uint64(n)
	for _, l := range t.sb[:n] {
		if len(t.free) >= 512 {
			break
		}
		if l.Img == nil {
			t.free = append(t.free, l)
		}
	}
	// append moves the rest to a new array when this one is used up
	clear(t.sb[:n])
	t.sb = t.sb[n:]
}

// blankLine returns a line of blanks, if possible one that has been used.
func (t *Terminal) blankLine() *Line {
	blank := t.blank()
	for n := len(t.free); n > 0; n = len(t.free) {
		l := t.free[n-1]
		t.free[n-1] = nil
		t.free = t.free[:n-1]
		if cap(l.Cells) < t.cols {
			continue // from before the grid was widened
		}
		l.Cells, l.Wrapped = l.Cells[:t.cols], false
		for i := range l.Cells {
			l.Cells[i] = blank
		}
		return l
	}
	return newLine(t.cols, blank)
}

// blank is an empty cell in the current background (background colour erase).
func (t *Terminal) blank() Cell { return Cell{R: ' ', Bg: t.pen.Bg} }

// erase blanks cells [from, to) of l. Erasing to the right edge includes the
// cells hidden beyond it, so that they do not come back.
func (t *Terminal) erase(l *Line, from, to int) {
	if to >= t.cols {
		to = len(l.Cells)
	}
	l.splitWide(from)
	l.splitWide(to)
	l.clear(from, to, t.blank())
}

// unwrapAbove notes that row y no longer continues the row above it.
func (t *Terminal) unwrapAbove(y int) {
	if y > 0 {
		t.scr[y-1].Wrapped = false
	} else if n := len(t.sb); n > 0 && !t.onAlt {
		t.sb[n-1].Wrapped = false
	}
}

// wrapLine moves to the start of the next line because the text goes on there.
func (t *Terminal) wrapLine() {
	l := t.scr[t.cy]
	l.Wrapped = false
	t.cx = 0
	t.index()
	// l is not above the cursor if that could not move, or if l was scrolled
	// out of existence
	if t.cy > 0 {
		l.Wrapped = t.scr[t.cy-1] == l
	} else if n := len(t.sb); n > 0 && !t.onAlt && t.sb[n-1] == l {
		l.Wrapped = true
	}
}

// scrollUp moves lines [top, bot] up by n, filling with blanks at the bottom.
func (t *Terminal) scrollUp(top, bot, n int) {
	if n <= 0 || top > bot {
		return
	}
	if n > bot-top+1 {
		n = bot - top + 1
	}
	t.scr[bot].Wrapped = false
	if top > 0 {
		t.unwrapAbove(top)
	}
	for i := 0; i < n; i++ {
		first := t.scr[top]
		copy(t.scr[top:bot], t.scr[top+1:bot+1])
		if top == 0 && !t.onAlt {
			t.pushScrollback(first)
			t.scr[bot] = t.blankLine()
		} else {
			t.erase(first, 0, t.cols)
			first.Img, first.Wrapped = nil, false
			t.scr[bot] = first
		}
	}
}

// scrollDown moves lines [top, bot] down by n, filling with blanks at the top.
func (t *Terminal) scrollDown(top, bot, n int) {
	if n <= 0 || top > bot {
		return
	}
	if n > bot-top+1 {
		n = bot - top + 1
	}
	t.unwrapAbove(top)
	for i := 0; i < n; i++ {
		last := t.scr[bot]
		copy(t.scr[top+1:bot+1], t.scr[top:bot])
		t.erase(last, 0, t.cols)
		last.Img, last.Wrapped = nil, false
		t.scr[top] = last
	}
	t.scr[bot].Wrapped = false
}

// index moves the cursor down one line, scrolling at the bottom margin.
func (t *Terminal) index() {
	if t.cy == t.bot {
		t.scrollUp(t.top, t.bot, 1)
	} else if t.cy < t.rows-1 {
		t.cy++
	}
}

// reverseIndex moves the cursor up one line, scrolling at the top margin.
func (t *Terminal) reverseIndex() {
	if t.cy == t.top {
		t.scrollDown(t.top, t.bot, 1)
	} else if t.cy > 0 {
		t.cy--
	}
}

func (t *Terminal) lineFeed() {
	t.wrapNext = false
	t.index()
	if t.newLine || t.opt.LFImpliesCR {
		t.cx = 0
	}
}

func (t *Terminal) carriageReturn() {
	t.cx, t.wrapNext = 0, false
}

func (t *Terminal) backspace() {
	t.wrapNext = false
	if t.cx > 0 {
		t.cx--
	}
}

// tab moves to the n-th next tab stop, or to the last column. As in xterm
// it does not cancel a pending wrap (it cannot move then), so a tab after a
// full row does not make the next character overwrite the last one.
func (t *Terminal) tab(n int) {
	for ; n > 0 && t.cx < t.cols-1; n-- {
		t.cx++
		for t.cx < t.cols-1 && !t.tabs[t.cx] {
			t.cx++
		}
	}
}

func (t *Terminal) backTab(n int) {
	t.wrapNext = false
	for ; n > 0 && t.cx > 0; n-- {
		t.cx--
		for t.cx > 0 && !t.tabs[t.cx] {
			t.cx--
		}
	}
}

// moveTo places the cursor; row is relative to the scroll region in origin mode.
func (t *Terminal) moveTo(x, y int) {
	lo, hi := 0, t.rows-1
	if t.origin {
		lo, hi = t.top, t.bot
		y += t.top
	}
	if y < lo {
		y = lo
	}
	if y > hi {
		y = hi
	}
	t.cx, t.cy = x, y
	t.clampCursor()
	t.wrapNext = false
}

func (t *Terminal) cursorUp(n int) {
	lo := 0
	if t.cy >= t.top {
		lo = t.top
	}
	t.cy -= n
	if t.cy < lo {
		t.cy = lo
	}
	t.wrapNext = false
}

func (t *Terminal) cursorDown(n int) {
	hi := t.rows - 1
	if t.cy <= t.bot {
		hi = t.bot
	}
	t.cy += n
	if t.cy > hi {
		t.cy = hi
	}
	t.wrapNext = false
}

// putRun writes printable ASCII at the cursor, as put would one by one.
func (t *Terminal) putRun(p []byte) {
	for len(p) > 0 {
		if t.wrapNext && t.autoWrap {
			t.wrapLine()
		}
		t.wrapNext = false
		n := min(len(p), t.cols-t.cx)
		if n < len(p) && !t.autoWrap && t.cx == t.cols-1 {
			p = p[len(p)-1:] // only the last one is left standing
		}
		l := t.scr[t.cy]
		l.splitWide(t.cx)
		l.splitWide(t.cx + n)
		c := t.pen
		cells := l.Cells[t.cx : t.cx+n]
		for i := range cells {
			c.R = rune(p[i])
			cells[i] = c
		}
		if l.Img != nil {
			clear(l.Img[t.cx : t.cx+n])
		}
		t.lastRune = rune(p[n-1])
		p = p[n:]
		if t.cx += n; t.cx >= t.cols {
			t.cx, t.wrapNext = t.cols-1, true
			l.Wrapped = false // until something follows
		}
	}
}

// put writes one character at the cursor.
func (t *Terminal) put(r rune) {
	w := RuneWidth(r)
	if w == 0 {
		return // combining marks are not composed
	}
	if t.wrapNext && t.autoWrap {
		t.wrapLine()
	}
	t.wrapNext = false
	if w == 2 && t.cx == t.cols-1 {
		if !t.autoWrap {
			return
		}
		if p := &t.scr[t.cy].Cells[t.cx-1]; p.R == 0 {
			p.R = ' ' // a gap in the text, unlike the next cell
		}
		// R is 0 to show that the place is not part of the text
		t.scr[t.cy].splitWide(t.cx)
		t.scr[t.cy].clear(t.cx, t.cols, Cell{Bg: t.pen.Bg})
		t.wrapLine()
	}
	l := t.scr[t.cy]
	if t.insert {
		t.insertChars(w)
	}
	// overwriting half of a wide character blanks its other half
	if c := l.Cells[t.cx]; c.A&AttrWideCont != 0 && t.cx > 0 {
		l.Cells[t.cx-1].R, l.Cells[t.cx-1].A = ' ', l.Cells[t.cx-1].A&^AttrWide
	}
	if end := t.cx + w - 1; end < t.cols && l.Cells[end].A&AttrWide != 0 && end+1 < len(l.Cells) {
		l.Cells[end+1].R, l.Cells[end+1].A = ' ', l.Cells[end+1].A&^AttrWideCont
	}
	c := t.pen
	c.R = r
	c.A &^= AttrWide | AttrWideCont
	if w == 2 {
		c.A |= AttrWide
	}
	l.Cells[t.cx] = c
	if l.Img != nil {
		l.Img[t.cx] = ImgFrag{}
	}
	if w == 2 {
		c.R, c.A = ' ', (c.A&^AttrWide)|AttrWideCont
		l.Cells[t.cx+1] = c
		if l.Img != nil {
			l.Img[t.cx+1] = ImgFrag{}
		}
	}
	t.lastRune = r
	t.cx += w
	if t.cx >= t.cols {
		t.cx = t.cols - 1
		t.wrapNext = true
		l.Wrapped = false // until something follows
	}
}

func (t *Terminal) insertChars(n int) {
	l := t.scr[t.cy]
	if n > t.cols-t.cx {
		n = t.cols - t.cx
	}
	t.wrapNext = false
	if n <= 0 {
		return
	}
	l.splitWide(t.cx)
	l.splitWide(t.cols - n)
	l.splitWide(t.cols)
	copy(l.Cells[t.cx+n:], l.Cells[t.cx:t.cols-n])
	if l.Img != nil {
		copy(l.Img[t.cx+n:], l.Img[t.cx:t.cols-n])
	}
	l.clear(t.cx, t.cx+n, t.blank())
}

func (t *Terminal) deleteChars(n int) {
	l := t.scr[t.cy]
	if n > t.cols-t.cx {
		n = t.cols - t.cx
	}
	t.wrapNext = false
	if n <= 0 {
		return
	}
	l.splitWide(t.cx)
	l.splitWide(t.cx + n)
	l.splitWide(t.cols)
	copy(l.Cells[t.cx:], l.Cells[t.cx+n:t.cols])
	if l.Img != nil {
		copy(l.Img[t.cx:], l.Img[t.cx+n:t.cols])
	}
	l.clear(t.cols-n, t.cols, t.blank())
}

// eraseChars is ECH.
func (t *Terminal) eraseChars(n int) {
	l := t.scr[t.cy]
	t.erase(l, t.cx, t.cx+n)
	if t.cx+n >= t.cols {
		l.Wrapped = false
	}
	t.wrapNext = false
}

func (t *Terminal) eraseDisplay(mode int) {
	rows := func(from, to int) {
		t.unwrapAbove(from)
		for y := from; y < to; y++ {
			t.erase(t.scr[y], 0, t.cols)
			t.scr[y].Wrapped = false
		}
	}
	switch mode {
	case 0:
		t.eraseLine(0)
		if t.cy+1 < t.rows {
			rows(t.cy+1, t.rows)
		}
	case 1:
		if t.cy > 0 {
			rows(0, t.cy)
		}
		t.eraseLine(1)
	case 2:
		rows(0, t.rows)
		t.wrapNext = false
	case 3:
		t.ClearScrollback()
	}
}

// eraseLine is EL. A pending wrap is cancelled, which means that text after
// a full row and an EL overwrites the last character: DEC terminals and xterm
// do the same.
func (t *Terminal) eraseLine(mode int) {
	l := t.scr[t.cy]
	if mode >= 0 && mode <= 2 {
		t.wrapNext = false
	}
	switch mode {
	case 0:
		t.erase(l, t.cx, t.cols)
		l.Wrapped = false
		if t.cx == 0 {
			t.unwrapAbove(t.cy)
		}
	case 1:
		t.erase(l, 0, t.cx+1)
		if t.cx == t.cols-1 {
			l.Wrapped = false
		}
	case 2:
		t.erase(l, 0, t.cols)
		l.Wrapped = false
		t.unwrapAbove(t.cy)
	}
}

// savedIndex is the place in t.saved for the buffer shown.
func (t *Terminal) savedIndex() int {
	if t.onAlt {
		return 1
	}
	return 0
}

// cursorState is what DECSC saves. The autowrap mode is not part of it, but
// a pending wrap is.
func (t *Terminal) cursorState() savedCursor {
	return savedCursor{cx: t.cx, cy: t.cy, pen: t.pen, origin: t.origin, g: t.g, gl: t.gl, set: true, wrap: t.wrapNext}
}

func (t *Terminal) saveCursor() { t.saved[t.savedIndex()] = t.cursorState() }

func (t *Terminal) restoreCursor() {
	s := t.saved[t.savedIndex()]
	if !s.set { // the defaults, and the cursor at home
		s = savedCursor{pen: Cell{R: ' '}, g: [4]byte{'B', 'B', 'B', 'B'}}
	}
	t.cx, t.cy, t.pen, t.origin, t.g, t.gl = s.cx, s.cy, s.pen, s.origin, s.g, s.gl
	t.clampCursor()
	if t.origin {
		t.cy = min(max(t.cy, t.top), t.bot)
	}
	t.wrapNext = s.wrap && t.cx == t.cols-1
}

// enterVT52 is DECANM reset. VT52 mode has its own character sets and no
// origin or insert mode; ESC < brings back those of the ANSI mode.
func (t *Terminal) enterVT52() {
	if t.vt52 {
		return
	}
	t.ansiSet = t.cursorState()
	t.ansiSet.insert = t.insert
	t.vt52, t.origin, t.insert = true, false, false
	t.resetCharsets()
}

func (t *Terminal) leaveVT52() {
	t.vt52 = false
	if s := &t.ansiSet; s.set {
		t.origin, t.insert, t.g, t.gl = s.origin, s.insert, s.g, s.gl
		s.set = false
	}
}

// setAlt switches between the primary and alternate buffers. The cursor
// stays where it is.
func (t *Terminal) setAlt(on bool) {
	if on == t.onAlt {
		return
	}
	t.scr, t.other = t.other, t.scr
	t.onAlt = on
	t.clampCursor()
	t.wrapNext = false
}

// clearAlt erases the alternate buffer, if it is shown.
func (t *Terminal) clearAlt() {
	if !t.onAlt {
		return
	}
	for _, l := range t.scr {
		t.erase(l, 0, t.cols)
		l.Img, l.Wrapped = nil, false
	}
}

func (t *Terminal) send(s string) {
	if t.Out != nil && s != "" {
		t.Out([]byte(s))
	}
}

// Text returns the screen contents as text, one line per row, trailing
// blanks removed.
func (t *Terminal) Text() string {
	var b []rune
	for y := 0; y < t.rows; y++ {
		b = append(b, LineText(t.Line(y), 0, t.cols)...)
		b = append(b, '\n')
	}
	return string(b)
}

// LineText returns the text of cells [from, to) with trailing blanks removed.
func LineText(l *Line, from, to int) []rune {
	if l == nil {
		return nil
	}
	if to > len(l.Cells) {
		to = len(l.Cells)
	}
	var out []rune
	for i := from; i < to; i++ {
		c := l.Cells[i]
		if c.A&AttrWideCont != 0 {
			continue
		}
		r := c.R
		if r == 0 {
			r = ' '
		}
		out = append(out, r)
	}
	for len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return out
}
