//go:build windows

package gui

import (
	"math"

	"bauderick/internal/session"
	"bauderick/internal/win"
)

// toolBar is the row of buttons under the menu.
type toolBar struct {
	app     *App
	hwnd    win.HWND
	images  uintptr
	buttons []win.ToolButton
	shown   []int // state of each button, to tell what changed
	plugged bool  // the connect button shows "disconnect"
	size    int   // of a button in pixels
}

// Images of the tool bar.
const (
	imgNew = iota
	imgSessions
	imgConnect
	imgDisconnect
	imgCopy
	imgPaste
	imgFind
	imgLog
	imgHex
	imgSend
	imgScript
	imgOptions
	imgCount
)

func newToolBar(a *App) *toolBar {
	b := &toolBar{app: a}
	add := func(cmd, img int, tip string) {
		b.buttons = append(b.buttons, win.ToolButton{Cmd: cmd, Image: img, Tip: win.UTF16(tip)})
	}
	add(cmdNewSession, imgNew, "New Session"+shortcutTip(cmdNewSession))
	add(cmdSessions, imgSessions, "Saved Sessions"+shortcutTip(cmdSessions))
	add(cmdToggleConnect, imgConnect, "Connect or Disconnect")
	add(0, 0, "")
	add(cmdCopy, imgCopy, "Copy"+shortcutTip(cmdCopy))
	add(cmdPaste, imgPaste, "Paste"+shortcutTip(cmdPaste))
	add(cmdFind, imgFind, "Find"+shortcutTip(cmdFind))
	add(0, 0, "")
	add(cmdToggleLog, imgLog, "Log Session")
	add(cmdToggleHex, imgHex, "Hex View"+shortcutTip(cmdToggleHex))
	add(0, 0, "")
	add(cmdSendFile, imgSend, "Send File")
	add(cmdRunScript, imgScript, "Run Script"+shortcutTip(cmdRunScript))
	add(0, 0, "")
	add(cmdOptions, imgOptions, "Session Options"+shortcutTip(cmdOptions))
	b.hwnd = win.NewToolbar(a.hwnd, b.buttons)
	b.shown = make([]int, len(b.buttons))
	for i := range b.shown {
		b.shown[i] = -1 // not known yet: a new button is enabled, whatever its command
	}
	return b
}

func shortcutTip(cmd int) string {
	if s := shortcut(cmd); s != "" {
		return " (" + s + ")"
	}
	return ""
}

func (b *toolBar) height() int { return b.size + b.app.scale(6) }

// dpiChanged draws the images again at the size for the DPI.
func (b *toolBar) dpiChanged() {
	px := b.app.scale(20)
	b.size = b.app.scale(28)
	old := b.images
	var imgs [][]uint32
	for i := 0; i < imgCount; i++ {
		imgs = append(imgs, toolIcon(i, px))
	}
	b.images = win.NewImageList(px, imgs)
	win.ToolbarImages(b.hwnd, b.images, b.size, b.size)
	win.DestroyImageList(old)
	win.Invalidate(b.hwnd)
}

// refresh enables, disables and presses the buttons as their commands are.
func (b *toolBar) refresh() {
	if !b.app.settings.ShowToolbar {
		return
	}
	for i, bt := range b.buttons {
		c := b.app.commands[bt.Cmd]
		if c == nil {
			continue
		}
		state, enabled, checked := 0, true, false
		if c.state != nil {
			enabled, checked = c.state()
		}
		if enabled {
			state |= win.TBSTATE_ENABLED
		}
		if checked && bt.Cmd != cmdToggleConnect {
			state |= win.TBSTATE_CHECKED
		}
		if state != b.shown[i] {
			b.shown[i] = state
			win.SendMessage(b.hwnd, win.TB_SETSTATE, uintptr(bt.Cmd), uintptr(state))
		}
	}
	t := b.app.current
	if on := t != nil && t.sess.Status().State != session.Disconnected; on != b.plugged {
		b.plugged = on
		img := imgConnect
		if on {
			img = imgDisconnect
		}
		win.SendMessage(b.hwnd, win.TB_CHANGEBITMAP, cmdToggleConnect, uintptr(img))
	}
}

