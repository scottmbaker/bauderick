//go:build windows

package gui

import (
	"regexp"
	"strings"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/session"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// Timers of a view window.
const (
	timerPaint  = 1 // a repaint put off to cap the frame rate
	timerBlink  = 2
	timerResize = 3 // the window size has settled
	timerScroll = 4 // selecting beyond the edge
	timerFlash  = 5 // end of a visual bell
)

const (
	frameTime   = 15 * time.Millisecond
	resizeDelay = 60 // ms
)

// Fonts of a view, combined from these bits.
const (
	fontBold = 1 << iota
	fontItalic
	fontCount
)

// view is the window that shows one session, as a terminal or as a hex dump.
type view struct {
	app  *App
	tab  *tab
	sess *session.Session // nil until attach
	hwnd win.HWND

	prof   profile.Profile // what the fonts and colours were made from
	scheme profile.Scheme
	dpi    int
	fonts  [fontCount]win.HGDIOBJ
	ctl    win.HGDIOBJ // draws control code symbols if the font has none, or 0
	face   string
	cellW  int
	cellH  int
	ascent int
	w, h   int // client area

	canvas    *win.Canvas
	images    imageCache
	frame     frame // what is on the screen now
	dirty     bool
	lastPaint time.Time
	waiting   bool // timerPaint is running
	blinkOff  bool // blink phase
	focused   bool
	flash     bool
	lastBell  time.Time
	bar       [3]int // scroll bar state: total, page, position

	scroll     int    // lines scrolled back from the bottom
	lastPushed uint64 // Terminal.Pushed at the last frame
	hpos       int    // first column shown of a grid wider than the window
	hbar       hbar
	followX    bool // keep the cursor's column in view

	marks []mark         // the profile's keyword highlights
	found *regexp.Regexp // what the find bar looks for, while it is open

	sel        selection
	selCols    int // the grid width that sel belongs to
	selecting  bool
	clicks     int // consecutive clicks at one place
	clickAt    int64
	clickX     int
	clickY     int
	mouseBtn   int // button reported to the device as held, or -1
	mouseX     int // last cell reported
	mouseY     int
	wheel      int  // wheel movement short of a whole notch
	altUsed    bool // Alt was combined with a key, so it must not open the menu
	surrogate  rune // first half of a character beyond U+FFFF
	hex        bool
	hexSel     hexSelection
	hexPos     int // first column shown when the rows are wider than the window
	hexFollow  bool
	hexTop     uint64 // first row shown when not following
	hexVisible int    // data rows on the screen
}

// views finds the view of a window. UI thread only.
var (
	views   = map[win.HWND]*view{}
	newborn *view // being created, not in views yet
)

func registerView() {
	win.RegisterClass(classView, win.CS_DBLCLKS, func(h win.HWND, msg uint32, wp, lp uintptr) uintptr {
		v := views[h]
		if v == nil {
			if newborn == nil {
				return win.DefWindowProc(h, msg, wp, lp)
			}
			v = newborn
			v.hwnd = h
			views[h] = v
		}
		if msg == win.WM_NCDESTROY {
			v.release()
			for _, f := range v.fonts {
				win.DeleteObject(f)
			}
			win.DeleteObject(v.ctl)
			delete(views, h)
			return win.DefWindowProc(h, msg, wp, lp)
		}
		return v.wndProc(msg, wp, lp)
	}, 0, win.LoadCursor(win.IDC_IBEAM), 0)
}

func newView(a *App, t *tab, p profile.Profile) *view {
	v := &view{app: a, tab: t, dpi: a.dpi, mouseBtn: -1, hexFollow: true, followX: true}
	v.setProfile(p)
	newborn = v
	h := win.CreateWindow(0, classView, "", win.WS_CHILD|win.WS_CLIPSIBLINGS|win.WS_VSCROLL, 0, 0, 0, 0, a.hwnd, 0)
	newborn = nil
	if h == 0 {
		return nil
	}
	return v
}

// attach connects the view to its session.
func (v *view) attach(s *session.Session) {
	v.sess = s
	s.Lock()
	s.Term.SetCellSize(v.cellW, v.cellH)
	s.Unlock()
	v.blinkTimer()
}

// release frees the drawing buffers; they are made again when needed.
func (v *view) release() {
	v.canvas.Free()
	v.canvas = nil
	v.images.clear()
	v.dirty = true
}

// setProfile takes fonts and colours from p; it reports whether the cell
// size may have changed.
func (v *view) setProfile(p profile.Profile) bool {
	fontChanged := v.fonts[0] == 0 || p.FontName != v.prof.FontName || p.FontSize != v.prof.FontSize
	v.prof, v.scheme = p, profile.Schemes[p.Scheme]
	v.marks = compileMarks(p.Highlights)
	if fontChanged {
		v.makeFonts()
	}
	return fontChanged
}

// applyProfile follows changes to the session's profile.
func (v *view) applyProfile(p profile.Profile) {
	refit := p.FitWindow && !v.prof.FitWindow
	regrid := !p.FitWindow && (v.prof.FitWindow || p.Cols != v.prof.Cols || p.Rows != v.prof.Rows)
	if v.setProfile(p) {
		v.cellChanged()
	} else if refit || regrid {
		v.fitGrid()
	}
	v.blinkTimer()
	v.changed()
}

// setDPI follows the window to a monitor with another DPI.
func (v *view) setDPI(dpi int) {
	if dpi != v.dpi {
		v.dpi = dpi
		v.makeFonts()
		v.sess.Lock()
		v.sess.Term.SetCellSize(v.cellW, v.cellH)
		v.sess.Unlock()
		// not before the window has its new size: a grid that shrinks for a
		// moment loses the text at its right edge
		win.SetTimer(v.hwnd, timerResize, resizeDelay)
		v.changed()
	}
}

// makeFonts creates the four styles of the profile's font and measures it.
func (v *view) makeFonts() {
	c := win.NewCanvas(1, 1)
	if c == nil {
		return
	}
	defer c.Free()
	old, oldCtl := v.fonts, v.ctl
	px := max((v.prof.FontSize*v.dpi+36)/72, 4)
	v.face = v.prof.FontName
	v.fonts[0] = win.CreateFont(win.Font(v.face, px, false, false))
	c.SetFont(v.fonts[0])
	tm, face := win.Metrics(c.DC)
	if len(face) == 0 || !strings.EqualFold(face, v.face) {
		// Windows substituted something; use a face known to be fixed width
		win.DeleteObject(v.fonts[0])
		v.face = "Consolas"
		v.fonts[0] = win.CreateFont(win.Font(v.face, px, false, false))
		c.SetFont(v.fonts[0])
		tm, _ = win.Metrics(c.DC)
	}
	w, _ := c.TextSize("MMMMMMMMMM")
	v.cellW, v.cellH, v.ascent = max((w+5)/10, 1), max(int(tm.Height+tm.ExternalLeading), 1), int(tm.Ascent)
	v.ctl = 0
	if !win.HasGlyph(c.DC, 0x241b) {
		for _, face := range []string{"Cascadia Mono", "Segoe UI Symbol"} {
			v.ctl = win.CreateFont(win.Font(face, px, false, false))
			c.SetFont(v.ctl)
			if win.HasGlyph(c.DC, 0x241b) {
				break
			}
			c.SetFont(v.fonts[0])
			win.DeleteObject(v.ctl)
			v.ctl = 0
		}
		c.SetFont(v.fonts[0])
	}
	for i := 1; i < fontCount; i++ {
		v.fonts[i] = win.CreateFont(win.Font(v.face, px, i&fontBold != 0, i&fontItalic != 0))
	}
	if v.canvas != nil {
		v.canvas.SetFont(v.fonts[0]) // an object in use cannot be deleted
	}
	for _, f := range old {
		win.DeleteObject(f)
	}
	win.DeleteObject(oldCtl)
}

// cellChanged tells the session about a new cell size and refits the grid.
func (v *view) cellChanged() {
	if v.sess == nil {
		return
	}
	v.sess.Lock()
	v.sess.Term.SetCellSize(v.cellW, v.cellH)
	v.sess.Unlock()
	v.fitGrid()
	v.changed()
}

// pad is the margin left of the text.
func (v *view) pad() int { return (3*v.dpi + 48) / 96 }

// gridSize is the grid the profile asks for in the current window.
func (v *view) gridSize() (cols, rows int) {
	if !v.prof.FitWindow || v.w < v.cellW*2 || v.h < v.cellH {
		return v.prof.Cols, v.prof.Rows
	}
	return max((v.w-v.pad())/v.cellW, 2), max(v.h/v.cellH, 1)
}

// fitGrid resizes the session to gridSize.
func (v *view) fitGrid() {
	if v.sess == nil || v.prof.FitWindow && (v.w < v.cellW*2 || v.h < v.cellH) {
		return // not laid out yet, or squeezed to nothing
	}
	cols, rows := v.gridSize()
	v.sess.Lock()
	c, r := v.sess.Term.Size()
	v.sess.Unlock()
	if c != cols || r != rows {
		v.sess.Resize(cols, rows)
		v.changed()
	}
}

// changed asks for a repaint, at most one per frameTime.
func (v *view) changed() {
	v.dirty = true
	v.images.purge() // now, as a minimised window is not drawn
	if v.app.current != v.tab || v.waiting {
		return
	}
	if since := time.Since(v.lastPaint); since >= frameTime {
		win.Invalidate(v.hwnd)
	} else {
		v.waiting = true
		win.SetTimer(v.hwnd, timerPaint, max(int((frameTime-since)/time.Millisecond), 1))
	}
}

func (v *view) blinkTimer() {
	ms := win.CaretBlinkTime()
	v.blinkOff = false
	if ms > 0 {
		win.SetTimer(v.hwnd, timerBlink, ms)
	}
}

// bell rings or flashes, but not more often than can be told apart.
func (v *view) bell() {
	if time.Since(v.lastBell) < 100*time.Millisecond {
		return
	}
	v.lastBell = time.Now()
	if v.prof.AudibleBell {
		win.MessageBeep()
	}
	if v.prof.VisualBell {
		v.flash = true
		win.Invalidate(v.hwnd)
		win.SetTimer(v.hwnd, timerFlash, 80)
	}
}

func (v *view) wndProc(msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		v.paint()
		return 0
	case win.WM_SIZE:
		r := win.ClientRect(v.hwnd)
		if v.w, v.h = r.W(), r.H(); v.sess != nil {
			if v.frame.cols == 0 {
				v.fitGrid()
			} else {
				win.SetTimer(v.hwnd, timerResize, resizeDelay)
			}
			v.dirty = true
			win.Invalidate(v.hwnd)
		}
		return 0
	case win.WM_TIMER:
		v.timer(wp)
		return 0
	case win.WM_SETFOCUS, win.WM_KILLFOCUS:
		v.focused = msg == win.WM_SETFOCUS
		v.altUsed = false
		if v.sess != nil {
			v.sess.Lock()
			b := v.sess.Term.FocusEvent(v.focused)
			v.sess.Unlock()
			v.sess.Send(b)
		}
		v.blinkTimer()
		v.changed()
		return 0
	case win.WM_VSCROLL:
		v.scrollBar(win.LoWord(wp))
		return 0
	case win.WM_HSCROLL:
		v.hscroll(win.LoWord(wp))
		return 0
	case win.WM_CHAR:
		v.char(rune(uint16(wp)), false)
		return 0
	case win.WM_SYSCHAR:
		if r := rune(uint16(wp)); r == ' ' || v.app.isMnemonic(r) {
			win.SendMessage(v.app.hwnd, win.WM_SYSCOMMAND, win.SC_KEYMENU, wp)
		} else {
			v.char(r, true)
		}
		return 0
	case win.WM_MOUSEWHEEL:
		v.mouseWheel(int(int16(wp>>16)), lp)
		return 0
	case win.WM_LBUTTONDOWN, win.WM_LBUTTONDBLCLK, win.WM_LBUTTONUP, win.WM_MOUSEMOVE,
		win.WM_RBUTTONDOWN, win.WM_RBUTTONUP, win.WM_MBUTTONDOWN, win.WM_MBUTTONUP:
		x, y := win.PointParam(lp)
		v.mouse(msg, x, y)
		return 0
	case msgStopDrag:
		if !v.selecting && v.mouseBtn < 0 {
			win.ReleaseCapture()
		}
		return 0
	case win.WM_CAPTURECHANGED:
		if win.HWND(lp) != v.hwnd {
			v.mouseBtn = -1 // the release will not come here
		}
		v.selecting = false
		win.KillTimer(v.hwnd, timerScroll)
		return 0
	case win.WM_CONTEXTMENU:
		if int32(lp) == -1 { // from the keyboard
			v.contextMenu(10, 10)
		}
		return 0
	}
	return win.DefWindowProc(v.hwnd, msg, wp, lp)
}

