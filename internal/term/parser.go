package term

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	stGround = iota
	stEsc
	stEscInter
	stCSI
	stCSIIgnore
	stDCS     // collecting DCS parameters
	stDCSPass // inside a DCS string
	stOSC
	stIgnoreStr // SOS, PM, APC
	stVT52Y
)

const (
	dcsIgnore = iota
	dcsSixel
	dcsOther
)

// Limits on what is kept of a sequence, or skipped while looking for its end.
const (
	maxParams = 64
	maxInter  = 4
	maxStr    = 1 << 20 // OSC 52 and unknown DCS strings
	maxShort  = 1 << 13 // other OSC strings
	maxIgnore = 1 << 16 // SOS, PM and APC strings
)

// Write feeds bytes received from the device.
func (t *Terminal) Write(p []byte) {
	for i := 0; i < len(p); {
		if t.state == stGround && t.utfLen == 0 && t.ss == 0 && !t.insert && !t.opt.ShowControls {
			if g := t.g[t.gl]; g != '0' && g != 'A' {
				j := i
				for j < len(p) && p[j] >= 0x20 && p[j] < 0x7f {
					j++
				}
				if j > i {
					t.putRun(p[i:j])
					i = j
					continue
				}
			}
		}
		b := p[i]
		if t.opt.Strip8 {
			b &= 0x7f
		}
		t.feed(b)
		i++
	}
}

// feed is the parser: the state machine of the DEC terminals. Controls act
// even inside a sequence, DEL is ignored there, and a byte that cannot be
// part of a sequence ends it and is treated as text.
func (t *Terminal) feed(b byte) {
	if t.opt.ShowControls {
		t.feedVisible(b)
		return
	}
	if b >= 0x80 && b < 0xa0 && t.opt.Charset == CharsetLatin1 && !t.vt52 {
		t.c1(b)
		return
	}
	switch t.state {
	case stGround:
		t.ground(b)
		return
	case stDCSPass, stOSC, stIgnoreStr:
		t.stringByte(b)
		return
	}
	switch {
	case t.quote != 0:
		t.quoted(b)
		return
	case b >= 0x80 && t.state != stVT52Y:
		t.state = stGround
		t.ground(b)
		return
	case b < 0x20:
		if t.state != stDCS || b == 0x18 || b == 0x1a || b == 0x1b {
			t.control(b)
		}
		return
	case b == 0x7f && t.state != stVT52Y:
		return
	}
	switch t.state {
	case stEsc:
		t.esc(b)
	case stEscInter:
		t.escInter(b)
	case stCSI:
		t.csi(b)
	case stCSIIgnore:
		if t.isQuote(b) {
			t.quote = b
		} else if b >= 0x40 {
			t.state = stGround
		}
	case stDCS:
		t.dcsHeader(b)
	case stVT52Y:
		if t.vt52pos == 2 {
			t.vt52row = int(b) - 32
			t.vt52pos = 1
		} else {
			t.moveTo(int(b)-32, t.vt52row)
			t.state = stGround
		}
	}
}

// isQuote reports whether b begins a string among the parameters of an
// ANSI.SYS key definition, such as ESC [ 0 ; 59 ; "dir" ; 13 p. The
// definitions are not obeyed, but the strings must not end up on the screen.
func (t *Terminal) isQuote(b byte) bool {
	return t.opt.Emulation == EmuANSI && (b == '"' || b == '\'')
}

// quoted skips a byte of such a string.
func (t *Terminal) quoted(b byte) {
	switch {
	case b == t.quote:
		t.quote = 0
	case b < 0x20: // not a definition after all
		t.quote, t.state = 0, stGround
		t.control(b)
	}
}

// feedVisible draws every byte, showing control codes as symbols.
func (t *Terminal) feedVisible(b byte) {
	if t.utfLen > 0 && b < 0x80 {
		t.utfLen = 0
		t.put(utf8.RuneError)
	}
	switch {
	case b < 0x20:
		t.put(rune(0x2400 + int(b)))
		if b == '\n' {
			t.carriageReturn()
			t.index()
		}
	case b == 0x7f:
		t.put(0x2421)
	case b < 0x80:
		t.put(rune(b)) // whatever character set is selected
	case b < 0xa0 && t.opt.Charset == CharsetLatin1:
		t.put(utf8.RuneError)
	default:
		t.printByte(b)
	}
}

