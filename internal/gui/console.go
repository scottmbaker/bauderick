//go:build windows

package gui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"bauderick/internal/profile"
	"bauderick/internal/script"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// console is the script side of a tab: its interpreter, whose variables
// last as long as the tab, and the text it has produced.
type console struct {
	app    *App
	t      *tab
	runner *script.Runner
	out    win.HWND // made when first needed; a child of the console pane
	busy   atomic.Bool
	name   string       // what is running
	path   string       // the script run last
	copy   *startScript // is given the output too; only its own run touches this

	mu      sync.Mutex
	pending []script.Line // not yet in the window
	size    int           // bytes in pending
	dropped int           // lines left out of pending

	length  int // characters in the window
	appends int // times that the window was given text
	errs    []errorSpan
	more    string // input that needs more lines
	typed   string // unfinished line, while another tab is shown
	history []string
	at      int
}

// errorSpan is an error in the output that has a place in a script file.
type errorSpan struct {
	from, to int // characters
	path     string
	line     int
}

// Limits that keep a script that prints without end from freezing the
// window or filling the memory.
const (
	maxPending  = 64 << 10 // bytes that wait for the next refresh
	maxConsole  = 400_000  // characters kept in the window
	keepConsole = 300_000  // and left after the oldest are removed
)

func newConsole(a *App, t *tab) *console {
	c := &console{app: a, t: t, at: -1}
	dev := script.NewSessionDevice(t.sess, script.TransferFuncs{
		Send: func(ctx context.Context, path, protocol string) error {
			_, err := a.scriptTransfer(ctx, t, true, path, protocol)
			return err
		},
		Receive: func(ctx context.Context, path, protocol string) ([]string, error) {
			return a.scriptTransfer(ctx, t, false, path, protocol)
		},
		Log: func(s string) { c.print(script.Line{Kind: script.Info, Text: s}) },
	})
	c.runner = script.NewRunner(dev, c.print)
	return c
}

func (c *console) running() bool { return c != nil && c.busy.Load() }

// print takes a line of output on any goroutine; flush shows it.
func (c *console) print(l script.Line) {
	c.copy.printed(l) // all of it, where the window may leave some out
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(l.Text) > maxPending {
		l.Text = strings.ToValidUTF8(l.Text[:maxPending], "") + "\u2026"
	}
	c.pending = append(c.pending, l)
	c.size += len(l.Text) + 1
	if c.size > maxPending {
		// too fast to read anyway: keep the newer half
		n := 0
		for ; n < len(c.pending)-1 && c.size > maxPending/2; n++ {
			c.size -= len(c.pending[n].Text) + 1
		}
		c.dropped += n
		c.pending = append([]script.Line(nil), c.pending[n:]...)
	}
}

func consoleColor(k script.Kind) uint32 {
	ink, paper := win.SysColor(win.COLOR_WINDOWTEXT), win.SysColor(win.COLOR_WINDOW)
	switch k {
	case script.Result:
		return win.Mix(0x0b5cad, ink, 0.1)
	case script.Error:
		return 0xc42b1c
	case script.Info:
		return win.Mix(ink, paper, 0.45)
	case script.Input:
		return 0x117a37
	}
	return ink
}

