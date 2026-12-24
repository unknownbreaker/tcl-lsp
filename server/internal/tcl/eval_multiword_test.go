package tcl

import (
	"strings"
	"testing"
)

// eval with more than one word concatenates its words as concat does and runs the
// result as a script in this frame, so `set x 0; eval set x 1; puts $x` prints 1
// (tclsh 8.6 and 9.0). The analysis does not read the joined script, so uses after it stay silent:
// a missed answer, never only `set x 0` (#132). Any literal head runs the builtin.
func TestReachingMultiWordEvalSilent(t *testing.T) {
	var cases []silentReachCase
	for _, h := range []string{"eval", `"eval"`, "{eval}", "::eval", "{*}eval"} {
		cases = append(cases,
			silentReachCase{h + "/bare words", "proc f {} {\n  set x 0\n  " + h + " set x 1\n  puts $x\n}", "$x\n}"},
			silentReachCase{h + "/braced words", "proc f {} {\n  set x 0\n  " + h + " {set x} {1}\n  puts $x\n}", "$x\n}"},
		)
	}
	runSilentReachCases(t, append(cases,
		silentReachCase{"second braced script binds", "proc f {} {\n  set x 0\n  eval {set y 1;} {set x 1}\n  puts $x\n}", "$x\n}"},
		silentReachCase{"use in a braced word", "proc f {} {\n  set x 0\n  eval {set x 1;} {puts $x}\n}", "$x}"},
		silentReachCase{"use in a braced word of a substituted eval", "proc f {} {\n  set x 0\n  puts [eval {set x 1;} {list $x}]\n}", "$x}"},
		silentReachCase{"back edge in a loop", "proc f {} {\n  set x 0\n  while {[incr n] < 3} {\n    puts $x\n    eval set x 1\n  }\n}", "$x\n"},
		silentReachCase{"after the loop", "proc f {} {\n  set x 0\n  while {[incr n] < 3} {\n    eval set x 1\n  }\n  puts $x\n}", "$x\n}"},
		silentReachCase{"inside catch", "proc f {} {\n  set x 0\n  catch {eval set x 1}\n  puts $x\n}", "$x\n}"},
		silentReachCase{"inside an unknown command's body", "proc f {} {\n  set x 0\n  foo {eval set x 1}\n  puts $x\n}", "$x\n}"},
		silentReachCase{"inside a bracket", "proc f {} {\n  set x 0\n  puts [eval set x 1]\n  puts $x\n}", "$x\n}"},
		silentReachCase{"inside an if body", "proc f {c} {\n  set x 0\n  if {$c} {\n    eval set x 1\n  }\n  puts $x\n}", "$x\n}"},
		silentReachCase{"page level", "set x 0\neval set x 1\nputs $x\n", "$x\n"},
	))
}

// One-word eval runs its braced script as catch does, and the words of a multi-word
// eval are substituted before it runs, so those uses keep their answers.
func TestReachingEvalAnswersKept(t *testing.T) {
	runReachCases(t, []reachCase{
		{"one-word eval binds", "proc f {} {\n  set x 0\n  eval {set x 1}\n  puts $x\n}", "$x\n}", []int{2, 3}},
		{"one-word qualified eval binds", "proc f {} {\n  set x 0\n  ::eval {set x 1}\n  puts $x\n}", "$x\n}", []int{2, 3}},
		{"use in an unbraced word", "proc f {} {\n  set x 0\n  eval set y $x\n}", "$x\n}", []int{2}},
		{"use in a bracket word", "proc f {} {\n  set x 0\n  eval set y [list $x]\n}", "$x]", []int{2}},
		{"use before the eval", "proc f {} {\n  set x 0\n  puts $x\n  eval set x 1\n}", "$x\n", []int{2}},
	})
}