func (t *Terminal) ground(b byte) {
	if b < 0x20 {
		if t.utfLen > 0 { // a character cut short
			t.utfLen = 0
			t.put(utf8.RuneError)
		}
		t.control(b)
		return
	}
	if b == 0x7f {
		// DEC terminals ignore DEL; ANSI.SYS displays it
		if t.opt.Charset == CharsetCP437 && t.opt.Emulation == EmuANSI {
			t.put(0x2302)
		}
		return
	}
	t.printByte(b)
}

// printByte handles a printable byte according to the character set.
func (t *Terminal) printByte(b byte) {
	if b < 0x80 {
		if t.utfLen > 0 {
			t.utfLen = 0
			t.put(utf8.RuneError)
		}
		t.put(t.translate(b))
		return
	}
	t.ss = 0
	switch t.opt.Charset {
	case CharsetCP437:
		t.put(cp437[b-0x80])
	case CharsetLatin1:
		if b >= 0xa0 { // VT52 mode has no 8-bit controls to obey
			t.put(rune(b))
		}
	default:
		if t.utfLen == 0 && b&0xc0 == 0x80 {
			t.put(utf8.RuneError)
			return
		}
		if t.utfLen > 0 && b&0xc0 != 0x80 {
			t.utfLen = 0
			t.put(utf8.RuneError)
		}
		t.utf[t.utfLen] = b
		t.utfLen++
		if utf8.FullRune(t.utf[:t.utfLen]) {
			r, _ := utf8.DecodeRune(t.utf[:t.utfLen])
			t.utfLen = 0
			// U+0080-U+009F are the 8-bit controls. They are not obeyed: in
			// practice they come from text that was encoded twice.
			if r >= 0xa0 {
				t.put(r)
			}
		}
	}
}

// c1 handles an 8-bit control (Latin-1 only). It ends whatever sequence or
// string it is found in.
func (t *Terminal) c1(b byte) {
	if b == 0x9c { // ST
		switch t.state {
		case stDCSPass, stOSC, stIgnoreStr:
			t.endString()
			return
		}
	}
	t.abortString()
	t.esc(b - 0x40)
}

// translate maps a 7-bit character through the active character set.
func (t *Terminal) translate(b byte) rune {
	g := t.g[t.gl]
	if t.ss != 0 {
		g, t.ss = t.g[t.ss], 0
	}
	return Translate(g, b)
}

func (t *Terminal) control(b byte) {
	switch b {
	case 0x05:
		t.send(t.opt.Answerback)
	case 0x07:
		if t.OnBell != nil {
			t.OnBell()
		}
	case 0x08:
		t.backspace()
	case 0x09:
		t.tab(1)
	case 0x0a, 0x0b, 0x0c:
		t.lineFeed()
	case 0x0d:
		t.carriageReturn()
		if t.opt.CRImpliesLF {
			t.index()
		}
	case 0x0e:
		t.gl = 1
	case 0x0f:
		t.gl = 0
	case 0x18, 0x1a:
		t.state = stGround
	case 0x1b:
		t.state = stEsc
	}
}

func (t *Terminal) esc(b byte) {
	t.state = stGround
	if t.vt52 {
		t.escVT52(b)
		return
	}
	switch {
	case b >= 0x20 && b <= 0x2f:
		t.inter = append(t.inter[:0], b)
		t.state = stEscInter
	case b == '[':
		t.startParams()
		t.state = stCSI
	case b == ']':
		t.str, t.strEsc, t.state = t.str[:0], false, stOSC
	case b == 'P':
		t.startParams()
		t.str, t.strEsc, t.state = t.str[:0], false, stDCS
	case b == 'X', b == '^', b == '_':
		t.ignoreString(false)
	case b == '7':
		t.saveCursor()
	case b == '8':
		t.restoreCursor()
	case b == 'D':
		t.wrapNext = false
		t.index()
	case b == 'N': // SS2
		t.ss = 2
	case b == 'O': // SS3
		t.ss = 3
	case b == 'E':
		t.carriageReturn()
		t.index()
	case b == 'H':
		t.tabs[t.cx] = true
	case b == 'M':
		t.wrapNext = false
		t.reverseIndex()
	case b == 'Z':
		t.deviceAttributes()
	case b == 'c':
		t.hardReset()
	case b == '=':
		t.appKeypad = true
	case b == '>':
		t.appKeypad = false
	case b == 'n':
		t.gl = 2
	case b == 'o':
		t.gl = 3
	}
}

