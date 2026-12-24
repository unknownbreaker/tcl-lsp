package resolve

import (
	"slices"
	"strings"
	"testing"

	"github.com/unknownbreaker/tcl-lsp/internal/index"
)

// A multi-word uplevel's words define nothing certain, in .tcl and .rvt, and a
// lookup that reaches what they may define answers nothing (#150).
func TestMultiWordUplevelThroughResolver(t *testing.T) {
	g := [2]string{"g.tcl", "proc h {} {}\n"}
	for _, l := range []string{"0", "1", "#0"} {
		up := "uplevel " + l + " "
		runJoinedCases(t, []joinedCase{
			{l + " decorated body in a proc", [][2]string{{"a.tcl", "proc p {} { set x 0; " + up + "DECO proc g {} {set x 1; puts $x} }"}}, "$x}", nil},
			{l + " decorated body in a page", [][2]string{{"p.rvt", "<? set x 0; " + up + "DECO proc g {} {set x 1; puts $x} ?>"}}, "$x}", nil},
			{l + " list in a page", [][2]string{{"p.rvt", "<? set x 0; " + up + "list {set x 1; puts $x} ?>"}}, "$x}", nil},
			{l + " list at file level", [][2]string{{"a.tcl", "set x 0\n" + up + "list {set x 1; puts $x}\n"}}, "$x}", nil},
			{l + " decorated proc", [][2]string{{"a.tcl", up + "DECO proc g {} {puts 1}\n@@g\n"}}, "", nil},
			{l + " decorated proc in a page", [][2]string{{"p.rvt", "<? " + up + "DECO proc g {} {puts 1}\n@@g ?>"}}, "", nil},
			{l + " proc hides a global one", [][2]string{g, {"a.tcl", "namespace eval ns {\n " + up + "proc h {a} {b}\n @@h\n}\n"}}, "", nil},
			{l + " word hides a global one", [][2]string{g, {"a.tcl", "namespace eval ns {\n " + up + "{set y 1;} {proc h {} {}}\n @@h\n}\n"}}, "", nil},
			{l + " call inside the word", [][2]string{g, {"a.tcl", up + "list {@@h}\n"}}, "", []string{"g.tcl"}},
			{l + " one script still defines", [][2]string{{"a.tcl", up + "{proc k {} {}}\n@@k\n"}}, "", []string{"a.tcl"}},
		})
		ix := index.New()
		ix.IndexFile("a.tcl", up+"DECO proc g {} {puts 1}\n")
		ix.IndexFile("p.rvt", "<? "+up+"list {proc g {} {puts 1}} ?>")
		if syms := ix.AllSymbols(); len(syms) != 0 {
			t.Errorf("uplevel %s: AllSymbols = %+v, want none", l, syms)
		}
	}
	runJoinedCases(t, []joinedCase{
		{"eval proc hides a global one", [][2]string{g, {"a.tcl", "namespace eval ns {\n eval proc h {a} {b}\n @@h\n}\n"}}, "", nil},
		{"instance variable in a spelled proc", [][2]string{{"a.tcl", "itcl::class C {\n variable x\n method m {} {uplevel #0 DECO proc ::g {x} {puts $@@x}}\n}\n"}}, "", nil},
		{"instance variable in the word", [][2]string{{"a.tcl", "itcl::class C {\n variable x\n method m {} {uplevel 1 {set y 1;} {puts $@@x}}\n}\n"}}, "", nil},
		{"instance variable in a proc in the word", [][2]string{{"a.tcl", "itcl::class C {\n variable x\n method m {} {uplevel 1 list {proc g {} {puts $@@x}}}\n}\n"}}, "", nil},
		{"instance variable in an eval in the word", [][2]string{{"a.tcl", "itcl::class C {\n variable x\n method m {} {uplevel 1 list {eval list {puts $@@x}}}\n}\n"}}, "", nil},
		{"instance variable in an uplevel in an eval", [][2]string{{"a.tcl", "itcl::class C {\n variable x\n method m {} {eval list {uplevel 1 list {puts $@@x}}}\n}\n"}}, "", nil},
		{"import in the word", [][2]string{g, {"a.tcl", "proc ::o::h {} {}\nnamespace eval ns {\n uplevel 0 list {namespace import ::o::h}\n @@h\n}\n"}}, "", nil},
		{"path in the word", [][2]string{g, {"a.tcl", "proc ::o::h {} {}\nnamespace eval ns {\n uplevel 0 list {namespace path ::o}\n @@h\n}\n"}}, "", nil},
		{"inherit in the word", [][2]string{g, {"b.tcl", "itcl::class B {method h {} {}}\n"}, {"a.tcl", "itcl::class C {\n uplevel 0 list {inherit B}\n method m {} {@@h}\n}\n"}}, "", nil},
		{"proc in a fallback itcl::body", [][2]string{g, {"a.tcl", "itcl::class ::K {method m {}}\nnamespace eval ns {itcl::body K::m {} {uplevel 0 proc h {a} {b}; @@h }}\n"}}, "", nil},
	})
}

