// Package profile holds named connection profiles and the application's
// own settings, and stores them as JSON under the user's config directory.
package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"regexp/syntax"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"bauderick/internal/appinfo"
	"bauderick/internal/serial"
	"bauderick/internal/term"
)

// Connection types.
const (
	TypeSerial = "serial"
	TypeTCP    = "tcp"
	TypeTelnet = "telnet"
	TypeDemo   = "demo"
)

// Profile is everything about one named session: where it connects and how
// it looks and behaves.
type Profile struct {
	Name string `json:"name"`

	// connection
	Type          string        `json:"type"`
	Port          string        `json:"port"`
	Serial        serial.Config `json:"serial"`
	Host          string        `json:"host"`
	TCPPort       int           `json:"tcp_port"`
	AutoReconnect bool          `json:"auto_reconnect"`
	BreakMs       int           `json:"break_ms"`
	PulseMs       int           `json:"pulse_ms"` // length of DTR and RTS pulses

	// emulation
	Emulation      string `json:"emulation"`
	Charset        string `json:"charset"`
	Cols           int    `json:"cols"`
	Rows           int    `json:"rows"`
	FitWindow      bool   `json:"fit_window"` // grid follows the window size
	Scrollback     int    `json:"scrollback"`
	Answerback     string `json:"answerback"`
	AutoWrap       bool   `json:"auto_wrap"`
	NewLineMode    bool   `json:"new_line_mode"`
	RxCRAddsLF     bool   `json:"rx_cr_adds_lf"`
	RxLFAddsCR     bool   `json:"rx_lf_adds_cr"`
	Strip8         bool   `json:"strip_8th_bit"`
	Sixel          bool   `json:"sixel"`
	SixelAspect    bool   `json:"sixel_vt340_aspect"`
	SixelMemoryMB  int    `json:"sixel_memory_mb"` // limit for the images kept, oldest dropped first
	ColumnSwitch   bool   `json:"allow_80_132"`
	AllowTitle     bool   `json:"allow_title"`
	AllowClipboard bool   `json:"allow_osc52"`
	BackspaceDEL   bool   `json:"backspace_sends_del"`

	// sending
	LocalEcho   bool   `json:"local_echo"`
	EnterSends  string `json:"enter_sends"` // "cr", "lf", "crlf"
	CharDelayMs int    `json:"char_delay_ms"`
	LineDelayMs int    `json:"line_delay_ms"`
	SendLineEnd string `json:"send_line_end"` // line end the send bar appends: "cr", "lf", "crlf", "none"
	ZmodemAuto  bool   `json:"zmodem_auto"`   // receive when the device starts a ZMODEM send

	// appearance
	FontName    string `json:"font_name"`
	FontSize    int    `json:"font_size"` // points
	Scheme      string `json:"scheme"`
	CursorStyle string `json:"cursor_style"` // "block", "underline", "bar"
	CursorBlink bool   `json:"cursor_blink"`
	BoldBright  bool   `json:"bold_is_bright"`
	AudibleBell bool   `json:"audible_bell"`
	VisualBell  bool   `json:"visual_bell"`

	Highlights []Highlight `json:"highlights"`

	// logging
	LogFile       string `json:"log_file"`
	LogFormat     string `json:"log_format"` // "raw", "text", "hex"
	LogTimestamps bool   `json:"log_timestamps"`
	LogOnConnect  bool   `json:"log_on_connect"`
	LogAppend     bool   `json:"log_append"`

	Macros []Macro `json:"macros"`
}

// Macro is a named string to send. Text uses backslash escapes (\r, \n,
// \t, \e, \xHH, \NNN, \\) so control characters can be written; see Unescape.
type Macro struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// Highlight colours text that matches a pattern when it is drawn.
type Highlight struct {
	Pattern   string `json:"pattern"`
	Regex     bool   `json:"regex"` // Pattern is a regular expression, not plain text
	MatchCase bool   `json:"match_case"`
	Color     Color  `json:"color"`
}