// The braced words of a multi-word eval are part of its joined script, never a
// decorated proc's body or a scope of their own (#140). `eval DECO proc g {} {set
// x 1; puts $x}` runs `DECO proc g {} set x 1; puts $x`, and `eval list {set x 1;
// puts $x}` runs `list set x 1; puts $x`, so x is 0 at each puts (tclsh 8.6 and
// 9.0). A use in such a word stays silent at every level.
func TestReachingMultiWordEvalBracedWordsNotAScope(t *testing.T) {
	var cases []silentReachCase
	for _, h := range []string{"eval", `"eval"`, "{eval}", "::eval", "{*}eval"} {
		cases = append(cases,
			silentReachCase{h + "/decorator in a proc", "proc p {} { set x 0; " + h + " DECO proc g {} {set x 1; puts $x} }", "$x}"},
			silentReachCase{h + "/decorator in a proc, multi-line", "proc p {} {\n  set x 0\n  " + h + " DECO proc g {} {\n    set x 1\n    puts $x\n  }\n}", "$x\n"},
			silentReachCase{h + "/decorator at page level", "set x 0\n" + h + " DECO proc g {} {\n  set x 1\n  puts $x\n}\n", "$x\n"},
			silentReachCase{h + "/decorator in a namespace", "namespace eval ns {\n  " + h + " DECO proc g {} {set x 1; puts $x}\n}", "$x}"},
			silentReachCase{h + "/namespace level", "namespace eval ns { set x 0; " + h + " list {set x 1; puts $x} }", "$x}"},
			silentReachCase{h + "/page level", "set x 0\n" + h + " list {set x 1; puts $x}\n", "$x}"},
			silentReachCase{h + "/no prior binding at page level", h + " list {set x 1; puts $x}\n", "$x}"},
			silentReachCase{h + "/if body in the word", "set x 0\n" + h + " list {if {1} {set x 1; puts $x}}\n", "$x}"},
			silentReachCase{h + "/wrapper body in the word", "set x 0\n" + h + " list {foo {set x 1; puts $x}}\n", "$x}"},
			silentReachCase{h + "/namespace eval in the word", "set x 0\n" + h + " list {namespace eval q {set x 1; puts $x}}\n", "$x}"},
			silentReachCase{h + "/inside a wrapper at page level", "foo {\n  set x 0\n  " + h + " list {set x 1; puts $x}\n}\n", "$x}"},
		)
	}
	runSilentReachCases(t, cases)
}

// Outside a multi-word eval, the scopes around it keep their answers: a proc in its
// word still has a body of its own, and a decorated proc beside it still defines.
func TestReachingMultiWordEvalNeighboursKept(t *testing.T) {
	runReachCases(t, []reachCase{
		{"decorated proc", "set x 0\nDECO proc g {} {\n  set x 1\n  puts $x\n}\n", "$x\n}", []int{3}},
		{"wrapper body at page level", "set x 0\nfoo {set x 1; puts $x}\n", "$x}", []int{2}},
		{"before the eval in a namespace body", "namespace eval ns {\n  set x 2\n  puts $x\n  eval list {set y 1}\n}", "$x\n", []int{2}},
	})
}

// Definitions indexing agrees with reaching: `eval DECO proc g {} {...}` defines no
// proc g and no local in its braced word, while the brace still folds as the word
// the walkers descend for calls (#140).
func TestDefsMultiWordEvalDecoratorDefinesNoProc(t *testing.T) {
	for _, c := range []struct {
		src string
		// fold says the brace folds: it is the command's last word, which the
		// walkers descend for calls. A brace before trailing flags is not walked.
		fold bool
	}{
		{"eval DECO proc g {} {\n  set x 1\n}\n", true},
		{"::eval DECO proc g {} {\n  set x 1\n}\n", true},
		{"\"eval\" DECO proc g {} {\n  set x 1\n}\n", true},
		{"{eval} DECO proc g {} {\n  set x 1\n}\n", true},
		{"{*}eval DECO proc g {} {\n  set x 1\n}\n", true},
		{"proc p {} {\n  eval DECO proc g {a} {\n    set x 1\n  }\n}\n", true},
		{"namespace eval ns {\n  eval CACHE_PROC proc g {} {\n    set x 1\n  } -ttl 60\n}\n", false},
	} {
		src := c.src
		for _, d := range FileDefs(src) {
			if d.Name == "::g" || d.Name == "::ns::g" || d.Name == "a" || (d.Name == "x" && d.Kind == DefLocal) {
				t.Errorf("FileDefs(%q) has %+v, want no proc g and no local", src, d)
			}
		}
		open := strings.LastIndex(src, "{\n")
		found := false
		for _, f := range FileFolds(src) {
			found = found || f.Open == open
		}
		if found != c.fold {
			t.Errorf("FileFolds(%q) = %v, fold at the braced word (offset %d) = %v, want %v", src, FileFolds(src), open, found, c.fold)
		}
	}
}