func (t *Terminal) escInter(b byte) {
	if b <= 0x2f {
		if len(t.inter) < maxInter {
			t.inter = append(t.inter, b)
		}
		return
	}
	t.state = stGround
	switch t.inter[0] {
	case '(', ')', '*', '+':
		if len(t.inter) > 1 {
			b = 'B' // a set with a longer name, none of which there is here
		}
		t.g[t.inter[0]-'('] = b
	case '#':
		if b == '8' && len(t.inter) == 1 { // DECALN
			t.top, t.bot, t.origin = 0, t.rows-1, false
			t.pen = Cell{R: ' '}
			t.eraseDisplay(2)
			for _, l := range t.scr {
				l.clear(0, t.cols, Cell{R: 'E'})
			}
			t.moveTo(0, 0)
		}
	}
}

func (t *Terminal) escVT52(b byte) {
	switch b {
	case 'A':
		t.cursorUp(1)
	case 'B':
		t.cursorDown(1)
	case 'C':
		t.cx, t.wrapNext = min(t.cx+1, t.cols-1), false
	case 'D':
		t.backspace()
	case 'F':
		t.g[0], t.gl = '0', 0
	case 'G':
		t.g[0], t.gl = 'B', 0
	case 'H':
		t.moveTo(0, 0)
	case 'I':
		t.wrapNext = false
		t.reverseIndex()
	case 'J':
		t.eraseDisplay(0)
	case 'K':
		t.eraseLine(0)
	case 'Y':
		t.vt52pos, t.state = 2, stVT52Y
	case 'Z':
		t.send("\x1b/Z")
	case '=':
		t.appKeypad = true
	case '>':
		t.appKeypad = false
	case '<':
		if t.opt.Emulation != EmuVT52 {
			t.leaveVT52()
		}
	}
}

// startParams makes ready for the parameters of CSI or DCS.
func (t *Terminal) startParams() {
	t.params, t.sub, t.extra = t.params[:0], t.sub[:0], false
	t.private, t.inter, t.quote = 0, t.inter[:0], 0
}

// param handles a digit or separator of a parameter list. Parameters past
// the limit are dropped.
func (t *Terminal) param(b byte) {
	if len(t.params) == 0 {
		t.params, t.sub = append(t.params, -1), append(t.sub, false)
	}
	switch {
	case t.extra:
	case b >= '0' && b <= '9':
		if n := &t.params[len(t.params)-1]; *n < 1<<24 {
			*n = max(*n, 0)*10 + int(b-'0')
		}
	case len(t.params) == maxParams:
		t.extra = true
	default:
		t.params, t.sub = append(t.params, -1), append(t.sub, b == ':')
	}
}

func (t *Terminal) csi(b byte) {
	switch {
	case b >= 0x40:
		t.state = stGround
		t.csiDispatch(b)
	case t.isQuote(b):
		t.quote, t.state = b, stCSIIgnore
	case b <= 0x2f:
		if t.inter = append(t.inter, b); len(t.inter) > maxInter {
			t.state = stCSIIgnore
		}
	case len(t.inter) > 0: // parameters do not come after intermediates
		t.state = stCSIIgnore
	case b <= ';':
		t.param(b)
	default: // < = > ?
		if len(t.params) == 0 && t.private == 0 {
			t.private = b
		} else {
			t.state = stCSIIgnore
		}
	}
}

// arg returns parameter i, or def when it is absent or zero.
func (t *Terminal) arg(i, def int) int {
	if i < len(t.params) && t.params[i] > 0 {
		return t.params[i]
	}
	return def
}

// raw returns parameter i as given (def when absent).
func (t *Terminal) raw(i, def int) int {
	if i < len(t.params) && t.params[i] >= 0 {
		return t.params[i]
	}
	return def
}

