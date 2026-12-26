package script

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	slmath "go.starlark.net/lib/math"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

// MethodDoc describes one function that scripts can call.
type MethodDoc struct {
	Name      string // full name, such as "term.send" or "hex"
	Signature string // with parameters and defaults, such as "term.dtr(on)"
	Doc       string // one line
}

// Methods lists the term methods, the time functions and the helpers, in the
// order help() shows them.
func Methods() []MethodDoc {
	var docs []MethodDoc
	for _, e := range entries() {
		docs = append(docs, e.MethodDoc)
	}
	return docs
}

// builtin implements a script function. args holds the call's arguments.
type builtin func(x *run, args callArgs) (starlark.Value, error)

// entry is a row of the function table.
type entry struct {
	MethodDoc
	fn builtin
}

// entries is the one table from which the script environment, help() and
// Methods are made. It is a function rather than a variable because help
// itself refers to it.
func entries() []entry {
	e := func(name, params, doc string, fn builtin) entry {
		return entry{MethodDoc{name, name + "(" + params + ")", doc}, fn}
	}
	return []entry{
		e("term.send", "data", "Send a string (as UTF-8) or bytes exactly as given.", termSend),
		e("term.send_line", `text, end="\r"`, "Send text followed by a line end.", termSendLine),
		e("term.send_bytes", "b", "Send bytes, or a list of integers 0-255.", termSendBytes),
		e("term.expect", "pattern, timeout=10", "Wait for a string, bytes, regex or any of a list; returns .index .match .before .groups, or None on timeout. With timeout=None it waits for ever.", termExpect),
		e("term.regex", "pattern", "Make a regular expression (RE2 syntax) for expect; it matches as soon as it can, so end it with a terminator. For bytes above 7F use b\"...\" in expect instead.", termRegex),
		e("term.read", "timeout=1, max=4096", "Collect and return bytes until the timeout passes or max (at most 1048576) have arrived; timeout=0 takes only what is waiting.", termRead),
		e("term.read_line", "timeout=10", "Return the next line without its line end (CR, LF or CR LF), or None on timeout.", termReadLine),
		e("term.flush", "", "Discard received data that has not been read.", termFlush),
		e("term.sleep", "seconds", "Pause the script.", doSleep),
		e("term.dtr", "on", "Raise (True) or lower (False) DTR.", termDTR),
		e("term.rts", "on", "Raise (True) or lower (False) RTS.", termRTS),
		e("term.send_break", "ms=250", "Hold a break condition for 1 to 60000 milliseconds; returns when it ends.", termSendBreak),
		e("term.signals", "", "Return the input lines as .cts .dsr .dcd .ri, each True or False.", termSignals),
		e("term.set_baud", "n", "Change the baud rate of a serial session, connected or not.", termSetBaud),
		e("term.connect", "", "Open the connection, unless it is open, and wait up to 15 seconds until it is up.", termConnect),
		e("term.disconnect", "", "Close the connection once what was sent before has gone out.", termDisconnect),
		e("term.connected", "", "Return True if the session is connected.", termConnected),
		e("term.screen_text", "", "Return the text on the screen, a line for each row.", termScreenText),
		e("term.log", "text", "Print a note in the script console, dimmer than what print shows; it does not go to the log file.", termLog),
		e("term.send_file", `path, protocol="xmodem"`, "Send a file; a relative path starts at the script's folder. The protocols are xmodem, xmodem-crc, xmodem-1k, ymodem and zmodem.", termSendFile),
		e("term.receive_file", `path, protocol="xmodem"`, "Receive a file, or with ymodem and zmodem several into a folder; returns a list of the paths written, which differ from path if that file exists already.", termReceiveFile),

		e("time.now", "", "Seconds since 1970, with a fraction.", timeNow),
		e("time.monotonic", "", "Seconds on a clock that never jumps, for measuring elapsed time.", timeMonotonic),
		e("time.sleep", "seconds", "Pause the script.", doSleep),
		e("time.strftime", `format="%Y-%m-%d %H:%M:%S", seconds=None`, "Format local time (now, or seconds since 1970); %f is microseconds.", timeStrftime),

		e("hex", "data", `Show data as hex: hex("A\r") is "41 0D". As for the checksums, data is a string, bytes or a list of integers.`, doHex),
		e("unhex", "text", `Turn hex text into bytes: unhex("1b 5b").`, doUnhex),
		e("crc16", "data, poly=0x1021, init=0", "16-bit CRC, high bit first; the defaults are the XMODEM CRC.", doCRC16),
		e("crc32", "data", "CRC-32 as used by ZIP and Ethernet.", doCRC32),
		e("checksum", "data", "Sum of all bytes, modulo 256.", doChecksum),
		e("help", "item=None", "Describe everything, one module such as term, or one function.", doHelp),
	}
}

