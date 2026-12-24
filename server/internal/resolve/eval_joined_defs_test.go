package resolve

import (
	"strings"
	"testing"

	"github.com/unknownbreaker/tcl-lsp/internal/index"
)

// joinedCase indexes files in order and asks at the last mark in the last file, or
// at @@ (removed) in whichever file has it when mark is "".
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
			last := c.files[len(c.files)-1]
			at := -1
			for _, f := range c.files {
				if i := strings.Index(f[1], "@@"); i >= 0 && c.mark == "" {
					f[1] = f[1][:i] + f[1][i+2:]
					last, at = f, i
				}
				ix.IndexFile(f[0], f[1])
			}
			if c.mark != "" {
				at = strings.LastIndex(last[1], c.mark)
				if at >= 0 && c.mark[0] == '$' {
					at++
				}
			}
			if at < 0 {
				t.Fatalf("mark %q not in source", c.mark)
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
		{"redefined in the word", [][2]string{g, {"a.tcl", "eval {set y 1;} {proc h {} {}}\nh\n"}}, "h\n", nil},
		{"variable also set in the word", [][2]string{{"v.tcl", "set ::x 0\n"}, {"a.tcl", "eval {set y 1;} {set ::x 1}\nputs $::x\n"}}, "$::x", []string{"v.tcl"}},
		{"call inside the word", [][2]string{g, {"a.tcl", "eval list {proc k {} {h }}\n"}}, "h }", []string{"g.tcl"}},
		{"another page", [][2]string{g, {"q.rvt", "<? eval {set y 1;} {proc h {} {}} ?>"}, {"p.rvt", "<? h ?>"}}, "h ", []string{"g.tcl"}},
		{"the same page", [][2]string{g, {"p.rvt", "<? eval {set y 1;} {proc h {} {}}\nh ?>"}}, "h ?", nil},
	})
}