func (v *view) timer(id uintptr) {
	switch id {
	case timerPaint:
		win.KillTimer(v.hwnd, timerPaint)
		v.waiting = false
		win.Invalidate(v.hwnd)
	case timerBlink:
		v.blinkOff = !v.blinkOff
		if v.frame.blinks {
			v.changed()
		}
	case timerResize:
		win.KillTimer(v.hwnd, timerResize)
		v.fitGrid()
	case timerScroll:
		v.dragScroll()
	case timerFlash:
		win.KillTimer(v.hwnd, timerFlash)
		v.flash = false
		win.Invalidate(v.hwnd)
	}
}

func (v *view) paint() {
	defer v.updateHBar() // which may resize the window, so not while painting
	var ps win.PAINTSTRUCT
	dc := win.BeginPaint(v.hwnd, &ps)
	defer win.EndPaint(v.hwnd, &ps)
	if v.sess == nil || v.w == 0 || v.h == 0 {
		return
	}
	if v.canvas == nil || v.canvas.W < v.w || v.canvas.H < v.h {
		v.canvas.Free()
		// some slack, so that dragging the frame does not reallocate each time
		if v.canvas = win.NewCanvas(v.w+128, v.h+128); v.canvas == nil {
			return
		}
		v.dirty = true
	}
	if v.dirty {
		v.dirty = false
		v.lastPaint = time.Now()
		if v.hex {
			v.drawHex()
		} else {
			v.drawTerminal()
		}
	}
	win.BitBlt(dc, 0, 0, v.w, v.h, v.canvas.DC, 0, 0, win.SRCCOPY)
	if v.flash {
		win.Invert(dc, 0, 0, v.w, v.h)
	}
}

