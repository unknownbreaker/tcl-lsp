package resolve

import (
	"strings"
	"testing"

	"github.com/unknownbreaker/tcl-lsp/internal/index"
)

// joinedCase indexes files in order and asks at the last mark in the last file.
// want lists the files that goto-definition answers with.
type joinedCase struct {
	name  string
	files [][2]string
	mark  string
	want  []string
}

func runJoinedCases(t *testing.T, cases []joinedCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ix := index.New()
			for _, f := range c.files {
				ix.IndexFile(f[0], f[1])
			}
			last := c.files[len(c.files)-1]
			at := strings.LastIndex(last[1], c.mark)
			if at < 0 {
				t.Fatalf("mark %q not in source", c.mark)
			}
			if c.mark[0] == '$' {
				at++
			}
			var got []string
			for _, l := range New(ix).Definition(last[0], last[1], at) {
				got = append(got, l.File)
			}
			if strings.Join(got, " ") != strings.Join(c.want, " ") {
				t.Errorf("Definition at %q = %v, want %v", c.mark, got, c.want)
			}
		})
	}
}

// Nothing in a multi-word eval's braced word is a definition, so nothing jumps to
// it, lists it or treats a proc in it as a scope, in .tcl and .rvt (#151; tclsh 8.6
// and 9.0: no h, ::x unset).
func TestMultiWordEvalWordDefinesNothingThroughResolver(t *testing.T) {
	runJoinedCases(t, []joinedCase{
		{"proc", [][2]string{{"a.tcl", "eval list {proc h {} {}}\nh\n"}}, "h\n", nil},
		{"proc in a page", [][2]string{{"p.rvt", "<? eval list {proc h {} {}}\nh\n?>"}}, "h\n", nil},
		{"variable", [][2]string{{"a.tcl", "eval foo {set ::x 1}\nputs $::x\n"}}, "$::x", nil},
		{"variable in a page", [][2]string{{"p.rvt", "<? eval foo {set ::x 1}\nputs $::x\n?>"}}, "$::x", nil},
		{"use in the proc", [][2]string{{"a.tcl", "eval list {proc h {x} {puts $x}}\n"}}, "$x}", nil},
		{"instance variable", [][2]string{{"a.tcl", "itcl::class C {\n variable v\n method m {} {eval list {proc h {} {puts $v}}}\n}\n"}}, "$v}", nil},
	})
	for file, src := range map[string]string{
		"a.tcl": "eval list {proc h {x} {puts $x}; set ::x 1; itcl::class K {method m {} {}}}\n",
		"p.rvt": "<? eval list {proc h {x} {puts $x}; set ::x 1; itcl::class K {method m {} {}}}\n?>",
	} {
		ix := index.New()
		ix.IndexFile(file, src)
		if syms := ix.AllSymbols(); len(syms) != 0 {
			t.Errorf("%s: AllSymbols = %+v, want none", file, syms)
		}
		use := strings.LastIndex(src, "$x") + 1
		r := New(ix)
		if refs, hl := r.References(file, src, use), r.FileHighlights(file, src, use); len(refs)+len(hl) != 0 {
			t.Errorf("%s: at $x in h, References = %v, FileHighlights = %v, want none", file, refs, hl)
		}
	}
}

// The word may still run (`eval {set y 1;} {proc h {} {}}` defines h), so a lookup
// that passes a command, class or import it may create answers nothing rather than
// the next candidate, which Tcl would not call.
func TestMultiWordEvalWordHidesLaterCandidates(t *testing.T) {
	g := [2]string{"g.tcl", "proc h {} {}\nitcl::class G {method run {} {}; method t {} {}}\n"}
	b := [2]string{"b.tcl", "proc ::b::h {} {}\n"}
	runJoinedCases(t, []joinedCase{
		{"proc in a namespace", [][2]string{g, {"a.tcl", "namespace eval ns {\n eval {set y 1;} {proc h {} {}}\n h\n}\n"}}, "h\n", nil},
		{"import", [][2]string{g, b, {"a.tcl", "namespace eval ns {\n eval {set y 1;} {namespace import ::b::h}\n h\n}\n"}}, "h\n", nil},
		{"path", [][2]string{g, b, {"a.tcl", "namespace eval ns {\n eval {set y 1;} {namespace path ::b}\n h\n}\n"}}, "h\n", nil},
		{"own command wins over an uncertain path", [][2]string{g, {"a.tcl", "namespace eval ns {\n eval {set y 1;} {namespace path ::b}\n proc h {} {}\n h\n}\n"}}, "h\n", []string{"a.tcl"}},
		{"export alone changes nothing", [][2]string{g, {"a.tcl", "namespace eval ns {\n eval {set y 1;} {namespace export h}\n h\n}\n"}}, "h\n", []string{"g.tcl"}},
		{"method of a class in the word", [][2]string{g, {"a.tcl", "eval {set y 1;} {itcl::class K {method a {} {h }; method h {} {}}}\n"}}, "h }", nil},
		{"method added to a class by eval", [][2]string{g, {"a.tcl", "itcl::class K {\n eval {set y 1;} {method h {} {}}\n method a {} {h }\n}\n"}}, "h }", nil},
		{"class in a namespace", [][2]string{g, {"a.tcl", "namespace eval ns {\n eval {set y 1;} {itcl::class G {method t {} {}}}\n itcl::body G::run {} {t }\n}\n"}}, "t }", nil},
		{"defined elsewhere", [][2]string{g, {"a.tcl", "eval list {proc h {} {}}\nh\n"}}, "h\n", []string{"g.tcl"}},
		{"call inside the word", [][2]string{g, {"a.tcl", "eval list {proc k {} {h }}\n"}}, "h }", []string{"g.tcl"}},
		{"another page", [][2]string{g, {"q.rvt", "<? eval {set y 1;} {proc h {} {}} ?>"}, {"p.rvt", "<? h ?>"}}, "h ", []string{"g.tcl"}},
		{"the same page", [][2]string{g, {"p.rvt", "<? eval {set y 1;} {proc h {} {}}\nh ?>"}}, "h ?", nil},
	})
}

// Re-indexing a file without the eval takes its uncertainty away.
func TestMultiWordEvalUncertaintyEndsWithTheFile(t *testing.T) {
	ix := index.New()
	ix.IndexFile("g.tcl", "proc h {} {}\n")
	use := "namespace eval ns {\n h\n}\n"
	ix.IndexFile("use.tcl", use)
	ask := func() int { return len(New(ix).Definition("use.tcl", use, strings.Index(use, "h\n"))) }
	for _, word := range []string{"proc h {} {}", "namespace import ::b::*"} {
		ix.IndexFile("e.tcl", "namespace eval ns {eval {set y 1;} {"+word+"}}\n")
		if n := ask(); n != 0 {
			t.Errorf("%s: %d answers while the eval may run it, want 0", word, n)
		}
		ix.IndexFile("e.tcl", "\n")
		if n := ask(); n != 1 {
			t.Errorf("%s: %d answers once it is gone, want 1", word, n)
		}
	}
}
