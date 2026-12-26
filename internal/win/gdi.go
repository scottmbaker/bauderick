//go:build windows

package win

import (
	"math"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TEXTMETRIC describes the selected font.
type TEXTMETRIC struct {
	Height, Ascent, Descent, InternalLeading, ExternalLeading int32
	AveCharWidth, MaxCharWidth, Weight, Overhang              int32
	DigitizedAspectX, DigitizedAspectY                        int32
	FirstChar, LastChar, DefaultChar, BreakChar               uint16
	Italic, Underlined, StruckOut, PitchAndFamily, CharSet    byte
}

type bitmapInfo struct {
	Size          uint32
	Width, Height int32
	Planes, Bits  uint16
	Compression   uint32
	SizeImage     uint32
	XPels, YPels  int32
	ClrUsed       uint32
	ClrImportant  uint32
	_             uint32
}

var (
	gdi32   = windows.NewLazySystemDLL("gdi32.dll")
	msimg32 = windows.NewLazySystemDLL("msimg32.dll")

	pCreateCompatibleDC   = gdi32.NewProc("CreateCompatibleDC")
	pDeleteDC             = gdi32.NewProc("DeleteDC")
	pCreateDIBSection     = gdi32.NewProc("CreateDIBSection")
	pSelectObject         = gdi32.NewProc("SelectObject")
	pDeleteObject         = gdi32.NewProc("DeleteObject")
	pCreateFontIndirectW  = gdi32.NewProc("CreateFontIndirectW")
	pGetTextMetricsW      = gdi32.NewProc("GetTextMetricsW")
	pGetTextFaceW         = gdi32.NewProc("GetTextFaceW")
	pGetTextExtentPoint32 = gdi32.NewProc("GetTextExtentPoint32W")
	pGetGlyphIndicesW     = gdi32.NewProc("GetGlyphIndicesW")
	pExtTextOutW          = gdi32.NewProc("ExtTextOutW")
	pSetTextColor         = gdi32.NewProc("SetTextColor")
	pSetBkColor           = gdi32.NewProc("SetBkColor")
	pSetBkMode            = gdi32.NewProc("SetBkMode")
	pBitBlt               = gdi32.NewProc("BitBlt")
	pPatBlt               = gdi32.NewProc("PatBlt")
	pGdiFlush             = gdi32.NewProc("GdiFlush")
	pGetObjectW           = gdi32.NewProc("GetObjectW")
	pPrintWindow          = user32.NewProc("PrintWindow")
	pAlphaBlend           = msimg32.NewProc("AlphaBlend")

	pImageListCreate  = comctl32.NewProc("ImageList_Create")
	pImageListAdd     = comctl32.NewProc("ImageList_Add")
	pImageListDestroy = comctl32.NewProc("ImageList_Destroy")
)

// Raster operations for BitBlt and PatBlt.
const (
	SRCCOPY   = 0x00CC0020
	DSTINVERT = 0x00550009
)

// BGR converts between 0xRRGGBB and a COLORREF, which are byte-swapped.
func BGR(c uint32) uint32 { return c&0xff<<16 | c&0xff00 | c>>16&0xff }

// DeleteObject frees a font, brush or bitmap.
func DeleteObject(o HGDIOBJ) {
	if o != 0 {
		pDeleteObject.Call(uintptr(o))
	}
}

// SelectObject selects an object into a device context and returns the
// previous one.
func SelectObject(dc HDC, o HGDIOBJ) HGDIOBJ {
	r, _, _ := pSelectObject.Call(uintptr(dc), uintptr(o))
	return HGDIOBJ(r)
}

// CreateFont makes a font from its description.
func CreateFont(lf LOGFONT) HGDIOBJ {
	r, _, _ := pCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&lf)))
	return HGDIOBJ(r)
}

// Font describes a face at a character height in pixels.
func Font(face string, px int, bold, italic bool) LOGFONT {
	lf := LOGFONT{Height: int32(-px), Weight: 400, CharSet: 1, Quality: 5}
	if bold {
		lf.Weight = 700
	}
	lf.Italic = byte(b2u(italic))
	copy(lf.FaceName[:31], utf16.Encode([]rune(face)))
	return lf
}

// Canvas is an off-screen 32-bit bitmap that can be drawn on with GDI and
// read and written as pixels (0xAARRGGBB, top row first).
type Canvas struct {
	DC   HDC
	Bmp  HGDIOBJ
	W, H int
	Pix  []uint32
	old  HGDIOBJ
}