func (t *Terminal) csiDispatch(b byte) {
	if b != 'm' {
		for _, s := range t.sub {
			if s {
				return // only colours and underlines have sub-parameters
			}
		}
	}
	if len(t.inter) > 0 {
		switch {
		case len(t.inter) > 1:
		case t.inter[0] == ' ' && b == 'q' && t.private == 0: // DECSCUSR
			n := t.raw(0, 0)
			if n > 6 {
				return
			}
			t.cursorStyleSet = n != 0
			t.cursorBlink = n == 0 || n%2 == 1
			switch n {
			case 3, 4:
				t.cursorStyle = CursorUnderline
			case 5, 6:
				t.cursorStyle = CursorBar
			default:
				t.cursorStyle = CursorBlock
			}
		case t.inter[0] == '!' && b == 'p' && t.private == 0: // DECSTR
			t.softReset()
		case t.inter[0] == '$' && b == 'p' && (t.private == 0 || t.private == '?'): // DECRQM
			t.reportMode()
		}
		return
	}
	switch t.private {
	case '?':
		switch b {
		case 'h', 'l':
			for i := 0; i < len(t.params) && !t.vt52; i++ {
				t.setPrivateMode(t.params[i], b == 'h')
			}
		case 'J':
			t.eraseDisplay(t.raw(0, 0))
		case 'K':
			t.eraseLine(t.raw(0, 0))
		case 'n':
			vt200 := t.opt.Emulation == EmuXterm || t.opt.Emulation == EmuVT340 || t.opt.Emulation == EmuVT220
			switch p := t.raw(0, 0); {
			case p == 6: // DECXCPR
				t.send(fmt.Sprintf("\x1b[?%d;%dR", t.reportRow(), t.cx+1))
			case p == 15 && vt200:
				t.send("\x1b[?13n") // no printer
			case p == 25 && vt200:
				t.send("\x1b[?21n") // user-defined keys are locked
			case p == 26 && vt200:
				t.send("\x1b[?27;1;0;0n") // North American keyboard
			}
		case 'S':
			t.graphicsAttr()
		}
		return
	case '>':
		if b == 'c' && t.raw(0, 0) == 0 {
			switch t.opt.Emulation { // the older terminals have no such report
			case EmuXterm:
				t.send("\x1b[>41;380;0c")
			case EmuVT340:
				t.send("\x1b[>19;10;0c")
			case EmuVT220:
				t.send("\x1b[>1;10;0c")
			}
		}
		return
	case '<', '=':
		return
	}
	switch b {
	case '@':
		t.insertChars(t.arg(0, 1))
	case 'A':
		t.cursorUp(t.arg(0, 1))
	case 'B':
		t.cursorDown(t.arg(0, 1))
	case 'e': // VPR, which unlike CUD does not stop at the margin
		t.moveTo(t.cx, t.reportRow()-1+t.arg(0, 1))
	case 'C', 'a':
		t.cx = min(t.cx+t.arg(0, 1), t.cols-1)
		t.wrapNext = false
	case 'D':
		t.cx = max(t.cx-t.arg(0, 1), 0)
		t.wrapNext = false
	case 'E':
		t.cursorDown(t.arg(0, 1))
		t.cx = 0
	case 'F':
		t.cursorUp(t.arg(0, 1))
		t.cx = 0
	case 'G', '`':
		t.cx = min(t.arg(0, 1), t.cols) - 1
		t.wrapNext = false
	case 'H', 'f':
		t.moveTo(t.arg(1, 1)-1, t.arg(0, 1)-1)
	case 'I':
		t.tab(t.arg(0, 1))
	case 'J':
		t.eraseDisplay(t.raw(0, 0))
		if t.opt.Emulation == EmuANSI && t.raw(0, 0) == 2 {
			t.moveTo(0, 0) // as ANSI.SYS does, and its programs rely on it
		}
	case 'K':
		t.eraseLine(t.raw(0, 0))
	case 'L':
		if t.cy >= t.top && t.cy <= t.bot {
			t.scrollDown(t.cy, t.bot, t.arg(0, 1))
			t.cx, t.wrapNext = 0, false
		}
	case 'M':
		if t.cy >= t.top && t.cy <= t.bot {
			t.scrollUp(t.cy, t.bot, t.arg(0, 1))
			t.cx, t.wrapNext = 0, false
		}
	case 'P':
		t.deleteChars(t.arg(0, 1))
	case 'S':
		t.scrollUp(t.top, t.bot, t.arg(0, 1))
	case 'T', '^':
		if len(t.params) <= 1 { // with more it is a mouse mode of xterm
			t.scrollDown(t.top, t.bot, t.arg(0, 1))
		}
	case 'X':
		t.eraseChars(t.arg(0, 1))
	case 'Z':
		t.backTab(t.arg(0, 1))
	case 'b':
		if t.lastRune != 0 {
			for n := min(t.arg(0, 1), t.cols*t.rows); n > 0; n-- {
				t.put(t.lastRune)
			}
		}
	case 'c':
		if t.raw(0, 0) == 0 {
			t.deviceAttributes()
		}
	case 'd':
		t.moveTo(t.cx, t.arg(0, 1)-1)
	case 'g':
		switch t.raw(0, 0) {
		case 0:
			t.tabs[t.cx] = false
		case 3:
			for i := range t.tabs {
				t.tabs[i] = false
			}
		}
	case 'h', 'l':
		for _, p := range t.params {
			switch p {
			case 4:
				t.insert = b == 'h'
			case 20:
				t.newLine = b == 'h'
			}
		}
	case 'm':
		t.sgr()
	case 'n':
		switch t.raw(0, 0) {
		case 5:
			t.send("\x1b[0n")
		case 6:
			t.send(fmt.Sprintf("\x1b[%d;%dR", t.reportRow(), t.cx+1))
		}
	case 'r':
		top, bot := t.arg(0, 1)-1, t.arg(1, t.rows)-1
		if bot >= t.rows {
			bot = t.rows - 1
		}
		if top < bot {
			t.top, t.bot = top, bot
			t.moveTo(0, 0)
		}
	case 's':
		t.saveCursor()
	case 'u':
		t.restoreCursor()
	case 'x': // DECREQTPARM
		if n := t.raw(0, 0); n <= 1 && (t.opt.Emulation == EmuVT100 || t.opt.Emulation == EmuVT102) {
			t.send(fmt.Sprintf("\x1b[%d;1;1;120;120;1;0x", n+2))
		}
	case '|', 'N':
		if t.opt.Emulation == EmuANSI {
			t.ignoreString(true)
		}
	case 't':
		switch t.raw(0, 0) {
		case 14:
			t.send(fmt.Sprintf("\x1b[4;%d;%dt", t.rows*t.cellH, t.cols*t.cellW))
		case 16:
			t.send(fmt.Sprintf("\x1b[6;%d;%dt", t.cellH, t.cellW))
		case 18:
			t.send(fmt.Sprintf("\x1b[8;%d;%dt", t.rows, t.cols))
		}
	}
}