// Compile turns the pattern into a regular expression.
func (h *Highlight) Compile() (*regexp.Regexp, error) {
	return Pattern(h.Pattern, h.Regex, h.MatchCase)
}

// Pattern compiles plain text or a regular expression to search for.
func Pattern(s string, regex, matchCase bool) (*regexp.Regexp, error) {
	if s == "" {
		return nil, errors.New("the pattern is empty")
	}
	if !regex {
		s = regexp.QuoteMeta(s)
	}
	prefix := ""
	if !matchCase {
		prefix = "(?i)"
	}
	re, err := regexp.Compile(prefix + s)
	if err != nil {
		var se *syntax.Error
		if errors.As(err, &se) {
			// some errors quote the whole expression, prefix and all
			return nil, fmt.Errorf("%s: %s", se.Code, strings.TrimPrefix(se.Expr, prefix))
		}
	}
	return re, err
}

// Color is 0xRRGGBB, stored as "#rrggbb".
type Color uint32

// MarshalText implements encoding.TextMarshaler.
func (c Color) MarshalText() ([]byte, error) {
	return fmt.Appendf(nil, "#%06x", uint32(c)&0xffffff), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (c *Color) UnmarshalText(b []byte) error {
	n, err := strconv.ParseUint(strings.TrimPrefix(string(b), "#"), 16, 32)
	if err != nil {
		return fmt.Errorf("%q is not a colour", b)
	}
	*c = Color(n & 0xffffff)
	return nil
}

// HighlightPresets are offered as a starting point.
func HighlightPresets() []Highlight {
	return []Highlight{
		{Pattern: `\b(error|fail(ed|ure)?|fatal|panic)\b`, Regex: true, Color: 0xf14c4c},
		{Pattern: `\bwarn(ing)?\b`, Regex: true, Color: 0xe5a50a},
		{Pattern: `\b(ok|pass(ed)?|done|success)\b`, Regex: true, Color: 0x2fb344},
	}
}

// Default returns the settings a new profile starts with.
func Default() Profile {
	return Profile{
		Name: "Default", Type: TypeSerial, Serial: serial.DefaultConfig(), TCPPort: 23,
		AutoReconnect: true, BreakMs: 250, PulseMs: 100,
		Emulation: "xterm", Charset: "UTF-8", Cols: 80, Rows: 24, FitWindow: true, Scrollback: 10000,
		AutoWrap: true, Sixel: true, SixelMemoryMB: term.DefaultSixelMemory, ColumnSwitch: true, AllowTitle: true,
		EnterSends: "cr", SendLineEnd: "cr", ZmodemAuto: true,
		FontName: "Cascadia Mono", FontSize: 11, Scheme: "Dark", CursorStyle: "block", CursorBlink: true,
		BoldBright: true, AudibleBell: true,
		LogFormat: "raw", LogTimestamps: true, LogAppend: true,
		Macros: []Macro{}, Highlights: []Highlight{},
	}
}

// MaxMs is the longest delay, break or pulse a profile can ask for.
const MaxMs = 10000

// MinSixelMB and MaxSixelMB are the limits of Profile.SixelMemoryMB.
const (
	MinSixelMB = 16
	MaxSixelMB = 4096
)

// Clone copies the profile, lists included.
func (p Profile) Clone() Profile {
	p.Macros = append([]Macro{}, p.Macros...)
	p.Highlights = append([]Highlight{}, p.Highlights...)
	return p
}

// Equal reports whether two profiles have the same settings.
func (p Profile) Equal(q Profile) bool { return reflect.DeepEqual(p.Clone(), q.Clone()) }

// Normalize repairs missing or invalid fields.
func (p *Profile) Normalize() {
	d := Default()
	switch p.Type {
	case TypeSerial, TypeTCP, TypeTelnet, TypeDemo:
	default:
		p.Type = TypeSerial
	}
	p.Serial.Normalize()
	if p.TCPPort <= 0 || p.TCPPort > 65535 {
		p.TCPPort = 23
	}
	if p.BreakMs <= 0 || p.BreakMs > MaxMs {
		p.BreakMs = d.BreakMs
	}
	if p.PulseMs <= 0 || p.PulseMs > MaxMs {
		p.PulseMs = d.PulseMs
	}
	p.CharDelayMs = min(max(p.CharDelayMs, 0), MaxMs)
	p.LineDelayMs = min(max(p.LineDelayMs, 0), MaxMs)
	if p.Emulation == "" {
		p.Emulation = d.Emulation
	}
	if p.Charset == "" {
		p.Charset = d.Charset
	}
	if p.Cols < 2 || p.Cols > 500 {
		p.Cols = 80
	}
	if p.Rows < 1 || p.Rows > 300 {
		p.Rows = 24
	}
	if p.Scrollback < 0 {
		p.Scrollback = 0
	}
	if p.Scrollback > 1000000 {
		p.Scrollback = 1000000
	}
	if p.SixelMemoryMB <= 0 {
		p.SixelMemoryMB = d.SixelMemoryMB
	}
	p.SixelMemoryMB = min(max(p.SixelMemoryMB, MinSixelMB), MaxSixelMB)
	switch p.EnterSends {
	case "cr", "lf", "crlf":
	default:
		p.EnterSends = "cr"
	}
	switch p.SendLineEnd {
	case "cr", "lf", "crlf", "none":
	default:
		p.SendLineEnd = "cr"
	}
	if p.FontName == "" {
		p.FontName = d.FontName
	}
	if p.FontSize < 5 || p.FontSize > 72 {
		p.FontSize = d.FontSize
	}
	if _, ok := Schemes[p.Scheme]; !ok {
		p.Scheme = d.Scheme
	}
	switch p.CursorStyle {
	case "block", "underline", "bar":
	default:
		p.CursorStyle = "block"
	}
	switch p.LogFormat {
	case "raw", "text", "hex":
	default:
		p.LogFormat = "raw"
	}
	if p.Macros == nil {
		p.Macros = []Macro{}
	}
	if p.Highlights == nil {
		p.Highlights = []Highlight{}
	}
}

// TermOptions returns the emulator options the profile asks for.
func (p *Profile) TermOptions() term.Options {
	return term.Options{
		Emulation: term.ParseEmulation(p.Emulation), Charset: term.ParseCharset(p.Charset),
		Scrollback: p.Scrollback, Answerback: p.Answerback, AutoWrap: p.AutoWrap, NewLine: p.NewLineMode,
		CRImpliesLF: p.RxCRAddsLF, LFImpliesCR: p.RxLFAddsCR, Strip8: p.Strip8,
		Sixel: p.Sixel, SixelAspect: p.SixelAspect, SixelMemory: p.SixelMemoryMB, AllowColumnSwitch: p.ColumnSwitch,
		AllowTitle: p.AllowTitle, AllowClipboard: p.AllowClipboard, BackspaceDEL: p.BackspaceDEL,
	}
}

// Target describes where the profile connects, such as "COM7 115200 8N1".
func (p *Profile) Target() string {
	switch p.Type {
	case TypeTCP:
		return fmt.Sprintf("tcp %s:%d", p.Host, p.TCPPort)
	case TypeTelnet:
		return fmt.Sprintf("telnet %s:%d", p.Host, p.TCPPort)
	case TypeDemo:
		return "demo"
	}
	if p.Port == "" {
		return "no port"
	}
	return p.Port + " " + p.Serial.String()
}

// Scheme is a colour scheme. Colours are 0xRRGGBB.
type Scheme struct {
	Fg, Bg, Cursor, SelBg uint32
	ANSI                  [16]uint32
}

var stdANSI = [16]uint32{
	0x0c0c0c, 0xc50f1f, 0x13a10e, 0xc19c00, 0x0037da, 0x881798, 0x3a96dd, 0xcccccc,
	0x767676, 0xe74856, 0x16c60c, 0xf9f1a5, 0x3b78ff, 0xb4009e, 0x61d6d6, 0xf2f2f2,
}

var lightANSI = [16]uint32{
	0x000000, 0xa31515, 0x0b7a0b, 0x8a6d00, 0x0033b3, 0x7a1fa2, 0x0e7490, 0x666666,
	0x4d4d4d, 0xcd3131, 0x14a514, 0xa07c00, 0x1a5fe0, 0xa626a4, 0x0997b3, 0x1e1e1e,
}

// Schemes are the built-in colour schemes.
var Schemes = map[string]Scheme{
	"Dark":           {Fg: 0xcccccc, Bg: 0x0c0c0c, Cursor: 0xffffff, SelBg: 0x264f78, ANSI: stdANSI},
	"Light":          {Fg: 0x1e1e1e, Bg: 0xffffff, Cursor: 0x000000, SelBg: 0xadd6ff, ANSI: lightANSI},
	"Green phosphor": {Fg: 0x33ff66, Bg: 0x001a08, Cursor: 0x66ff99, SelBg: 0x0d5c2a, ANSI: stdANSI},
	"Amber":          {Fg: 0xffb000, Bg: 0x1a0f00, Cursor: 0xffcc55, SelBg: 0x664400, ANSI: stdANSI},
	"Blue":           {Fg: 0xffffff, Bg: 0x000080, Cursor: 0xffff00, SelBg: 0x3a6ea5, ANSI: stdANSI},
}

// SchemeNames lists the built-in schemes in menu order.
func SchemeNames() []string { return []string{"Dark", "Light", "Green phosphor", "Amber", "Blue"} }

// App is the application's own state, kept between runs.
type App struct {
	LastProfile string   `json:"last_profile"`
	WindowX     int      `json:"window_x"`
	WindowY     int      `json:"window_y"`
	WindowW     int      `json:"window_w"`
	WindowH     int      `json:"window_h"`
	Maximized   bool     `json:"maximized"`
	ShowSignals bool     `json:"show_signals"`
	ShowSendBar bool     `json:"show_send_bar"`
	ShowStatus  bool     `json:"show_status"`
	SendHistory []string `json:"send_history"`
	ScriptDir   string   `json:"script_dir"`
	TransferDir string   `json:"transfer_dir"` // files received go here

	ShowToolbar   bool `json:"show_toolbar"`
	ShowMacros    bool `json:"show_macros"`
	ShowConsole   bool `json:"show_console"`
	ConsoleHeight int  `json:"console_height"` // at 96 DPI

	ConfirmClose  bool `json:"confirm_close"`  // ask before closing a connected session
	StartSessions bool `json:"start_sessions"` // begin with the list of saved sessions
	RestoreWindow bool `json:"restore_window"` // put the window where it was

	LastNew *Profile `json:"last_new,omitempty"` // what the New Session dialog was last used for

	SendDir       string   `json:"send_dir"`
	LogDir        string   `json:"log_dir"`
	HexHistory    []string `json:"hex_history"`
	SendHex       bool     `json:"send_hex"`     // the send bar takes hex bytes
	SendDlgHex    bool     `json:"send_dlg_hex"` // and so does the send dialog
	SendDlgEnd    string   `json:"send_dlg_end"` // line end the send dialog appends
	SendRepeatMs  int      `json:"send_repeat_ms"`
	RecentScripts []string `json:"recent_scripts"`

	FindHistory []string `json:"find_history"`
	FindCase    bool     `json:"find_case"`
	FindRegex   bool     `json:"find_regex"`

	HexRow    int    `json:"hex_row"` // bytes per row: 8, 16 or 32
	HexTime   bool   `json:"hex_time"`
	HexFilter string `json:"hex_filter"` // "both", "rx", "tx"
}

// Normalize repairs missing or invalid fields.
func (a *App) Normalize() {
	switch a.HexRow {
	case 8, 16, 32:
	default:
		a.HexRow = 16
	}
	switch a.HexFilter {
	case "both", "rx", "tx":
	default:
		a.HexFilter = "both"
	}
	switch a.SendDlgEnd {
	case "cr", "lf", "crlf", "none":
	default:
		a.SendDlgEnd = "none"
	}
	if a.SendRepeatMs < 10 || a.SendRepeatMs > 3600_000 {
		a.SendRepeatMs = 1000
	}
	a.ConsoleHeight = min(max(a.ConsoleHeight, 80), 2000)
	a.WindowW, a.WindowH = max(a.WindowW, 300), max(a.WindowH, 200)
	if a.LastNew != nil {
		a.LastNew.Normalize()
	}
}

// AddRecent puts s at the front of a history list of at most max entries.
func AddRecent(list []string, s string, max int) []string {
	out := []string{s}
	for _, x := range list {
		if x != s && len(out) < max {
			out = append(out, x)
		}
	}
	return out
}

// Store reads and writes profiles and settings in one directory.
type Store struct {
	Dir string
}

// DefaultStore is the store under the user's config directory.
func DefaultStore() (*Store, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return &Store{Dir: filepath.Join(base, appinfo.Name)}, nil
}

func (s *Store) profileDir() string { return filepath.Join(s.Dir, "profiles") }

// reservedName matches names that mean a device to Windows, some versions of
// it even with an extension: a profile named COM7 must not open that port.
var reservedName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|(com|lpt)[0-9¹²³]) *(\.|$)`)

// fileName turns a profile name into a safe file name. Names that differ
// only by case or in the characters replaced share a file; Exists says so.
func fileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case strings.ContainsRune(`<>:"/\|?*`, r), r < 0x20:
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	s := strings.TrimRight(b.String(), ". ")
	if m := reservedName.FindStringSubmatchIndex(s); m != nil {
		s = s[:m[3]] + "_" + s[m[3]:]
	}
	if s == "" {
		s = "_"
	}
	return s + ".json"
}