// The words after `proc NAME ARGS` may run in NAME's namespace or in the one around
// the command (`eval proc ::m {v} {set y 1; h}` runs h here, and `eval proc ::m {v}
// {h}` in m; tclsh 8.6 and 9.0). A relative call in them is silent when the two
// differ, and what they may define hides a later candidate in both.
func TestSpelledProcBodyRunsInEitherNamespace(t *testing.T) {
	g := [2]string{"g.tcl", "proc h {} {}\nitcl::class B {method h {} {}}\n"}
	o := "proc ::o::h {} {}\n"
	for _, head := range []string{"eval", "uplevel 0", "uplevel #0", "eval DECO", "uplevel 0 DECO"} {
		runJoinedCases(t, []joinedCase{
			{head + " call, another namespace", [][2]string{g, {"a.tcl", "namespace eval ns {\n proc h {} {}\n proc k {} {" + head + " proc ::m {v} {set y 1; @@h}}\n}\n"}}, "", nil},
			{head + " call, a namespace's proc", [][2]string{g, {"a.tcl", o + head + " proc ::o::m {v} {@@h}\n"}}, "", nil},
			{head + " nested call", [][2]string{g, {"a.tcl", o + head + " proc ::o::m {v} {if {1} {puts [@@h]}}\n"}}, "", nil},
			{head + " absolute call", [][2]string{g, {"a.tcl", o + head + " proc ::o::m {v} {@@::h}\n"}}, "", []string{"g.tcl"}},
			{head + " call, the same namespace", [][2]string{g, {"a.tcl", head + " proc m {v} {@@h}\n"}}, "", []string{"g.tcl"}},
			{head + " call after the body", [][2]string{g, {"a.tcl", head + " proc m {a} {b} {; @@h}\n"}}, "", []string{"g.tcl"}},
			{head + " proc for the namespace around it", [][2]string{g, {"a.tcl", "namespace eval ns {\n " + head + " proc ::o::m {a} {set y 1; proc h {} {}}\n @@h\n}\n"}}, "", nil},
			{head + " proc for the proc's namespace", [][2]string{g, {"a.tcl", head + " proc ::o::m {a} {proc h {} {}}\nnamespace eval o {\n @@h\n}\n"}}, "", nil},
			{head + " import for the namespace around it", [][2]string{g, {"a.tcl", o + "namespace eval ns {\n " + head + " proc ::q::m {a} {set y 1; namespace import ::o::h}\n @@h\n}\n"}}, "", nil},
			{head + " import for the proc's namespace", [][2]string{g, {"a.tcl", o + head + " proc ::q::m {a} {namespace import ::o::h}\nnamespace eval q {\n @@h\n}\n"}}, "", nil},
			{head + " proc after the body", [][2]string{g, {"a.tcl", "namespace eval ns {\n " + head + " proc m {a} {b} {; proc h {} {}}\n @@h\n}\n"}}, "", nil},
			{head + " path after the body", [][2]string{g, {"a.tcl", o + "namespace eval ns {\n " + head + " proc m {a} {b} {; namespace path ::o}\n @@h\n}\n"}}, "", nil},
			{head + " proc before flags", [][2]string{g, {"a.tcl", "namespace eval ns {\n " + head + " proc m {a} {; proc h {} {}} -ttl 60\n @@h\n}\n"}}, "", nil},
			{head + " proc nested in joined words", [][2]string{g, {"a.tcl", "namespace eval n {\n eval {set z 1;} {" + head + " proc ::m::g v {proc h {} {}}}\n}\nnamespace eval m {\n @@h\n}\n"}}, "", nil},
			{head + " import nested in joined words", [][2]string{g, {"a.tcl", o + "uplevel 0 {set z 1;} {" + head + " proc ::m::g v {namespace import ::o::h}}\nnamespace eval m {\n @@h\n}\n"}}, "", nil},
			{head + " path nested in joined words", [][2]string{g, {"a.tcl", o + "uplevel 0 {set z 1;} {" + head + " proc ::m::g v {namespace path ::o}}\nnamespace eval m {\n @@h\n}\n"}}, "", nil},
			{head + " proc nested in a spelled proc", [][2]string{g, {"a.tcl", "namespace eval n {\n " + head + " proc ::m::g v {" + head + " proc ::k::j v {proc h {} {}}}\n}\nnamespace eval k {\n @@h\n}\n"}}, "", nil},
			{head + " relative proc nested in a spelled proc", [][2]string{g, {"a.tcl", head + " proc ::m::g v {" + head + " proc k::j v {proc h {} {}}}\nnamespace eval m::k {\n @@h\n}\n"}}, "", nil},
			{head + " import after the body, for the proc's namespace", [][2]string{g, {"a.tcl", o + head + " proc ::m::g v {eval} {namespace import ::o::h}\nnamespace eval m {\n @@h\n}\n"}}, "", nil},
			{head + " relative variable", [][2]string{{"a.tcl", "namespace eval a {variable x}\nnamespace eval m::a {variable x}\nproc p {} {" + head + " proc ::m::g v {puts $@@a::x}}\n"}}, "", nil},
			{head + " inherit for the proc's namespace", [][2]string{g, {"a.tcl", "itcl::class ::m::D {method k {} {@@h}}\n" + head + " proc ::m::g v {itcl::class D {inherit ::B}}\n"}}, "", nil},
			{head + " proc for a class's namespace around it", [][2]string{g, {"a.tcl", "namespace eval o {\n itcl::class C {method m {} {" + head + " proc ::o::g v {proc h {} {}}}}\n}\nnamespace eval o {\n @@h\n}\n"}}, "", nil},
			{head + " bare variable in a relative namespace", [][2]string{{"a.tcl", "namespace eval a {variable x}\nnamespace eval m::a {variable x}\n" + head + " proc ::m::g v {namespace eval a {puts $@@x}}\n"}}, "", nil},
			{head + " call in an absolute namespace", [][2]string{g, {"a.tcl", o + head + " proc ::m::g v {eval; namespace eval ::o {@@h}}\n"}}, "", []string{"a.tcl"}},
			{head + " call in an absolute proc", [][2]string{g, {"a.tcl", o + head + " proc ::m::g v {proc ::o::k {} {@@h}}\n"}}, "", []string{"a.tcl"}},
			{head + " call in an absolute decorated proc", [][2]string{g, {"a.tcl", o + head + " proc ::m::g v {DECO proc ::o::k {} {@@h}}\n"}}, "", []string{"a.tcl"}},
			{head + " proc in a method, for its class by name", [][2]string{g, {"a.tcl", "itcl::class C {\n method m {} {" + head + " proc ::C::g v {proc h {} {}}}\n method n {} {@@h}\n}\n"}}, "", nil},
			{head + " proc in a method, for its class by relative name", [][2]string{g, {"a.tcl", "itcl::class C {\n method m {} {" + head + " proc C::g v {proc h {} {}}}\n method n {} {@@h}\n}\n"}}, "", nil},
			{head + " proc in a method, unqualified", [][2]string{g, {"a.tcl", "itcl::class C {\n method m {} {" + head + " proc g v {proc h {} {}}}\n method n {} {@@h}\n}\n"}}, "", nil},
			{head + " import in a method, for its class", [][2]string{g, {"a.tcl", o + "itcl::class C {\n method m {} {" + head + " proc ::C::g v {namespace import ::o::h}}\n method n {} {@@h}\n}\n"}}, "", nil},
			{head + " import in a method, unqualified", [][2]string{g, {"a.tcl", o + "itcl::class C {\n method m {} {" + head + " proc g v {namespace import ::o::h}}\n method n {} {@@h}\n}\n"}}, "", nil},
			{head + " proc nested in a method, for its class", [][2]string{g, {"a.tcl", "itcl::class C {\n method m {} {" + head + " proc ::m::g v {" + head + " proc ::C::j v {proc h {} {}}}}\n method n {} {@@h}\n}\n"}}, "", nil},
			{head + " proc in an itcl::body", [][2]string{g, {"a.tcl", "namespace eval ns {\n itcl::class K {method m {}; method n {} {@@h}}\n itcl::body K::m {} {" + head + " proc g v {proc h {} {}}}\n}\n"}}, "", nil},
			{head + " proc in an itcl::body of the global class", [][2]string{g, {"a.tcl", "itcl::class K {method m {}; method n {} {@@h}}\nnamespace eval ns {\n itcl::body K::m {} {" + head + " proc g v {proc h {} {}}}\n}\n"}}, "", nil},
			{head + " itcl::body of either class in the word", [][2]string{g, {"a.tcl", head + " proc ::o::g v {itcl::body C::m {} {proc h {} {}}}\nnamespace eval o {\n itcl::class C {method n {} {@@h}}\n}\n"}}, "", nil},
			{head + " in a method", [][2]string{g, {"a.tcl", "itcl::class C {\n method h {} {}\n method m {} {" + head + " proc ::g {} {set y 1; @@h}}\n}\n"}}, "", nil},
		})
	}
}