// predeclared builds the names a script starts with, afresh so that nothing
// is shared between runs.
func predeclared() starlark.StringDict {
	env := starlark.StringDict{
		"math":   slmath.Module,
		"struct": starlark.NewBuiltin("struct", starlarkstruct.Make),
	}
	for _, e := range entries() {
		fn := e.fn
		b := starlark.NewBuiltin(e.Name, func(t *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			x := t.Local(runKey).(*run)
			if x.ctx.Err() != nil {
				return nil, ErrStopped
			}
			return fn(x, callArgs{b.Name(), args, kwargs})
		})
		mod, name, ok := strings.Cut(e.Name, ".")
		if !ok {
			env[e.Name] = b
			continue
		}
		m, _ := env[mod].(*starlarkstruct.Module)
		if m == nil {
			m = &starlarkstruct.Module{Name: mod, Members: starlark.StringDict{}}
			env[mod] = m
		}
		m.Members[name] = b
	}
	addGuards(env)
	return env
}

// callArgs are the arguments of one call.
type callArgs struct {
	fn     string
	args   starlark.Tuple
	kwargs []starlark.Tuple
}

// unpack stores arguments through name, pointer pairs; a name ending in "?"
// is optional.
func (a callArgs) unpack(pairs ...any) error {
	return starlark.UnpackArgs(a.fn, a.args, a.kwargs, pairs...)
}

// maxWait stands in for any longer wait, keeping clear of overflow.
const maxWait = 10 * 365 * 24 * time.Hour

// seconds is a duration argument given as a number of seconds.
type seconds time.Duration

// Unpack implements starlark.Unpacker.
func (s *seconds) Unpack(v starlark.Value) error {
	f, ok := starlark.AsFloat(v)
	switch {
	case !ok:
		return fmt.Errorf("got %s, want a number of seconds", v.Type())
	case math.IsNaN(f) || f < 0:
		return fmt.Errorf("%v is not a valid number of seconds", v)
	case f >= maxWait.Seconds():
		*s = seconds(maxWait)
	default:
		*s = seconds(f * float64(time.Second))
	}
	return nil
}

// timeout is a seconds argument that may also be None, for no limit.
type timeout struct {
	d     time.Duration
	never bool
}

// Unpack implements starlark.Unpacker.
func (t *timeout) Unpack(v starlark.Value) error {
	if v == starlark.None {
		*t = timeout{never: true}
		return nil
	}
	var s seconds
	err := s.Unpack(v)
	*t = timeout{d: time.Duration(s)}
	return err
}

func (t timeout) deadline() deadline {
	return deadline{at: time.Now().Add(t.d), never: t.never}
}

// onOff is a line state: a bool, or 0 or 1. Other values are refused, since
// "off" would otherwise count as true.
type onOff bool

// Unpack implements starlark.Unpacker.
func (o *onOff) Unpack(v starlark.Value) error {
	switch v := v.(type) {
	case starlark.Bool:
		*o = onOff(v)
		return nil
	case starlark.Int:
		if n, ok := v.Int64(); ok && (n == 0 || n == 1) {
			*o = n == 1
			return nil
		}
	}
	return fmt.Errorf("got %s, want True or False", brief(v))
}

// text is a string or bytes argument, held as raw bytes.
type text []byte

// Unpack implements starlark.Unpacker.
func (t *text) Unpack(v starlark.Value) error {
	switch v := v.(type) {
	case starlark.String:
		*t = text(v)
	case starlark.Bytes:
		*t = text(v)
	default:
		return fmt.Errorf("got %s, want string or bytes", v.Type())
	}
	return nil
}

// octets is a bytes argument that may be given as a list of integers.
type octets []byte

// Unpack implements starlark.Unpacker.
func (o *octets) Unpack(v starlark.Value) error {
	if b, ok := v.(starlark.Bytes); ok {
		*o = octets(b)
		return nil
	}
	seq, ok := v.(starlark.Iterable)
	if !ok {
		return fmt.Errorf("got %s, want bytes or a list of integers", v.Type())
	}
	it := seq.Iterate()
	defer it.Done()
	*o = octets{}
	var item starlark.Value
	for i := 0; it.Next(&item); i++ {
		n, err := starlark.AsInt32(item)
		if err != nil || n < 0 || n > 255 {
			return fmt.Errorf("item %d is %s, want an integer from 0 to 255", i, brief(item))
		}
		*o = append(*o, byte(n))
	}
	return nil
}

// regex is a compiled regular expression made by term.regex.
type regex struct{ re *regexp.Regexp }

