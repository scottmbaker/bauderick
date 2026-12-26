//go:build windows

package gui

import (
	"bauderick/internal/appinfo"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// Window classes.
const (
	classMain    = appinfo.Name + "Main"
	classView    = appinfo.Name + "View"
	classSignals = appinfo.Name + "Signals"
	classStrip   = appinfo.Name + "Strip"
)

// strip is a docked pane that holds ordinary controls: the send bar, the
// macro bar, the find bar and the script console.
//
// Keys typed in one: Ctrl+key and Shift+key belong to the text box, so
// they edit rather than run a command. Ctrl+Shift commands work as usual,
// except that Copy, Paste and Select All act on the text box. Esc goes back
// to the terminal.
type strip struct {
	app     *App
	hwnd    win.HWND
	font    win.HGDIOBJ // the font of controls, or 0 for the application's
	command func(id, code int)
	// key sees key presses before anything else and returns true if it used one
	key    func(h win.HWND, vk int, m term.Mods) bool
	layout func(w, h int)
	mouse  func(msg uint32, x, y int) bool
}

// strips finds the strip of a window. UI thread only.
var strips = map[win.HWND]*strip{}

func registerStrip() {
	win.RegisterClass(classStrip, 0, func(h win.HWND, msg uint32, wp, lp uintptr) uintptr {
		if s := strips[h]; s != nil {
			switch msg {
			case win.WM_COMMAND:
				if s.command != nil && lp != 0 {
					s.command(win.LoWord(wp), win.HiWord(wp))
				}
				return 0
			case win.WM_SIZE:
				if s.layout != nil {
					s.layout(win.LoWord(lp), win.HiWord(lp))
				}
				return 0
			case win.WM_ERASEBKGND:
				r := win.DefWindowProc(h, msg, wp, lp)
				if c := win.NewCanvas(win.ClientRect(h).W(), 1); c != nil {
					c.Fill(win.Rect(0, 0, c.W, 1), win.Mix(win.SysColor(win.COLOR_BTNFACE), win.SysColor(win.COLOR_BTNTEXT), 0.18))
					win.BitBlt(win.HDC(wp), 0, 0, c.W, 1, c.DC, 0, 0, win.SRCCOPY)
					c.Free()
				}
				return r
			case win.WM_MOUSEMOVE, win.WM_LBUTTONDOWN, win.WM_LBUTTONUP:
				x, y := win.PointParam(lp)
				if s.mouse != nil && s.mouse(msg, x, y) {
					return 0
				}
			case win.WM_NCDESTROY:
				delete(strips, h)
			}
		}
		return win.DefWindowProc(h, msg, wp, lp)
	}, 0, win.LoadCursor(win.IDC_ARROW), win.HGDIOBJ(win.COLOR_BTNFACE+1))
}

func newStrip(a *App) *strip {
	s := &strip{app: a}
	s.hwnd = win.CreateWindow(win.WS_EX_CONTROLPARENT, classStrip, "", win.WS_CHILD|win.WS_CLIPSIBLINGS|win.WS_CLIPCHILDREN, 0, 0, 0, 0, a.hwnd, 0)
	strips[s.hwnd] = s
	return s
}

// add makes a control in the strip; the layout function places it.
func (s *strip) add(class, text string, id int, style, exStyle uint32) win.HWND {
	h := win.CreateWindow(exStyle, class, text, win.WS_CHILD|win.WS_VISIBLE|style, 0, 0, 0, 0, s.hwnd, uintptr(id))
	win.SendMessage(h, win.WM_SETFONT, uintptr(s.app.uiFont), 0)
	return h
}

// setFont gives controls the application's font again after it has changed.
func (s *strip) setFont(hs ...win.HWND) {
	for _, h := range hs {
		win.SendMessage(h, win.WM_SETFONT, uintptr(s.app.uiFont), 1)
	}
}

func isKeyDown(m *win.MSG) bool { return m.Message == win.WM_KEYDOWN || m.Message == win.WM_SYSKEYDOWN }

// stripOf is the strip that a window is in, or nil.
func stripOf(h win.HWND) *strip {
	for sh, s := range strips {
		if sh == h || win.IsChild(sh, h) {
			return s
		}
	}
	return nil
}

// dispatch handles a message for the strip or a control in it.
func (s *strip) dispatch(m *win.MSG) bool {
	if isKeyDown(m) {
		vk, md := int(m.WParam), mods()
		if s.key != nil && s.key(m.Hwnd, vk, md) {
			return true
		}
		switch {
		case vk == win.VK_ESCAPE && md == 0:
			s.app.focusView()
			return true
		case md == term.ModCtrl && vk == 'A':
			win.SendMessage(m.Hwnd, win.EM_SETSEL, 0, ^uintptr(0))
			return true
		case md == term.ModCtrl|term.ModShift && editCommand[vk] != 0:
			if vk == 'A' {
				win.SendMessage(m.Hwnd, win.EM_SETSEL, 0, ^uintptr(0))
			} else {
				win.SendMessage(m.Hwnd, editCommand[vk], 0, 0)
			}
			return true
		case (md == term.ModCtrl || md == term.ModShift) && vk != win.VK_TAB && (vk < win.VK_F1 || vk > win.VK_F12):
			return s.deliver(m)
		}
	}
	return s.app.accelerate(m) || s.deliver(m)
}

var editCommand = map[int]uint32{'C': win.WM_COPY, 'V': win.WM_PASTE, 'A': win.EM_SETSEL}

func (s *strip) deliver(m *win.MSG) bool {
	if !win.DialogKeys(s.hwnd, m) {
		win.TranslateMessage(m)
		win.DispatchMessage(m)
	}
	return true
}

// rowItem is one control of a row.
type rowItem struct {
	h     win.HWND
	w     int // at 96 DPI; 0 takes the space that is left over
	combo bool
}

// row places controls side by side in a strip. Heights are those of a text
// box, and of the drop-down part for a combo box.
func (s *strip) row(w, h int, items ...rowItem) {
	px := s.app.scale
	free, gap := w-px(8), px(6)
	for _, it := range items {
		free -= px(it.w) + gap
	}
	x, ch := px(8), px(24)
	y := (h - ch + 1) / 2
	for _, it := range items {
		iw := px(it.w)
		if it.w == 0 {
			iw = max(free, px(40))
		}
		if it.combo {
			win.MoveWindow(it.h, x, y, iw, px(200))
		} else {
			win.MoveWindow(it.h, x, y, iw, ch)
		}
		x += iw + gap
	}
}

// barHeight is the height of a strip with one row of controls.
func (a *App) barHeight() int { return a.scale(34) }
