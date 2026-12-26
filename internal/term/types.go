// Package term is the terminal emulator: it turns the byte stream from a
// device into a grid of cells (with scrollback and sixel images) and turns
// key presses into the bytes a terminal would send. It has no knowledge of
// the window that draws it or the port that feeds it.
package term

import "sync/atomic"

// Color is a cell colour: the default, a palette index, or direct RGB.
type Color uint32

const (
	// ColorDefault is the profile's default foreground or background.
	ColorDefault Color = 0
	colorIndexed Color = 1 << 24
	colorRGB     Color = 2 << 24
)

// Indexed returns palette colour i (0-255).
func Indexed(i int) Color { return colorIndexed | Color(i&0xff) }

// RGB returns a direct colour.
func RGB(r, g, b uint8) Color { return colorRGB | Color(r)<<16 | Color(g)<<8 | Color(b) }

// IsDefault reports whether c is the default colour.
func (c Color) IsDefault() bool { return c == ColorDefault }

// Index returns the palette index of an indexed colour.
func (c Color) Index() (int, bool) { return int(c & 0xff), c&0xff000000 == colorIndexed }

// RGB returns the components of a direct colour.
func (c Color) RGB() (r, g, b uint8, ok bool) {
	return uint8(c >> 16), uint8(c >> 8), uint8(c), c&0xff000000 == colorRGB
}

// Attr is a set of character attributes.
type Attr uint16

const (
	AttrBold Attr = 1 << iota
	AttrFaint
	AttrItalic
	AttrUnderline
	AttrBlink
	AttrReverse
	AttrInvisible
	AttrStrike
	AttrWide     // first half of a double-width character
	AttrWideCont // second half; drawn by the first
)

// Cell is one character position.
type Cell struct {
	R      rune
	Fg, Bg Color
	A      Attr
}

// Image is a decoded sixel image. Pix holds W*H pixels as 0xAARRGGBB with
// premultiplied alpha (alpha is 0 or 255, so unset pixels are simply 0).
// CellW and CellH are the cell size in pixels when the image was placed:
// fragments are addressed in those units, and the view scales if its cell
// size has changed since. An Image does not change once it is on the screen.
type Image struct {
	W, H         int
	Pix          []uint32
	CellW, CellH int

	dropped atomic.Bool
}

// Dropped reports whether the terminal has given the image up to save memory,
// so that a view need not keep anything of it. It may be called at any time.
func (m *Image) Dropped() bool { return m.dropped.Load() }

// ImgFrag is the part of an image shown in one cell: the cell-sized
// rectangle of Img whose top-left pixel is (X, Y). Img is nil for no image.
type ImgFrag struct {
	Img  *Image
	X, Y int
}

// Line is one row of the screen or of the scrollback. It can have more cells
// than the grid has columns; see Terminal.Line.
type Line struct {
	Cells   []Cell
	Img     []ImgFrag // nil, or one entry per cell
	Wrapped bool      // the line continues on the next (autowrap, not a newline)
}

func newLine(cols int, blank Cell) *Line {
	l := &Line{Cells: make([]Cell, cols)}
	for i := range l.Cells {
		l.Cells[i] = blank
	}
	return l
}

// clear blanks cells [from, to).
func (l *Line) clear(from, to int, blank Cell) {
	if from < 0 {
		from = 0
	}
	if to > len(l.Cells) {
		to = len(l.Cells)
	}
	for i := from; i < to; i++ {
		l.Cells[i] = blank
	}
	if l.Img != nil {
		for i := from; i < to && i < len(l.Img); i++ {
			l.Img[i] = ImgFrag{}
		}
	}
}

// splitWide blanks the wide character, if any, that lies across the boundary
// before cell x, so that a change to one side does not leave half of it.
func (l *Line) splitWide(x int) {
	if x > 0 && x < len(l.Cells) && l.Cells[x].A&AttrWideCont != 0 {
		for i := x - 1; i <= x; i++ {
			l.Cells[i].R, l.Cells[i].A = ' ', l.Cells[i].A&^(AttrWide|AttrWideCont)
		}
	}
}

// Emulation selects which terminal is imitated.
type Emulation int

const (
	EmuXterm Emulation = iota
	EmuVT340
	EmuVT220
	EmuVT102
	EmuVT100
	EmuVT52
	EmuANSI
)

var emulationNames = []string{"xterm", "VT340", "VT220", "VT102", "VT100", "VT52", "ANSI"}

// EmulationNames lists the emulations in menu order.
func EmulationNames() []string { return append([]string(nil), emulationNames...) }

func (e Emulation) String() string {
	if int(e) < len(emulationNames) {
		return emulationNames[e]
	}
	return "?"
}

// ParseEmulation returns the emulation with the given name (xterm if unknown).
func ParseEmulation(s string) Emulation {
	for i, n := range emulationNames {
		if n == s {
			return Emulation(i)
		}
	}
	return EmuXterm
}

// Charset is how bytes 0x80-0xFF from the device are read.
type Charset int

const (
	CharsetUTF8 Charset = iota
	CharsetCP437
	CharsetLatin1
)

var charsetNames = []string{"UTF-8", "CP437", "Latin-1"}

// CharsetNames lists the character sets in menu order.
func CharsetNames() []string { return append([]string(nil), charsetNames...) }

func (c Charset) String() string {
	if int(c) < len(charsetNames) {
		return charsetNames[c]
	}
	return "?"
}

// ParseCharset returns the character set with the given name (UTF-8 if unknown).
func ParseCharset(s string) Charset {
	for i, n := range charsetNames {
		if n == s {
			return Charset(i)
		}
	}
	return CharsetUTF8
}

// CursorStyle is the shape of the text cursor.
type CursorStyle int

const (
	CursorBlock CursorStyle = iota
	CursorUnderline
	CursorBar
)

// Options are the settings a profile gives the emulator.
type Options struct {
	Emulation         Emulation
	Charset           Charset
	Scrollback        int    // lines kept
	Answerback        string // sent in reply to ENQ
	AutoWrap          bool   // initial DECAWM
	NewLine           bool   // initial LNM: LF also returns the carriage
	CRImpliesLF       bool   // treat a received CR as CR LF
	LFImpliesCR       bool   // treat a received LF as CR LF
	Strip8            bool   // clear bit 7 of received bytes
	ShowControls      bool   // draw control codes as symbols instead of acting on them
	Sixel             bool   // decode sixel graphics
	SixelAspect       bool   // honour the 2:1 default pixel aspect of a real VT340
	SixelMemory       int    // most memory for the images kept, in MB; 0 is DefaultSixelMemory
	AllowColumnSwitch bool   // let DECCOLM change the width
	AllowTitle        bool   // let the device set the window title
	AllowClipboard    bool   // let OSC 52 write the clipboard
	BackspaceDEL      bool   // Backspace sends DEL instead of BS
}

// DefaultOptions are sensible defaults for a new profile.
func DefaultOptions() Options {
	return Options{
		Emulation: EmuXterm, Charset: CharsetUTF8, Scrollback: 10000,
		AutoWrap: true, Sixel: true, AllowColumnSwitch: true, AllowTitle: true,
	}
}
