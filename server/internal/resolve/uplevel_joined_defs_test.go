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
		{"call in a spelled proc of a namespace", [][2]string{g, {"a.tcl", "namespace eval A {}\nproc A::h {} {}\nuplevel #0 proc A::m {v} {@@h}\n"}}, "", []string{"a.tcl"}},
		{"the same after eval", [][2]string{g, {"a.tcl", "namespace eval A {}\nproc A::h {} {}\neval proc A::m {v} {@@h}\n"}}, "", []string{"a.tcl"}},
		{"call in a spelled global proc", [][2]string{g, {"a.tcl", "namespace eval A {\n proc h {} {}\n proc mk {} {uplevel #0 proc ::m {v} {@@h}}\n}\n"}}, "", []string{"g.tcl"}},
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

// A $x in an uplevel's joined words may be another frame's, so it is never listed
// with the x of the proc around it.
func TestMultiWordUplevelReferencesOutsideTheWord(t *testing.T) {
	for _, word := range []string{"#0 proc g {x} {puts $x}", "1 DECO proc g {x} {puts $x}", "1 list {puts $x}", "1 list {proc g {x} {puts $x}}"} {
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