func (t *Terminal) reportRow() int {
	if t.origin {
		return t.cy - t.top + 1
	}
	return t.cy + 1
}

func (t *Terminal) deviceAttributes() {
	sixel := ""
	if t.opt.Sixel {
		sixel = ";4"
	}
	switch t.opt.Emulation {
	case EmuVT100:
		t.send("\x1b[?1;2c")
	case EmuVT102, EmuANSI:
		t.send("\x1b[?6c")
	case EmuVT52:
		t.send("\x1b/Z")
	case EmuVT220:
		t.send("\x1b[?62;1;2;6;8;9;15c")
	case EmuVT340:
		t.send("\x1b[?63;1;2" + sixel + ";6;8;9;15c")
	default:
		t.send("\x1b[?64;1;2" + sixel + ";6;9;15;22c")
	}
}

func (t *Terminal) setPrivateMode(p int, on bool) {
	switch p {
	case 1:
		t.appCursor = on
	case 2:
		if !on {
			t.enterVT52()
		}
	case 3:
		if t.opt.AllowColumnSwitch {
			cols := 80
			if on {
				cols = 132
			}
			// erased first, so that nothing is wrapped into the scrollback
			t.eraseDisplay(2)
			t.cx, t.cy = 0, 0
			t.Resize(cols, t.rows)
			t.top, t.bot = 0, t.rows-1 // also if the width was right already
			if t.OnResize != nil {
				t.OnResize(cols, t.rows)
			}
		}
	case 5:
		t.reverseVideo = on
	case 6:
		t.origin = on
		t.moveTo(0, 0)
	case 7:
		t.autoWrap = on
		if !on {
			t.wrapNext = false
		}
	case 9:
		t.mouseMode = pick(on, 9, 0)
	case 12:
		t.cursorBlink = on
	case 25:
		t.cursorVisible = on
	case 47, 1047:
		if !on && p == 1047 {
			t.clearAlt()
		}
		t.setAlt(on)
	case 66:
		t.appKeypad = on
	case 80:
		t.sixelDisplayMode = on
	case 1000, 1002, 1003:
		t.mouseMode = pick(on, p, 0)
	case 1004:
		t.focusEvents = on
	case 1006:
		t.mouseSGR = on
	case 1048:
		if on {
			t.saveCursor()
		} else {
			t.restoreCursor()
		}
	case 1049:
		if on {
			t.saveCursor()
			t.setAlt(true)
			t.clearAlt()
		} else {
			t.setAlt(false)
			t.restoreCursor()
		}
	case 1070:
		t.sixelPrivate = on
	case 2004:
		t.bracketedPaste = on
	}
}

func pick(on bool, a, b int) int {
	if on {
		return a
	}
	return b
}