func (r *regex) String() string        { return "term.regex(" + syntax.Quote(r.re.String(), false) + ")" }
func (r *regex) Type() string          { return "regex" }
func (r *regex) Freeze()               {}
func (r *regex) Truth() starlark.Bool  { return true }
func (r *regex) Hash() (uint32, error) { return starlark.String(r.re.String()).Hash() }

// newStruct makes a struct(...) value.
func newStruct(fields starlark.StringDict) starlark.Value {
	return starlarkstruct.FromStringDict(starlarkstruct.Default, fields)
}

func termSend(x *run, args callArgs) (starlark.Value, error) {
	var data text
	if err := args.unpack("data", &data); err != nil {
		return nil, err
	}
	return starlark.None, x.dev.Send(data)
}

func termSendLine(x *run, args callArgs) (starlark.Value, error) {
	var line text
	end := text("\r")
	if err := args.unpack("text", &line, "end?", &end); err != nil {
		return nil, err
	}
	b := make([]byte, 0, len(line)+len(end))
	return starlark.None, x.dev.Send(append(append(b, line...), end...))
}

func termSendBytes(x *run, args callArgs) (starlark.Value, error) {
	var b octets
	if err := args.unpack("b", &b); err != nil {
		return nil, err
	}
	return starlark.None, x.dev.Send(b)
}

// toPattern converts one expect pattern.
func toPattern(v starlark.Value) (pattern, error) {
	if r, ok := v.(*regex); ok {
		return pattern{re: r.re}, nil
	}
	var t text
	if t.Unpack(v) != nil {
		return pattern{}, fmt.Errorf("pattern is %s, want string, bytes, term.regex or a list of those", v.Type())
	}
	if len(t) == 0 {
		return pattern{}, errors.New("empty pattern")
	}
	return pattern{lit: t}, nil
}

// termExpect returns received text as strings holding the raw bytes: valid
// UTF-8 reads as text, and anything else is kept unchanged rather than
// replaced.
func termExpect(x *run, args callArgs) (starlark.Value, error) {
	var want starlark.Value
	wait := timeout{d: 10 * time.Second}
	if err := args.unpack("pattern", &want, "timeout?", &wait); err != nil {
		return nil, err
	}
	items := []starlark.Value{want}
	switch v := want.(type) {
	case *starlark.List, starlark.Tuple:
		seq := v.(starlark.Indexable)
		items = items[:0]
		for i := range seq.Len() {
			items = append(items, seq.Index(i))
		}
		if len(items) == 0 {
			return nil, errors.New("no patterns given")
		}
	}
	pats := make([]pattern, len(items))
	for i, v := range items {
		var err error
		if pats[i], err = toPattern(v); err != nil {
			return nil, err
		}
	}
	m, err := x.in.expect(pats, wait.deadline())
	if err != nil {
		return nil, err
	}
	if m == nil {
		return starlark.None, nil
	}
	groups := make(starlark.Tuple, len(m.groups))
	for i, g := range m.groups {
		if g == nil {
			groups[i] = starlark.None
		} else {
			groups[i] = starlark.String(g)
		}
	}
	return newStruct(starlark.StringDict{
		"index":  starlark.MakeInt(m.index),
		"match":  starlark.String(m.text),
		"before": starlark.String(m.before),
		"groups": groups,
	}), nil
}

func termRegex(_ *run, args callArgs) (starlark.Value, error) {
	var pat string
	if err := args.unpack("pattern", &pat); err != nil {
		return nil, err
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, err
	}
	return &regex{re}, nil
}

func termRead(x *run, args callArgs) (starlark.Value, error) {
	wait := timeout{d: time.Second}
	limit := 4096
	if err := args.unpack("timeout?", &wait, "max?", &limit); err != nil {
		return nil, err
	}
	if limit < 1 || limit > inputCap {
		return nil, fmt.Errorf("max is %d, want 1 to %d", limit, inputCap)
	}
	b, err := x.in.read(limit, wait.deadline())
	if err != nil {
		return nil, err
	}
	return starlark.Bytes(b), nil
}

func termReadLine(x *run, args callArgs) (starlark.Value, error) {
	wait := timeout{d: 10 * time.Second}
	if err := args.unpack("timeout?", &wait); err != nil {
		return nil, err
	}
	line, ok, err := x.in.readLine(wait.deadline())
	if err != nil {
		return nil, err
	}
	if !ok {
		return starlark.None, nil
	}
	return starlark.String(line), nil
}

func termFlush(x *run, args callArgs) (starlark.Value, error) {
	if err := args.unpack(); err != nil {
		return nil, err
	}
	x.in.flush()
	return starlark.None, nil
}

func doSleep(x *run, args callArgs) (starlark.Value, error) {
	var d seconds
	if err := args.unpack("seconds", &d); err != nil {
		return nil, err
	}
	return starlark.None, x.sleep(time.Duration(d))
}