// Shapes for icons, as signed distances (negative inside) on a square of
// 16 units.
type shape func(x, y float64) float64

func line(x0, y0, x1, y1, w float64) shape {
	return func(x, y float64) float64 {
		dx, dy := x1-x0, y1-y0
		t := 0.0
		if l := dx*dx + dy*dy; l > 0 {
			t = min(max(((x-x0)*dx+(y-y0)*dy)/l, 0), 1)
		}
		return math.Hypot(x-x0-t*dx, y-y0-t*dy) - w/2
	}
}

func box(x0, y0, x1, y1, r float64) shape {
	return func(x, y float64) float64 {
		dx := math.Abs(x-(x0+x1)/2) - (x1-x0)/2 + r
		dy := math.Abs(y-(y0+y1)/2) - (y1-y0)/2 + r
		return math.Hypot(max(dx, 0), max(dy, 0)) + min(max(dx, dy), 0) - r
	}
}

func disc(cx, cy, r float64) shape {
	return func(x, y float64) float64 { return math.Hypot(x-cx, y-cy) - r }
}

// outline is the edge of a shape, w wide, inside it.
func outline(s shape, w float64) shape {
	return func(x, y float64) float64 { d := s(x, y); return max(d, -d-w) }
}

// triangle is the inside of three lines, given clockwise.
func triangle(ax, ay, bx, by, cx, cy float64) shape {
	side := func(x0, y0, x1, y1 float64) shape {
		l := math.Hypot(x1-x0, y1-y0)
		return func(x, y float64) float64 { return ((y1-y0)*(x-x0) - (x1-x0)*(y-y0)) / l }
	}
	a, b, c := side(ax, ay, bx, by), side(bx, by, cx, cy), side(cx, cy, ax, ay)
	return func(x, y float64) float64 { return max(a(x, y), b(x, y), c(x, y)) }
}

type paintShape struct {
	s   shape
	rgb uint32
}

// drawShapes renders shapes, later ones on top, as premultiplied pixels.
func drawShapes(px int, ps []paintShape) []uint32 {
	out := make([]uint32, px*px)
	unit := 16 / float64(px)
	for i := range out {
		x, y := (float64(i%px)+0.5)*unit, (float64(i/px)+0.5)*unit
		var r, g, b, a float64
		for _, p := range ps {
			cov := min(max(0.5-p.s(x, y)/unit, 0), 1)
			if cov == 0 {
				continue
			}
			r = r*(1-cov) + float64(p.rgb>>16&0xff)*cov
			g = g*(1-cov) + float64(p.rgb>>8&0xff)*cov
			b = b*(1-cov) + float64(p.rgb&0xff)*cov
			a = a*(1-cov) + 255*cov
		}
		out[i] = uint32(a+0.5)<<24 | uint32(r+0.5)<<16 | uint32(g+0.5)<<8 | uint32(b+0.5)
	}
	return out
}