// hbar is the state of the horizontal scroll bar.
type hbar struct {
	on               bool
	total, page, pos int
}

// hpage is how many whole columns fit in the window.
func (v *view) hpage() int { return max((v.w-v.pad())/v.cellW, 1) }

// updateHBar shows a horizontal scroll bar when a grid of fixed size, or a
// row of the hex view, is wider than the window.
func (v *view) updateHBar() {
	if v.sess == nil || v.w == 0 || v.frame.cols == 0 {
		return
	}
	b, page := hbar{}, v.hpage()
	if v.hex {
		if w := v.hexWidth(v.app.settings.HexRow); page < w {
			b = hbar{true, w, page, v.hexPos}
		}
	} else if !v.prof.FitWindow && page < v.frame.cols {
		b = hbar{true, v.frame.cols, page, v.hpos}
	}
	if b != v.hbar {
		v.hbar = b
		win.SetHScroll(v.hwnd, b.on, b.total, b.page, b.pos)
	}
}

func (v *view) hscroll(code int) {
	pos := v.hbar.pos
	switch code {
	case win.SB_LINEUP:
		pos--
	case win.SB_LINEDOWN:
		pos++
	case win.SB_PAGEUP:
		pos -= max(v.hbar.page-1, 1)
	case win.SB_PAGEDOWN:
		pos += max(v.hbar.page-1, 1)
	case win.SB_THUMBTRACK:
		pos = win.HScrollTrack(v.hwnd)
	case win.SB_TOP:
		pos = 0
	case win.SB_BOTTOM:
		pos = v.hbar.total
	default:
		return
	}
	pos = min(max(pos, 0), max(v.hbar.total-v.hbar.page, 0))
	if v.hex {
		v.hexPos = pos
	} else {
		v.followX, v.hpos = false, pos
	}
	v.hbar.pos = pos // for several steps between two frames
	win.SetHScroll(v.hwnd, v.hbar.on, v.hbar.total, v.hbar.page, pos)
	v.changed()
}

