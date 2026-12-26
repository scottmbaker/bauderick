package profile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestStore(t *testing.T) {
	s := &Store{Dir: filepath.Join(t.TempDir(), "new", "folder")}
	if len(s.List()) != 0 {
		t.Error("an empty store lists profiles")
	}
	p := Default()
	p.Name, p.Port, p.Serial.Baud = "Board: rev/2", "COM7", 9600
	p.Macros = []Macro{{"Reset", `reset\r`}}
	p.Highlights = HighlightPresets()
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	q, err := s.Load(p.Name)
	if err != nil || !reflect.DeepEqual(p, q) {
		t.Fatalf("%v\nsaved  %+v\nloaded %+v", err, p, q)
	}
	if !p.Equal(q) {
		t.Error("Equal says they differ")
	}
	p.Name = "alpha"
	s.Save(p)
	if got := s.List(); !reflect.DeepEqual(got, []string{"alpha", "Board: rev/2"}) {
		t.Errorf("list %q", got)
	}
	if err := s.Rename("alpha", "Board: rev/2"); err == nil {
		t.Error("renamed over another profile")
	}
	if err := s.Rename("alpha", "Alpha"); err != nil || !s.Exists("Alpha") {
		t.Errorf("changing only the case: %v", err)
	}
	if err := s.Rename("Alpha", "beta"); err != nil {
		t.Error(err)
	}
	if s.Exists("alpha") || !s.Exists("beta") {
		t.Error("the old name is still there after renaming")
	}
	if err := s.Delete("beta"); err != nil || len(s.List()) != 1 {
		t.Errorf("deleting: %v, list %q", err, s.List())
	}
	if s.Save(Profile{Name: "  "}) == nil {
		t.Error("saved a profile without a name")
	}
}

// TestOldFile loads a profile written before the newer fields existed.
func TestOldFile(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	os.MkdirAll(s.profileDir(), 0o755)
	os.WriteFile(filepath.Join(s.profileDir(), "old.json"),
		[]byte(`{"name":"old","type":"serial","port":"COM3","serial":{"baud":300},"scheme":"gone","char_delay_ms":-4,"macros":null}`), 0o644)
	os.WriteFile(filepath.Join(s.profileDir(), "broken.json"), []byte(`{`), 0o644)
	p, err := s.Load("old")
	if err != nil {
		t.Fatal(err)
	}
	if p.Serial.Baud != 300 || p.Serial.DataBits != 8 || !p.ZmodemAuto || p.PulseMs != 100 || p.Scheme != "Dark" ||
		p.CharDelayMs != 0 || p.Macros == nil || p.Highlights == nil {
		t.Errorf("%+v", p)
	}
	if got := s.List(); len(got) != 1 {
		t.Errorf("list %q", got)
	}
}

func TestApp(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	a := s.LoadApp()
	if !a.ConfirmClose || !a.ShowToolbar || a.HexRow != 16 {
		t.Errorf("defaults %+v", a)
	}
	p := Default()
	a.LastNew, a.HexRow, a.ShowToolbar, a.FindHistory = &p, 32, false, []string{"x"}
	if err := s.SaveApp(a); err != nil {
		t.Fatal(err)
	}
	if b := s.LoadApp(); !reflect.DeepEqual(a, b) {
		t.Errorf("saved  %+v\nloaded %+v", a, b)
	}
	os.WriteFile(filepath.Join(s.Dir, "settings.json"), []byte(`{"show_signals":false,"hex_row":7}`), 0o644)
	if b := s.LoadApp(); b.ShowSignals || !b.ShowToolbar || b.HexRow != 16 {
		t.Errorf("old settings became %+v", b)
	}
	if got := AddRecent([]string{"a", "b", "c"}, "b", 3); !reflect.DeepEqual(got, []string{"b", "a", "c"}) {
		t.Errorf("AddRecent %q", got)
	}
}

// TestDeviceNames checks the file names before it saves anything: saving under
// a name that Windows takes for a device could open that device.
func TestDeviceNames(t *testing.T) {
	for name, want := range map[string]string{
		"COM7": "COM7_.json", "com1.old": "com1_.old.json", "NUL": "NUL_.json", "Con ": "Con_.json", "LPT1 .x": "LPT1_ .x.json",
		"COM10": "COM10.json", "COM": "COM.json", "Console": "Console.json", "my COM7": "my COM7.json",
		"a/b:c": "a_b_c.json", "dots.. ": "dots.json", "...": "_.json", "é*": "é_.json",
	} {
		if got := fileName(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	if t.Failed() {
		return
	}
	s := &Store{Dir: t.TempDir()}
	for _, name := range []string{"COM7", "NUL", "...", strings.Repeat("n", 100)} {
		p := Default()
		p.Name = name
		if err := s.Save(p); err != nil {
			t.Fatal(err)
		}
		if q, err := s.Load(name); err != nil || q.Name != name {
			t.Errorf("%q: loaded %q, %v", name, q.Name, err)
		}
	}
	if got := s.List(); len(got) != 4 {
		t.Errorf("list %q", got)
	}
}

// TestFilesByHand has profile files that were copied and edited.
func TestFilesByHand(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	p := Default()
	p.Name, p.Port = "one", "COM3"
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(s.profileDir(), "one.json"))
	os.WriteFile(filepath.Join(s.profileDir(), "two.json"), append([]byte("\xef\xbb\xbf"), b...), 0o644)
	if got := s.List(); !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Fatalf("list %q", got)
	}
	q, err := s.Load("two")
	if err != nil || q.Name != "two" || q.Port != "COM3" {
		t.Errorf("%v, %+v", err, q)
	}
	if err := s.Delete("two"); err != nil || !s.Exists("one") {
		t.Errorf("deleting the copy: %v", err)
	}
}

