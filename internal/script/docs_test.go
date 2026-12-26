package script

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"bauderick/internal/xfer"
)

// reference reads the scripting reference.
func reference(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/scripting.md")
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// row returns the line of a table that begins with a cell.
func row(doc, cell string) string {
	_, rest, _ := strings.Cut(doc, "\n| "+cell+" |")
	line, _, _ := strings.Cut(rest, "\n")
	return line
}

// TestReferenceFunctions compares the headings of the reference with the
// function table, signatures and all.
func TestReferenceFunctions(t *testing.T) {
	var got, want []string
	for _, m := range regexp.MustCompile("(?m)^### `(.+)`$").FindAllStringSubmatch(reference(t), -1) {
		got = append(got, m[1])
	}
	for _, d := range Methods() {
		want = append(want, d.Signature)
	}
	for _, s := range want {
		if !slices.Contains(got, s) {
			t.Errorf("docs/scripting.md has no heading `%s`", s)
		}
	}
	for _, s := range got {
		if !slices.Contains(want, s) {
			t.Errorf("docs/scripting.md describes `%s`, which does not exist", s)
		}
	}
}

// TestReferenceNames checks that everything else a script can use is named in
// the reference.
func TestReferenceNames(t *testing.T) {
	doc := reference(t)
	names := func(where, text string, want []string) {
		t.Helper()
		for _, n := range want {
			if !strings.Contains(text, "`"+n+"`") {
				t.Errorf("docs/scripting.md does not name `%s` %s", n, where)
			}
		}
	}
	_, builtins, _ := strings.Cut(doc, "These functions and constants of Starlark are available:")
	builtins, _, _ = strings.Cut(builtins, "Its values have")
	names("as a function of Starlark", builtins, starlark.Universe.Keys())

	for typ, v := range map[string]starlark.HasAttrs{
		"string": starlark.String(""),
		"bytes":  starlark.Bytes(""),
		"list":   starlark.NewList(nil),
		"dict":   starlark.NewDict(0),
		"set":    starlark.NewSet(0),
	} {
		names("as a method of "+typ, row(doc, typ), v.AttrNames())
	}

	documented := map[string]bool{}
	for _, d := range Methods() {
		name, _, _ := strings.Cut(d.Name, ".")
		documented[name] = true
	}
	for name, v := range predeclared() {
		if starlark.Universe.Has(name) || isHidden(name) || name == methodName || documented[name] {
			continue
		}
		mod, ok := v.(*starlarkstruct.Module)
		switch {
		case !ok || name == "json":
			members := []string{name}
			if ok {
				members = nil
				for _, m := range mod.AttrNames() {
					members = append(members, name+"."+m)
				}
			}
			for _, m := range members {
				if !strings.Contains(doc, "\n| `"+m+"(") {
					t.Errorf("docs/scripting.md does not describe %s", m)
				}
			}
		case name == "math":
			for _, m := range mod.AttrNames() {
				if s := row(doc, "`math`"); !strings.Contains(s, "`"+m+"`") && !strings.Contains(s, "`math."+m+"`") {
					t.Errorf("docs/scripting.md does not name math.%s", m)
				}
			}
		default:
			t.Errorf("no test looks for the module %s in docs/scripting.md", name)
		}
	}
}

// TestReferenceValues checks the numbers and codes in the reference.
func TestReferenceValues(t *testing.T) {
	doc := reference(t)
	want := []string{
		fmt.Sprintf("Up to %d MB that has not been taken", inputCap>>20),
		fmt.Sprintf("`max` can be 1 to %d.", inputCap),
		fmt.Sprintf("at most %d MB, or a list", maxText>>20),
		fmt.Sprintf("%d million items", maxItems/1_000_000),
		fmt.Sprintf("about %d million bits", maxBits/1_000_000),
		fmt.Sprintf("%d,000 digits", maxDigits/1000),
		fmt.Sprintf("more than %d levels", maxDepth),
		fmt.Sprintf("decode can be %d MB", maxJSON>>20),
		fmt.Sprintf("%d MB more memory", maxMemory>>20),
		fmt.Sprintf("more than %d seconds", int(connectTimeout.Seconds())),
		fmt.Sprintf("after %d seconds", int(sentTimeout.Seconds())),
		"`%%`", "`%f`",
	}
	for c := range strftimeLayouts {
		want = append(want, "`%"+string(c)+"`")
	}
	for _, p := range xfer.ProtocolNames() {
		want = append(want, "`\""+strings.ToLower(p)+"\"`")
	}
	text := strings.Join(strings.Fields(doc), " ")
	for _, s := range want {
		if !strings.Contains(text, s) {
			t.Errorf("docs/scripting.md lacks %q", s)
		}
	}
}

// TestReferenceExamples parses the scripts in the reference and runs those
// that suit the demo device.
func TestReferenceExamples(t *testing.T) {
	blocks := regexp.MustCompile("(?s)\n```python\n(.*?)```").FindAllStringSubmatch(reference(t), -1)
	want := []string{"PASS", "time,cts,dsr,dcd,ri", ""} // what each prints first; "" for one that is not run
	if len(blocks) != len(want) {
		t.Fatalf("%d scripts, and results for %d", len(blocks), len(want))
	}
	for i, b := range blocks {
		f, err := dialect.Parse("example", b[1], 0)
		if err == nil {
			_, err = starlark.FileProgram(f, predeclared().Has)
		}
		if err != nil {
			t.Errorf("example %d: %v", i, err)
			continue
		}
		if want[i] == "" {
			continue
		}
		s, r, out := demoRunner(t, nil)
		s.Connect()
		waitFor(t, "a connection", func() bool { return s.Status().State.String() == "Connected" })
		if err := r.Run("example", b[1], ""); err != nil || !strings.HasPrefix(out(), want[i]) {
			t.Errorf("example %d: %v\n%s", i, err, out())
		}
	}
}
