//go:build windows

package gui

import (
	"fmt"
	"strconv"
	"time"

	"bauderick/internal/session"
	"bauderick/internal/win"
)

// signalBar is the strip under the terminal that shows the control lines,
// traffic and line errors, and has the buttons that drive DTR, RTS and break.
type signalBar struct {
	app     *App
	hwnd    win.HWND
	tip     win.HWND
	canvas  *win.Canvas
	items   []barItem
	textH   int
	hot     int // button under the mouse, or -1
	pressed int
	shown   barState
}

// barState is everything the bar displays, to tell when to repaint.
type barState struct {
	open        bool
	lines       bool // the connection has control lines
	in          [4]bool
	dtr, rts    bool
	brk         bool
	tx, rx      bool // traffic just now
	held        bool // bytes are waiting to be sent, without progress
	txN, rxN    uint64
	errs        [5]uint32
	hot, active int
}

// Parts of the bar.
const (
	itemLED = iota // an input line
	itemButton
	itemTraffic
	itemError
	itemGap
)

type barItem struct {
	kind  int
	label string
	index int // within the kind
	cmd   int // command of a button
	tip   string
	rect  win.RECT
}

const trafficGlow = 120 * time.Millisecond

// Colours of the lights.
const (
	ledOn    uint32 = 0x1fc24a
	ledTX    uint32 = 0xf0a010
	ledRX    uint32 = 0x2f9bff
	ledAlert uint32 = 0xe23b3b
)

// theBar receives the messages of the signal bar class; there is one.
var theBar *signalBar

func registerSignalBar() {
	win.RegisterClass(classSignals, 0, func(h win.HWND, msg uint32, wp, lp uintptr) uintptr {
		if theBar == nil || theBar.hwnd != h {
			return win.DefWindowProc(h, msg, wp, lp)
		}
		return theBar.wndProc(msg, wp, lp)
	}, 0, win.LoadCursor(win.IDC_ARROW), 0)
}

func newSignalBar(a *App) *signalBar {
	b := &signalBar{app: a, hot: -1, pressed: -1}
	add := func(kind int, label string, index, cmd int, tip string) {
		b.items = append(b.items, barItem{kind: kind, label: label, index: index, cmd: cmd, tip: tip})
	}
	add(itemLED, "CTS", 0, 0, "Clear To Send (input)")
	add(itemLED, "DSR", 1, 0, "Data Set Ready (input)")
	add(itemLED, "DCD", 2, 0, "Data Carrier Detect (input)")
	add(itemLED, "RI", 3, 0, "Ring Indicator (input)")
	add(itemGap, "", 0, 0, "")
	add(itemButton, "DTR", 0, cmdDTR, "Data Terminal Ready (output): click to toggle")
	add(itemButton, "RTS", 1, cmdRTS, "Request To Send (output): click to toggle")
	add(itemButton, "BREAK", 2, cmdSendBreak, "Click to send a break")
	add(itemGap, "", 0, 0, "")
	add(itemTraffic, "TX", 0, 0, "Bytes sent; red while flow control or the device holds up sending")
	add(itemTraffic, "RX", 1, 0, "Bytes received")
	add(itemGap, "", 0, 0, "")
	add(itemError, "FE", 0, 0, "Framing errors: usually the wrong baud rate")
	add(itemError, "PE", 1, 0, "Parity errors")
	add(itemError, "OE", 2, 0, "Overruns: bytes lost in the port hardware")
	add(itemError, "BRK", 3, 0, "Breaks received")
	add(itemError, "OVF", 4, 0, "Overflows: bytes lost because the receive buffer was full")
	theBar = b
	b.hwnd = win.CreateWindow(0, classSignals, "", win.WS_CHILD|win.WS_CLIPSIBLINGS, 0, 0, 0, 0, a.hwnd, 0)
	b.tip = win.NewTooltip(b.hwnd)
	for i, it := range b.items {
		if it.tip != "" {
			win.TooltipAdd(b.tip, b.hwnd, i, win.RECT{}, it.tip)
		}
	}
	return b
}

func (b *signalBar) height() int { return b.textH + b.app.scale(12) }

