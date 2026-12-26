package term

import (
	"sort"
	"unicode"
)

// cp437 maps bytes 0x80-0xFF of IBM code page 437.
//
// The page also has pictures for 0x01-0x1F, which DOS showed only for text
// put straight into the video memory. On a serial line those bytes are
// controls, whatever the character set, and the ones without a function here
// are ignored; Options.ShowControls makes them visible.
var cp437 = []rune("ÇüéâäàåçêëèïîìÄÅ" +
	"ÉæÆôöòûùÿÖÜ¢£¥₧ƒ" +
	"áíóúñÑªº¿⌐¬½¼¡«»" +
	"░▒▓│┤╡╢╖╕╣║╗╝╜╛┐" +
	"└┴┬├─┼╞╟╚╔╩╦╠═╬╧" +
	"╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀" +
	"αßΓπΣσµτΦΘΩδ∞φε∩" +
	"≡±≥≤⌠⌡÷≈°∙·√ⁿ²■\u00a0")

// Encode returns s as the device expects typed text. Characters that the
// set does not have are left out.
func (c Charset) Encode(s string) []byte {
	if c == CharsetUTF8 {
		return []byte(s)
	}
	out := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r < 0x80:
			out = append(out, byte(r))
		case c == CharsetLatin1:
			if r <= 0xff {
				out = append(out, byte(r))
			}
		default:
			for i, x := range cp437 {
				if x == r {
					out = append(out, byte(0x80+i))
					break
				}
			}
		}
	}
	return out
}

// Decode returns the character of a byte from 0x80 on in a set other than
// UTF-8, or 0 if it has none.
func (c Charset) Decode(b byte) rune {
	switch {
	case c == CharsetCP437 && b >= 0x80:
		return cp437[b-0x80]
	case c == CharsetLatin1 && b >= 0xa0:
		return rune(b)
	}
	return 0
}

// Translate returns the character of a 7-bit byte in a set as designated by
// the final byte of ESC ( and its like: '0' for the DEC special graphics, 'A'
// for the British set.
func Translate(set, b byte) rune {
	switch {
	case set == '0' && b >= 0x5f && b <= 0x7e:
		return decGraphics[b-0x5f]
	case set == 'A' && b == '#':
		return 0xa3
	}
	return rune(b)
}

// decGraphics maps 0x5F-0x7E of the DEC special graphics set.
var decGraphics = []rune(" ◆▒␉␌␍␊°±␤␋┘┐┌└┼⎺⎻─⎼⎽├┤┴┬│≤≥π≠£·")

// wideRunes are the ranges of characters two cells wide: East Asian wide and
// fullwidth ones, and the emoji that are shown as pictures by default.
var wideRunes = [][2]rune{
	{0x1100, 0x115f}, {0x231a, 0x231b}, {0x2329, 0x232a}, {0x23e9, 0x23ec}, {0x23f0, 0x23f0},
	{0x23f3, 0x23f3}, {0x25fd, 0x25fe}, {0x2614, 0x2615}, {0x2648, 0x2653}, {0x267f, 0x267f},
	{0x2693, 0x2693}, {0x26a1, 0x26a1}, {0x26aa, 0x26ab}, {0x26bd, 0x26be}, {0x26c4, 0x26c5},
	{0x26ce, 0x26ce}, {0x26d4, 0x26d4}, {0x26ea, 0x26ea}, {0x26f2, 0x26f3}, {0x26f5, 0x26f5},
	{0x26fa, 0x26fa}, {0x26fd, 0x26fd}, {0x2705, 0x2705}, {0x270a, 0x270b}, {0x2728, 0x2728},
	{0x274c, 0x274c}, {0x274e, 0x274e}, {0x2753, 0x2755}, {0x2757, 0x2757}, {0x2795, 0x2797},
	{0x27b0, 0x27b0}, {0x27bf, 0x27bf}, {0x2b1b, 0x2b1c}, {0x2b50, 0x2b50}, {0x2b55, 0x2b55},
	{0x2e80, 0x303e}, {0x3041, 0x4dbf}, {0x4e00, 0xa4cf}, {0xa960, 0xa97c}, {0xac00, 0xd7a3},
	{0xf900, 0xfaff}, {0xfe10, 0xfe19}, {0xfe30, 0xfe6f}, {0xff01, 0xff60}, {0xffe0, 0xffe6},
	{0x16fe0, 0x18cff}, {0x1aff0, 0x1b2ff}, {0x1f004, 0x1f004}, {0x1f0cf, 0x1f0cf}, {0x1f18e, 0x1f18e},
	{0x1f191, 0x1f19a}, {0x1f200, 0x1f202}, {0x1f210, 0x1f23b}, {0x1f240, 0x1f248}, {0x1f250, 0x1f251},
	{0x1f260, 0x1f265}, {0x1f300, 0x1f320}, {0x1f32d, 0x1f335}, {0x1f337, 0x1f37c}, {0x1f37e, 0x1f393},
	{0x1f3a0, 0x1f3ca}, {0x1f3cf, 0x1f3d3}, {0x1f3e0, 0x1f3f0}, {0x1f3f4, 0x1f3f4}, {0x1f3f8, 0x1f43e},
	{0x1f440, 0x1f440}, {0x1f442, 0x1f4fc}, {0x1f4ff, 0x1f53d}, {0x1f54b, 0x1f54e}, {0x1f550, 0x1f567},
	{0x1f57a, 0x1f57a}, {0x1f595, 0x1f596}, {0x1f5a4, 0x1f5a4}, {0x1f5fb, 0x1f64f}, {0x1f680, 0x1f6c5},
	{0x1f6cc, 0x1f6cc}, {0x1f6d0, 0x1f6d2}, {0x1f6d5, 0x1f6d7}, {0x1f6dc, 0x1f6df}, {0x1f6eb, 0x1f6ec},
	{0x1f6f4, 0x1f6fc}, {0x1f7e0, 0x1f7eb}, {0x1f7f0, 0x1f7f0}, {0x1f90c, 0x1f93a}, {0x1f93c, 0x1f945},
	{0x1f947, 0x1f9ff}, {0x1fa70, 0x1faff}, {0x20000, 0x2fffd}, {0x30000, 0x3fffd},
}

// RuneWidth is the number of cells r occupies: 0 for combining marks and
// invisible format characters, 2 for East Asian wide characters and emoji,
// otherwise 1.
func RuneWidth(r rune) int {
	switch {
	case r < 0x300, r >= 0x2500 && r < 0x25fd: // Latin, line drawing
		return 1
	case r >= 0x4e00 && r <= 0x9fff:
		return 2
	case r >= 0x1160 && r <= 0x11ff, // the later parts of a decomposed Hangul syllable
		r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2060 && r <= 0x2064, r == 0xfeff,
		unicode.In(r, unicode.Mn, unicode.Me):
		return 0
	}
	i := sort.Search(len(wideRunes), func(i int) bool { return wideRunes[i][1] >= r })
	if i < len(wideRunes) && wideRunes[i][0] <= r {
		return 2
	}
	return 1
}
