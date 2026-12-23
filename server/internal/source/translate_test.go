package source

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// translate reads line ends as source does under its default translation, and
// keeps every byte offset (#184).
func TestTranslate(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"a\nb", "a\nb"},
		{"a\rb", "a\nb"},
		{"a\r\nb", "a \nb"},
		{"a\r\r\nb", "a\n \nb"},
		{"a\r", "a\n"},
		{"\r\n", " \n"},
		{"a\\\r\n  b", "a\\\n   b"},
		{"a\\\\\r\nb", "a\\\\ \nb"},
		{"a\\\\\\\r\nb", "a\\\\\\\n b"},
		{"a\\\rb", "a\\\nb"},
		{"a\\\r", "a\\\n"},
	}
	for _, c := range cases {
		got := translate(c.in)
		if got != c.want {
			t.Errorf("translate(%q) = %q, want %q", c.in, got, c.want)
		}
		if len(got) != len(c.in) {
			t.Errorf("translate(%q) changed the length", c.in)
		}
	}
}

// Content with no carriage return is returned as is, with no copy.
func TestTranslateNoCRKeepsString(t *testing.T) {
	src := strings.Repeat("proc p {} { set x 1 }\n", 100)
	if got := translate(src); unsafe.StringData(got) != unsafe.StringData(src) {
		t.Fatal("translate copied content holding no carriage return")
	}
	if n := testing.AllocsPerRun(10, func() { translate(src) }); n != 0 {
		t.Fatalf("translate allocated %v times", n)
	}
}

func defNames(defs []tcl.Definition) []string {
	var out []string
	for _, d := range defs {
		if d.Kind == tcl.DefProc {
			out = append(out, d.Name)
		}
	}
	slices.Sort(out)
	return out
}

// Every analysis reads a file as source reads it (tclsh 8.6 and 9.0, #184): a
// lone carriage return ends a command and a comment, and a backslash before a
// CRLF continues the line, in a word and in a comment.
func TestFilesReadAsSourceReadsThem(t *testing.T) {
	cases := []struct {
		name, src string
		want      []string
	}{
		{"lone CR ends a command", "proc a {} {}\rproc b {} {}\n", []string{"::a", "::b"}},
		{"lone CR ends a comment", "# note\rproc b {} {}\n", []string{"::b"}},
		{"backslash-CRLF continues a comment", "# note \\\r\nproc b {} {}\r\nproc c {} {}\r\n", []string{"::c"}},
		{"backslash-CRLF continues a command", "proc b \\\r\n {} {}\r\n", []string{"::b"}},
		{"CRLF ends a command", "proc a {} {}\r\nproc b {} {}\r\n", []string{"::a", "::b"}},
	}
	for _, c := range cases {
		if got := defNames(Defs("x.tcl", c.src)); !slices.Equal(got, c.want) {
			t.Errorf("%s: Defs = %v, want %v", c.name, got, c.want)
		}
		if got := defNames(IndexUnit("x.tcl", c.src).Defs); !slices.Equal(got, c.want) {
			t.Errorf("%s: IndexUnit = %v, want %v", c.name, got, c.want)
		}
	}
}

// A .rvt is translated before its code blocks are read, and its offsets still
// map to the template.
func TestRVTReadAsSourceReadsIt(t *testing.T) {
	src := "<? proc a {} {}\rproc b {} {} ?>"
	defs := Defs("p.rvt", src)
	if got := defNames(defs); !slices.Equal(got, []string{"::request::a", "::request::b"}) {
		t.Fatalf("Defs = %v", got)
	}
	for _, d := range defs {
		if d.Name == "::request::b" && src[d.NameStart:d.NameEnd] != "b" {
			t.Errorf("b at %d..%d = %q", d.NameStart, d.NameEnd, src[d.NameStart:d.NameEnd])
		}
	}
}

// The Checks read the translated text: after a lone CR, `return` ends its own
// command, so the next one never runs (tclsh 8.6 and 9.0 print only "done").
func TestChecksReadAsSourceReadsIt(t *testing.T) {
	src := "proc p {} {\r    return\r    puts a\r}\r"
	_, fs := IndexUnitChecked("x.tcl", src)
	if len(fs) != 1 || src[fs[0].Start:fs[0].End] != "puts a" {
		t.Fatalf("findings = %+v, want one on puts a", fs)
	}
}

// Rivet passes an echo block's words to puts, past a vertical tab or form feed
// as past a space, so they are never read as a command.
func TestRVTEchoArgsSkipControlSpace(t *testing.T) {
	for _, sp := range []string{" ", "\v", "\f", "\t\v"} {
		src := "<b><?=" + sp + "set x $x ?></b>"
		if _, fs := IndexUnitChecked("p.rvt", src); len(fs) != 0 {
			t.Errorf("%q: findings = %+v, want none", src, fs)
		}
	}
	if _, fs := IndexUnitChecked("p.rvt", "<? set x $x ?>"); len(fs) != 1 {
		t.Fatalf("control: findings = %+v, want one", fs)
	}
}

// Every entry point answers for lone-CR line ends exactly as for LF ones, for
// .tcl and .rvt alike: each translates its content before reading it.
func TestEveryEntryTranslates(t *testing.T) {
	body := "namespace eval ::n {\r  proc f {x} {\r    set y $x\r    return $y\r  }\r}\r" +
		"itcl::class C {\r  inherit B\r  method m {} {}\r}\r" +
		"proc g {} {\r  set o [C #auto]\r  $o m\r}\r"
	for _, c := range []struct{ path, src string }{
		{"x.tcl", body},
		{"p.rvt", "<p><? " + body + " ?></p>"},
	} {
		cr, lf := c.src, strings.ReplaceAll(c.src, "\r", "\n")
		use := strings.Index(cr, "return $y") + len("return $")
		recv := strings.Index(cr, "$o m") + 1
		meth := recv + len("o ")
		same := func(name string, f func(string) any) {
			t.Helper()
			if a, b := f(cr), f(lf); !reflect.DeepEqual(a, b) {
				t.Errorf("%s %s: lone CR gave %#v, LF gave %#v", c.path, name, a, b)
			}
		}
		same("Defs", func(s string) any { return Defs(c.path, s) })
		same("IndexUnit", func(s string) any { return IndexUnit(c.path, s) })
		same("IndexUnitChecked", func(s string) any { fi, fs := IndexUnitChecked(c.path, s); return []any{fi, fs} })
		same("Refs", func(s string) any { return Refs(c.path, s) })
		same("Namespaces", func(s string) any { return Namespaces(c.path, s) })
		same("Classes", func(s string) any { return Classes(c.path, s) })
		same("Folds", func(s string) any { return Folds(c.path, s) })
		same("Reaching", func(s string) any { d, ok := Reaching(c.path, s, use); return []any{d, ok} })
		same("ClassOf", func(s string) any { return ClassOf(c.path, s, recv) })
		same("ObjMethodAt", func(s string) any { r, m, ok := ObjMethodAt(c.path, s, meth); return []any{r, m, ok} })
	}
}
