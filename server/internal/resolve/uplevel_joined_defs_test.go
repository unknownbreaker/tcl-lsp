package resolve

import (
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
		{"proc in a fallback itcl::body", [][2]string{g, {"a.tcl", "itcl::class ::K {method m {}}\nnamespace eval ns {itcl::body K::m {} {uplevel 0 proc h {a} {b}; @@h }}\n"}}, "", nil},
	})
}