// checkSel drops the selection when the grid's width has changed: the text
// is then wrapped anew, and the row numbers of the selection mean other rows.
func (v *view) checkSel(cols int) {
	if cols == v.selCols {
		return
	}
	v.selCols = cols
	v.sel = selection{}
	if v.selecting && !v.hex {
		v.selecting = false
		win.KillTimer(v.hwnd, timerScroll)
		win.PostMessage(v.hwnd, msgStopDrag, 0, 0) // the session is locked now
	}
}

// setBar updates the scroll bar if it changed.
func (v *view) setBar(total, page, pos int) {
	if b := [3]int{total, page, pos}; b != v.bar {
		v.bar = b
		win.SetVScroll(v.hwnd, total, page, pos)
	}
}

// scrollBar handles a scroll bar action.
func (v *view) scrollBar(code int) {
	total, page, pos := v.bar[0], v.bar[1], v.bar[2]
	switch code {
	case win.SB_LINEUP:
		pos--
	case win.SB_LINEDOWN:
		pos++
	case win.SB_PAGEUP:
		pos -= max(page-1, 1)
	case win.SB_PAGEDOWN:
		pos += max(page-1, 1)
	case win.SB_THUMBTRACK:
		pos = win.VScrollTrack(v.hwnd)
	case win.SB_TOP:
		pos = 0
	case win.SB_BOTTOM:
		pos = total
	default:
		return
	}
	v.scrollBy(pos - v.bar[2])
}

