package script

import (
	"fmt"
	"hash/crc32"
	"math"
	"strings"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"bauderick/internal/appinfo"
	"bauderick/internal/profile"
)

// started is the zero of time.monotonic.
var started = time.Now()

func timeNow(_ *run, args callArgs) (starlark.Value, error) {
	if err := args.unpack(); err != nil {
		return nil, err
	}
	return starlark.Float(float64(time.Now().UnixMicro()) / 1e6), nil
}

func timeMonotonic(_ *run, args callArgs) (starlark.Value, error) {
	if err := args.unpack(); err != nil {
		return nil, err
	}
	return starlark.Float(time.Since(started).Seconds()), nil
}

func timeStrftime(_ *run, args callArgs) (starlark.Value, error) {
	format := "%Y-%m-%d %H:%M:%S"
	var at starlark.Value = starlark.None
	if err := args.unpack("format?", &format, "seconds?", &at); err != nil {
		return nil, err
	}
	t := time.Now()
	if at != starlark.None {
		f, ok := starlark.AsFloat(at)
		if !ok || math.IsNaN(f) || math.Abs(f) > 1e11 {
			return nil, fmt.Errorf("%s is not a time in seconds since 1970", brief(at))
		}
		whole, frac := math.Modf(f)
		t = time.Unix(int64(whole), int64(frac*1e9)).Round(time.Microsecond)
	}
	s, err := strftime(format, t)
	return starlark.String(s), err
}

// strftimeLayouts maps the % codes to Go time layouts.
var strftimeLayouts = map[byte]string{
	'Y': "2006", 'y': "06", 'm': "01", 'd': "02", 'j': "002",
	'H': "15", 'I': "03", 'M': "04", 'S': "05", 'p': "PM",
	'a': "Mon", 'A': "Monday", 'b': "Jan", 'B': "January",
	'z': "-0700", 'Z': "MST",
}

// strftime formats t by the usual % codes; %f is microseconds.
func strftime(format string, t time.Time) (string, error) {
	var b strings.Builder
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			b.WriteByte(format[i])
			continue
		}
		i++
		if i == len(format) {
			return "", fmt.Errorf("format ends in a lone %%")
		}
		switch c := format[i]; c {
		case '%':
			b.WriteByte('%')
		case 'f':
			fmt.Fprintf(&b, "%06d", t.Nanosecond()/1000)
		default:
			layout, ok := strftimeLayouts[c]
			if !ok {
				return "", fmt.Errorf("unknown format code %%%c", c)
			}
			b.WriteString(t.Format(layout))
		}
	}
	return b.String(), nil
}

// dataArg unpacks the single argument data: a string, bytes or integers.
func (a callArgs) dataArg(more ...any) ([]byte, error) {
	var v starlark.Value
	if err := a.unpack(append([]any{"data", &v}, more...)...); err != nil {
		return nil, err
	}
	if s, ok := v.(starlark.String); ok {
		return []byte(s), nil
	}
	var o octets
	err := o.Unpack(v)
	return o, err
}

func doHex(_ *run, args callArgs) (starlark.Value, error) {
	b, err := args.dataArg()
	if err != nil {
		return nil, err
	}
	return starlark.String(fmt.Sprintf("% X", b)), nil
}

func doUnhex(_ *run, args callArgs) (starlark.Value, error) {
	var s string
	if err := args.unpack("text", &s); err != nil {
		return nil, err
	}
	b, err := profile.ParseHex(s)
	return starlark.Bytes(b), err
}

func doCRC16(_ *run, args callArgs) (starlark.Value, error) {
	poly, init := 0x1021, 0
	b, err := args.dataArg("poly?", &poly, "init?", &init)
	if err != nil {
		return nil, err
	}
	if poly < 0 || poly > 0xffff || init < 0 || init > 0xffff {
		return nil, fmt.Errorf("poly and init must be from 0 to 0xFFFF")
	}
	return starlark.MakeInt(int(crc16(b, uint16(poly), uint16(init)))), nil
}

// crc16 computes a CRC most significant bit first, with no final inversion.
func crc16(data []byte, poly, crc uint16) uint16 {
	for _, b := range data {
		crc ^= uint16(b) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ poly
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func doCRC32(_ *run, args callArgs) (starlark.Value, error) {
	b, err := args.dataArg()
	if err != nil {
		return nil, err
	}
	return starlark.MakeUint64(uint64(crc32.ChecksumIEEE(b))), nil
}

func doChecksum(_ *run, args callArgs) (starlark.Value, error) {
	b, err := args.dataArg()
	if err != nil {
		return nil, err
	}
	var sum byte
	for _, c := range b {
		sum += c
	}
	return starlark.MakeInt(int(sum)), nil
}

func doHelp(x *run, args callArgs) (starlark.Value, error) {
	var item starlark.Value = starlark.None
	if err := args.unpack("item?", &item); err != nil {
		return nil, err
	}
	x.thread.Print(x.thread, helpText(item))
	return starlark.None, nil
}

// helpText describes a function or module, or everything for None.
func helpText(item starlark.Value) string {
	name := ""
	switch v := item.(type) {
	case starlark.NoneType:
	case *starlarkstruct.Module:
		name = v.Name
	case *starlark.Builtin:
		name = v.Name()
	case *starlark.Function:
		if doc := v.Doc(); doc != "" {
			return v.Name() + "\n    " + strings.TrimSpace(doc)
		}
		return v.Name() + " is a function defined by the script."
	case starlark.String:
		name = string(v)
	default:
		return "A value of type " + v.Type() + "."
	}
	var lines []string
	for _, d := range Methods() {
		if name == "" || d.Name == name || strings.HasPrefix(d.Name, name+".") {
			lines = append(lines, d.Signature+"\n    "+d.Doc)
		}
	}
	if name == "" {
		lines = append(lines,
			"Also available: math, json, struct(...) and the Starlark built-ins such as len, range and print.",
			"To run a script from a batch file: "+appinfo.Name+" -profile NAME -script FILE -exit",
			"A script sees what arrives after it starts. The console keeps what arrives from its first input on, so the reply to one line can be read by the next; term.flush() discards what is old. Up to 1 MB that has not been read is kept; beyond that the oldest is lost.")
	}
	if len(lines) > 0 {
		return strings.Join(lines, "\n")
	}
	if m, ok := item.(*starlarkstruct.Module); ok {
		return m.Name + " contains: " + strings.Join(m.AttrNames(), ", ")
	}
	return "No help for " + name + "."
}
