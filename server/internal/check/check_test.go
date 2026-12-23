package check

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// findings runs every Check over src.
func findings(src string) []Finding {
	var col Collector
	tcl.VisitCommands(src, col.Visitor())
	return col.Findings()
}

// only returns the findings of the Check id.
func only(fs []Finding, id string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Check == id {
			out = append(out, f)
		}
	}
	return out
}

// The parser's hostile inputs (unterminated braces, quotes and brackets,
// continuations, comment edges) hold no self-assignment and one constant
// condition, hidden_close.tcl's `"if" {1}`, which Tcl runs as `if 1`, so no
// other Check fires.
func TestHostileInputsFindOnlyKnownFindings(t *testing.T) {
	files, _ := filepath.Glob("../tcl/testdata/parsedump/*.tcl")
	if len(files) == 0 {
		t.Fatal("no hostile inputs found")
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		var got []string
		for _, fd := range findings(src) {
			got = append(got, fd.Check+" "+src[fd.Start:fd.End])
		}
		var want []string
		if filepath.Base(f) == "hidden_close.tcl" {
			want = []string{"constant-condition {1}"}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %q, want %q", f, got, want)
		}
	}
}

// Every prefix of a self-assignment, as it is typed, is silent until the
// command is whole.
func TestHalfTypedIsSilent(t *testing.T) {
	src := "proc p {} {\n    set x ${x}\n}\n"
	whole := len("proc p {} {\n    set x ${x}")
	for n := 0; n < len(src); n++ {
		fs := findings(src[:n])
		if n < whole && len(fs) != 0 {
			t.Errorf("prefix %q: got %+v, want none", src[:n], fs)
		}
	}
}

// Every prefix of a constant condition, as it is typed, is silent until the
// if has its body.
func TestConstantConditionHalfTyped(t *testing.T) {
	src := "if {1 == 1} {\n    puts x\n}\n"
	whole := len("if {1 == 1} {\n    puts x\n}")
	for n := 0; n <= len(src); n++ {
		fs := only(findings(src[:n]), constantConditionID)
		if want := n >= whole; (len(fs) == 1) != want || len(fs) > 1 {
			t.Errorf("prefix %q: got %+v, want a finding: %v", src[:n], fs, want)
		}
	}
}

func TestSelfAssignmentRange(t *testing.T) {
	src := "if 1 {\n  set  x  $x\n}"
	fs := only(findings(src), selfAssignmentID)
	if len(fs) != 1 {
		t.Fatalf("got %+v, want one finding", fs)
	}
	f := fs[0]
	if got := src[f.Start:f.End]; got != "set  x  $x" || f.Check != "self-assignment" || f.Severity != Warning || !reflect.DeepEqual(f.Assumes, []string{"if", "set"}) {
		t.Errorf("got %+v covering %q", f, got)
	}
}

func TestUnshadowed(t *testing.T) {
	fs := []Finding{
		{Check: "a", Assumes: []string{"set"}},
		{Check: "b", Assumes: []string{"string"}},
		{Check: "c"},
		{Check: "d", Assumes: []string{"foreach", "string"}},
		{Check: "e", Assumes: []string{"set", "string"}},
	}
	got := Unshadowed(fs, func(name string) bool { return name == "set" || name == "foreach" })
	if len(got) != 2 || got[0].Check != "b" || got[1].Check != "c" {
		t.Fatalf("got %+v, want b and c", got)
	}
}

func TestIsVarName(t *testing.T) {
	for s, want := range map[string]bool{
		"x": true, "x1_": true, "::x": true, "a::b": true, "::a::b": true, "1": true,
		"": false, "::": false, "a::": false, "a:b": false, "a:::b": false, "a(1)": false,
		"a b": false, "$x": false, "::::a": false, "a::::b": false,
	} {
		if got := isVarName(s); got != want {
			t.Errorf("isVarName(%q) = %v, want %v", s, got, want)
		}
	}
}

