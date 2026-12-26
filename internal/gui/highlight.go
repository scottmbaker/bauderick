//go:build windows

package gui

import (
	"regexp"
	"unicode/utf8"

	"bauderick/internal/profile"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// mark is a keyword highlight ready for use.
type mark struct {
	re    *regexp.Regexp
	color uint32
}

// compileMarks prepares a profile's highlights, leaving out broken ones.
func compileMarks(hs []profile.Highlight) []mark {
	var out []mark
	for _, h := range hs {
		if re, err := h.Compile(); err == nil {
			out = append(out, mark{re, uint32(h.Color)})
		}
	}
	return out
}

// appendCells adds the text of cells to buf as UTF-8, and to cols the cell
// each byte came from.
func appendCells(buf []byte, cols []int, cells []term.Cell, first int) ([]byte, []int) {
	for i, c := range cells {
		if c.A&term.AttrWideCont != 0 {
			continue
		}
		r := c.R
		if r == 0 {
			r = ' '
		}
		n := len(buf)
		buf = utf8.AppendRune(buf, r)
		for ; n < len(buf); n++ {
			cols = append(cols, first+i)
		}
	}
	return buf, cols
}

// mark colours what the highlights and the find bar match in a row.
func (v *view) mark(cells []term.Cell, looks []look) {
	f := &v.frame
	f.lineText, f.lineCol = appendCells(f.lineText[:0], f.lineCol[:0], cells, 0)
	each := func(re *regexp.Regexp, set func(k *look)) {
		for _, m := range re.FindAllIndex(f.lineText, -1) {
			if m[0] == m[1] {
				continue
			}
			for x := f.lineCol[m[0]]; x <= f.lineCol[m[1]-1]; x++ {
				set(&looks[x])
			}
		}
	}
	// the first highlight in the list wins, so it is applied last
	for i := len(v.marks) - 1; i >= 0; i-- {
		each(v.marks[i].re, func(k *look) { k.fg = v.marks[i].color })
	}
	if v.found != nil {
		tint := win.Mix(v.scheme.Bg, 0xffc800, 0.35)
		each(v.found, func(k *look) { k.bg = tint })
	}
}