// ValidName reports whether name can be used for a profile.
func ValidName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("the session needs a name")
	}
	if len(name) > 100 {
		return errors.New("the name is too long")
	}
	return nil
}

// Problem is a profile file that cannot be used.
type Problem struct {
	File string // its name, without the folder
	Err  error  // why, without the file name
}

// Name is the name the profile goes by: that of its file.
func (p Problem) Name() string { return strings.TrimSuffix(p.File, filepath.Ext(p.File)) }

// List returns the names of the saved profiles, sorted. Damaged ones are left
// out; ListAll tells of them.
func (s *Store) List() []string {
	names, _ := s.ListAll()
	return names
}

// ListAll returns the names of the saved profiles, sorted, and the files that
// cannot be read as profiles.
func (s *Store) ListAll() (names []string, problems []Problem) {
	ents, _ := os.ReadDir(s.profileDir())
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		p, err := s.loadFile(filepath.Join(s.profileDir(), e.Name()))
		switch {
		case err == nil:
			names = append(names, p.Name)
		case !errors.Is(err, os.ErrNotExist): // else it was deleted just now
			if inner := errors.Unwrap(err); inner != nil {
				err = inner
			}
			problems = append(problems, Problem{e.Name(), err})
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	return names, problems // the files are in order already
}

// File is the path of the file that holds the named profile.
func (s *Store) File(name string) string { return filepath.Join(s.profileDir(), fileName(name)) }

// ProblemFile is the path of a damaged profile's file.
func (s *Store) ProblemFile(p Problem) string {
	return filepath.Join(s.profileDir(), filepath.Base(p.File))
}

// DeleteProblem removes a damaged profile's file.
func (s *Store) DeleteProblem(p Problem) error { return os.Remove(s.ProblemFile(p)) }

func (s *Store) loadFile(path string) (Profile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Profile{}, err
	}
	p := Default()
	if err := readJSON(b, &p); err != nil {
		return Profile{}, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	// a file that was copied or renamed by hand goes by its file name
	if base := filepath.Base(path); !strings.EqualFold(fileName(p.Name), base) {
		p.Name = strings.TrimSuffix(base, filepath.Ext(base))
	}
	p.Normalize()
	return p, nil
}

// Load reads the named profile.
func (s *Store) Load(name string) (Profile, error) {
	return s.loadFile(filepath.Join(s.profileDir(), fileName(name)))
}

// Exists reports whether a profile with that name is saved.
func (s *Store) Exists(name string) bool {
	_, err := os.Stat(filepath.Join(s.profileDir(), fileName(name)))
	return err == nil
}

// Save writes the profile under its name.
func (s *Store) Save(p Profile) error {
	if err := ValidName(p.Name); err != nil {
		return err
	}
	p.Normalize()
	return writeJSON(filepath.Join(s.profileDir(), fileName(p.Name)), p)
}

// Delete removes the named profile.
func (s *Store) Delete(name string) error {
	return os.Remove(filepath.Join(s.profileDir(), fileName(name)))
}

// Rename changes a profile's name.
func (s *Store) Rename(old, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	if s.Exists(name) && !strings.EqualFold(fileName(old), fileName(name)) {
		return fmt.Errorf("a session named %q already exists", name)
	}
	p, err := s.Load(old)
	if err != nil {
		return err
	}
	p.Name = name
	if err := s.Save(p); err != nil {
		return err
	}
	if !strings.EqualFold(fileName(old), fileName(name)) {
		return s.Delete(old)
	}
	return nil
}

// LoadApp reads the application settings (defaults if there are none).
func (s *Store) LoadApp() App {
	a, _ := s.ReadApp()
	return a
}

// ReadApp reads the application settings. If the file is damaged it is put
// aside under a name of its own, since the next SaveApp would replace it, and
// the error says so; what could not be read of it has its default value.
func (s *Store) ReadApp() (App, error) {
	a := App{ShowSignals: true, ShowStatus: true, ShowToolbar: true, WindowW: 1000, WindowH: 680, WindowX: -1, WindowY: -1,
		ConfirmClose: true, StartSessions: true, RestoreWindow: true, HexTime: true, ConsoleHeight: 200}
	path := filepath.Join(s.Dir, "settings.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	} else if err != nil {
		err = fmt.Errorf("the settings could not be read, so the default ones are used: %w", err)
	} else if bad := readJSON(b, &a); bad != nil {
		kept := path + ".bad-" + time.Now().Format("20060102-150405")
		if err = os.Rename(path, kept); err != nil { // another program has it open
			err = os.WriteFile(kept, b, 0o644)
		}
		if err != nil {
			err = fmt.Errorf("the settings file %s is damaged (%w), and no copy of it could be made: %w", path, bad, err)
		} else {
			err = fmt.Errorf("the settings file was damaged (%w), so default settings are used; the damaged file has been kept as %s", bad, kept)
		}
	}
	a.Normalize()
	return a, err
}

// SaveApp writes the application settings.
func (s *Store) SaveApp(a App) error {
	return writeJSON(filepath.Join(s.Dir, "settings.json"), a)
}

// fileError puts an error of the json package in words for the user.
type fileError struct {
	text string
	err  error
}

func (e *fileError) Error() string { return e.text }
func (e *fileError) Unwrap() error { return e.err }

// readJSON reads the contents of a file into v.
func readJSON(b []byte, v any) error {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")) // some editors add a byte order mark
	err := json.Unmarshal(b, v)
	line := func(end int64) int { return 1 + bytes.Count(b[:end], []byte("\n")) }
	var (
		syn *json.SyntaxError
		typ *json.UnmarshalTypeError
	)
	switch {
	case errors.As(err, &syn):
		// the last byte read may itself be a line end
		return &fileError{fmt.Sprintf("the file is not valid JSON near line %d", line(max(0, syn.Offset-1))), err}
	case errors.As(err, &typ) && typ.Field == "":
		return &fileError{"the file holds no settings", err}
	case errors.As(err, &typ):
		return &fileError{fmt.Sprintf("the setting %q on line %d has the wrong kind of value", typ.Field, line(typ.Offset)), err}
	}
	return err
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	// a name of its own, as another instance may be saving too
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync() // else a power cut could leave the new name on an empty file
	}
	err = errors.Join(err, f.Close())
	for try := 0; err == nil; try++ {
		if err = os.Rename(f.Name(), path); err == nil {
			return nil
		}
		// Windows refuses while another program has the old file open, which
		// virus scanners and other instances do for a moment
		if try < 20 {
			time.Sleep(20 * time.Millisecond)
			err = nil
		}
	}
	os.Remove(f.Name())
	return err
}

