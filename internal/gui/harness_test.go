//go:build windows

package gui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bauderick/internal/capture"
	"bauderick/internal/profile"
	"bauderick/internal/serial"
	"bauderick/internal/session"
	"bauderick/internal/win"
	"bauderick/internal/xfer"
	"golang.org/x/sys/windows"
)

// The test program has no manifest, so it asks for the current common
// controls and for real pixels itself. That makes the dialogs what the user
// sees, for the screenshots.
const testManifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0"><dependency><dependentAssembly>
<assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
</dependentAssembly></dependency></assembly>`

var pActivateActCtx, actCtx = windows.NewLazySystemDLL("kernel32.dll").NewProc("ActivateActCtx"), uintptr(0)

func TestMain(m *testing.M) {
	os.Setenv(serial.NoSerialEnv, "1") // no test can open a real port
	f, err := writeManifest()
	if err != nil {
		fmt.Fprintln(os.Stderr, "no manifest:", err)
		os.Exit(1)
	}
	ctx := struct {
		size, flags uint32
		source      *uint16
		arch, lang  uint16
		_           [5]uintptr
	}{source: win.UTF16(f)}
	ctx.size = uint32(unsafe.Sizeof(ctx))
	actCtx, _, _ = windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateActCtxW").Call(uintptr(unsafe.Pointer(&ctx)))
	windows.NewLazySystemDLL("user32.dll").NewProc("SetProcessDpiAwarenessContext").Call(^uintptr(3)) // per monitor, version 2
	win.Offscreen = true
	code := m.Run()
	os.Remove(f)
	os.Exit(code)
}

// writeManifest puts the manifest into a file of its own, as several test
// programs may run at a time.
func writeManifest() (string, error) {
	f, err := os.CreateTemp("", "gui-test-*.manifest")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(testManifest)
	return f.Name(), errors.Join(err, f.Close())
}

// themed makes this thread use the current common controls. It has to come
// before their first use.
func themed() {
	var cookie uintptr
	pActivateActCtx.Call(actCtx, uintptr(unsafe.Pointer(&cookie)))
}

// said collects the message boxes of the current test, popped is the last
// context menu, and answers holds what the test chooses in the system's
// dialogs.
var (
	said    []string
	popped  []int // command IDs, 0 for a separator
	answers struct {
		yes    bool
		file   string
		files  []string
		folder string
		save   int
	}
)

func testDialogs(t *testing.T) userDialogs {
	said, popped = nil, nil
	win.ErrorHook = func(msg string) { said = append(said, msg) }
	answers.yes, answers.file, answers.files, answers.folder, answers.save = true, "", nil, "", win.IDCANCEL
	return userDialogs{
		alert:   func(_ win.HWND, msg string) { said = append(said, msg) },
		confirm: func(_ win.HWND, msg string) bool { said = append(said, msg); return answers.yes },
		file:    func(win.HWND, bool, string, string, string, string, string) string { return answers.file },
		name:    func(win.HWND, string, string, string, string, string) string { return answers.file },
		files:   func(win.HWND, string, string, string) []string { return answers.files },
		folder:  func(win.HWND, string, string) string { return answers.folder },
		font:    func(win.HWND, string, int) (string, int, bool) { return "Consolas", 14, true },
		color:   func(win.HWND, uint32) (uint32, bool) { return 0x123456, true },
		reveal:  func(_ win.HWND, path string) { said = append(said, "reveal "+path) },
		open:    func(_ win.HWND, path string) { said = append(said, "open "+path) },
		save:    func(_ win.HWND, msg string, _ bool) int { said = append(said, msg); return answers.save },
		popup: func(_ win.HWND, m win.HMENU, _, _ int) {
			popped = nil
			for i := 0; i < win.MenuCount(m); i++ {
				popped = append(popped, win.MenuItemID(m, i))
			}
		},
	}
}

// copied is the text on the clipboard of the current test.
var copied string

func testClipboard() clipboard {
	copied = ""
	return clipboard{
		has: func() bool { return copied != "" },
		get: func(win.HWND) string { return copied },
		set: func(_ win.HWND, s string) error { copied = s; return nil },
	}
}

// testApp makes the real window, hidden, with a demo session.
func testApp(t *testing.T) (*App, *tab) {
	t.Helper()
	a := startApp(t, &profile.Store{Dir: t.TempDir()})
	tb := a.openDemo()
	a.wait(t, func() bool { return tb.sess.Status().RX > 15000 })
	return a, tb
}

// startApp makes the real window, hidden, with the settings of a store.
func startApp(t *testing.T, store *profile.Store) *App {
	t.Helper()
	runtime.LockOSThread()
	themed()
	win.InitCommonControls()
	a := &App{commands: map[int]*command{}, hidden: true, store: store, ui: testDialogs(t), clip: testClipboard()}
	a.settings = a.store.LoadApp()
	a.settings.TransferDir = t.TempDir()
	if !a.create() {
		t.Fatal("no window")
	}
	t.Cleanup(func() {
		win.SetKeyState(&[256]byte{})
		win.DestroyWindow(a.hwnd)
		a.closing.Wait()
		var m win.MSG
		for win.PeekMessage(&m, 0, 0, 0) {
		}
		runtime.UnlockOSThread()
	})
	return a
}

// pump handles the messages that are waiting.
func (a *App) pump() {
	var m win.MSG
	for win.PeekMessage(&m, 0, 0, 0) {
		a.dispatch(&m)
	}
}

// wait handles messages until ok, and longWait does for what takes longer.
func (a *App) wait(t *testing.T, ok func() bool) {
	t.Helper()
	a.waitFor(t, 5*time.Second, ok)
}

func (a *App) longWait(t *testing.T, ok func() bool) {
	t.Helper()
	a.waitFor(t, 30*time.Second, ok)
}

func (a *App) waitFor(t *testing.T, limit time.Duration, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(limit); ; time.Sleep(2 * time.Millisecond) {
		a.pump()
		if ok() {
			return
		}
		if time.Now().After(end) {
			for _, x := range a.tabs {
				t.Logf("%+v mark %d ev %b", x.sess.Status(), x.mark, x.events.Load())
			}
			t.Fatal("timed out")
		}
	}
}

func (a *App) settle(d time.Duration) {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		a.pump()
	}
}

// showOff puts the main window on the desktop, but outside the screen, so
// that Windows draws it.
func (a *App) showOff(w, h int) {
	win.SetWindowPos(a.hwnd, 0, -20000, 100, w, h, win.SWP_NOZORDER|win.SWP_NOACTIVATE)
	win.ShowWindow(a.hwnd, win.SW_SHOWNA)
}

// listener opens a TCP or Telnet tab whose far end is the test.
func (a *App) listener(t *testing.T, typ string) (*tab, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	p := profile.Default()
	p.Name, p.Type, p.Host, p.TCPPort, p.AutoReconnect = "Net", typ, "127.0.0.1", ln.Addr().(*net.TCPAddr).Port, false
	tb := a.openSession(p)
	far, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { far.Close() })
	a.wait(t, func() bool { return tb.sess.Status().State == session.Connected })
	return tb, far
}

// editOptions runs use in the options dialog for p, and returns what use left of
// it and whether it was accepted. use has to close the dialog.
func (a *App) editOptions(p profile.Profile, page string, use func(o *options, d *win.Dlg)) (q profile.Profile, ok bool) {
	a.dialog(func() {
		q, _, ok = a.editProfile(p, editMode{owner: a.hwnd, title: "Test", page: page})
	}, func(d *win.Dlg) { use(a.options, d) })
	return q, ok
}

// dialog runs open, which shows a modal dialog, and use with that dialog
// from inside its message loop. use has to close it.
func (a *App) dialog(open func(), use func(d *win.Dlg)) {
	a.post(func() {
		d := win.ActiveDialog()
		win.ShowWindow(d.Hwnd, win.SW_SHOWNA) // the system does so only when idle
		use(d)
	})
	open()
}

// enter replaces the text of a control as typing would.
func enter(d *win.Dlg, id int, s string) {
	win.SendMessage(d.Item(id), win.EM_SETSEL, 0, ^uintptr(0))
	win.SendString(d.Item(id), win.EM_REPLACESEL, 1, s)
}

func click(d *win.Dlg, id int) {
	win.SendMessage(d.Hwnd, win.WM_COMMAND, uintptr(id), uintptr(d.Item(id)))
}

// setCheck clicks a check box if it is not as wanted.
func setCheck(d *win.Dlg, id int, on bool) {
	d.SetChecked(id, on)
	click(d, id)
}

// choose picks an entry of a combo box as the user would.
func choose(d *win.Dlg, id, sel int) {
	d.SetComboSel(id, sel)
	win.SendMessage(d.Hwnd, win.WM_COMMAND, uintptr(id|win.CBN_SELCHANGE<<16), uintptr(d.Item(id)))
}

const (
	keyShift = 1 << iota
	keyCtrl
	keyAlt
	keyExtended
)

// hold presses modifier keys until release is called.
func hold(mod int) (release func()) {
	var ks [256]byte
	for bit, k := range map[int]int{keyShift: win.VK_SHIFT, keyCtrl: win.VK_CONTROL, keyAlt: win.VK_MENU} {
		if mod&bit != 0 {
			ks[k] = 0x80
		}
	}
	win.SetKeyState(&ks)
	return func() { win.SetKeyState(&[256]byte{}) }
}

// press posts a key press with modifiers, as the keyboard driver would.
func press(a *App, tb *tab, vk, mod int) {
	defer hold(mod)()
	down, up, lp := uint32(win.WM_KEYDOWN), uint32(win.WM_KEYUP), uintptr(1)
	if mod&keyExtended != 0 {
		lp |= 1 << 24
	}
	if mod&keyAlt != 0 || vk == win.VK_F10 {
		down, up = win.WM_SYSKEYDOWN, win.WM_SYSKEYUP
	}
	if mod&keyAlt != 0 {
		lp |= 1 << 29
	}
	h := tb.view.hwnd
	win.PostMessage(h, down, uintptr(vk), lp)
	a.pump()
	win.PostMessage(h, up, uintptr(vk), lp|3<<30)
	a.pump()
}

// key posts a key press to any window, with modifiers.
func (a *App) key(h win.HWND, vk, mod int) {
	defer hold(mod)()
	win.PostMessage(h, win.WM_KEYDOWN, uintptr(vk), 1)
	a.pump()
}

// sent runs f and returns the bytes it sent to the device.
func sent(a *App, tb *tab, f func()) []byte {
	tb.sess.Lock()
	from := tb.sess.Cap.End()
	tb.sess.Unlock()
	f()
	a.pump()
	tb.sess.Lock()
	defer tb.sess.Unlock()
	var out []byte
	for o := from; o < tb.sess.Cap.End(); o++ {
		if d, _ := tb.sess.Cap.At(o); d == capture.TX {
			out = append(out, tb.sess.Cap.Bytes(o, o+1)...)
		}
	}
	return out
}

func edit(tb *tab, f func(p *profile.Profile)) {
	p := tb.sess.Profile()
	f(&p)
	tb.sess.SetProfile(p)
}

// feed gives the emulator output without a device.
func feed(tb *tab, s string) {
	tb.sess.Lock()
	tb.sess.Term.Write([]byte(s))
	tb.sess.Unlock()
}

func screen(tb *tab) string {
	tb.sess.Lock()
	defer tb.sess.Unlock()
	return tb.sess.Term.Text()
}

func consoleText(a *App, tb *tab) string {
	tb.con.flush()
	return strings.ReplaceAll(win.Text(tb.con.out), "\r\n", "\n")
}

// drawFor draws a frame, which a hidden window is not asked for.
func (v *view) drawFor(t *testing.T) {
	t.Helper()
	v.canvas.Free()
	if v.canvas = win.NewCanvas(v.w, v.h); v.canvas == nil {
		t.Fatal("no canvas")
	}
	if v.hex {
		v.drawHex()
	} else {
		v.drawTerminal()
	}
	v.canvas.Flush()
}

// middle is the point in the middle of a cell of the terminal.
func (v *view) middle(col, row int) (x, y int) {
	return v.frame.x0 + col*v.cellW + v.cellW/2, v.frame.y0 + row*v.cellH + v.cellH/2
}

// pixel is the colour drawn at a point.
func (v *view) pixel(x, y int) uint32 { return v.canvas.Pix[y*v.canvas.W+x] & 0xffffff }

// pointParam packs a position as mouse messages have it.
func pointParam(x, y int) uintptr { return uintptr(uint16(y))<<16 | uintptr(uint16(x)) }

// clearAll empties the screen and the scrollback.
func clearAll(tb *tab) {
	feed(tb, "\x1b[2J\x1b[H")
	tb.view.clearScrollback()
}

// borrowClipboard lets a test use the system's clipboard and gives the user's
// text back at the end. Only text can be given back, so with anything else on
// the clipboard the test is skipped.
func borrowClipboard(t *testing.T, a *App) {
	t.Helper()
	formats, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("CountClipboardFormats").Call()
	old := win.Clipboard(a.hwnd)
	if formats != 0 && old == "" {
		t.Skip("the clipboard holds something other than text")
	}
	t.Cleanup(func() { win.SetClipboard(a.hwnd, old) })
}

// focusInside checks that a dialog has not lost the keyboard.
func focusInside(t *testing.T, what string, d *win.Dlg) {
	t.Helper()
	if f := win.GetFocus(); f == 0 || !win.IsChild(d.Hwnd, f) || !win.IsEnabled(f) {
		t.Errorf("%s: the focus is lost", what)
	}
}

// netLink is the far end of a transfer over a socket.
type netLink struct{ c net.Conn }

func (l netLink) Read(p []byte, d time.Duration) (int, error) {
	l.c.SetReadDeadline(time.Now().Add(d))
	n, err := l.c.Read(p)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = xfer.ErrTimeout
	}
	return n, err
}

func (l netLink) Write(p []byte) (int, error) { return l.c.Write(p) }

func randomFile(t *testing.T, name string, size int) (string, []byte) {
	data := make([]byte, size)
	rand.New(rand.NewSource(int64(size))).Read(data)
	data[size-1] = 'x' // XMODEM pads with SUB
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path, data
}

// shots is the folder for screenshots, or "" when none are wanted.
var shots = os.Getenv("BAUDERICK_SHOTS")

// shot saves a picture of a window.
func shot(t *testing.T, h win.HWND, name string) {
	t.Helper()
	if shots == "" {
		return
	}
	runtime.Gosched()
	c := win.Capture(h)
	if c == nil {
		t.Fatal("no picture")
	}
	defer c.Free()
	savePNG(t, c, c.W, c.H, filepath.Join(shots, name+".png"))
}

func savePNG(t *testing.T, c *win.Canvas, w, h int, path string) {
	c.Flush()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			p := c.Pix[y*c.W+x]
			img.SetRGBA(x, y, color.RGBA{uint8(p >> 16), uint8(p >> 8), uint8(p), 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, img)
}