// TestDamaged has files that cannot be read: they are told of, not hidden.
func TestDamaged(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	p := Default()
	p.Name = "good"
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	if a, err := s.ReadApp(); err != nil || !a.ConfirmClose {
		t.Errorf("without a settings file: %v", err)
	}
	os.WriteFile(filepath.Join(s.profileDir(), "cut short.json"), []byte(`{"name":"cut short","po`), 0o644)
	os.WriteFile(filepath.Join(s.profileDir(), "wrong.json"), []byte(`{"name":"wrong","serial":{"baud":"fast"}}`), 0o644)
	os.WriteFile(filepath.Join(s.profileDir(), "notes.txt"), []byte(`not a profile`), 0o644)
	names, problems := s.ListAll()
	if !reflect.DeepEqual(names, []string{"good"}) || !reflect.DeepEqual(s.List(), names) {
		t.Errorf("names %q", names)
	}
	if len(problems) != 2 || problems[0].Name() != "cut short" || problems[1].File != "wrong.json" ||
		problems[0].Err.Error() != "the file is not valid JSON near line 1" ||
		problems[1].Err.Error() != `the setting "serial.baud" on line 1 has the wrong kind of value` {
		t.Fatalf("problems %v", problems)
	}
	if err := s.DeleteProblem(problems[0]); err != nil {
		t.Error(err)
	}
	if _, left := s.ListAll(); len(left) != 1 || !s.Exists("wrong") || s.Exists("cut short") {
		t.Errorf("after deleting one: %v", left)
	}

	settings := filepath.Join(s.Dir, "settings.json")
	const damaged = `{"show_signals":false,"hex_row":`
	os.WriteFile(settings, []byte(damaged), 0o644)
	a, err := s.ReadApp()
	if err == nil || !a.ShowSignals || a.HexRow != 16 {
		t.Errorf("damaged settings: %v, %+v", err, a)
	}
	kept, _ := filepath.Glob(settings + ".bad-*")
	if len(kept) != 1 || !strings.Contains(err.Error(), kept[0]) {
		t.Fatalf("kept %q: %v", kept, err)
	}
	if b, _ := os.ReadFile(kept[0]); string(b) != damaged {
		t.Errorf("the copy has %q", b)
	}
	if _, err := s.ReadApp(); err != nil {
		t.Errorf("told twice: %v", err)
	}
	if err := s.SaveApp(a); err != nil {
		t.Error(err)
	}
	if _, err := s.ReadApp(); err != nil {
		t.Errorf("after saving: %v", err)
	}
}

// TestDamageInWords checks what the user reads about a damaged file.
func TestDamageInWords(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	os.MkdirAll(s.profileDir(), 0o755)
	for _, c := range []struct{ file, want string }{
		{"{\n  \"name\": \"x\",\n  \"port\": 7\n}\n", `the setting "port" on line 3 has the wrong kind of value`},
		{"{\n  \"port\": {\n    \"a\": 1\n  }\n}\n", `the setting "port" on line 2 has the wrong kind of value`},
		{"{\n  \"serial\": {\n    \"baud\": [\n9600]\n  }\n}\n", `the setting "serial.baud" on line 3 has the wrong kind of value`},
		{"\xef\xbb\xbf{\r\n\"serial\": {\"baud\": 9600.5}\r\n}", `the setting "serial.baud" on line 2 has the wrong kind of value`},
		{"[1]", "the file holds no settings"},
		{"", "the file is not valid JSON near line 1"},
		{"{\n  \"port\": \"COM3\n}\n", "the file is not valid JSON near line 2"},
		{"{\n  \"port\": \"COM3\",\n}\n", "the file is not valid JSON near line 3"},
		{"{\n  \"port\": \"COM3\"\n", "the file is not valid JSON near line 2"},
	} {
		os.WriteFile(s.File("x"), []byte(c.file), 0o644)
		_, err := s.Load("x")
		if err == nil || err.Error() != "x.json: "+c.want {
			t.Errorf("%q: %v, want %s", c.file, err, c.want)
		}
		var (
			syn *json.SyntaxError
			typ *json.UnmarshalTypeError
		)
		if !errors.As(err, &syn) && !errors.As(err, &typ) {
			t.Errorf("%q: the cause is lost", c.file)
		}
	}
	os.WriteFile(filepath.Join(s.Dir, "settings.json"), []byte("{\n\"hex_row\": \"16\"}"), 0o644)
	if _, err := s.ReadApp(); err == nil || !strings.Contains(err.Error(), `(the setting "hex_row" on line 2 has the wrong kind of value)`) {
		t.Errorf("settings: %v", err)
	}
	if _, err := s.Load("missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

// TestSaveTogether saves and loads one profile from many goroutines, as
// several instances of the program might.
func TestSaveTogether(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	p := Default()
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Go(func() {
			q := p
			q.Answerback = strings.Repeat("x", 5000*i)
			for j := 0; j < 10; j++ {
				if err := s.Save(q); err != nil {
					t.Error(err)
				}
				var se *json.SyntaxError
				if _, err := s.Load(p.Name); errors.As(err, &se) {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if _, err := s.Load(p.Name); err != nil {
		t.Error(err)
	}
	if ents, _ := os.ReadDir(s.profileDir()); len(ents) != 1 {
		t.Errorf("%d files left", len(ents))
	}
}