// fontChanged lays the bar out again for a new font or DPI.
func (b *signalBar) fontChanged() {
	c := win.NewCanvas(1, 1)
	if c == nil {
		return
	}
	defer c.Free()
	c.SetFont(b.app.uiFont)
	px := b.app.scale
	_, b.textH = c.TextSize("Xg")
	h := b.height()
	x := px(8)
	for i := range b.items {
		it := &b.items[i]
		w, _ := c.TextSize(it.label)
		switch it.kind {
		case itemLED:
			w += px(16)
		case itemButton:
			w += px(18)
			if it.cmd != cmdSendBreak {
				w += px(16)
			}
		case itemTraffic:
			n, _ := c.TextSize(" 9,999,999")
			w += px(16) + n
		case itemError:
			n, _ := c.TextSize(" 9999")
			w += n
		case itemGap:
			w = px(9)
		}
		it.rect = win.Rect(x, 0, w, h)
		if it.kind == itemButton {
			it.rect = win.Rect(x, px(2), w, h-px(4))
		}
		x += w + px(8)
		if it.tip != "" {
			win.TooltipMove(b.tip, b.hwnd, i, it.rect)
		}
	}
	win.Invalidate(b.hwnd)
}

func (b *signalBar) state() barState {
	s := barState{hot: b.hot, active: b.pressed}
	t := b.app.current
	if t == nil {
		return s
	}
	st := t.sess.Status()
	s.open = st.State == session.Connected
	s.lines = s.open && st.HasLines
	s.in = [4]bool{st.Signals.CTS, st.Signals.DSR, st.Signals.DCD, st.Signals.RI}
	s.dtr, s.rts, s.brk = st.DTR, st.RTS, st.Break
	s.tx, s.rx = time.Since(st.LastTX) < trafficGlow, time.Since(st.LastRX) < trafficGlow
	s.held = st.Blocked
	s.txN, s.rxN = st.TX, st.RX
	e := st.Errors
	s.errs = [5]uint32{e.Framing, e.Parity, e.Overrun, e.Break, e.Overflow}
	return s
}

// refresh repaints if anything shown has changed.
func (b *signalBar) refresh() {
	if s := b.state(); s != b.shown {
		b.shown = s
		win.Invalidate(b.hwnd)
	}
}

func (b *signalBar) wndProc(msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		var ps win.PAINTSTRUCT
		dc := win.BeginPaint(b.hwnd, &ps)
		b.draw()
		if b.canvas != nil {
			win.BitBlt(dc, 0, 0, b.canvas.W, b.canvas.H, b.canvas.DC, 0, 0, win.SRCCOPY)
		}
		win.EndPaint(b.hwnd, &ps)
		return 0
	case win.WM_SIZE:
		win.Invalidate(b.hwnd)
		return 0
	case win.WM_MOUSEMOVE:
		b.setHot(b.buttonAt(lp))
		win.TrackLeave(b.hwnd)
		return 0
	case win.WM_MOUSELEAVE:
		b.setHot(-1)
		return 0
	case win.WM_LBUTTONDOWN:
		b.pressed = b.buttonAt(lp)
		if b.pressed >= 0 {
			win.SetCapture(b.hwnd)
		}
		b.refresh()
		return 0
	case win.WM_LBUTTONUP:
		i := b.pressed
		b.pressed = -1
		if i >= 0 {
			win.ReleaseCapture()
			if b.buttonAt(lp) == i {
				b.app.runCommand(b.items[i].cmd)
			}
		}
		b.refresh()
		return 0
	case win.WM_CAPTURECHANGED:
		b.pressed = -1
		return 0
	case win.WM_DESTROY:
		b.canvas.Free()
		b.canvas = nil
	}
	return win.DefWindowProc(b.hwnd, msg, wp, lp)
}

func (b *signalBar) setHot(i int) {
	b.hot = i
	b.refresh()
}

// buttonAt is the usable button at a mouse position, or -1.
func (b *signalBar) buttonAt(lp uintptr) int {
	x, y := win.PointParam(lp)
	for i, it := range b.items {
		if it.kind == itemButton && it.rect.Has(x, y) && b.shown.lines {
			return i
		}
	}
	return -1
}