// reportMode answers DECRQM: 1 is set, 2 is reset, 0 is not known.
func (t *Terminal) reportMode() {
	p := t.raw(0, 0)
	v := 0
	set := func(b bool) { v = pick(b, 1, 2) }
	if t.private == '?' {
		switch p {
		case 1:
			set(t.appCursor)
		case 2:
			set(true) // or it would not have got here
		case 3:
			set(t.cols == 132)
		case 5:
			set(t.reverseVideo)
		case 6:
			set(t.origin)
		case 7:
			set(t.autoWrap)
		case 9, 1000, 1002, 1003:
			set(t.mouseMode == p)
		case 12:
			set(t.cursorBlink)
		case 25:
			set(t.cursorVisible)
		case 66:
			set(t.appKeypad)
		case 80:
			set(t.sixelDisplayMode)
		case 1004:
			set(t.focusEvents)
		case 1006:
			set(t.mouseSGR)
		case 1048:
			set(t.saved[t.savedIndex()].set)
		case 1049, 47, 1047:
			set(t.onAlt)
		case 1070:
			set(t.sixelPrivate)
		case 2004:
			set(t.bracketedPaste)
		}
		t.send(fmt.Sprintf("\x1b[?%d;%d$y", p, v))
		return
	}
	switch p {
	case 4:
		set(t.insert)
	case 20:
		set(t.newLine)
	}
	t.send(fmt.Sprintf("\x1b[%d;%d$y", p, v))
}

// graphicsAttr answers XTSMGRAPHICS (CSI ? Pi ; Pa ; Pv S). Programs use the
// size read with action 1 to fit their images to the window.
func (t *Terminal) graphicsAttr() {
	item, action := t.raw(0, 0), t.raw(1, 0)
	status := 0
	switch {
	case item != 1 && item != 2:
		status = 1
	case action < 1 || action > 4:
		status = 2
	case !t.opt.Sixel || item == 2 && action != 1 && action != 4 || item == 1 && action == 3 && t.raw(2, 0) != 256:
		status = 3
	case item == 1:
		t.send("\x1b[?1;0;256S")
	case action == 1:
		t.send(fmt.Sprintf("\x1b[?2;0;%d;%dS", min(t.cols*t.cellW, sixelMaxW), min(t.rows*t.cellH, sixelMaxH)))
	default:
		t.send(fmt.Sprintf("\x1b[?2;0;%d;%dS", sixelMaxW, sixelMaxH))
	}
	if status != 0 {
		t.send(fmt.Sprintf("\x1b[?%d;%dS", item, status))
	}
}

func (t *Terminal) sgr() {
	if len(t.params) == 0 {
		t.pen = Cell{R: ' '}
		return
	}
	for i := 0; i < len(t.params); i++ {
		p := t.params[i]
		if p < 0 {
			p = 0
		}
		switch {
		case p == 0:
			t.pen = Cell{R: ' '}
		case p == 1:
			t.pen.A |= AttrBold
		case p == 2:
			t.pen.A |= AttrFaint
		case p == 3:
			t.pen.A |= AttrItalic
		case p == 4:
			t.pen.A |= AttrUnderline
			if i+1 < len(t.params) && t.sub[i+1] && t.params[i+1] == 0 { // 4:0 turns it off
				t.pen.A &^= AttrUnderline
			}
		case p == 5 || p == 6:
			t.pen.A |= AttrBlink
		case p == 7:
			t.pen.A |= AttrReverse
		case p == 8:
			t.pen.A |= AttrInvisible
		case p == 9:
			t.pen.A |= AttrStrike
		case p == 21:
			t.pen.A |= AttrUnderline
		case p == 22:
			t.pen.A &^= AttrBold | AttrFaint
		case p == 23:
			t.pen.A &^= AttrItalic
		case p == 24:
			t.pen.A &^= AttrUnderline
		case p == 25:
			t.pen.A &^= AttrBlink
		case p == 27:
			t.pen.A &^= AttrReverse
		case p == 28:
			t.pen.A &^= AttrInvisible
		case p == 29:
			t.pen.A &^= AttrStrike
		case p >= 30 && p <= 37:
			t.pen.Fg = Indexed(p - 30)
		case p == 38:
			i = t.extColor(i, &t.pen.Fg)
		case p == 39:
			t.pen.Fg = ColorDefault
		case p >= 40 && p <= 47:
			t.pen.Bg = Indexed(p - 40)
		case p == 48:
			i = t.extColor(i, &t.pen.Bg)
		case p == 49:
			t.pen.Bg = ColorDefault
		case p == 58: // the colour of the underline, which is not kept
			var c Color
			i = t.extColor(i, &c)
		case p >= 90 && p <= 97:
			t.pen.Fg = Indexed(p - 90 + 8)
		case p >= 100 && p <= 107:
			t.pen.Bg = Indexed(p - 100 + 8)
		}
		for i+1 < len(t.params) && t.sub[i+1] {
			i++ // sub-parameters that mean nothing here are no codes either
		}
	}
}