func termDTR(x *run, args callArgs) (starlark.Value, error) {
	var on onOff
	if err := args.unpack("on", &on); err != nil {
		return nil, err
	}
	return starlark.None, x.await(callGrace, func() error { return x.dev.SetDTR(x.ctx, bool(on)) })
}

func termRTS(x *run, args callArgs) (starlark.Value, error) {
	var on onOff
	if err := args.unpack("on", &on); err != nil {
		return nil, err
	}
	return starlark.None, x.await(callGrace, func() error { return x.dev.SetRTS(x.ctx, bool(on)) })
}

func termSendBreak(x *run, args callArgs) (starlark.Value, error) {
	ms := 250
	if err := args.unpack("ms?", &ms); err != nil {
		return nil, err
	}
	if ms < 1 || ms > 60000 {
		return nil, fmt.Errorf("ms is %d, want 1 to 60000", ms)
	}
	return starlark.None, x.await(callGrace, func() error {
		return x.dev.SendBreak(x.ctx, time.Duration(ms)*time.Millisecond)
	})
}

func termSignals(x *run, args callArgs) (starlark.Value, error) {
	if err := args.unpack(); err != nil {
		return nil, err
	}
	var cts, dsr, dcd, ri bool
	err := x.await(callGrace, func() (err error) {
		cts, dsr, dcd, ri, err = x.dev.Signals(x.ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return newStruct(starlark.StringDict{
		"cts": starlark.Bool(cts), "dsr": starlark.Bool(dsr),
		"dcd": starlark.Bool(dcd), "ri": starlark.Bool(ri),
	}), nil
}

func termSetBaud(x *run, args callArgs) (starlark.Value, error) {
	var n int
	if err := args.unpack("n", &n); err != nil {
		return nil, err
	}
	if n < 1 || n > math.MaxInt32 {
		return nil, fmt.Errorf("%d is not a baud rate", n)
	}
	return starlark.None, x.await(callGrace, func() error { return x.dev.SetBaud(x.ctx, n) })
}

func termConnect(x *run, args callArgs) (starlark.Value, error) {
	if err := args.unpack(); err != nil {
		return nil, err
	}
	return starlark.None, x.await(callGrace, func() error { return x.dev.Connect(x.ctx) })
}

func termDisconnect(x *run, args callArgs) (starlark.Value, error) {
	if err := args.unpack(); err != nil {
		return nil, err
	}
	return starlark.None, x.await(callGrace, func() error { return x.dev.Disconnect(x.ctx) })
}

func termConnected(x *run, args callArgs) (starlark.Value, error) {
	if err := args.unpack(); err != nil {
		return nil, err
	}
	return starlark.Bool(x.dev.Connected()), nil
}

func termScreenText(x *run, args callArgs) (starlark.Value, error) {
	if err := args.unpack(); err != nil {
		return nil, err
	}
	return starlark.String(x.dev.ScreenText()), nil
}

func termLog(x *run, args callArgs) (starlark.Value, error) {
	var v starlark.Value
	if err := args.unpack("text", &v); err != nil {
		return nil, err
	}
	s, ok := starlark.AsString(v)
	if !ok {
		if err := checkValue(v); err != nil {
			return nil, err
		}
		s = v.String()
	}
	x.dev.Log(s)
	return starlark.None, nil
}

// transferArgs unpacks the arguments of a file transfer.
func (x *run) transferArgs(args callArgs) (path, protocol string, err error) {
	protocol = "xmodem"
	if err := args.unpack("path", &path, "protocol?", &protocol); err != nil {
		return "", "", err
	}
	if path == "" {
		return "", "", errors.New("empty path")
	}
	path = filepath.FromSlash(path)
	if filepath.IsAbs(path) {
		path = filepath.Clean(path)
	} else {
		path = filepath.Join(x.baseDir, path)
	}
	return path, strings.ToLower(protocol), nil
}

func termSendFile(x *run, args callArgs) (starlark.Value, error) {
	path, protocol, err := x.transferArgs(args)
	if err != nil {
		return nil, err
	}
	return starlark.None, x.await(stopGrace, func() error { return x.dev.SendFile(x.ctx, path, protocol) })
}

func termReceiveFile(x *run, args callArgs) (starlark.Value, error) {
	path, protocol, err := x.transferArgs(args)
	if err != nil {
		return nil, err
	}
	var paths []string // not to be read unless await says that the call has ended
	if err := x.await(stopGrace, func() (err error) { paths, err = x.dev.ReceiveFile(x.ctx, path, protocol); return err }); err != nil {
		return nil, err
	}
	list := make([]starlark.Value, len(paths))
	for i, p := range paths {
		list[i] = starlark.String(p)
	}
	return starlark.NewList(list), nil
}