// A $x in an uplevel's joined words may be another frame's, so it is never listed
// with the x of the proc around it.
func TestMultiWordUplevelReferencesOutsideTheWord(t *testing.T) {
	for _, word := range []string{"#0 proc g {x} {puts $x}", "1 DECO proc g {x} {puts $x}", "1 DECO proc ::o::g {x} {puts $x} -ttl 60", "1 list {puts $x}", "1 list {proc g {x} {puts $x}}"} {
		src := "proc p {x} {uplevel " + word + "; puts $x}"
		ix := index.New()
		ix.IndexFile("a.tcl", src)
		r := New(ix)
		var got []int
		for _, l := range r.References("a.tcl", src, len("proc p {")) {
			got = append(got, l.NameStart)
		}
		slices.Sort(got)
		if len(got) != 2 || got[0] != len("proc p {") || got[1] < strings.LastIndex(src, "$x") {
			t.Errorf("References of p's x in %q = %v, want the parameter and the last $x", src, got)
		}
		if hl := r.FileHighlights("a.tcl", src, len("proc p {")); len(hl) != 2 {
			t.Errorf("FileHighlights of p's x in %q = %v, want 2", src, hl)
		}
	}
}

// Every shape indexes, asked about or not, wherever its command is written: bracketed
// scripts are walked apart from the file.
func TestJoinedWordsIndexInEveryPosition(t *testing.T) {
	for _, cmd := range []string{
		"eval list {a b}", "eval exec $a {b}", "eval interp create {b}", "eval proc g {a} {b}", "eval proc ::m::g {a} {proc h {} {}}",
		"uplevel 1 list {a b}", "uplevel #0 proc ::m::g {a} {b} {c}", "uplevel 0 {set y 1;} {eval DECO proc a::g v {proc h {} {}}}",
	} {
		for _, wrap := range []string{"%", "set r [%]\n", "return [%]", "puts \"[%]\"", "if {[%]} {}", "proc p {} {set r [list [%]]}",
			"namespace eval n {set r [%]}", "itcl::class C {method m {} {set r [%]}}", "eval list {set r [%]}", "uplevel 0 proc ::o::g v {set r [%]}"} {
			src := strings.Replace(wrap, "%", cmd, 1)
			for file, text := range map[string]string{"a.tcl": src, "p.rvt": "<? " + src + " ?>"} {
				ix := index.New()
				ix.IndexFile(file, text)
				ix.IndexFileChecked(file, text)
				r := New(ix)
				for at := range len(text) {
					r.Definition(file, text, at)
				}
			}
		}
	}
}