// NewCanvas makes a canvas, or returns nil if the system is out of memory
// or handles.
func NewCanvas(w, h int) *Canvas {
	w, h = max(w, 1), max(h, 1)
	bi := bitmapInfo{Size: 40, Width: int32(w), Height: int32(-h), Planes: 1, Bits: 32}
	dc, _, _ := pCreateCompatibleDC.Call(0)
	if dc == 0 {
		return nil
	}
	var bits unsafe.Pointer
	bmp, _, _ := pCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		pDeleteDC.Call(dc)
		return nil
	}
	c := &Canvas{DC: HDC(dc), Bmp: HGDIOBJ(bmp), W: w, H: h, Pix: unsafe.Slice((*uint32)(bits), w*h)}
	c.old = SelectObject(c.DC, c.Bmp)
	pSetBkMode.Call(dc, 1)
	return c
}

// Free releases the bitmap; the canvas is not used again.
func (c *Canvas) Free() {
	if c == nil || c.DC == 0 {
		return
	}
	SelectObject(c.DC, c.old)
	pDeleteDC.Call(uintptr(c.DC))
	DeleteObject(c.Bmp)
	c.DC, c.Bmp, c.Pix = 0, 0, nil
}

// Flush finishes pending GDI drawing, which must be done before touching Pix.
func (c *Canvas) Flush() { pGdiFlush.Call() }

// Fill paints a rectangle in one colour (0xRRGGBB).
func (c *Canvas) Fill(r RECT, rgb uint32) {
	pSetBkColor.Call(uintptr(c.DC), uintptr(BGR(rgb)))
	pExtTextOutW.Call(uintptr(c.DC), 0, 0, 2, uintptr(unsafe.Pointer(&r)), 0, 0, 0)
}

// SetFont selects the font for drawing text.
func (c *Canvas) SetFont(f HGDIOBJ) { SelectObject(c.DC, f) }

// Text draws s with its top left corner at (x, y).
func (c *Canvas) Text(x, y int, s string, rgb uint32) {
	u := utf16.Encode([]rune(s))
	if len(u) > 0 {
		c.TextRun(x, y, u, nil, rgb, nil)
	}
}

// TextRun draws UTF-16 text; dx, if not nil, is the advance of each unit,
// and clip, if not nil, limits the drawing.
func (c *Canvas) TextRun(x, y int, u []uint16, dx []int32, rgb uint32, clip *RECT) {
	if len(u) == 0 {
		return
	}
	pSetTextColor.Call(uintptr(c.DC), uintptr(BGR(rgb)))
	opt := uintptr(0)
	if clip != nil {
		opt = 4
	}
	var d *int32
	if dx != nil {
		d = &dx[0]
	}
	pExtTextOutW.Call(uintptr(c.DC), uintptr(x), uintptr(y), opt, uintptr(unsafe.Pointer(clip)),
		uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(d)))
}

// TextSize measures s in the selected font.
func (c *Canvas) TextSize(s string) (w, h int) { return TextSize(c.DC, s) }

// TextSize measures s in the selected font.
func TextSize(dc HDC, s string) (w, h int) {
	u := utf16.Encode([]rune(s))
	if len(u) == 0 {
		u = []uint16{' '}
	}
	var sz SIZE
	pGetTextExtentPoint32.Call(uintptr(dc), uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&sz)))
	return int(sz.CX), int(sz.CY)
}

// HasGlyph reports whether the selected font itself has a character.
func HasGlyph(dc HDC, r uint16) bool {
	g := uint16(0xffff)
	pGetGlyphIndicesW.Call(uintptr(dc), uintptr(unsafe.Pointer(&r)), 1, uintptr(unsafe.Pointer(&g)), 1)
	return g != 0xffff
}

// Metrics describes the selected font, with its actual face name.
func Metrics(dc HDC) (TEXTMETRIC, string) {
	var tm TEXTMETRIC
	pGetTextMetricsW.Call(uintptr(dc), uintptr(unsafe.Pointer(&tm)))
	var face [64]uint16
	pGetTextFaceW.Call(uintptr(dc), 64, uintptr(unsafe.Pointer(&face[0])))
	return tm, windows.UTF16ToString(face[:])
}

// Disc paints an anti-aliased filled circle with a rim. Centre and radius
// are in pixels.
func (c *Canvas) Disc(cx, cy, r float64, fill, rim uint32) {
	c.Flush()
	for y := max(int(cy-r-1), 0); y <= int(cy+r+1) && y < c.H; y++ {
		for x := max(int(cx-r-1), 0); x <= int(cx+r+1) && x < c.W; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			if a := r + 0.5 - d; a > 0 {
				p := &c.Pix[y*c.W+x]
				inner := min(max(r-0.5-d, 0), 1)
				*p = Mix(*p, Mix(rim, fill, inner), min(a, 1)) | 0xff000000
			}
		}
	}
}

