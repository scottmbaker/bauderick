//go:build windows

package gui

import (
	"strings"
	"unicode"

	"bauderick/internal/term"
)

// position is a place between two characters: col 0 is before the first
// one of the line. Lines are numbered from the start of the session, so a
// position stays with its text as it scrolls.
type position struct {
	line int64
	col  int
}

func (p position) before(q position) bool {
	return p.line < q.line || p.line == q.line && p.col < q.col
}

// Units in which a selection grows.
const (
	selChars = iota
	selWords
	selLines
)

// selection is the selected text. from and to are in order; the anchors
// are where the drag began.
type selection struct {
	from, to position
	block    bool // a rectangle rather than running text
	unit     int

	anchor, anchorEnd position // the unit first clicked
}

func (s *selection) empty() bool {
	return s.from == s.to || s.block && s.from.col == s.to.col
}

// extend moves the free end to p; end is the other side of the unit there.
func (s *selection) extend(p, end position) {
	if s.block {
		a := s.anchor
		s.from = position{min(a.line, p.line), min(a.col, p.col)}
		s.to = position{max(a.line, p.line), max(a.col, p.col)}
		return
	}
	s.from, s.to = s.anchor, s.anchorEnd
	if p.before(s.from) {
		s.from = p
	}
	if s.to.before(end) {
		s.to = end
	}
}

// span is the selected part [from, to) of a line of n cells.
func (s *selection) span(line int64, n int) (from, to int) {
	if s.empty() || line < s.from.line || line > s.to.line {
		return 0, 0
	}
	from, to = 0, n
	if s.block || line == s.from.line {
		from = s.from.col
	}
	if s.block || line == s.to.line {
		to = min(s.to.col, n)
	}
	return from, to
}

// text returns the selected text. Lines that were wrapped by the terminal
// are joined again; other lines lose their trailing blanks.
func (s *selection) text(line func(int64) *term.Line) string {
	if s.empty() {
		return ""
	}
	var b strings.Builder
	for i := s.from.line; i <= s.to.line; i++ {
		l := line(i)
		joined := false
		if l != nil {
			from, to := s.span(i, len(l.Cells))
			joined = l.Wrapped && !s.block && to == len(l.Cells)
			t := string(cellText(l, from, to))
			if !joined {
				t = strings.TrimRight(t, " ")
			}
			b.WriteString(t)
		}
		if i < s.to.line && !joined {
			b.WriteString("\r\n")
		}
	}
	return b.String()
}

// cellText is the text of cells [from, to), blanks included, but not cells
// that were only added at the end when the window was widened.
func cellText(l *term.Line, from, to int) []rune {
	to = min(to, len(l.Cells))
	for to > from && l.Cells[to-1].R == 0 {
		to--
	}
	var out []rune
	for i := from; i < to; i++ {
		c := l.Cells[i]
		if c.A&term.AttrWideCont != 0 {
			continue
		}
		if c.R == 0 {
			c.R = ' '
		}
		out = append(out, c.R)
	}
	return out
}

// wordClass sorts characters into blanks, words and punctuation; a double
// click selects a run of one class. File names, addresses and numbers
// count as one word.
func wordClass(r rune) int {
	switch {
	case r == 0 || r == ' ' || r == '\u00a0':
		return 0
	case unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_-./\\:~+@%#$&?=", r):
		return 1
	}
	return 2
}

// wordAt is the run of one class around a cell.
func wordAt(l *term.Line, col int) (from, to int) {
	if l == nil || len(l.Cells) == 0 {
		return col, col
	}
	col = min(max(col, 0), len(l.Cells)-1)
	class := func(i int) int {
		if l.Cells[i].A&term.AttrWideCont != 0 && i > 0 {
			i--
		}
		return wordClass(l.Cells[i].R)
	}
	k := class(col)
	for from = col; from > 0 && class(from-1) == k; {
		from--
	}
	for to = col + 1; to < len(l.Cells) && class(to) == k; {
		to++
	}
	return from, to
}