// The same holds along an inheritance chain, through an itcl::body outside the word,
// and for a namespace path the word may clear. A plain proc in the word is no class,
// so it hides none (tclsh 8.6 and 9.0, Itcl 4.3).
func TestMultiWordEvalWordHidesLaterClassesAndPaths(t *testing.T) {
	g := [2]string{"g.tcl", "proc m {} {}\nproc n {} {}\n"}
	b := [2]string{"b.tcl", "itcl::class B {\n public method m {} {}\n protected variable v b\n}\n"}
	a := "eval {set y 1;} {itcl::class A {method m {} {}; protected variable v a}}\n"
	one := func(src string) [][2]string { return [][2]string{g, b, {"a.tcl", src}} }
	runJoinedCases(t, []joinedCase{
		{"base in the word, then a proc", one(a + "itcl::class D {inherit A; method go {} {@@m}}\n"), "", nil},
		{"base in the word, then a second base", one(a + "itcl::class D {inherit A B; method go {} {@@m}}\n"), "", nil},
		{"the same through $obj", one(a + "itcl::class D {inherit A B}\nproc c {} {set o [::D #auto]; $o @@m}\n"), "", nil},
		{"the same for an instance variable", one(a + "itcl::class D {inherit A B; method go {} {return $@@v}}\n"), "", nil},
		{"base in another file's word", [][2]string{g, {"z.tcl", a}, {"a.tcl", "itcl::class D {inherit A; method go {} {@@m}}\n"}}, "", nil},
		{"method added in the class body", one("itcl::class D {\n inherit B\n eval {set y 1;} {method m {} {}}\n method go {} {@@m}\n}\n"), "", nil},
		{"$this method added in the class body", one("itcl::class D {\n inherit B\n eval {set y 1;} {method m {} {}}\n method go {} {$this @@m}\n}\n"), "", nil},
		{"variable added in the class body", one("itcl::class D {\n inherit B\n eval {set y 1;} {variable v d}\n method go {} {return $@@v}\n}\n"), "", nil},
		{"inherit added in the class body", one("itcl::class D {\n eval {set y 1;} {inherit B}\n method go {} {@@m}\n}\n"), "", nil},
		{"$this through an added inherit", one("itcl::class D {\n eval {set y 1;} {inherit B}\n method go {} {$this @@m}\n}\n"), "", nil},
		{"variable through an added inherit", one("itcl::class D {\n eval {set y 1;} {inherit B}\n method go {} {return $@@v}\n}\n"), "", nil},
		{"base added before a later inherit", one("itcl::class A {method m {} {}}\nitcl::class D {\n eval {set y 1;} {inherit A}\n catch {inherit B}\n inherit B\n method go {} {@@m}\n}\n"), "", nil},
		{"variable of a base added before a later inherit", one("itcl::class A {protected variable v a}\nitcl::class D {\n eval {set y 1;} {inherit A}\n inherit B\n method go {} {return $@@v}\n}\n"), "", nil},
		{"added base without the method", one("itcl::class A {}\nitcl::class D {\n eval list {inherit A}\n inherit B\n method go {} {@@m}\n}\n"), "", []string{"b.tcl"}},
		{"variable of an added base two classes up", one("itcl::class A {protected variable v a}\nitcl::class D {eval {set y 1;} {inherit A}}\nitcl::class E {inherit D B; method go {} {return $@@v}}\n"), "", nil},
		{"base added in a class in a namespace", one("namespace eval ns {itcl::class D {eval {set y 1;} {inherit B}; method q {}; method go {} {@@m}}\nitcl::body D::q {} {}}\n"), "", nil},
		{"import before a later one", one("proc ::a::n {} {}\nproc ::b::n {} {}\nnamespace eval app {\n eval {set y 1;} {namespace import ::a::n}\n catch {namespace import ::b::n}\n proc c {} {@@n}\n}\n"), "", nil},
		{"forced import over an earlier one", one("proc ::a::n {} {}\nproc ::b::n {} {}\nnamespace eval app {\n namespace import ::b::n\n eval {set y 1;} {namespace import -force ::a::n}\n proc c {} {@@n}\n}\n"), "", nil},
		{"import, another file declares the namespace", [][2]string{g, {"a.tcl", "proc ::lib::n {} {}\nnamespace eval app {eval x {namespace import ::lib::n}\n@@n }\n"}, {"z.tcl", "namespace eval app {namespace export q}\n"}}, "", nil},
		{"the same page's import", [][2]string{g, {"l.tcl", "proc ::lib::n {} {}\n"}, {"q.rvt", "<? eval x {namespace import ::lib::n}\n@@n ?>"}}, "", nil},
		{"wrapper in a method, global import unsure", [][2]string{{"a.tcl", "proc ::a::n {} {}\nproc ::b::n {} {}\neval {set y 1;} {namespace import ::a::n}\ncatch {namespace import ::b::n}\nnamespace eval K {namespace path ::b}\nitcl::class K {method go {} {after 0 {@@n}}}\n"}}, "", nil},
		{"wrapper in a method, global path unsure", [][2]string{{"a.tcl", "proc ::P::n {} {}\nnamespace path ::P\neval {set y 1;} {namespace path {}}\nnamespace eval K {namespace path ::P}\nitcl::class K {method go {} {after 0 {@@n}}}\n"}}, "", nil},
		{"unrelated method in the word", one("itcl::class D {\n inherit B\n eval list {method k {} {}}\n method go {} {@@m}\n}\n"), "", []string{"b.tcl"}},
		{"itcl::body outside the word", one("eval {set y 1;} {itcl::class K {method n {} {}; method q {}}}\nitcl::body K::q {} {@@n}\n"), "", nil},
		{"method body replaced in the word", one("itcl::class D {\n method m {}\n method go {} {@@m}\n}\nitcl::body D::m {} {}\neval {set y 1;} {itcl::body D::m {} {}}\n"), "", nil},
		{"proc of a base's name", one("namespace eval ns {\n eval {set y 1;} {proc B {} {}}\n itcl::class D {inherit B; method go {} {@@m}}\n}\n"), "", []string{"b.tcl"}},
		{"proc of the class's name", one("namespace eval ns {\n eval list {proc B {} {}}\n itcl::body B::go {} {@@m}\n}\n"), "", []string{"b.tcl"}},
		{"path cleared", [][2]string{g, {"a.tcl", "proc ::lib::n {} {}\nnamespace eval app {\n namespace path ::lib\n eval {set y 1;} {namespace path {}}\n proc c {} {@@n}\n}\n"}}, "", nil},
		{"path kept beside an unrelated import", [][2]string{g, {"a.tcl", "proc ::lib::n {} {}\nnamespace eval app {\n namespace path ::lib\n eval list {namespace import ::b::z}\n proc c {} {@@n}\n}\n"}}, "", []string{"a.tcl"}},
		{"import before a certain path", [][2]string{g, {"a.tcl", "proc ::lib::n {} {}\nproc ::b::n {} {}\nnamespace eval app {\n namespace path ::lib\n eval list {namespace import ::b::n}\n proc c {} {@@n}\n}\n"}}, "", nil},
		{"path set, neither has it", [][2]string{g, {"a.tcl", "namespace eval app {\n eval list {namespace path ::lib}\n proc c {} {@@n}\n}\n"}}, "", []string{"g.tcl"}},
		{"nested eval", [][2]string{g, {"a.tcl", "proc ::lib::n {} {}\nnamespace eval app {eval x {eval y {namespace path ::lib}}\n@@n }\n"}}, "", nil},
		{"another file declares the namespace too", [][2]string{g, {"a.tcl", "proc ::lib::n {} {}\nnamespace eval app {eval x {namespace path ::lib}\n@@n }\n"}, {"c.tcl", "namespace eval app {namespace path ::zz}\n"}}, "", nil},
		{"another page's path", [][2]string{g, {"l.tcl", "proc ::lib::n {} {}\n"}, {"p.rvt", "<? eval x {namespace path ::lib} ?>"}, {"q.rvt", "<? @@n ?>"}}, "", []string{"g.tcl"}},
		{"the same page's path", [][2]string{g, {"l.tcl", "proc ::lib::n {} {}\n"}, {"q.rvt", "<? eval x {namespace path ::lib}\n@@n ?>"}}, "", nil},
	})
}

