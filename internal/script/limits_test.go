package script

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// result runs one input at the prompt and returns what it showed.
func (h *harness) result(src string) (value, errText string) {
	h.Prompt(src, "")
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, l := range h.out {
		switch l.Kind {
		case Result, Print:
			value += l.Text
		case Error:
			errText += l.Text
		}
	}
	h.out = nil
	return value, errText
}

// TestExpectBoundaries splits a stream at every point, and into single
// bytes, in front of patterns of several bytes.
func TestExpectBoundaries(t *testing.T) {
	const stream = "ab\x00\xffaab\u20ac\r\nOK\r\nabc>"
	feeds := [][]string{strings.Split(stream, "")}
	var single []string
	for i := range len(stream) {
		single = append(single, stream[i:i+1])
		feeds = append(feeds, []string{stream[:i], stream[i:]})
	}
	feeds = append(feeds, single)
	for i, feed := range feeds {
		h := newHarness()
		h.dev.reply["go"] = feed
		err := h.Run("t", `
term.send("go")
m = term.expect(b"\xffaab\xe2\x82")
print(hex(m.before), hex(m.match))
print(repr(term.read_line()))
m = term.expect([">", "bc", "OK\r\nab", term.regex("b+")])
print(m.index, repr(m.before), repr(m.match))
print([term.read(max=1, timeout=1), term.read(max=1, timeout=1), term.read(timeout=0)])
`, "")
		want := "61 62 00 FF 61 61 62 E2 82\n" + `"\xac"` + "\n" + `2 "" "OK\r\nab"` + "\n" + `[b"c", b">", b""]`
		if got := h.text(Print); err != nil || got != want {
			t.Errorf("feed %d: %v\n got %s\nwant %s", i, err, got, want)
		}
	}
}

// TestExpectEarliest has the pattern listed last arrive first, in one piece
// with the others.
func TestExpectEarliest(t *testing.T) {
	h := newHarness()
	h.dev.reply["go"] = []string{"one two three"}
	if got, e := h.result(`term.send("go"); print([term.expect(["three", term.regex("t\\w+"), "one"]).index for _ in range(3)])`); got != "[2, 1, 0]" {
		t.Errorf("got %s %s", got, e)
	}
}

// TestExpectAcrossTrim finds a pattern that arrives in pieces while the
// buffer is full and being trimmed.
func TestExpectAcrossTrim(t *testing.T) {
	for _, short := range []int{0, 1, 2, 3, 4, 5} {
		h := newHarness()
		h.dev.reply["go"] = []string{strings.Repeat("x", inputCap-short), "ab", "cd", "e"}
		got, e := h.result(`term.send("go"); m = term.expect("abcd", timeout=5); print(m.match, m.before.strip("x") == "", repr(term.read(max=1)))`)
		if got != `abcd True b"e"` {
			t.Errorf("%d short of full: %s %s", short, got, e)
		}
	}
	h := newHarness()
	h.dev.reply["go"] = []string{strings.Repeat("x", 2*inputCap), "\r\nnext\r\n"}
	if got, e := h.result(`term.send("go"); print(len(term.read_line(timeout=5)), term.read_line(timeout=1))`); got != fmt.Sprint(inputCap-8, " next") {
		t.Errorf("long line: %s %s", got, e)
	}
}

func TestTimeoutValues(t *testing.T) {
	for arg, want := range map[string]string{
		"0":            "None",
		"0.01":         "None",
		"-1":           "not a valid number of seconds",
		`float("nan")`: "not a valid number of seconds",
		`"5"`:          "got string, want a number of seconds",
		"[1]":          "got list, want a number of seconds",
		"True":         "got bool, want a number of seconds",
	} {
		h := newHarness()
		got, e := h.result(`print(term.expect("x", timeout=` + arg + `))`)
		if !strings.Contains(got+e, want) {
			t.Errorf("timeout=%s: %s %s", arg, got, e)
		}
	}
	for _, arg := range []string{"None", "1e300", `float("inf")`, "10000000000000000000000"} { // for ever
		h := newHarness()
		h.dev.reply["go"] = []string{"x"}
		if got, e := h.result(`term.send("go"); print(term.expect("x", timeout=` + arg + `).match)`); got != "x" {
			t.Errorf("timeout=%s: %s %s", arg, got, e)
		}
	}
}

// floodDevice sends without end, faster than anyone can look at it.
type floodDevice struct{ *fakeDevice }

type floodReader struct{ data []byte }

func (d floodDevice) NewReader() Reader {
	return &floodReader{[]byte(strings.Repeat("noise\r\n", 5000))}
}