// flush moves pending output into the window. It is called on every tick.
func (c *console) flush() {
	c.mu.Lock()
	lines, dropped := c.pending, c.dropped
	c.pending, c.size, c.dropped = nil, 0, 0
	c.mu.Unlock()
	if len(lines) == 0 || !c.window() {
		return
	}
	if dropped > 0 {
		lines = append([]script.Line{{Kind: script.Info, Text: fmt.Sprintf("... %s left out ...", count(dropped, "line"))}}, lines...)
	}
	h := c.out
	from, to := win.RichSel(h)
	total, page, pos := win.VScrollInfo(h)
	follow := pos+page >= total-page/4
	sx, sy := win.RichScroll(h)
	win.SendMessage(h, win.WM_SETREDRAW, 0, 0)
	for i := 0; i < len(lines); {
		// lines of a kind in one go, except errors, whose places are kept
		l := lines[i]
		text := l.Text + "\n"
		for i++; i < len(lines) && lines[i].Kind == l.Kind && l.Kind != script.Error; i++ {
			text += lines[i].Text + "\n"
		}
		a, b := win.RichAppend(h, strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\x00", "\u2400"), consoleColor(l.Kind))
		c.length = b
		c.appends++
		if l.Kind == script.Error && l.Line > 0 && c.path != "" && l.File == filepath.Base(c.path) {
			c.errs = append(c.errs, errorSpan{a, b, c.path, l.Line})
		}
	}
	if cut := c.length - keepConsole; c.length > maxConsole {
		win.RichDelete(h, 0, cut)
		c.length -= cut
		from, to = max(from-cut, 0), max(to-cut, 0)
		var keep []errorSpan
		for _, e := range c.errs {
			if e.from >= cut {
				e.from, e.to = e.from-cut, e.to-cut
				keep = append(keep, e)
			}
		}
		c.errs = keep
	}
	if from != to {
		win.RichSelect(h, from, to)
	}
	win.SendMessage(h, win.WM_SETREDRAW, 1, 0)
	if follow {
		win.SendMessage(h, win.WM_VSCROLL, win.SB_BOTTOM, 0)
	} else {
		win.RichSetScroll(h, sx, sy)
	}
	win.InvalidateErase(h)
}

// window makes the output window if there is none yet.
func (c *console) window() bool {
	if c.out != 0 {
		return true
	}
	p := c.app.console
	if c.out = win.NewRichEdit(p.hwnd); c.out == 0 {
		return false
	}
	c.look()
	win.Subclass(c.out, func(h win.HWND, msg uint32, wp, lp uintptr) (uintptr, bool) {
		if msg == win.WM_LBUTTONDBLCLK {
			x, y := win.PointParam(lp)
			if c.openError(win.RichCharAt(h, x, y)) {
				return 0, true
			}
		}
		if msg == win.WM_CHAR && wp >= ' ' && mods()&term.ModCtrl == 0 { // the output takes no text, the prompt does
			win.SetFocus(p.edit)
			win.SendMessage(p.edit, msg, wp, lp)
			return 0, true
		}
		return 0, false
	})
	p.arrange()
	return true
}

func (c *console) look() {
	if c.out != 0 {
		win.RichFont(c.out, "Consolas", 10)
		win.RichBackground(c.out, win.SysColor(win.COLOR_WINDOW))
	}
}

// openError opens the script of an error message in the user's editor.
func (c *console) openError(at int) bool {
	for _, e := range c.errs {
		if at >= e.from && at < e.to {
			c.app.ui.open(c.app.hwnd, e.path)
			c.app.say(fmt.Sprintf("%s, line %d", e.path, e.line))
			return true
		}
	}
	return false
}

func (c *console) clear() {
	c.mu.Lock()
	c.pending, c.size, c.dropped = nil, 0, 0
	c.mu.Unlock()
	if c.out != 0 {
		win.SetText(c.out, "")
	}
	c.length, c.errs = 0, nil
}

// start runs a script or console input in the background. f has no error to
// return, as the runner prints its errors itself.
func (c *console) start(name string, f func()) bool {
	if c.t.busy() {
		c.app.say("Wait for the running script or transfer to end, or stop it")
		win.MessageBeep()
		return false
	}
	c.busy.Store(true)
	c.name = name
	a := c.app
	a.closing.Add(1)
	go func() {
		defer a.closing.Done()
		f()
		c.busy.Store(false)
		a.post(func() {
			if a.tabIndex(c.t) >= 0 {
				c.flush()
				a.tick()
			}
		})
	}()
	a.tick()
	return true
}

// runFile runs a script file that the user has chosen.
func (c *console) runFile(path string) {
	if err := c.runScript(path, nil); err != nil && err != errBusy {
		c.app.unreadable(err)
	}
}

func (a *App) unreadable(err error) {
	a.errorBox("The script could not be read.\n\n" + err.Error())
}

// runScript starts a script file. It returns errBusy if the tab is at work,
// which the status bar says too, or another error if the file cannot be read.
// s, if not nil, is given the output and the outcome.
func (c *console) runScript(path string, s *startScript) error {
	a := c.app
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	a.showConsole(true)
	name, before := filepath.Base(path), c.path
	c.path = path // before starting, as its errors are looked up by it
	ok := c.start(name, func() {
		if s != nil {
			c.copy = s
		}
		c.print(script.Line{Kind: script.Info, Text: "Running " + path})
		err := c.runner.Run(name, string(src), filepath.Dir(path))
		if err == nil {
			c.print(script.Line{Kind: script.Info, Text: name + " has ended"})
		}
		if s != nil {
			c.copy = nil
			s.ended(c.t, err)
		}
	})
	if !ok {
		c.path = before
		return errBusy
	}
	a.settings.ScriptDir = filepath.Dir(path)
	a.settings.RecentScripts = profile.AddRecent(a.settings.RecentScripts, path, maxRecent)
	return nil
}

// input takes a line typed at the prompt.
func (c *console) input(line string) bool {
	if c.t.busy() {
		c.app.say("Wait for the running script or transfer to end, or stop it")
		win.MessageBeep()
		return false
	}
	prompt := ">>> "
	src := line
	if c.more != "" {
		prompt = "... "
		src = c.more + "\n" + line
	}
	c.print(script.Line{Kind: script.Input, Text: prompt + line})
	if line != "" {
		c.history = profile.AddRecent(c.history, line, 100)
	}
	c.at = -1
	c.more = ""
	switch {
	case strings.TrimSpace(src) == "":
	case !script.Complete(src):
		c.more = src
	default:
		c.start("console input", func() { c.runner.Prompt(src, c.app.scriptDir()) })
	}
	c.flush()
	return true
}

func (c *console) stop() { c.runner.Stop() }

// close ends the tab's script; the tab is going away.
func (c *console) close() {
	c.runner.Close()
	if c.out != 0 {
		win.DestroyWindow(c.out)
		c.out = 0
	}
}

// scriptDir is where scripts are looked for first.
func (a *App) scriptDir() string {
	def := win.KnownFolder(win.Documents)
	if exe, err := os.Executable(); err == nil {
		def = folder(filepath.Join(filepath.Dir(exe), "examples"), def)
	}
	return folder(a.settings.ScriptDir, def)
}

func (a *App) runScriptDialog() {
	if p := a.pickOpen("Run Script", a.scriptDir(), "Scripts (*.star)|*.star|"+allFiles); p != "" {
		a.current.con.runFile(p)
	}
}

// Controls of the console pane.
const (
	idConInput = 100 + iota
	idConRun
	idConStop
	idConClear
	idConClose
)

// consolePane is the window around the current tab's console.
type consolePane struct {
	*strip
	title, run, stop, clear, end, prompt, edit win.HWND
	mono                                       win.HGDIOBJ
	shown                                      *console
	dragY                                      int // where the edge was taken hold of, or -1
}

func newConsolePane(a *App) *consolePane {
	p := &consolePane{strip: newStrip(a), dragY: -1}
	p.title = p.add(win.WC_STATIC, "Script Console", -1, win.SS_ENDELLIPSIS|win.SS_CENTERIMAGE, 0)
	p.run = p.add(win.WC_BUTTON, "&Run\u2026", idConRun, win.WS_TABSTOP, 0)
	p.stop = p.add(win.WC_BUTTON, "S&top", idConStop, win.WS_TABSTOP, 0)
	p.clear = p.add(win.WC_BUTTON, "&Clear", idConClear, win.WS_TABSTOP, 0)
	p.end = p.add(win.WC_BUTTON, "\u2715", idConClose, win.WS_TABSTOP, 0)
	p.prompt = p.add(win.WC_STATIC, ">>>", -1, win.SS_RIGHT|win.SS_CENTERIMAGE, 0)
	p.edit = p.add(win.WC_EDIT, "", idConInput, win.WS_TABSTOP|win.ES_AUTOHSCROLL, win.WS_EX_CLIENTEDGE)
	win.SendString(p.edit, win.EM_SETCUEBANNER, 1, "Type an expression or statement; help() lists what scripts can do")
	p.layout = func(w, h int) { p.arrange() }
	p.command = func(id, code int) {
		c := p.shown
		if c == nil {
			return
		}
		switch id {
		case idConRun:
			a.runCommand(cmdRunScript)
		case idConStop:
			c.stop()
		case idConClear:
			c.clear()
		case idConClose:
			a.showConsole(false)
		}
	}
	p.key = func(h win.HWND, vk int, m term.Mods) bool {
		c := p.shown
		if h != p.edit || c == nil || m != 0 {
			return false
		}
		switch vk {
		case win.VK_RETURN:
			if c.input(win.Text(p.edit)) {
				win.SetText(p.edit, "")
			}
			p.setPrompt()
		case win.VK_UP, win.VK_DOWN:
			recall(p.edit, c.history, &c.at, vk == win.VK_UP)
		case win.VK_ESCAPE:
			if c.more == "" {
				return false // to the terminal
			}
			c.more = ""
			win.SetText(p.edit, "")
			p.setPrompt()
		default:
			return false
		}
		return true
	}
	p.mouse = p.drag
	return p
}

func (p *consolePane) setPrompt() {
	s := ">>>"
	if p.shown != nil && p.shown.more != "" {
		s = "..."
	}
	win.SetText(p.prompt, s)
}

func (p *consolePane) fontChanged() {
	a := p.app
	p.setFont(p.title, p.run, p.stop, p.clear, p.end)
	old := p.mono
	p.mono = win.CreateFont(win.Font("Consolas", a.scale(13), false, false))
	win.SendMessage(p.edit, win.WM_SETFONT, uintptr(p.mono), 1)
	win.SendMessage(p.prompt, win.WM_SETFONT, uintptr(p.mono), 1)
	win.DeleteObject(old)
	for _, t := range a.tabs {
		t.con.look()
	}
}

func (p *consolePane) height() int { return p.app.scale(p.app.settings.ConsoleHeight) }

func (p *consolePane) arrange() {
	px := p.app.scale
	r := win.ClientRect(p.hwnd)
	w, h := r.W(), r.H()
	if w == 0 || h == 0 {
		return
	}
	y, bh := px(6), px(24)
	x := w - px(8)
	for _, b := range []struct {
		h win.HWND
		w int
	}{{p.end, 26}, {p.clear, 56}, {p.stop, 56}, {p.run, 60}} {
		x -= px(b.w)
		win.MoveWindow(b.h, x, y, px(b.w), bh)
		x -= px(6)
	}
	win.MoveWindow(p.title, px(8), y, max(x-px(8), 0), bh)
	top, bottom := y+bh+px(5), h-px(30)
	for _, t := range p.app.tabs {
		if t.con != nil && t.con.out != 0 {
			win.MoveWindow(t.con.out, px(8), top, w-px(16), max(bottom-top, 0))
			win.SetVisible(t.con.out, t.con == p.shown)
		}
	}
	win.MoveWindow(p.prompt, px(6), bottom+px(4), px(30), px(22))
	win.MoveWindow(p.edit, px(40), bottom+px(4), w-px(48), px(22))
}

// drag moves the upper edge of the pane.
func (p *consolePane) drag(msg uint32, x, y int) bool {
	px := p.app.scale
	switch msg {
	case win.WM_LBUTTONDOWN:
		if y < px(6) {
			p.dragY = y
			win.SetCapture(p.hwnd)
		}
	case win.WM_LBUTTONUP:
		p.dragY = -1
		win.ReleaseCapture()
	case win.WM_MOUSEMOVE:
		if y < px(6) || p.dragY >= 0 {
			win.SetCursor(win.LoadCursor(win.IDC_SIZENS))
		}
		if p.dragY >= 0 {
			room := win.ClientRect(p.app.hwnd).H() * 3 / 4
			h := min(max(p.height()-(y-p.dragY), px(110)), max(room, px(110)))
			p.app.settings.ConsoleHeight = h * 96 / p.app.dpi
			p.app.layout()
		}
	}
	return true
}

// refresh shows the console of the current tab and whether it is busy.
func (p *consolePane) refresh() {
	var c *console
	if t := p.app.current; t != nil {
		c = t.con
	}
	if c != p.shown {
		if p.shown != nil {
			p.shown.typed = win.Text(p.edit)
		}
		p.shown = c
		if c != nil {
			c.window()
			win.SetText(p.edit, c.typed)
			p.setPrompt()
		}
		p.arrange()
	}
	title := "Script Console"
	if c.running() {
		title += ": running " + c.name
	}
	if win.Text(p.title) != title {
		win.SetText(p.title, title)
	}
	enable := func(h win.HWND, on bool) {
		if on == win.IsEnabled(h) {
			return
		}
		if !on && win.GetFocus() == h {
			win.SetFocus(p.edit) // a disabled window would keep the keys to itself
		}
		win.Enable(h, on)
	}
	enable(p.stop, c.running())
	enable(p.run, c != nil && !c.t.busy())
}

func (a *App) showConsole(on bool) {
	if a.settings.ShowConsole != on {
		a.settings.ShowConsole = on
		a.layout()
		a.tick()
	}
	if on {
		win.SetFocus(a.console.edit)
	} else {
		a.focusView()
	}
}