// Mix blends two colours: t = 0 gives a, t = 1 gives b.
func Mix(a, b uint32, t float64) uint32 {
	f := func(s uint) uint32 {
		x, y := float64(a>>s&0xff), float64(b>>s&0xff)
		return uint32(x+(y-x)*t+0.5) << s
	}
	return f(16) | f(8) | f(0)
}

// BitBlt copies pixels between device contexts.
func BitBlt(dst HDC, x, y, w, h int, src HDC, sx, sy int, rop uint32) {
	pBitBlt.Call(uintptr(dst), uintptr(x), uintptr(y), uintptr(w), uintptr(h), uintptr(src), uintptr(sx), uintptr(sy), uintptr(rop))
}

// Invert inverts a rectangle.
func Invert(dc HDC, x, y, w, h int) {
	pPatBlt.Call(uintptr(dc), uintptr(x), uintptr(y), uintptr(w), uintptr(h), DSTINVERT)
}

// AlphaBlend draws a premultiplied source over dst, stretching it if the
// sizes differ. alpha scales the whole source.
func AlphaBlend(dst HDC, x, y, w, h int, src HDC, sx, sy, sw, sh int, alpha byte) {
	pAlphaBlend.Call(uintptr(dst), uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		uintptr(src), uintptr(sx), uintptr(sy), uintptr(sw), uintptr(sh), uintptr(alpha)<<16|1<<24)
}

// NewImageList makes a list of 32-bit images of one size from premultiplied
// pixels.
func NewImageList(size int, images [][]uint32) uintptr {
	l, _, _ := pImageListCreate.Call(uintptr(size), uintptr(size), 0x20, uintptr(len(images)), 1)
	for _, im := range images {
		c := NewCanvas(size, size)
		if c == nil {
			break
		}
		copy(c.Pix, im)
		SelectObject(c.DC, c.old) // a selected bitmap cannot be added
		pImageListAdd.Call(l, uintptr(c.Bmp), 0)
		c.Free()
	}
	return l
}

// DestroyImageList frees an image list.
func DestroyImageList(l uintptr) {
	if l != 0 {
		pImageListDestroy.Call(l)
	}
}

// Capture draws a window, with its frame and children, into a new canvas.
func Capture(h HWND) *Canvas {
	r := WindowRect(h)
	c := NewCanvas(r.W(), r.H())
	if c != nil {
		pPrintWindow.Call(uintptr(h), uintptr(c.DC), 2) // PW_RENDERFULLCONTENT
		c.Flush()
	}
	return c
}

// BoldFont makes a bold copy of the font a control uses, at a percentage of
// its size.
func BoldFont(h HWND, percent int) HGDIOBJ {
	var lf LOGFONT
	f := SendMessage(h, WM_GETFONT, 0, 0)
	pGetObjectW.Call(f, unsafe.Sizeof(lf), uintptr(unsafe.Pointer(&lf)))
	lf.Weight, lf.Width = 600, 0
	lf.Height = lf.Height * int32(percent) / 100
	return CreateFont(lf)
}

// SetTextColor sets the text colour of a device context, for WM_CTLCOLOR
// messages.
func SetTextColor(dc HDC, rgb uint32) {
	pSetTextColor.Call(uintptr(dc), uintptr(BGR(rgb)))
	pSetBkMode.Call(uintptr(dc), 1)
}

// DRAWITEM is what WM_DRAWITEM points to.
type DRAWITEM struct {
	CtlType, CtlID, ItemID, Action, State uint32
	Item                                  HWND
	DC                                    HDC
	Rect                                  RECT
	Data                                  uintptr
}

// DrawItem reads the lParam of WM_DRAWITEM.
func DrawItem(lp uintptr) *DRAWITEM { return (*DRAWITEM)(Ptr(lp)) }

// Paint draws an owner-drawn control through a canvas of its size.
func (it *DRAWITEM) Paint(f func(c *Canvas)) {
	c := NewCanvas(it.Rect.W(), it.Rect.H())
	if c == nil {
		return
	}
	defer c.Free()
	f(c)
	BitBlt(it.DC, int(it.Rect.Left), int(it.Rect.Top), c.W, c.H, c.DC, 0, 0, SRCCOPY)
}