// extColor parses the 38/48 colour forms starting at params[i] and returns
// the index of the last parameter it used. A form that is cut short or out of
// range leaves the colour alone.
func (t *Terminal) extColor(i int, c *Color) int {
	if i+1 >= len(t.params) {
		return i
	}
	// the end of the arguments: of the sub-parameters, or of the list
	end := len(t.params)
	colon := t.sub[i+1]
	if colon {
		for end = i + 1; end < len(t.params) && t.sub[end]; {
			end++
		}
	}
	v := func(k int) int { return max(t.params[k], 0) }
	switch t.params[i+1] {
	case 5:
		if i+2 < end && v(i+2) <= 255 {
			*c = Indexed(v(i + 2))
		}
		return min(i+2, end-1)
	case 2:
		j := i + 2
		if colon && end-j >= 4 {
			j++ // a colour-space id comes before the components
		}
		if j+2 < end {
			b := func(k int) uint8 { return uint8(min(v(k), 255)) }
			*c = RGB(b(j), b(j+1), b(j+2))
		}
		return min(j+2, end-1)
	}
	return i + 1
}

// dcsHeader collects DCS parameters up to the final byte.
func (t *Terminal) dcsHeader(b byte) {
	switch {
	case b <= 0x2f:
		if len(t.inter) < maxInter {
			t.inter = append(t.inter, b)
		}
	case b <= ';':
		t.param(b)
	case b <= 0x3f:
		t.private = b
	default:
		t.state = stDCSPass
		t.dcsKind = dcsOther
		t.str = append(t.str[:0], t.inter...)
		t.str = append(t.str, b)
		if b == 'q' && len(t.inter) == 0 && t.private == 0 {
			t.junk = 0
			if t.opt.Sixel {
				t.dcsKind = dcsSixel
				t.sx = newSixelDec(t, t.raw(0, 0), t.raw(1, 0))
			} else {
				t.dcsKind = dcsIgnore
			}
		}
	}
}

// ignoreString starts skipping a string: SOS, PM, APC or ANSI music.
func (t *Terminal) ignoreString(music bool) {
	t.strEsc, t.strLen, t.music, t.state = false, 0, music, stIgnoreStr
}

// stringByte handles a byte inside an OSC, DCS or ignored string.
//
// Such a string can begin by accident (line noise, a wrong baud rate, a board
// that was reset in the middle of one), and on a serial line nothing may
// follow for a long time that ends it. A real terminal would show nothing
// more. Here a string is given up at a line feed, except for the kinds that
// may contain one, and when it gets too long.
func (t *Terminal) stringByte(b byte) {
	if t.strEsc {
		t.strEsc = false
		if b == '\\' {
			t.endString()
			return
		}
		// not a string terminator: the string is abandoned
		t.abortString()
		t.state = stEsc
		t.feed(b)
		return
	}
	switch b {
	case 0x1b:
		t.strEsc = true
		return
	case 0x18, 0x1a:
		t.abortString()
		return
	}
	switch {
	case t.state == stDCSPass && t.dcsKind != dcsOther:
		if t.junkByte(b) {
			t.abortString()
		} else if t.dcsKind == dcsSixel {
			t.sx.feed(b)
		}
	case t.state == stOSC:
		t.oscByte(b)
	case b == '\n':
		t.abortString()
		t.control(b)
	case t.state == stIgnoreStr:
		t.strLen++
		if t.music && b == 0x0e {
			t.state = stGround
		} else if t.music && b == '\r' {
			t.state = stGround
			t.control(b)
		} else if t.strLen > maxIgnore {
			t.state = stGround
		}
	case len(t.str) >= maxStr:
		t.abortString()
	default:
		t.str = append(t.str, b)
	}
}

// junkByte reports whether what is taken for sixel data must be text, by a
// concentration of characters that sixel data does not have. A few of them,
// from errors on the line, are let pass.
func (t *Terminal) junkByte(b byte) bool {
	if sixelJunk(b) {
		t.junk += 32
	} else if t.junk > 0 {
		t.junk--
	}
	return t.junk >= 256
}