func (r *floodReader) Read(p []byte, _ time.Duration) (int, error) {
	time.Sleep(100 * time.Microsecond)
	return copy(p, r.data), nil
}
func (r *floodReader) Flush() {}
func (r *floodReader) Close() {}

// TestTimeoutDuringFlood checks that a wait ends though data never does.
func TestTimeoutDuringFlood(t *testing.T) {
	for _, src := range []string{
		`term.expect("never", timeout=0.2)`,
		`term.expect(term.regex("n[a-z]+ver"), timeout=0.2)`,
		`term.expect("never", timeout=0)`,
		`term.read(timeout=0.2, max=1048576)`,
	} {
		h := newHarness()
		h.Runner = NewRunner(floodDevice{h.dev}, nil)
		timer := time.AfterFunc(ceiling, h.Stop)
		err := h.Run("t", src, "")
		timer.Stop()
		if err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
}

// TestHugeValues makes values that would take the memory of the machine.
// None of this may take long, let alone end the program.
func TestHugeValues(t *testing.T) {
	const number = "n = 7\nfor _ in range(20):\n    n *= n\n" // 900 thousand digits
	for _, src := range []string{
		`[0] * 1000000000`,
		`1000000000 * [0]`,
		`(1, 2) * 900000000`,
		`"x" * 1000000000`,
		`b"xy" * 500000000`,
		`y = [0]; y *= 1000000000`,
		"def f():\n    z = 'x'\n    z *= 1000000000\nf()\n",
		`[len("ab" * n) for n in [1000000000]]`,
		`{"a": [0] * 1000000000}`,
		`print("x" * 1000000000)`,
		`list(range(1000000000))`,
		`sorted(range(1000000000))`,
		`max(range(1000000000000))`,
		`tuple(range(1000000000))`,
		`set(range(1000000000))`,
		`list(enumerate(range(1000000000)))`,
		"s = 'x'\nwhile True:\n    s = s + s\n",
		"s = b'x'\nwhile True:\n    s += s\n",
		"l = [0]\nwhile True:\n    l = l + l\n",
		"l = [0]\nwhile True:\n    l += l\n",
		"l = [0]\nwhile True:\n    l.extend(l)\n",
		"t = (0,)\nwhile True:\n    t += t\n",
		"d = {'k': 'x'}\nwhile True:\n    d['k'] += d['k']\n",
		`l = ["x"]; l[0] *= 1000000000`,
		`s = struct(a=[0]); s.a *= 1000000000`,
		`l = []; l += range(1000000000)`,
		`[].extend(range(1000000000))`,
		`set([1]).union(range(1000000000))`,
		`print(*range(1000000000))`,
		`sorted(iterable=range(1000000000))`,
		`zip(*[range(10000000)] * 100)`,
		`list(("x" * 20000000).elems())`,
		`list(("x" * 20000000).codepoints())`,
		`",".join(["x" * 1000000] * 1000)`,
		`("x" * 1000000).join(["a"] * 1000)`,
		`"%s" * 1000 % (("x" * 1000000,) * 1000)`,
		`"%(a)s" * 1000 % {"a": "x" * 1000000}`,
		`"%f" * 1000000 % ((1e300,) * 1000000)`,
		`s = "%(a)s" * 1000; s %= {"a": "x" * 1000000}`,
		`("{}" * 1000).format(*["x" * 1000000] * 1000)`,
		`("{0}" * 1000).format("x" * 1000000)`,
		`("{a!r}" * 1000).format(a="x" * 1000000)`,
		`("x" * 1000000).replace("x", "y" * 1000)`,
		`("x" * 1000000).replace("", "y" * 1000)`,
		`getattr("x" * 1000000, "replace")("x", "y" * 1000)`,
		`("a," * 20000000).split(",")`,
		`("a " * 20000000).split()`,
		`("\n" * 20000000).splitlines()`,
		`str(["x" * 1000000] * 1000)`,
		`print(*["x" * 1000000] * 1000)`,
		`print(sep="x" * 1000000, *[1] * 1000)`,
		`json.encode(range(1000000000))`,
		`json.encode(["x" * 1000000] * 1000)`,
		`json.encode_indent([1] * 1000, indent="x" * 1000000)`,
		`json.indent("[" * 9000 + "]" * 9000, indent="  ")`,
		`json.decode("[" * 5000000)`,
		`json.decode("[" + "{}," * 10000000 + "{}]")`,
		`int("9" * 1000000)`,
		`int("-" + "1" * 1000000, 2)`,
		`int(base=36, x="z" * 1000000)`,
		`json.decode("[1, " + "9" * 1000000 + "]")`,
		`int("9" * 100000) * int("9" * 100000)`, // too long to show
		number + `str(n)`,
		number + `repr([n])`,
		number + `print(n)`,
		number + `fail(n)`,
		number + `"%d" % n`,
		number + `"%x" % n`,
		number + `"%(n)s" % {"n": n}`,
		number + `"{}".format(n)`,
		number + `json.encode(n)`,
		number + `term.log(n)`,
		number + `"x" * n`,
	} {
		h := newHarness()
		start := time.Now()
		got, e := h.result(src)
		if got != "" || !strings.Contains(e, "limit is") {
			t.Errorf("%s: %.60q %q", src, got, e)
		}
		if took := time.Since(start); took > ceiling {
			t.Errorf("%s: took %v", src, took)
		}
	}
	// numbers that grow by squaring
	h := newHarness()
	if _, e := h.result("n = 3\nfor i in range(100):\n    n = n * n\n"); !strings.Contains(e, "bits") {
		t.Errorf("squaring: %q", e)
	}
}

// TestMultiply checks that guarding multiplication has not changed it.
func TestMultiply(t *testing.T) {
	for src, want := range map[string]string{
		`2 * 3 + 4 * 5`:               "26",
		`2 * (3 + 4) * 5`:             "70",
		`-2 * 3.5`:                    "-7.0",
		`"ab" * 3`:                    `"ababab"`,
		`3 * "ab"`:                    `"ababab"`,
		`[1] * 2 * 2`:                 "[1, 1, 1, 1]",
		`"x" * -5`:                    `""`,
		`"" * 1000000000`:             `""`,
		`[] * 1000000000`:             "[]",
		`(1, 2) * 0`:                  "()",
		`100000000000 * 100000000000`: "10000000000000000000000",
		`[a * b for a in [1, 2] for b in [3 * 4]]`: "[12, 24]",
		`(lambda a, b=2*3: a * b)(7)`:              "42",
		`{2 * 2: 3 * 3}[2 * 2]`:                    "9",
		`1 * 2 if 3 * 0 else 4 * 5`:                "20",
		`print(*[1 * 1, 2])`:                       "1 2",
		`"%d" % (2 * 3)`:                           `"6"`,
		`list([3, 1]) + sorted([2, 1])`:            "[3, 1, 1, 2]",
		`sorted([1, 2], key=lambda n: -1 * n)`:     "[2, 1]",
		`max(1, 2) * len(list(range(3)))`:          "6",
	} {
		h := newHarness()
		if got, e := h.result(src); got != want {
			t.Errorf("%s: %s %s", src, got, e)
		}
	}
	h := newHarness()
	got, e := h.result("x = 3\nx *= 4\nl = [5]\nl[0] *= 6\ndef f(n):\n    n *= 2\n    return n\nprint(x, l, f(7))\n")
	if got != "12 [30] 14" {
		t.Errorf("assignments: %s %s", got, e)
	}
	h.Run("a.star", "x = 1\ny = x + 1 * {}\n", "")
	if l := h.out[0]; l.Line != 2 || !strings.HasSuffix(l.Text, "Error: unknown binary op: int * dict") {
		t.Errorf("a wrong type at line %d: %s", l.Line, l.Text)
	}
}

// TestNestedValues writes values that hold others many times over, or are
// nested very deeply, as text.
func TestNestedValues(t *testing.T) {
	for _, value := range []string{
		"v = [0]\nfor _ in range(60):\n    v = [v, v]\n",
		"v = [0]\nfor _ in range(100000):\n    v = [v]\n",
		"v = []\nv.append(struct(v=v))\n",
	} {
		h := newHarness()
		h.Prompt(value, "")
		for _, use := range []string{`str(v)`, `repr({1: v})`, `print(v)`, `fail(v)`, `"%s" % v`, `"{}".format(v)`, `json.encode(v)`, `term.log(v)`, `v`} {
			start := time.Now()
			got, e := h.result(use)
			if got != "" || !strings.Contains(e, "limit is") {
				t.Errorf("%s%s: %.60q %.200q", value, use, got, e)
			}
			if took := time.Since(start); took > ceiling {
				t.Errorf("%s%s: took %v", value, use, took)
			}
		}
		if _, e := h.result(`term.send_bytes([v])`); !strings.Contains(e, "item 0 is list") {
			t.Errorf("in an error message: %.200q", e)
		}
	}
}

// TestGuarded checks that the guards change nothing for ordinary sizes.
func TestGuarded(t *testing.T) {
	for src, want := range map[string]string{
		`1 + 2.5`:                                            "3.5",
		`"ab" + "c" + "d"`:                                   `"abcd"`,
		`b"ab" + b"c"`:                                       `b"abc"`,
		`[1] + [2, 3]`:                                       "[1, 2, 3]",
		`(1,) + (2,)`:                                        "(1, 2)",
		`(struct(a=1) + struct(b=2)).b`:                      "2",
		`7 % 4`:                                              "3",
		`"%s %d %% %r" % ("a", 5, "b")`:                      `"a 5 % \"b\""`,
		`"%(a)s-%(a)s" % {"a": [1]}`:                         `"[1]-[1]"`,
		`"{} {}".format(1, "b")`:                             `"1 b"`,
		`"{1}{0}{{}}{k}".format(1, 2, k=3)`:                  `"21{}3"`,
		`"-".join(["a", "b"])`:                               `"a-b"`,
		`"-".join(["a", "b"]).replace("-", "+++")`:           `"a+++b"`,
		`"aaa".replace("a", "bc", 2)`:                        `"bcbca"`,
		`"a b".split() + "c,d".split(",")`:                   `["a", "b", "c", "d"]`,
		`getattr("a b", "split")()`:                          `["a", "b"]`,
		`getattr("a", "nope", 5)`:                            "5",
		`"a".join`:                                           "<built-in method join of string value>",
		`(lambda *a: len(a))(*range(5))`:                     "5",
		`zip([1, 2], "ab".elems())`:                          `[(1, "a"), (2, "b")]`,
		`sorted(set([3]).union([1, 2]))`:                     "[1, 2, 3]",
		`json.decode(json.encode({"a": [1, "]"]}))`:          `{"a": [1, "]"]}`,
		`json.encode_indent([1], prefix="p", indent="  ")`:   `"[\np  1\np]"`,
		`len("x" * 30000000 + "x" * 30000000)`:               "60000000",
		`len([0] * 4000000 + [0] * 4000000)`:                 "8000000",
		`len(str([0] * 10000000))`:                           "30000000",
		`len(",".join(["x" * 1000] * 50000))`:                "50049999",
		`int("-42") + int("ff", 16) + int(x="0b11", base=0)`: "216",
		`int(7.9) + int(True)`:                               "8",
		`len(str(int("-" + "9" * 100000)))`:                  "100001",
		`json.decode("9" * 100000) == int("9" * 100000)`:     "True",
		`len(json.decode(json.encode("9" * 200000)))`:        "200000",
		`float("9" * 200 + "." + "9" * 200000)`:              "1e+200",
	} {
		h := newHarness()
		if got, e := h.result(src); got != want {
			t.Errorf("%s: %.200s %.200s", src, got, e)
		}
	}
	for src, want := range map[string]string{
		"l = [1]\nm = l\nl += (2,)\nl += 'ab'.elems()\nprint(m)\n":                                   `[1, 2, "a", "b"]`,
		"l = [1]\nm = l\nl = l + [2]\nprint(m, l)\n":                                                 "[1] [1, 2]",
		"l = []\nl.append(l)\nprint(l)\n":                                                            "[[...]]",
		"def f():\n    print('once')\n    return 0\nl = [[1]]\nm = l[0]\nl[f()] += [2]\nprint(m)\n":  "once[1, 2]",
		"d = {'a': 'x%d'}\nif d:\n    d['a'] += 'y'\n    d['a'] %= 5\n    (d['a']) *= 2\nprint(d)\n": `{"a": "x5yx5y"}`,
		"def f(d):\n    for k in d.keys():\n        d[k] += d[k]\n    return d\nprint(f({1: 2}))\n":  "{1: 4}",
		"l = [1, [2]]\nl[1][0] += l[0]\nl[-1] += [l[0]]\nprint(l)\n":                                 "[1, [3, 1]]",
		"d = {}\nd.update([(1, 2)])\nd.update(a=3)\nprint(d)\n":                                      `{1: 2, "a": 3}`,
	} {
		h := newHarness()
		if got, e := h.result(src); got != want {
			t.Errorf("%s\n%s %s", src, got, e)
		}
	}
	for src, want := range map[string]string{
		"x = 1\n'a' + 1\n":            "Error: unknown binary op: string + int",
		"x = {}\nx[5] += 1\n":         "Error: key 5 not in dict",
		"x = 'a'\nx += 1\n":           "Error: unknown binary op: string + int",
		"x = struct(a=1)\nx.a += 1\n": "Error: can't assign to .a field of struct",
		"x = {}\nx.join('')\n":        "Error: dict has no .join field or method",
		"x = 1\nprint(*x)\n":          "Error: argument after * must be iterable, not int",
		"x = 1\nx.update = 2\n":       "Error: can't assign to .update field of int",
		"x = 'a' * 40000000\nx + x\n": "Error: adding 40000000 bytes to 40000000 is too much; the limit is 67108864 bytes",
		"x = ['ab']\n'cd'.join(1)\n":  "Error in join: for parameter 1: got int, want iterable",
	} {
		h := newHarness()
		h.Run("a.star", src, "")
		if l := h.out[0]; l.Line != 2 || !strings.HasSuffix(l.Text, want) {
			t.Errorf("%s: at line %d: %s", src, l.Line, l.Text)
		}
	}
}

// TestMemoryWatchdog stops scripts whose every step is within the limits.
func TestMemoryWatchdog(t *testing.T) {
	old := maxMemory
	maxMemory = 40 << 20
	defer func() { maxMemory = old }()
	// 16 MB at a time
	h := newHarness()
	err := h.Run("t.star", "l = []\nfor i in range(1000):\n    print(i)\n    l.append([0] * 1000000)\n", "")
	if err == nil || !strings.Contains(err.Error(), "more than 40 MB of memory") {
		t.Errorf("large steps: %v", err)
	}
	if n := strings.Count(h.text(Print), "\n"); n > 20 {
		t.Errorf("stopped after %d large steps", n)
	}
	// a little at a time
	for _, src := range []string{
		"l = []\nwhile True:\n    l.append('item')\n",
		"l = []\nwhile True:\n    l += ['item']\n",
		"d = {}\nn = 0\nwhile True:\n    n += 1\n    d[n] = str(n)\n",
		"d = {}\ndef f(n):\n    d[n] = str(n)\n    return n\nmax(range(10000000), key=f)\n",
	} {
		h := newHarness()
		timer := time.AfterFunc(90*time.Second, h.Stop)
		err := h.Run("t.star", src, "")
		timer.Stop()
		if err == nil || !strings.Contains(err.Error(), "more than 40 MB of memory") {
			t.Errorf("%s\n%v", src, err)
		}
		if l := h.out[0]; l.Kind != Error || l.Line == 0 {
			t.Errorf("reported %+v", l)
		}
	}
	// garbage does not count
	h = newHarness()
	if err := h.Run("t.star", "for i in range(300):\n    s = 'x' * 2000000\n", ""); err != nil {
		t.Error(err)
	}
}

// TestStopAndRunAgain stops a busy script and starts the next at once, over
// and over.
func TestStopAndRunAgain(t *testing.T) {
	h := newHarness()
	for i := range 50 {
		done := make(chan error, 1)
		go func() { done <- h.Run("t", "while True: print('x' * 100)", "") }()
		for !h.Running() {
			time.Sleep(time.Millisecond)
		}
		h.Stop()
		for { // until the first has gone, the second is refused
			err := h.Run("t", "x = 1", "")
			if err == nil {
				break
			}
			if err != ErrBusy {
				t.Fatalf("round %d: %v", i, err)
			}
		}
		if err := <-done; err != ErrStopped {
			t.Fatalf("round %d: the first ended with %v", i, err)
		}
	}
	h.Stop() // with nothing running
}

// TestTwoRunners runs scripts on two sessions at once.
func TestTwoRunners(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := newHarness()
			for range 20 {
				err := h.Run("t", fmt.Sprintf("term.send('AT\\r')\nx = %d\nprint(term.expect('OK').match, x * 2)\nhelp(term.send)\n", i), "")
				if got := h.text(Print); err != nil || !strings.HasPrefix(got, fmt.Sprintf("OK %d\n", 2*i)) {
					t.Errorf("%v, %q", err, got)
				}
			}
		}()
	}
	wg.Wait()
}

// TestSandbox looks for ways to the rest of the system.
func TestSandbox(t *testing.T) {
	for _, name := range []string{"open", "exec", "eval", "compile", "__import__", "input", "globals", "os", "sys", "io", "file", "socket", "subprocess", "getenv", "exit", "quit"} {
		h := newHarness()
		if err := h.Run("t", "print("+name+")", ""); err == nil {
			t.Errorf("%s exists", name)
		}
	}
	h := newHarness()
	for _, src := range []string{`load("a.star", "b")`, `import os`, `print.__globals__`, `term.dev`, `term.send.__self__`, `struct(x=1).__class__`} {
		if err := h.Run("t", src, ""); err == nil {
			t.Errorf("%s works", src)
		}
	}
	// modules cannot be changed under another script's feet
	if err := h.Run("t", "term.send = 1", ""); err == nil {
		t.Error("term.send was replaced")
	}
}