// Nothing in a multi-word eval's braced word is indexed: `eval list {proc h {} {}}`
// runs `list proc h {} {}`, so no definition of any kind, inherit edge or namespace
// declaration in the word is certain (tclsh 8.6 and 9.0; #140, #151). What it may
// set up is kept apart: Joined definitions, never a local, MaybeClasses, and the
// namespace's Maybe fields.
func TestMultiWordEvalWordIndexesNothing(t *testing.T) {
	word := "{set x 1; global gl; upvar 1 u v; proc h {a} {set b 1; global g2; set g2 1}; set ::n 1; " +
		"array set ::arr {}; DECO proc d {} {}; namespace eval q {variable w; namespace path ::p; proc i {} {}}; " +
		"itcl::class K {inherit B; variable iv; method m {} {}}; itcl::body ::J::k {} {}}"
	for _, h := range []string{"eval list", "eval foo", "::eval foo", "{*}eval foo", "eval {set y 1;}"} {
		for _, wrap := range [][2]string{{"", "\n"}, {"proc p {} {\n", "\n}\n"}, {"namespace eval ::ns {\n", "\n}\n"}, {"if {1} {\n", "\n}\n"}} {
			src := wrap[0] + h + " " + word + wrap[1]
			fi := FileAll(src)
			for _, d := range fi.Defs {
				if d.Name != "::p" {
					t.Errorf("FileAll(%q) defines %+v, want nothing from the word", src, d)
				}
			}
			if len(fi.Classes) != 0 || len(fi.MaybeClasses) != 1 {
				t.Errorf("FileAll(%q) Classes = %v, want none, MaybeClasses = %v, want K's", src, fi.Classes, fi.MaybeClasses)
			}
			if fd := FileDefs(src); len(fd) != len(fi.Defs) {
				t.Errorf("FileDefs(%q) = %+v, want FileAll's %+v", src, fd, fi.Defs)
			}
			for _, d := range fi.Joined {
				if !d.Joined || d.Kind == DefLocal || d.Kind == DefGlobalLink {
					t.Errorf("FileAll(%q).Joined has %+v, want only marked definitions and no local", src, d)
				}
			}
			ns := "::"
			if strings.HasPrefix(wrap[0], "namespace") {
				ns = "::ns"
			}
			for _, name := range []string{"h", "d", "q::i", "K"} {
				if len(defsNamed(fi.Joined, qualifyName(name, ns))) != 1 {
					t.Errorf("FileAll(%q).Joined = %+v, want one %s", src, fi.Joined, name)
				}
			}
			if q := fi.Namespaces[qualifyName("q", ns)]; q == nil || !q.PathUnsure || len(q.Path) != 0 || len(q.MaybePath) != 1 {
				t.Errorf("FileAll(%q).Namespaces q = %+v, want only an unsure path", src, q)
			}
		}
	}
}

// One-word eval runs its braced script here, so everything in it is still indexed.
func TestOneWordEvalStillIndexes(t *testing.T) {
	fi := FileAll("eval {proc h {} {}; set ::x 1; namespace eval q {variable v; namespace path ::p}}")
	for _, name := range []string{"::h", "::x", "::q::v"} {
		if len(defsNamed(fi.Defs, name)) != 1 {
			t.Errorf("one-word eval defines %d %s, want 1: %+v", len(defsNamed(fi.Defs, name)), name, fi.Defs)
		}
	}
	if q := fi.Namespaces["::q"]; q == nil || q.PathUnsure || len(q.Path) != 1 {
		t.Errorf("::q = %+v, want its path and no uncertainty", q)
	}
	if len(fi.Joined) != 0 {
		t.Errorf("Joined = %+v, want none", fi.Joined)
	}
}

// A use in the body of a proc written inside the word is silent: the proc may never
// exist (#151).
func TestReachingInAProcInAMultiWordEvalWordSilent(t *testing.T) {
	runSilentReachCases(t, []silentReachCase{
		{"page level", "eval list {proc h {} {set x 1; puts $x}}\n", "$x}"},
		{"parameter", "eval foo {proc h {x} {puts $x}}\n", "$x}"},
		{"in a proc", "proc p {} {\n  set x 0\n  eval list {proc h {} {set x 1; puts $x}}\n}\n", "$x}"},
		{"nested proc", "eval list {proc h {} {proc k {} {set x 1; puts $x}}}\n", "$x}"},
		{"in an if", "eval list {proc h {} {if {1} {set x 1; puts $x}}}\n", "$x}"},
	})
}
