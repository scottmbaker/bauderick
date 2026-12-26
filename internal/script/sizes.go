package script

import (
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// The checks in this file work out how large the result of one operation
// would be, without making it.

const (
	maxItems = 10_000_000  // longest list or tuple made in one step
	maxText  = 64 << 20    // longest string or bytes made in one step
	maxBits  = maxText / 8 // most bits in a product of integers
	maxJSON  = 8 << 20     // longest text to decode; the values take far more room
	maxDepth = 1000        // deepest nesting of values turned into text or back

	// maxDigits is the longest integer turned into text or read from it. It is
	// far below what maxBits allows, as the time to read a number grows with
	// the square of its length and nothing can interrupt it.
	maxDigits = 100_000
)

var (
	errText  = fmt.Errorf("the text would be too long; the limit is %d bytes", maxText)
	errDepth = fmt.Errorf("the values are nested too deeply; the limit is %d levels", maxDepth)
)

// check returns an error if a call would make something huge. recv is the
// value whose method is called, or nil for a function. Arguments of the wrong
// type or number pass, since the function itself reports those.
type check func(recv starlark.Value, args starlark.Tuple, kwargs []starlark.Tuple) error

// extent returns the length of a string, bytes, list or tuple, and the limit
// for its kind. For other values the length is 0.
func extent(v starlark.Value) (size, limit int64, unit string) {
	switch v := v.(type) {
	case starlark.String:
		return int64(len(v)), maxText, "bytes"
	case starlark.Bytes:
		return int64(len(v)), maxText, "bytes"
	case *starlark.List:
		return int64(v.Len()), maxItems, "items"
	case starlark.Tuple:
		return int64(v.Len()), maxItems, "items"
	}
	return 0, maxText, "bytes"
}

// checkAdd checks the size of x + y.
func checkAdd(x, y starlark.Value) error {
	a, limit, unit := extent(x)
	b, _, _ := extent(y)
	return checkSum(a, b, limit, unit)
}

// checkExtend checks the size of x after x += y, which for a list x takes any
// iterable y.
func checkExtend(x, y starlark.Value) error {
	if l, ok := x.(*starlark.List); ok {
		return checkSum(int64(l.Len()), int64(count(y)), maxItems, "items")
	}
	return checkAdd(x, y)
}

func checkSum(a, b, limit int64, unit string) error {
	if a+b > limit {
		return fmt.Errorf("adding %d %s to %d is too much; the limit is %d %s", b, unit, a, limit, unit)
	}
	return nil
}

// checkMultiply checks the size of x * y.
func checkMultiply(x, y starlark.Value) error {
	if err := checkRepeat(x, y); err != nil {
		return err
	}
	return checkRepeat(y, x)
}

// checkRepeat checks the size of seq * count.
func checkRepeat(seq, count starlark.Value) error {
	n, ok := count.(starlark.Int)
	if !ok || n.Sign() <= 0 {
		return nil
	}
	if seq, ok := seq.(starlark.Int); ok {
		if bits := seq.BigInt().BitLen() + n.BigInt().BitLen(); bits > maxBits {
			return fmt.Errorf("the product would have %d bits", bits)
		}
		return nil
	}
	size, limit, unit := extent(seq)
	if size == 0 {
		return nil
	}
	if k, ok := n.Int64(); !ok || k > limit/size {
		times := "that many"
		if ok {
			times = strconv.FormatInt(k, 10)
		}
		return fmt.Errorf("%d %s repeated %s times is too much; the limit is %d %s", size, unit, times, limit, unit)
	}
	return nil
}

// checkPercent checks the length of x % y where x is a format string.
func checkPercent(x, y starlark.Value) error {
	format, ok := x.(starlark.String)
	if !ok {
		return nil
	}
	s := textSize{n: int64(len(format))}
	add := func(v starlark.Value) error {
		if f, ok := v.(starlark.Float); ok { // %f writes 1e300 in full
			_, exp := math.Frexp(float64(f))
			s.n += int64(max(0, exp*3/10))
		}
		return s.add(v, nil)
	}
	if m, ok := y.(starlark.Mapping); ok && strings.Contains(string(format), "%(") {
		for rest := string(format); ; {
			var key string
			if _, rest, ok = strings.Cut(rest, "%("); !ok {
				return nil
			}
			if key, rest, ok = strings.Cut(rest, ")"); !ok {
				return nil
			}
			if v, found, _ := m.Get(starlark.String(key)); found {
				if err := add(v); err != nil {
					return err
				}
			}
		}
	}
	args, ok := y.(starlark.Tuple)
	if !ok {
		args = starlark.Tuple{y}
	}
	for _, v := range args {
		if err := add(v); err != nil {
			return err
		}
	}
	return nil
}

// count returns the number of items in v. For an iterable that does not know
// its length it stops counting just above maxItems. It returns -1 for a value
// that has no items.
func count(v starlark.Value) int {
	n := starlark.Len(v)
	if n >= 0 {
		return n
	}
	it := starlark.Iterate(v)
	if it == nil {
		return n
	}
	defer it.Done()
	var item starlark.Value
	for n = 0; n <= maxItems && it.Next(&item); n++ {
	}
	return n
}

func tooMany(n int) error {
	if n > maxItems {
		return fmt.Errorf("%d items are too many; the limit is %d", n, maxItems)
	}
	return nil
}

// checkItems is for functions that go through all of an argument in one step,
// which nothing can interrupt.
func checkItems(_ starlark.Value, args starlark.Tuple, kwargs []starlark.Tuple) error {
	for _, a := range args {
		if err := tooMany(count(a)); err != nil {
			return err
		}
	}
	for _, kv := range kwargs {
		if kv[0] == starlark.String("iterable") { // of sorted
			return tooMany(count(kv[1]))
		}
	}
	return nil
}

// checkZip counts the items in all the tuples that zip makes.
func checkZip(_ starlark.Value, args starlark.Tuple, _ []starlark.Tuple) error {
	rows := maxItems + 1
	for _, a := range args {
		rows = min(rows, count(a))
	}
	return tooMany(rows * len(args))
}

func checkListExtend(recv starlark.Value, args starlark.Tuple, _ []starlark.Tuple) error {
	if len(args) != 1 {
		return nil
	}
	return checkExtend(recv, args[0])
}

func checkJoin(recv starlark.Value, args starlark.Tuple, _ []starlark.Tuple) error {
	if len(args) != 1 {
		return nil
	}
	it := starlark.Iterate(args[0])
	if it == nil {
		return nil
	}
	defer it.Done()
	var s textSize
	var item starlark.Value
	for sep := 0; it.Next(&item); sep = starlark.Len(recv) {
		str, ok := item.(starlark.String)
		if !ok {
			return nil
		}
		if err := s.grow(sep + len(str)); err != nil {
			return err
		}
	}
	return nil
}

func checkReplace(recv starlark.Value, args starlark.Tuple, _ []starlark.Tuple) error {
	if len(args) < 2 {
		return nil
	}
	text, _ := starlark.AsString(recv)
	from, ok1 := starlark.AsString(args[0])
	to, ok2 := starlark.AsString(args[1])
	if !ok1 || !ok2 || len(to) <= len(from) {
		return nil
	}
	n := strings.Count(text, from)
	if len(args) > 2 {
		if most, err := starlark.AsInt32(args[2]); err == nil && most >= 0 {
			n = min(n, most)
		}
	}
	s := textSize{n: int64(len(text))}
	return s.grow(n * (len(to) - len(from)))
}

// checkSplit is for split, rsplit and splitlines. It ignores maxsplit, which
// matters only for a string of more than maxItems bytes.
func checkSplit(recv starlark.Value, args starlark.Tuple, _ []starlark.Tuple) error {
	text, _ := starlark.AsString(recv)
	if len(text) <= maxItems {
		return nil
	}
	if len(args) > 0 {
		if sep, ok := starlark.AsString(args[0]); ok && sep != "" {
			return tooMany(strings.Count(text, sep) + 1)
		}
	}
	words, space := 0, true
	for _, r := range text {
		was := space
		if space = unicode.IsSpace(r); was && !space {
			words++
		}
	}
	return tooMany(max(words, strings.Count(text, "\n")))
}

// checkFields checks the length of what str.format returns.
func checkFields(recv starlark.Value, args starlark.Tuple, kwargs []starlark.Tuple) error {
	rest, _ := starlark.AsString(recv)
	s := textSize{n: int64(len(rest))}
	for next := 0; ; {
		var field string
		var ok bool
		if _, rest, ok = strings.Cut(rest, "{"); !ok {
			return nil
		}
		if strings.HasPrefix(rest, "{") {
			rest = rest[1:]
			continue
		}
		if field, rest, ok = strings.Cut(rest, "}"); !ok {
			return nil
		}
		if i := strings.IndexAny(field, "!:"); i >= 0 {
			field = field[:i]
		}
		if field == "" {
			field = strconv.Itoa(next)
			next++
		}
		var arg starlark.Value
		if i, err := strconv.Atoi(field); err == nil {
			if i >= 0 && i < len(args) {
				arg = args[i]
			}
		} else {
			for _, kv := range kwargs {
				if kv[0] == starlark.String(field) {
					arg = kv[1]
					break
				}
			}
		}
		if arg == nil {
			return nil
		}
		if err := s.add(arg, nil); err != nil {
			return err
		}
	}
}

// checkInt checks the length of a number that int reads from a string.
func checkInt(_ starlark.Value, args starlark.Tuple, kwargs []starlark.Tuple) error {
	var x starlark.Value
	if len(args) > 0 {
		x = args[0]
	}
	for _, kv := range kwargs {
		if kv[0] == starlark.String("x") {
			x = kv[1]
		}
	}
	text, _ := starlark.AsString(x)
	return checkDigits(len(strings.TrimLeft(text, "+-")))
}

func checkDigits(n int) error {
	if n > maxDigits {
		return fmt.Errorf("a number of %d digits is too long to convert; the limit is %d digits", n, maxDigits)
	}
	return nil
}

// checkText is for functions that write their arguments as text.
func checkText(_ starlark.Value, args starlark.Tuple, kwargs []starlark.Tuple) error {
	var s textSize
	for _, kv := range kwargs {
		if kv[0] == starlark.String("sep") {
			s.n = int64(max(0, starlark.Len(kv[1]))) * int64(max(0, len(args)-1))
		}
	}
	return s.addAll(args)
}

// checkValue checks the length of v written as text.
func checkValue(v starlark.Value) error {
	return new(textSize).add(v, nil)
}

// brief shows a value of any kind for use in an error message.
func brief(v starlark.Value) string {
	if checkValue(v) != nil {
		return v.Type()
	}
	return truncate(v.String(), 100)
}

// textSize adds up the length of values written as text. It counts a little
// too few bytes rather than too many, and gives up at maxText.
type textSize struct {
	n     int64
	depth int
	json  bool // written by json.encode, not str
	// seen has the lengths of large lists and dicts, as a few of them that hold
	// each other many times over can stand for any amount of text. The length
	// of one in a cycle depends on where it is, so those are left out.
	seen   map[starlark.Value]int64
	cycles int
}

func (s *textSize) grow(n int) error {
	if s.n += int64(n); s.n > maxText {
		return errText
	}
	return nil
}

func (s *textSize) addAll(vs starlark.Tuple) error {
	for _, v := range vs {
		if err := s.add(v, nil); err != nil {
			return err
		}
	}
	return nil
}

// add counts v. path holds the lists and dicts that v is in.
func (s *textSize) add(v starlark.Value, path []starlark.Value) error {
	switch v := v.(type) {
	case starlark.String:
		return s.grow(len(v))
	case starlark.Bytes:
		return s.grow(len(v))
	case starlark.Int:
		n := digits(v)
		if err := checkDigits(n); err != nil {
			return err
		}
		return s.grow(n)
	case *regex:
		return s.grow(len(v.re.String()))
	case *starlark.List, *starlark.Dict:
		if n, ok := s.seen[v]; ok {
			return s.grow(int(n))
		}
		if slices.Contains(path, v) {
			s.cycles++
			return s.grow(len("..."))
		}
		path = append(path, v)
	case *starlarkstruct.Struct:
		path = nil // its String method knows nothing of the path so far
	case starlark.Iterable:
		if v.Type() == "range" && !s.json {
			return s.grow(len("range(0)"))
		}
	default:
		return s.grow(1)
	}

	start, cycles := s.n, s.cycles
	if s.depth++; s.depth > maxDepth {
		return errDepth
	}
	if err := s.grow(len("[]")); err != nil {
		return err
	}
	switch v := v.(type) {
	case *starlark.Dict:
		for key, x := range v.Entries() {
			if err := s.add(key, path); err != nil {
				return err
			}
			if err := s.add(x, path); err != nil {
				return err
			}
		}
	case *starlarkstruct.Struct:
		for i := range v.Len() {
			name, x := v.AttrAt(i)
			if err := s.grow(len(name)); err != nil {
				return err
			}
			if err := s.add(x, path); err != nil {
				return err
			}
		}
	case starlark.Iterable:
		for x := range starlark.Elements(v) {
			if err := s.add(x, path); err != nil {
				return err
			}
		}
	}
	s.depth--
	if n := s.n - start; n > 1000 && s.cycles == cycles {
		switch v.(type) {
		case *starlark.List, *starlark.Dict:
			if s.seen == nil {
				s.seen = map[starlark.Value]int64{}
			}
			s.seen[v] = n
		}
	}
	return nil
}

// digits returns the number of decimal digits in n, or slightly fewer.
func digits(n starlark.Int) int {
	var size int
	if i, ok := n.Int64(); ok {
		size = bits.Len64(uint64(max(i, -i)))
	} else {
		size = n.BigInt().BitLen()
	}
	return (size-1)*3/10 + 1
}

func checkEncode(_ starlark.Value, args starlark.Tuple, _ []starlark.Tuple) error {
	s := textSize{json: true}
	return s.addAll(args)
}

func checkDecode(_ starlark.Value, args starlark.Tuple, _ []starlark.Tuple) error {
	if len(args) == 0 {
		return nil
	}
	text, _ := starlark.AsString(args[0])
	if len(text) > maxJSON {
		return fmt.Errorf("%d bytes are too many; the limit is %d", len(text), maxJSON)
	}
	depth, _, _, digits := jsonLayout(text)
	if depth > maxDepth {
		return errDepth
	}
	return checkDigits(digits)
}

// checkIndent checks the length of what json.indent returns.
func checkIndent(_ starlark.Value, args starlark.Tuple, kwargs []starlark.Tuple) error {
	if len(args) == 0 {
		return nil
	}
	text, _ := starlark.AsString(args[0])
	prefix, indent := 0, 1
	for _, kv := range kwargs {
		switch kv[0] {
		case starlark.String("prefix"):
			prefix = starlark.Len(kv[1])
		case starlark.String("indent"):
			indent = starlark.Len(kv[1])
		}
	}
	_, lines, levels, _ := jsonLayout(text)
	// in floating point, as the products may be beyond any integer
	size := float64(len(text)) + float64(lines)*float64(1+prefix) + float64(levels)*float64(indent)
	if size > maxText {
		return errText
	}
	return nil
}

// jsonLayout returns how deeply JSON text is nested and, for when it is
// indented, the number of line breaks and the sum of the levels of all lines.
// digits is the length of the longest run of digits outside strings.
func jsonLayout(text string) (depth, lines, levels, digits int) {
	level, run := 0, 0
	for i := 0; i < len(text); i++ {
		if '0' <= text[i] && text[i] <= '9' {
			run++
			digits = max(digits, run)
			continue
		}
		run = 0
		switch text[i] {
		case '"':
			for i++; i < len(text) && text[i] != '"'; i++ {
				if text[i] == '\\' {
					i++
				}
			}
			continue
		case '[', '{':
			level++
			depth = max(depth, level)
		case ']', '}':
			level--
		case ',':
		default:
			continue
		}
		lines++
		levels += level
	}
	return depth, lines, levels, digits
}
