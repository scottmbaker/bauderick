package script

import "strings"

// Complete reports whether console input is ready to run or needs more
// lines. src is everything typed so far, its lines joined by "\n" with none
// added after the last.
//
// Input is incomplete inside an open bracket or triple-quoted string and
// after a trailing backslash. As at a Python prompt, a block (if, for, while
// or def) ends with an empty line. Input that is wrong counts as
// complete, so that running it shows the error.
func Complete(src string) bool {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	depth := 0      // open brackets
	block := false  // the last unindented statement opens a block
	newStmt := true // at the start of a logical line
	n := len(src)
	for i := 0; i < n; {
		if newStmt {
			line, _, _ := strings.Cut(src[i:], "\n")
			body := strings.TrimLeft(line, " \t")
			if body != "" && body[0] != '#' && len(body) == len(line) {
				block = opensBlock(body)
			}
			newStmt = false
		}
		switch c := src[i]; c {
		case '\n':
			newStmt = depth == 0
			i++
		case '#':
			for i < n && src[i] != '\n' {
				i++
			}
		case '(', '[', '{':
			depth++
			i++
		case ')', ']', '}':
			if depth == 0 {
				return true // stray bracket: an error
			}
			depth--
			i++
		case '\\':
			if i+1 == n {
				return false
			}
			i += 2 // a continued line does not start a statement
		case '"', '\'':
			end, state := skipString(src, i)
			switch state {
			case strOpen:
				return false
			case strBad:
				return true
			}
			i = end
		default:
			i++
		}
	}
	if depth > 0 {
		return false
	}
	if block {
		last := strings.LastIndexByte(src, '\n')
		return last >= 0 && strings.TrimSpace(src[last:]) == ""
	}
	return true
}

// opensBlock reports whether a statement begins with a keyword that takes
// an indented block.
func opensBlock(stmt string) bool {
	end := strings.IndexFunc(stmt, func(r rune) bool {
		return !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	})
	if end >= 0 {
		stmt = stmt[:end]
	}
	switch stmt {
	case "if", "elif", "else", "for", "while", "def":
		return true
	}
	return false
}

// Outcomes of skipString.
const (
	strClosed = iota
	strOpen   // more input could close it
	strBad    // a newline inside a single-line string
)

// skipString scans the string literal whose opening quote is at src[i] and
// returns the index after it.
func skipString(src string, i int) (end, state int) {
	quote := src[i : i+1]
	triple := strings.HasPrefix(src[i:], strings.Repeat(quote, 3))
	if triple {
		quote = src[i : i+3]
	}
	for i += len(quote); i < len(src); {
		switch {
		case src[i] == '\\':
			if i+1 >= len(src) {
				return i, strOpen
			}
			i += 2
		case strings.HasPrefix(src[i:], quote):
			return i + len(quote), strClosed
		case src[i] == '\n' && !triple:
			return i, strBad
		default:
			i++
		}
	}
	if triple {
		return i, strOpen
	}
	return i, strBad
}
