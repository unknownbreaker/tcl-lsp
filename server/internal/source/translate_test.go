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
		{"a\r\nb", "a\r\nb"},
		{"a\r\r\nb", "a\n\r\nb"},
		{"a\r", "a\n"},
		{"\r\n", "\r\n"},
		{"a\\\r\n  b", "a\\\n   b"},
		{"a\\\\\r\nb", "a\\\\\r\nb"},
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
	src := "<? proc a {} {}\rproc b {} {} ?>\n"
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
	src := "proc p {} {\r    return\r    puts a\r}\n"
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
	body := "# c\rnamespace eval ::n {\r  namespace export f\r  proc f {x} {\r    set y $x\r    return $y\r  }\r}\r" +
		"itcl::class C {\r  inherit B\r  method m {} {}\r}\r" +
		"proc g {} {\r  set o [::C #auto]\r  $o m\r}\n"
	for _, c := range []struct{ path, src string }{
		{"x.tcl", body},
		{"p.rvt", "<p><? " + body + " ?></p>\n"},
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
			if raw := f(strings.ReplaceAll(cr, "\r", " ")); reflect.DeepEqual(raw, f(lf)) {
				t.Errorf("%s %s: the same with no line ends, so the case tests nothing", c.path, name)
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

// A file whose only line ends are lone CRs is one line in a Neovim buffer with
// fileformat=unix (the default) and many in one with fileformat=mac, and both
// send the server the same text. No position in it is certain, so nothing that
// carries one is reported (#184). The names it may define still count, so a Check
// elsewhere knows a builtin it redefines.
func TestCROnlyFileReportsNoPosition(t *testing.T) {
	body := "proc set {args} {}\rnamespace eval ::n {\r  namespace export f\r}\r" +
		"itcl::class C {\r  inherit B\r  method m {} {}\r}\r" +
		"proc g {x} {\r  set x $x\r  set o [::C #auto]\r  $o m\r}\r"
	for _, c := range []struct{ path, src string }{
		{"x.tcl", body},
		{"p.rvt", "<? " + body + " ?>"},
	} {
		if d := Defs(c.path, c.src); len(d) != 0 {
			t.Errorf("%s Defs = %+v", c.path, d)
		}
		if r := Refs(c.path, c.src); len(r) != 0 {
			t.Errorf("%s Refs = %+v", c.path, r)
		}
		if f := Folds(c.path, c.src); len(f) != 0 {
			t.Errorf("%s Folds = %+v", c.path, f)
		}
		if d, ok := Reaching(c.path, c.src, strings.Index(c.src, "$x")+1); ok {
			t.Errorf("%s Reaching = %+v", c.path, d)
		}
		recv := strings.Index(c.src, "$o m") + 1
		if k := ClassOf(c.path, c.src, recv); len(k) != 0 {
			t.Errorf("%s ClassOf = %v", c.path, k)
		}
		if _, m, ok := ObjMethodAt(c.path, c.src, recv+len("o ")); ok {
			t.Errorf("%s ObjMethodAt = %s", c.path, m)
		}
		checked, fs := IndexUnitChecked(c.path, c.src)
		if len(fs) != 0 {
			t.Errorf("%s findings = %+v", c.path, fs)
		}
		for _, fi := range []tcl.FileIndex{checked, IndexUnit(c.path, c.src)} {
			if len(fi.Defs) != 0 || len(fi.Refs) != 0 {
				t.Errorf("%s index: %d defs, %d refs", c.path, len(fi.Defs), len(fi.Refs))
			}
			if !slices.Contains(fi.Created, "set") || len(fi.Classes) == 0 || len(fi.Namespaces) == 0 {
				t.Errorf("%s index lost its names: %+v", c.path, fi)
			}
		}
	}
}

// Strings that differ under source are never called repeats: a CRLF is one LF,
// not a space and an LF (tclsh 8.6 and 9.0).
func TestCRLFInAStringIsNotSpaceLF(t *testing.T) {
	for name, src := range map[string]string{
		"operands":  "if {$x eq \"a\r\nb\" || $x eq \"a \nb\"} { puts hi }\n",
		"condition": "if {$x eq \"a\r\nb\"} { puts 1 } elseif {$x eq \"a \nb\"} { puts 2 }\n",
		"braced":    "if {$x eq {a\r\nb} || $x eq {a \nb}} { puts hi }\n",
		"bodies":    "if {$x} { puts \"a\r\nb\" } else { puts \"a \nb\" }\n",
		"index":     "if {$x(a\r\nb) == $x(a \nb)} { puts hi }\n",
		"name":      "set {a\r\nb} ${a \nb}\n",
		"lone CR":   "if {$x eq \"a\r\nb\" || $x eq \"a \rb\"} { puts hi }\n",
	} {
		if _, fs := IndexUnitChecked("x.tcl", src); len(fs) != 0 {
			t.Errorf("%s: %q: findings = %+v, want none", name, src, fs)
		}
	}
	src := "if {$x eq \"a\r\nb\" || $x eq \"a\r\nb\"} { puts hi }\r\n"
	if _, fs := IndexUnitChecked("x.tcl", src); len(fs) != 1 {
		t.Fatalf("control: findings = %+v, want one", fs)
	}
}