// scrollBy moves the text d lines: negative goes back in time.
func (v *view) scrollBy(d int) {
	if d == 0 {
		return
	}
	total, page, pos := v.bar[0], v.bar[1], v.bar[2]
	last := max(total-page, 0)
	pos = min(max(pos+d, 0), last)
	if v.hex {
		v.hexFollow = pos == last
		v.hexTop = v.frame.hexFirst + uint64(pos)
	} else if d < 0 || v.scroll > 0 {
		v.scroll = last - pos
	}
	// keep count here too, for several steps between two frames
	v.setBar(total, page, pos)
	v.changed()
}

// toBottom shows the newest output.
func (v *view) toBottom() {
	v.scroll, v.hexFollow = 0, true
	v.changed()
}

// send sends typed bytes.
func (v *view) send(b []byte) {
	if len(b) == 0 {
		return
	}
	v.sentKey(v.sess.Send(b))
}

// sentKey follows up on a key or a paste: err says why it was not sent.
func (v *view) sentKey(err error) {
	switch err {
	case nil:
		v.typed()
	case session.ErrTransferring:
		v.app.say("Nothing can be sent while a file transfer is running")
	case session.ErrNotConnected:
		if v.sess.Status().State == session.Disconnected {
			v.app.say("Not connected. Choose File > Connect to connect again")
		}
	}
}

// typed is called after a key was sent.
func (v *view) typed() {
	if !v.selecting { // a drag needs to know where it began
		v.sel = selection{}
	}
	v.followX = true
	v.blinkTimer() // keep the cursor lit while typing
	v.toBottom()
}

func (v *view) setHex(on bool) {
	if on != v.hex {
		v.hex, v.hexFollow = on, true
		v.changed()
	}
}

func (v *view) toggleControls() {
	v.sess.ToggleControls()
	v.changed()
}

func (v *view) clearScreen() {
	v.sess.Lock()
	v.sess.Term.ClearScreen()
	v.sess.Unlock()
	v.sel = selection{}
	v.changed()
}

func (v *view) clearScrollback() {
	v.sess.Lock()
	v.sess.Term.ClearScrollback()
	v.sess.Unlock()
	v.sel, v.scroll = selection{}, 0
	v.changed()
}

func (v *view) resetTerminal() {
	v.sess.ResetTerminal()
	v.sel, v.scroll = selection{}, 0
	v.changed()
}

func (v *view) copy() {
	s := ""
	if v.hex {
		s = v.hexText(false)
	} else {
		s = v.selText()
	}
	v.app.toClipboard(s)
}

// selText is the selected text of the terminal.
func (v *view) selText() string {
	v.sess.Lock()
	defer v.sess.Unlock()
	cols, _ := v.sess.Term.Size()
	v.checkSel(cols)
	return v.sel.text(func(l int64) *term.Line { return rowAt(v.sess.Term, l) })
}

// hasSel reports whether there is something to copy.
func (v *view) hasSel() bool {
	if v.hex {
		return v.hexSel.from < v.hexSel.to
	}
	return !v.sel.empty()
}

func (v *view) paste() {
	s := v.app.clip.get(v.app.hwnd)
	if s == "" {
		return
	}
	v.sentKey(v.sess.Paste(string(v.charset().Encode(s))))
}

// charset is the profile's character set.
func (v *view) charset() term.Charset { return term.ParseCharset(v.prof.Charset) }