// literalLogic's recursion is bounded: a left-deep chain of `&&` (which the
// parser builds without nesting limits) is walked up to maxLogicDepth joiners and
// silent past it, so a huge generated condition cannot exhaust the stack.
func TestConstantConditionLongChains(t *testing.T) {
	chain := func(n int) string { // n comparisons, n-1 joiners
		return "if {1 == 1" + strings.Repeat(" && 1 == 1", n-1) + "} {}\n"
	}
	if fs := only(findings(chain(maxLogicDepth/2)), constantConditionID); len(fs) != 1 {
		t.Errorf("%d terms: got %+v, want one finding", maxLogicDepth/2, fs)
	}
	if fs := only(findings(chain(maxLogicDepth+1)), constantConditionID); len(fs) != 1 {
		t.Errorf("%d joiners: got %+v, want one finding", maxLogicDepth, fs)
	}
	if fs := only(findings(chain(maxLogicDepth+2)), constantConditionID); len(fs) != 0 {
		t.Errorf("%d joiners: got %+v, want none", maxLogicDepth+1, fs)
	}
}

// The hint covers the dead commands, from the first to the last, comments
// between them included; it assumes the exit and every body around it.
func TestUnreachableCodeRange(t *testing.T) {
	src := "proc p {} {\n    return\n    puts a ;# gone\n    set b 1\n}\n"
	fs := only(findings(src), unreachableCodeID)
	if len(fs) != 1 {
		t.Fatalf("got %+v, want one finding", fs)
	}
	f := fs[0]
	if got := src[f.Start:f.End]; got != "puts a ;# gone\n    set b 1" || f.Severity != Hint || !f.Unnecessary || !reflect.DeepEqual(f.Assumes, []string{"proc", "return"}) {
		t.Errorf("got %+v covering %q", f, got)
	}
}

// A script's unterminated last command (a brace, quote, bracket or `$name(`
// index left open) is rejected by Tcl, so it is left out of the range; with
// nothing else after the exit, the script is silent. A proc still being typed
// is silent until its body closes.
func TestUnreachableCodeHalfTyped(t *testing.T) {
	for src, want := range map[string]string{
		"return\nputs a {":         "",
		"return\nputs a\nputs \"b": "puts a",
		"return\nputs a\nset x [f": "puts a",
		// An index that never closes: Tcl reports "missing )" (#174).
		"return\nputs a\nputs $y(a b":   "puts a",
		"return\nputs a\nputs x$y(a b)": "puts a\nputs x$y(a b)",
		"proc p {} {\n    return\n  x":  "",
	} {
		fs := only(findings(src), unreachableCodeID)
		var got string
		if len(fs) == 1 {
			got = src[fs[0].Start:fs[0].End]
		}
		if len(fs) > 1 || got != want {
			t.Errorf("%q: got %+v, want a finding on %q", src, fs, want)
		}
	}
	src := "proc p {} {\n    return\n    puts a\n}\n"
	whole := len("proc p {} {\n    return\n    puts a\n}")
	for n := 0; n <= len(src); n++ {
		fs := only(findings(src[:n]), unreachableCodeID)
		if want := n >= whole; (len(fs) == 1) != want || len(fs) > 1 {
			t.Errorf("prefix %q: got %+v, want a finding: %v", src[:n], fs, want)
		}
	}
}

// Tcl splits words at a vertical tab, form feed and carriage return, so
// `return -level<VT>0 a` goes on in Tcl (tclsh 8.6 and 9.0). Such an exit reads
// its option and is silent, and an exit whose words hold one in a quoted word,
// or end at one, still ends its script (#184). CRLF line ends leave the hint
// alone.
func TestUnreachableCodeOtherSpace(t *testing.T) {
	for _, sp := range []string{"\v", "\f", "\r"} {
		src := "proc p {} { return -level" + sp + "0 a; puts runs }\n"
		if fs := only(findings(src), unreachableCodeID); len(fs) != 0 {
			t.Errorf("%q: got %+v, want none", src, fs)
		}
		for _, src := range []string{
			"proc p {} { return \"a" + sp + "b\"; puts runs }\n",
			"proc p {} { return" + sp + "; puts runs }\n",
		} {
			if fs := only(findings(src), unreachableCodeID); len(fs) != 1 || src[fs[0].Start:fs[0].End] != "puts runs" {
				t.Errorf("%q: got %+v, want one finding on puts runs", src, fs)
			}
		}
	}
	src := "proc p {} {\r\n    return\r\n    puts a\r\n}\r\n"
	if fs := only(findings(src), unreachableCodeID); len(fs) != 1 || src[fs[0].Start:fs[0].End] != "puts a" {
		t.Errorf("CRLF: got %+v, want one finding on puts a", fs)
	}
}