func (b *signalBar) draw() {
	r := win.ClientRect(b.hwnd)
	if r.W() == 0 || r.H() == 0 {
		return
	}
	if b.canvas == nil || b.canvas.W != r.W() || b.canvas.H != r.H() {
		b.canvas.Free()
		if b.canvas = win.NewCanvas(r.W(), r.H()); b.canvas == nil {
			return
		}
	}
	c, px, s := b.canvas, b.app.scale, &b.shown
	face, ink := win.SysColor(win.COLOR_BTNFACE), win.SysColor(win.COLOR_BTNTEXT)
	grey := win.SysColor(win.COLOR_GRAYTEXT)
	line := win.Mix(face, ink, 0.18)
	c.Fill(r, face)
	c.Fill(win.Rect(0, 0, r.W(), 1), line)
	c.SetFont(b.app.uiFont)
	ty := (r.H() - b.textH) / 2

	led := func(x int, on, usable bool, color uint32) {
		fill, rim := win.Mix(face, ink, 0.25), win.Mix(face, ink, 0.45)
		if on && usable {
			fill, rim = color, win.Mix(color, 0, 0.35)
		} else if !usable {
			fill, rim = win.Mix(face, ink, 0.06), win.Mix(face, ink, 0.2)
		}
		c.Disc(float64(x)+float64(px(6)), float64(r.H())/2, float64(px(10))/2, fill, rim)
	}
	inkIf := func(usable bool) uint32 {
		if usable {
			return ink
		}
		return grey
	}
	for i, it := range b.items {
		x := int(it.rect.Left)
		switch it.kind {
		case itemLED:
			led(x, s.in[it.index], s.lines, ledOn)
			c.Text(x+px(16), ty, it.label, inkIf(s.lines))
		case itemButton:
			on := [3]bool{s.dtr, s.rts, s.brk}[it.index]
			fill, edge := win.Mix(face, 0xffffff, 0.5), win.Mix(face, ink, 0.3)
			switch {
			case !s.lines:
				fill, edge = face, win.Mix(face, ink, 0.12)
			case s.active == i:
				fill = win.Mix(face, ink, 0.2)
			case s.hot == i:
				fill, edge = win.Mix(0xffffff, ledRX, 0.15), ledRX
			}
			q := it.rect
			c.Fill(q, edge)
			c.Fill(win.RECT{Left: q.Left + 1, Top: q.Top + 1, Right: q.Right - 1, Bottom: q.Bottom - 1}, fill)
			if it.cmd == cmdSendBreak {
				col := inkIf(s.lines)
				if on && s.lines {
					col = ledAlert
				}
				c.Text(x+px(9), ty, it.label, col)
			} else {
				led(x+px(5), on, s.lines, ledOn)
				c.Text(x+px(22), ty, it.label, inkIf(s.lines))
			}
		case itemTraffic:
			on, n, col, text := s.tx, s.txN, ledTX, inkIf(s.open)
			if it.index == 1 {
				on, n, col = s.rx, s.rxN, ledRX
			} else if s.held {
				on, col, text = true, ledAlert, ledAlert
			}
			led(x, on, s.open, col)
			c.Text(x+px(16), ty, it.label+" "+thousands(n), text)
		case itemError:
			col := grey
			if s.errs[it.index] != 0 {
				col = ledAlert
			}
			n := s.errs[it.index]
			str := strconv.FormatUint(uint64(n), 10)
			if n > 9999 {
				str = ">9999"
			}
			c.Text(x, ty, it.label+" "+str, col)
		case itemGap:
			c.Fill(win.Rect(x+px(4), px(5), 1, r.H()-px(10)), line)
		}
	}
}

// thousands formats a count with separators, shortened when it is long.
func thousands(n uint64) string {
	switch {
	case n >= 10_000_000_000:
		return fmt.Sprintf("%.1f G", float64(n)/1e9)
	case n >= 10_000_000:
		return fmt.Sprintf("%.2f M", float64(n)/1e6)
	}
	s := strconv.FormatUint(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