// oscByte handles a byte of an OSC string.
func (t *Terminal) oscByte(b byte) {
	// The Linux console has palette commands without an end: ESC ] R and
	// ESC ] P with seven hexadecimal digits.
	if len(t.str) == 0 && b == 'R' {
		t.state = stGround
		return
	}
	if len(t.str) > 0 && t.str[0] == 'P' {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
			t.abortString()
			t.feed(b)
		} else if t.str = append(t.str, b); len(t.str) == 8 {
			t.abortString()
		}
		return
	}
	clip := len(t.str) >= 3 && string(t.str[:3]) == "52;" // base64, perhaps in lines
	switch {
	case b == 0x07:
		t.endString()
	case b == '\n' && !clip:
		t.abortString()
		t.control(b)
	case b < 0x20:
	case len(t.str) >= maxStr || len(t.str) >= maxShort && !clip:
		t.abortString()
	default:
		t.str = append(t.str, b)
	}
}

// abortString gives up a sequence or string, if there is one. Only an image
// has any effect: it is shown as far as it came.
func (t *Terminal) abortString() {
	t.state, t.strEsc, t.quote, t.str = stGround, false, 0, t.str[:0]
	t.finishSixel()
}

func (t *Terminal) endString() {
	st := t.state
	t.state = stGround
	switch {
	case st == stOSC:
		t.osc(t.str)
	case st == stDCSPass && t.dcsKind == dcsSixel:
		t.finishSixel()
	case st == stDCSPass && t.dcsKind == dcsOther:
		t.dcs(string(t.str))
	}
	t.str = t.str[:0]
}

func (t *Terminal) dcs(s string) {
	// DECRQSS: report a setting
	what, ok := strings.CutPrefix(s, "$q")
	if !ok {
		return
	}
	level := 64
	switch t.opt.Emulation {
	case EmuVT340:
		level = 63
	case EmuVT220:
		level = 62
	case EmuVT102, EmuVT100, EmuANSI:
		level = 61
	}
	switch what {
	case "r":
		what = fmt.Sprintf("%d;%dr", t.top+1, t.bot+1)
	case "m":
		what = t.sgrString() + "m"
	case " q":
		n := 1 + 2*int(t.cursorStyle)
		if !t.cursorBlink {
			n++
		}
		what = fmt.Sprintf("%d q", n)
	case "\"p":
		what = fmt.Sprintf("%d;1\"p", level)
	default:
		t.send("\x1bP0$r\x1b\\")
		return
	}
	t.send("\x1bP1$r" + what + "\x1b\\")
}

// sgrString is the parameters of the SGR sequence that makes the pen.
func (t *Terminal) sgrString() string {
	b := []byte("0")
	for _, a := range []struct {
		attr Attr
		code string
	}{
		{AttrBold, ";1"}, {AttrFaint, ";2"}, {AttrItalic, ";3"}, {AttrUnderline, ";4"},
		{AttrBlink, ";5"}, {AttrReverse, ";7"}, {AttrInvisible, ";8"}, {AttrStrike, ";9"},
	} {
		if t.pen.A&a.attr != 0 {
			b = append(b, a.code...)
		}
	}
	color := func(c Color, base int) {
		if n, ok := c.Index(); ok {
			switch {
			case n < 8:
				b = append(b, ';')
				b = strconv.AppendInt(b, int64(base+n), 10)
			case n < 16:
				b = append(b, ';')
				b = strconv.AppendInt(b, int64(base+60+n-8), 10)
			default:
				b = fmt.Appendf(b, ";%d;5;%d", base+8, n)
			}
		} else if r, g, bl, ok := c.RGB(); ok {
			b = fmt.Appendf(b, ";%d;2;%d;%d;%d", base+8, r, g, bl)
		}
	}
	color(t.pen.Fg, 30)
	color(t.pen.Bg, 40)
	return string(b)
}

// text decodes a string received from the device.
func (t *Terminal) text(b []byte) string {
	if t.opt.Charset == CharsetUTF8 || utf8.Valid(b) {
		return strings.ToValidUTF8(string(b), string(utf8.RuneError))
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
		if c >= 0x80 && t.opt.Charset == CharsetCP437 {
			r[i] = cp437[c-0x80]
		}
	}
	return string(r)
}

func (t *Terminal) osc(b []byte) {
	code, rest, _ := strings.Cut(string(b), ";")
	switch code {
	case "0", "2":
		if t.opt.AllowTitle && t.OnTitle != nil {
			t.OnTitle(strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return -1
				}
				return r
			}, t.text([]byte(rest))))
		}
	case "52":
		_, data, ok := strings.Cut(rest, ";")
		if ok && data != "?" && t.opt.AllowClipboard && t.OnClipboard != nil {
			// some programs leave out the padding
			if b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(data, "=")); err == nil {
				t.OnClipboard(t.text(b))
			}
		}
	}
}