// toolIcon draws one of the tool bar's images.
func toolIcon(img, px int) []uint32 {
	const (
		ink   = 0x4a5560
		pale  = 0xf4f7fa
		blue  = 0x1f7ad1
		green = 0x1e9e48
		red   = 0xd13b3b
		amber = 0xe09a10
	)
	var ps []paintShape
	add := func(rgb uint32, ss ...shape) {
		for _, s := range ss {
			ps = append(ps, paintShape{s, rgb})
		}
	}
	page := func(x0, y0, x1, y1 float64) {
		add(pale, box(x0, y0, x1, y1, 1))
		add(ink, outline(box(x0, y0, x1, y1, 1), 1.1))
	}
	switch img {
	case imgNew: // a terminal window with a plus
		add(0x26323d, box(1, 2, 14, 12.5, 1.5))
		add(0x7fe0a0, line(3.6, 5, 5.8, 7, 1.2), line(5.8, 7, 3.6, 9, 1.2))
		add(green, disc(11.8, 11.6, 3.9))
		add(0xffffff, line(9.8, 11.6, 13.8, 11.6, 1.3), line(11.8, 9.6, 11.8, 13.6, 1.3))
	case imgSessions: // a list
		page(1.5, 2, 14.5, 14)
		for i, c := range []uint32{green, blue, amber} {
			y := 5 + float64(i)*3
			add(c, disc(4.3, y, 1))
			add(ink, line(6.8, y, 12, y, 1.1))
		}
	case imgConnect, imgDisconnect: // a plug and a socket
		c := uint32(green)
		if img == imgDisconnect {
			c = red
		}
		add(ink, line(0.8, 8, 3, 8, 1.5), line(13, 8, 15.2, 8, 1.5))
		add(c, box(2.6, 4.6, 7, 11.4, 1.6), box(9.6, 4.6, 13.4, 11.4, 1.6))
		add(ink, line(7, 6.4, 9.2, 6.4, 1.2), line(7, 9.6, 9.2, 9.6, 1.2))
		if img == imgDisconnect {
			add(0xffffff, line(3.6, 13.4, 12.4, 2.6, 3.2))
			add(red, line(3.6, 13.4, 12.4, 2.6, 1.5))
		}
	case imgCopy:
		page(1.8, 1.5, 10, 11)
		page(5.5, 4.8, 14, 14.5)
		add(blue, line(7.6, 8, 11.9, 8, 1), line(7.6, 10, 11.9, 10, 1), line(7.6, 12, 10.6, 12, 1))
	case imgPaste:
		add(amber, box(2, 2.4, 12.4, 14.4, 1.2))
		add(ink, box(4.8, 1.2, 9.6, 4, 0.9))
		page(5.5, 6, 14.3, 15)
		add(blue, line(7.6, 9, 12.2, 9, 1), line(7.6, 11.6, 12.2, 11.6, 1))
	case imgFind:
		add(0xdcecfb, disc(6.6, 6.6, 4.6))
		add(ink, outline(disc(6.6, 6.6, 5.2), 1.5), line(10.6, 10.6, 14, 14, 2.4))
	case imgLog: // a page with a record mark
		page(2, 1.5, 12, 14.5)
		add(ink, line(4.3, 4.6, 9.7, 4.6, 1), line(4.3, 7, 9.7, 7, 1), line(4.3, 9.4, 7, 9.4, 1))
		add(red, disc(11.4, 11.4, 3.4))
	case imgHex: // 0x
		page(1, 2.5, 15, 13.5)
		add(blue, outline(box(3, 5, 7.2, 11, 2), 1.2), line(9, 7, 12.6, 11, 1.3), line(12.6, 7, 9, 11, 1.3))
	case imgSend: // a page with an arrow up
		page(2, 1.5, 11.5, 14.5)
		add(green, triangle(11, 4.6, 15.4, 9.4, 6.6, 9.4), box(9.6, 9, 12.4, 14, 0.3))
	case imgScript: // a page with a play mark
		page(2, 1.5, 12, 14.5)
		add(ink, line(4.3, 4.6, 9.7, 4.6, 1), line(4.3, 7, 7, 7, 1))
		add(green, triangle(7.4, 6.4, 15, 10.9, 7.4, 15.4))
	case imgOptions: // sliders
		for i, x := range []float64{10.5, 5, 9} {
			y := 3.6 + float64(i)*4.4
			add(ink, line(1.8, y, 14.2, y, 1.3))
			add(blue, disc(x, y, 2))
			add(0xffffff, disc(x, y, 0.8))
		}
	}
	return drawShapes(px, ps)
}