// A $x in the word itself belongs to the enclosing proc's scope; one in a proc in
// the word belongs to none, however deep the evals nest.
func TestMultiWordEvalReferencesInTheWord(t *testing.T) {
	for _, c := range []struct {
		src  string
		want int
	}{
		{"proc p {x} {eval list {puts $x}}", 2},
		{"proc p {} {eval list {proc h {} {puts $x}}}", 0},
		{"proc p {} {eval list {proc h {} {eval foo {puts $x}}}}", 0},
	} {
		ix := index.New()
		ix.IndexFile("a.tcl", c.src)
		if refs := New(ix).References("a.tcl", c.src, strings.LastIndex(c.src, "$x")+1); len(refs) != c.want {
			t.Errorf("References in %q = %v, want %d", c.src, refs, c.want)
		}
	}
}

// Find-references from the certain proc still lists its own declaration when a
// multi-word eval may redefine it.
func TestMultiWordEvalRedefinitionKeepsDeclaration(t *testing.T) {
	ix := index.New()
	src := "proc h {} {}\neval {set y 1;} {proc h {} {}}\n"
	ix.IndexFile("a.tcl", src)
	if decls := New(ix).Declarations("a.tcl", src, len("proc ")); len(decls) != 1 || decls[0].NameStart != len("proc ") {
		t.Errorf("Declarations = %v, want only the certain proc", decls)
	}
}

// A `global` link to a variable only the word sets answers the link itself, a real
// binding, never the word's set.
func TestMultiWordEvalSetIsNoLinkOrigin(t *testing.T) {
	src := "eval foo {set ::a 1}\nproc c {} {global a; puts $a}\n"
	ix := index.New()
	ix.IndexFile("a.tcl", src)
	locs := New(ix).Definition("a.tcl", src, strings.LastIndex(src, "$a")+1)
	if link := strings.Index(src, "global a") + len("global "); len(locs) != 1 || locs[0].NameStart != link {
		t.Errorf("Definition at $a = %v, want the global link at %d", locs, link)
	}
}

// A call to a method that only the word adds binds to no symbol, so it has no
// references, and its symbols stay out of the list.
func TestMultiWordEvalMemberHasNoReferences(t *testing.T) {
	src := "itcl::class D {\n eval {set y 1;} {method m {} {}; variable v 1}\n method go {} {m }\n}\n"
	ix := index.New()
	ix.IndexFile("a.tcl", src)
	if refs := New(ix).References("a.tcl", src, strings.LastIndex(src, "m }")); len(refs) != 0 {
		t.Errorf("References = %v, want none", refs)
	}
	if syms := ix.AllSymbols(); len(syms) != 2 {
		t.Errorf("AllSymbols = %+v, want D and go only", syms)
	}
}

// A builtin the word may redefine counts as redefined, so no Check fires on it.
func TestMultiWordEvalMayRedefineABuiltin(t *testing.T) {
	for _, src := range []string{
		"eval {set y 1;} {proc puts {} {}}", "eval {set y 1;} {itcl::class puts {}}",
		"itcl::class K {eval {set y 1;} {method puts {} {}}}", "eval {set y 1;} {itcl::body K::puts {} {}}",
	} {
		ix := index.New()
		ix.IndexFile("a.tcl", src)
		if !ix.DefinesCommand("puts") {
			t.Errorf("DefinesCommand(puts) is false after %q", src)
		}
	}
}

// Re-indexing a file without the eval takes its uncertainty away.
func TestMultiWordEvalUncertaintyEndsWithTheFile(t *testing.T) {
	ix := index.New()
	ix.IndexFile("g.tcl", "proc h {} {}\n")
	use := "namespace eval ns {\n h\n}\n"
	ix.IndexFile("use.tcl", use)
	d := "itcl::class D {method go {} {m }}\n"
	ix.IndexFile("m.tcl", "proc m {} {}\nitcl::class B {method m {} {}}\n"+d)
	askInherit := func() int { return len(New(ix).Definition("d.tcl", d, strings.Index(d, "m }"))) }
	ix.IndexFile("d.tcl", d)
	ix.IndexFile("e.tcl", "itcl::class D {eval {set y 1;} {inherit B}}\n")
	if n := askInherit(); n != 0 {
		t.Errorf("inherit: %d answers while the eval may run it, want 0", n)
	}
	ix.RemoveFile("e.tcl")
	if n := askInherit(); n != 1 {
		t.Errorf("inherit: %d answers once it is gone, want 1", n)
	}
	ask := func() int { return len(New(ix).Definition("use.tcl", use, strings.Index(use, "h\n"))) }
	ix.IndexFile("b.tcl", "proc ::b::h {} {}\n")
	for _, word := range []string{"proc h {} {}", "namespace import ::b::*", "namespace path ::b"} {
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