// Unescape expands the backslash escapes used in macros and the send
// dialog: \r \n \t \e \b \a \\ \xHH, and \NNN with one to three octal digits,
// such as \033 or \0. As in C, all octal digits that follow count, up to three.
// An unknown escape is an error.
func Unescape(s string) ([]byte, error) {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			out = append(out, c)
			continue
		}
		i++
		if i >= len(s) {
			return nil, errors.New(`a lone "\" at the end`)
		}
		switch s[i] {
		case 'r':
			out = append(out, '\r')
		case 'n':
			out = append(out, '\n')
		case 't':
			out = append(out, '\t')
		case 'e':
			out = append(out, 0x1b)
		case 'b':
			out = append(out, 0x08)
		case 'a':
			out = append(out, 0x07)
		case '0', '1', '2', '3', '4', '5', '6', '7':
			n, j := 0, i
			for ; j < len(s) && j < i+3 && s[j] >= '0' && s[j] <= '7'; j++ {
				n = n*8 + int(s[j]-'0')
			}
			if n > 0xff {
				return nil, fmt.Errorf(`"\%s" is more than a byte; the largest is "\377"`, s[i:j])
			}
			out = append(out, byte(n))
			i = j - 1
		case '\\':
			out = append(out, '\\')
		case 'x':
			if i+2 >= len(s) {
				return nil, errors.New(`"\x" needs two hex digits`)
			}
			hi, lo := hexVal(s[i+1]), hexVal(s[i+2])
			if hi < 0 || lo < 0 {
				return nil, fmt.Errorf(`"\x%s" is not a hex byte`, s[i+1:i+3])
			}
			out = append(out, byte(hi<<4|lo))
			i += 2
		default:
			return nil, fmt.Errorf(`unknown escape "\%c"`, s[i])
		}
	}
	return out, nil
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// ParseHex reads hex bytes written in any common way: "1B 5B 41", "1b5b41",
// "0x1B,0x5B", "1Bh 5Bh". White space and , : ; - separate groups. A digit on
// its own is a byte, so "1 2 A" is 01 02 0A, but a longer group must have two
// digits for each byte: in "1B5B4" one is missing, and nobody can tell which.
// It reports the first thing it cannot read.
func ParseHex(s string) ([]byte, error) {
	var out []byte
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",:;-", r)
	})
	for _, token := range fields {
		f := strings.TrimPrefix(strings.TrimPrefix(token, "0x"), "0X")
		f = strings.TrimSuffix(strings.TrimSuffix(f, "h"), "H")
		if f == "" {
			continue
		}
		for i := range len(f) {
			if hexVal(f[i]) < 0 {
				return nil, fmt.Errorf("%q is not hex", token)
			}
		}
		if len(f) == 1 {
			f = "0" + f
		} else if len(f)%2 == 1 {
			return nil, fmt.Errorf("%q has an odd number of hex digits", token)
		}
		for i := 0; i < len(f); i += 2 {
			out = append(out, byte(hexVal(f[i])<<4|hexVal(f[i+1])))
		}
	}
	return out, nil
}
