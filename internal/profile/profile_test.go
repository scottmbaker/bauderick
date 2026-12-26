package profile

import (
	"reflect"
	"testing"

	"bauderick/internal/serial"
	"bauderick/internal/term"
)

func TestUnescape(t *testing.T) {
	for in, want := range map[string]string{
		`plain`: "plain", `a\r\n\t\e\0\\`: "a\r\n\t\x1b\x00\\", `\x41\xfF`: "A\xff", `\a\b`: "\a\b", "é": "é", "": "",
		`\033[A`: "\x1b[A", `\33[A`: "\x1b[A", `\0x`: "\x00x", `\08`: "\x008", `\377\1012`: "\xffA2", `\7`: "\a", `\0\0`: "\x00\x00",
	} {
		if got, err := Unescape(in); err != nil || string(got) != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{`\`, `a\q`, `\x4`, `\xZZ`, `\x`, `\400`, `\777`, `\8`} {
		if got, err := Unescape(in); err == nil {
			t.Errorf("%q gave %q without an error", in, got)
		}
	}
}

func TestParseHex(t *testing.T) {
	for in, want := range map[string]string{
		"1B 5B 41": "\x1b[A", "1b5b41": "\x1b[A", "0x1B,0x5B": "\x1b[", "7": "\x07", "AA:bb;cc": "\xaa\xbb\xcc", "41h 42H": "AB", " \n": "",
		"1 2 A": "\x01\x02\x0a", "1,2,0xA,Bh": "\x01\x02\x0a\x0b",
		"1B-5B-41": "\x1b[A", "-1": "\x01", "1b\v5b\u00a041": "\x1b[A", "0X1b;5Bh-7": "\x1b[\a", "0x": "",
	} {
		if got, err := ParseHex(in); err != nil || string(got) != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for in, want := range map[string]string{
		"xyz": `"xyz" is not hex`, "1B 5G": `"5G" is not hex`,
		"1B5B4":    `"1B5B4" has an odd number of hex digits`,
		"41 0x123": `"0x123" has an odd number of hex digits`,
	} {
		if got, err := ParseHex(in); err == nil || err.Error() != want {
			t.Errorf("%q gave %q, %v", in, got, err)
		}
	}
}

func TestPattern(t *testing.T) {
	for _, tc := range []struct {
		pat         string
		regex, mc   bool
		text, match string
	}{
		{"a.c", false, false, "xA.Cx abc", "A.C"},
		{"a.c", true, true, "xA.Cx abc", "abc"},
		{HighlightPresets()[0].Pattern, true, false, "no FAILED here", "FAILED"},
	} {
		re, err := Pattern(tc.pat, tc.regex, tc.mc)
		if err != nil {
			t.Fatal(err)
		}
		if got := re.FindString(tc.text); got != tc.match {
			t.Errorf("%q in %q: %q", tc.pat, tc.text, got)
		}
	}
	// an error quotes what was typed and no more
	for pat, want := range map[string]string{
		"E(":     "missing closing ): E(",
		"(?i)E(": "missing closing ): (?i)E(",
		"a[z":    "missing closing ]: [z",
		"*":      "missing argument to repetition operator: *",
	} {
		for _, matchCase := range []bool{true, false} {
			if _, err := Pattern(pat, true, matchCase); err == nil || err.Error() != want {
				t.Errorf("%q, match case %v: %v, want %s", pat, matchCase, err, want)
			}
		}
	}
}

// TestNormalize checks that each bad value is repaired, that nothing else is
// touched, and that values at the limits are kept.
func TestNormalize(t *testing.T) {
	for name, c := range map[string]struct{ set, want func(*Profile) }{
		"default":          {func(p *Profile) {}, func(p *Profile) {}},
		"type":             {func(p *Profile) { p.Type = "x" }, func(p *Profile) { p.Type = TypeSerial }},
		"baud":             {func(p *Profile) { p.Serial.Baud = 0 }, func(p *Profile) { p.Serial.Baud = 115200 }},
		"data bits":        {func(p *Profile) { p.Serial.DataBits = 9 }, func(p *Profile) { p.Serial.DataBits = 8 }},
		"parity":           {func(p *Profile) { p.Serial.Parity = "x" }, func(p *Profile) { p.Serial.Parity = serial.ParityNone }},
		"stop bits":        {func(p *Profile) { p.Serial.StopBits = "3" }, func(p *Profile) { p.Serial.StopBits = "1" }},
		"flow":             {func(p *Profile) { p.Serial.Flow = "x" }, func(p *Profile) { p.Serial.Flow = serial.FlowNone }},
		"no TCP port":      {func(p *Profile) { p.TCPPort = 0 }, func(p *Profile) { p.TCPPort = 23 }},
		"big TCP port":     {func(p *Profile) { p.TCPPort = 65536 }, func(p *Profile) { p.TCPPort = 23 }},
		"last TCP port":    {func(p *Profile) { p.TCPPort = 65535 }, func(p *Profile) { p.TCPPort = 65535 }},
		"no break":         {func(p *Profile) { p.BreakMs = 0 }, func(p *Profile) { p.BreakMs = 250 }},
		"long break":       {func(p *Profile) { p.BreakMs = MaxMs + 1 }, func(p *Profile) { p.BreakMs = 250 }},
		"no pulse":         {func(p *Profile) { p.PulseMs = 0 }, func(p *Profile) { p.PulseMs = 100 }},
		"long pulse":       {func(p *Profile) { p.PulseMs = MaxMs + 1 }, func(p *Profile) { p.PulseMs = 100 }},
		"longest pulse":    {func(p *Profile) { p.PulseMs = MaxMs }, func(p *Profile) { p.PulseMs = MaxMs }},
		"char delay < 0":   {func(p *Profile) { p.CharDelayMs = -1 }, func(p *Profile) { p.CharDelayMs = 0 }},
		"long char delay":  {func(p *Profile) { p.CharDelayMs = MaxMs + 1 }, func(p *Profile) { p.CharDelayMs = MaxMs }},
		"line delay < 0":   {func(p *Profile) { p.LineDelayMs = -1 }, func(p *Profile) { p.LineDelayMs = 0 }},
		"long line delay":  {func(p *Profile) { p.LineDelayMs = MaxMs + 1 }, func(p *Profile) { p.LineDelayMs = MaxMs }},
		"emulation":        {func(p *Profile) { p.Emulation = "" }, func(p *Profile) { p.Emulation = "xterm" }},
		"charset":          {func(p *Profile) { p.Charset = "" }, func(p *Profile) { p.Charset = "UTF-8" }},
		"few columns":      {func(p *Profile) { p.Cols = 1 }, func(p *Profile) { p.Cols = 80 }},
		"many columns":     {func(p *Profile) { p.Cols = 501 }, func(p *Profile) { p.Cols = 80 }},
		"most columns":     {func(p *Profile) { p.Cols = 500 }, func(p *Profile) { p.Cols = 500 }},
		"no rows":          {func(p *Profile) { p.Rows = 0 }, func(p *Profile) { p.Rows = 24 }},
		"many rows":        {func(p *Profile) { p.Rows = 301 }, func(p *Profile) { p.Rows = 24 }},
		"most rows":        {func(p *Profile) { p.Rows = 300 }, func(p *Profile) { p.Rows = 300 }},
		"scrollback < 0":   {func(p *Profile) { p.Scrollback = -1 }, func(p *Profile) { p.Scrollback = 0 }},
		"long scrollback":  {func(p *Profile) { p.Scrollback = 1000001 }, func(p *Profile) { p.Scrollback = 1000000 }},
		"no sixel memory":  {func(p *Profile) { p.SixelMemoryMB = 0 }, func(p *Profile) { p.SixelMemoryMB = term.DefaultSixelMemory }},
		"low sixel memory": {func(p *Profile) { p.SixelMemoryMB = 1 }, func(p *Profile) { p.SixelMemoryMB = MinSixelMB }},
		"big sixel memory": {func(p *Profile) { p.SixelMemoryMB = 5000 }, func(p *Profile) { p.SixelMemoryMB = MaxSixelMB }},
		"enter":            {func(p *Profile) { p.EnterSends = "none" }, func(p *Profile) { p.EnterSends = "cr" }},
		"line end":         {func(p *Profile) { p.SendLineEnd = "" }, func(p *Profile) { p.SendLineEnd = "cr" }},
		"no line end":      {func(p *Profile) { p.SendLineEnd = "none" }, func(p *Profile) { p.SendLineEnd = "none" }},
		"font":             {func(p *Profile) { p.FontName = "" }, func(p *Profile) { p.FontName = "Cascadia Mono" }},
		"small font":       {func(p *Profile) { p.FontSize = 4 }, func(p *Profile) { p.FontSize = 11 }},
		"big font":         {func(p *Profile) { p.FontSize = 73 }, func(p *Profile) { p.FontSize = 11 }},
		"scheme":           {func(p *Profile) { p.Scheme = "gone" }, func(p *Profile) { p.Scheme = "Dark" }},
		"cursor":           {func(p *Profile) { p.CursorStyle = "x" }, func(p *Profile) { p.CursorStyle = "block" }},
		"log format":       {func(p *Profile) { p.LogFormat = "x" }, func(p *Profile) { p.LogFormat = "raw" }},
		"macros":           {func(p *Profile) { p.Macros = nil }, func(p *Profile) { p.Macros = []Macro{} }},
		"highlights":       {func(p *Profile) { p.Highlights = nil }, func(p *Profile) { p.Highlights = []Highlight{} }},
	} {
		got, want := Default(), Default()
		c.set(&got)
		c.want(&want)
		for _, nth := range []string{"first", "second"} {
			got.Normalize()
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s, the %s time:\n got %+v\nwant %+v", name, nth, got, want)
			}
		}
	}
}

func TestNormalizeApp(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	for name, c := range map[string]struct{ set, want func(*App) }{
		"default":       {func(a *App) {}, func(a *App) {}},
		"hex row":       {func(a *App) { a.HexRow = 7 }, func(a *App) { a.HexRow = 16 }},
		"hex filter":    {func(a *App) { a.HexFilter = "x" }, func(a *App) { a.HexFilter = "both" }},
		"line end":      {func(a *App) { a.SendDlgEnd = "x" }, func(a *App) { a.SendDlgEnd = "none" }},
		"fast repeat":   {func(a *App) { a.SendRepeatMs = 9 }, func(a *App) { a.SendRepeatMs = 1000 }},
		"slow repeat":   {func(a *App) { a.SendRepeatMs = 3600_001 }, func(a *App) { a.SendRepeatMs = 1000 }},
		"hourly repeat": {func(a *App) { a.SendRepeatMs = 3600_000 }, func(a *App) { a.SendRepeatMs = 3600_000 }},
		"low console":   {func(a *App) { a.ConsoleHeight = 0 }, func(a *App) { a.ConsoleHeight = 80 }},
		"high console":  {func(a *App) { a.ConsoleHeight = 2001 }, func(a *App) { a.ConsoleHeight = 2000 }},
		"narrow":        {func(a *App) { a.WindowW = -5 }, func(a *App) { a.WindowW = 300 }},
		"flat":          {func(a *App) { a.WindowH = 0 }, func(a *App) { a.WindowH = 200 }},
		"last new": {
			func(a *App) { p := Default(); p.Cols = 0; a.LastNew = &p },
			func(a *App) { p := Default(); a.LastNew = &p },
		},
	} {
		got, want := s.LoadApp(), s.LoadApp()
		c.set(&got)
		c.want(&want)
		for _, nth := range []string{"first", "second"} {
			got.Normalize()
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s, the %s time:\n got %+v\nwant %+v", name, nth, got, want)
			}
		}
	}
}

func TestTarget(t *testing.T) {
	for want, set := range map[string]func(*Profile){
		"COM7 115200 8N1":        func(p *Profile) { p.Port = "COM7" },
		"no port":                func(p *Profile) {},
		"tcp 10.0.0.5:4001":      func(p *Profile) { p.Type, p.Host, p.TCPPort = TypeTCP, "10.0.0.5", 4001 },
		"telnet router.local:23": func(p *Profile) { p.Type, p.Host = TypeTelnet, "router.local" },
		"demo":                   func(p *Profile) { p.Type, p.Port = TypeDemo, "COM7" },
	} {
		p := Default()
		set(&p)
		if got := p.Target(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// TestTermOptions sets one field of an empty profile at a time and looks for
// it in the emulator's options, none of which may be left out.
func TestTermOptions(t *testing.T) {
	fields := map[string]struct {
		set  func(*Profile)
		want any
	}{
		"Emulation":         {func(p *Profile) { p.Emulation = "VT220" }, term.EmuVT220},
		"Charset":           {func(p *Profile) { p.Charset = "CP437" }, term.CharsetCP437},
		"Scrollback":        {func(p *Profile) { p.Scrollback = 77 }, 77},
		"Answerback":        {func(p *Profile) { p.Answerback = "me" }, "me"},
		"AutoWrap":          {func(p *Profile) { p.AutoWrap = true }, true},
		"NewLine":           {func(p *Profile) { p.NewLineMode = true }, true},
		"CRImpliesLF":       {func(p *Profile) { p.RxCRAddsLF = true }, true},
		"LFImpliesCR":       {func(p *Profile) { p.RxLFAddsCR = true }, true},
		"Strip8":            {func(p *Profile) { p.Strip8 = true }, true},
		"Sixel":             {func(p *Profile) { p.Sixel = true }, true},
		"SixelAspect":       {func(p *Profile) { p.SixelAspect = true }, true},
		"SixelMemory":       {func(p *Profile) { p.SixelMemoryMB = 99 }, 99},
		"AllowColumnSwitch": {func(p *Profile) { p.ColumnSwitch = true }, true},
		"AllowTitle":        {func(p *Profile) { p.AllowTitle = true }, true},
		"AllowClipboard":    {func(p *Profile) { p.AllowClipboard = true }, true},
		"BackspaceDEL":      {func(p *Profile) { p.BackspaceDEL = true }, true},
	}
	for _, f := range reflect.VisibleFields(reflect.TypeFor[term.Options]()) {
		if f.Name == "ShowControls" { // a view setting, not part of the profile
			continue
		}
		c, ok := fields[f.Name]
		if !ok {
			t.Errorf("no profile field for %s", f.Name)
			continue
		}
		var p Profile
		want := p.TermOptions()
		reflect.ValueOf(&want).Elem().FieldByIndex(f.Index).Set(reflect.ValueOf(c.want))
		if want == p.TermOptions() {
			t.Errorf("%s: the test value is the same as the empty one", f.Name)
		}
		c.set(&p)
		if got := p.TermOptions(); got != want {
			t.Errorf("%s:\n got %+v\nwant %+v", f.Name, got, want)
		}
	}
}
