package tcl

import (
	"strings"
	"testing"
)

// uplevel joins its script words as eval does, so its braced words are never a
// decorated proc's body or a scope of their own, whatever the level (#150). x is 0,
// or the caller's, at each puts (tclsh 8.6 and 9.0).
func TestReachingMultiWordUplevelBracedWordsNotAScope(t *testing.T) {
	var cases []silentReachCase
	for _, h := range []string{"uplevel", `"uplevel"`, "::uplevel", "{*}uplevel"} {
		for _, l := range []string{"", "0 ", "1 ", "#0 ", `\#0 `, "{ 0} ", "$l ", "[l] ", "foo ", "{*}$l foo ", "foo$l ", `"foo $l" `, "2nd ", "1.5 ", "1e3 "} {
			c := h + " " + l
			cases = append(cases,
				silentReachCase{c + "decorator in a proc", "proc p {} { set x 0; " + c + "DECO proc g {} {set x 1; puts $x} }", "$x}"},
				silentReachCase{c + "decorator at page level", "set x 0\n" + c + "DECO proc g {} {\n  set x 1\n  puts $x\n}\n", "$x\n"},
				silentReachCase{c + "list in a proc", "proc p {} { set x 0; " + c + "list {set x 1; puts $x} }", "$x}"},
				silentReachCase{c + "list at page level", "set x 0\n" + c + "list {set x 1; puts $x}\n", "$x}"},
				silentReachCase{c + "list in a namespace", "namespace eval ns { set x 0; " + c + "list {set x 1; puts $x} }", "$x}"},
				silentReachCase{c + "proc in the word", c + "list {proc h {x} {puts $x}}\n", "$x}"},
			)
		}
	}
	runSilentReachCases(t, append(cases,
		silentReachCase{"a word that is no level", "set x 0\nuplevel { #0} {set x 1; puts $x}\n", "$x}"},
		silentReachCase{"a level only 9.0 reads as a command", "proc p {} { set x 0; uplevel 2nd {set x 1; puts $x} }", "$x}"},
		silentReachCase{"a word no level starts with", "proc p {l} { set x 0; uplevel foo$l {set x 1; puts $x} }", "$x}"},
		silentReachCase{"a fraction", "set x 0\nuplevel 1.5 {set x 1; puts $x}\n", "$x}"},
		silentReachCase{"an unread eval in the word", "proc p {l s} {\n  set x 0\n  uplevel $l {set y 1;} {set x 1; eval $s}\n  puts $x\n}", "$x\n}"},
		silentReachCase{"the same in an unknown body", "proc p {l s} {\n  set x 0\n  foo {uplevel $l {set y 1;} {set x 1; eval $s}}\n  puts $x\n}", "$x\n}"},
		silentReachCase{"a negative level", "set x 0\nuplevel -1 {set x 1; puts $x}\n", "$x}"},
		silentReachCase{"flags after the body, in a proc", "proc p {} { set x 0; uplevel 1 DECO proc g {} {set x 1; puts $x} -ttl 60 }", "$x}"},
		silentReachCase{"flags after the body, at page level", "set x 0\nuplevel 1 DECO proc g {} {set x 1; puts $x} -ttl 60\n", "$x}"},
		silentReachCase{"the word binds nothing after it", "proc p {} {\n  uplevel 1 list {set x 1}\n  puts $x\n}", "$x\n}"},
		silentReachCase{"nor inside an unknown body", "proc p {} {\n  foo {uplevel 1 list {set x 1}}\n  puts $x\n}", "$x\n}"},
	))
}

// One script after a level is read as before, and so is one after a level only known
// at run time.
func TestReachingOneScriptUplevelKept(t *testing.T) {
	var cases []reachCase
	for _, l := range []string{"", "0 ", "00 ", "1 ", "#0 ", `\#0 `, `"#0" `, "{ 0} ", "{\\\n0} ", "0x1 ", "$l ", "[l] ", "{*}$l ", "{*}$l 1 ", "#$l ", "1$l ", "08 ", "0d0 ", "-0 "} {
		cases = append(cases, reachCase{l + "at page level", "set y 0; uplevel " + l + "{set x 1; puts $x}", "$x}", []int{1 + strings.Count(l, "\n")}})
	}
	runReachCases(t, append(cases,
		reachCase{"uplevel 0 in a proc", "proc p {} {\n  set x 0\n  uplevel 0 {set x 1}\n  puts $x\n}", "$x\n}", []int{2, 3}},
		reachCase{"after an uplevel 1 of words", "proc p {} {\n  set x 0\n  uplevel 1 list {set x 1}\n  puts $x\n}", "$x\n}", []int{2}},
	))
}

// No definition in a multi-word uplevel's braced word is certain, nor is a proc its
// words spell out: both are kept apart as Joined. The brace still folds.
func TestMultiWordUplevelIndexesNothing(t *testing.T) {
	for _, h := range []string{"uplevel", "uplevel 0", "uplevel 1", "uplevel #0", "uplevel $l", "::uplevel #0", "eval"} {
		for _, wrap := range [][2]string{{"", "\n"}, {"proc p {} {\n", "\n}\n"}, {"namespace eval ns {\n", "\n}\n"}} {
			for _, cmd := range []string{"DECO proc g {a} {\n  set b 1\n}", "proc g {a} {\n  set b 1\n}", "list {\n  proc g {a} {set b 1}; set c 1\n}"} {
				src := wrap[0] + h + " " + cmd + wrap[1]
				fi := FileAll(src)
				for _, d := range fi.Defs {
					if d.Name != "::p" {
						t.Errorf("FileAll(%q) defines %+v, want nothing from the uplevel", src, d)
					}
				}
				if got := FileDefs(src); len(got) != len(fi.Defs) {
					t.Errorf("FileDefs(%q) = %+v, want FileAll's %+v", src, got, fi.Defs)
				}
				name := "::g"
				if strings.HasPrefix(wrap[0], "namespace") {
					name = "::ns::g"
				}
				if len(defsNamed(fi.Joined, name)) != 1 {
					t.Errorf("FileAll(%q).Joined = %+v, want one %s", src, fi.Joined, name)
				}
				open, found := strings.LastIndex(src, "{\n"), false
				for _, f := range FileFolds(src) {
					found = found || f.Open == open
				}
				if !found {
					t.Errorf("FileFolds(%q) = %v, want one at %d", src, FileFolds(src), open)
				}
			}
		}
	}
}

// One script after a level, literal or not, still defines what it holds.
func TestOneScriptUplevelStillIndexes(t *testing.T) {
	for _, l := range []string{"", "0", "1", "#0", `\#0`, "+1", "0x1", "$l", "[l]", "{*}$l"} {
		fi := FileAll("uplevel " + l + " {proc h {} {}}")
		if len(defsNamed(fi.Defs, "::h")) != 1 || len(fi.Joined) != 0 {
			t.Errorf("uplevel %s: Defs = %+v, Joined = %+v, want one certain ::h", l, fi.Defs, fi.Joined)
		}
	}
}

// Spelled procs nested in one another are read once per namespace, within a bound, so
// the work does not double at each level.
func TestNestedSpelledProcsAreReadABoundedNumberOfTimes(t *testing.T) {
	for _, name := range []string{"a::g", "::m::g", "g"} {
		const depth = 40
		src := strings.Repeat("uplevel 0 DECO proc "+name+" v {", depth) + strings.Repeat("}", depth)
		if n := len(FileAll(src).Joined); n < depth || n > depth*(maxJoinedNamespaces+1) {
			t.Errorf("%s nested %d deep has %d Joined definitions, want %d to %d", name, depth, n, depth, depth*(maxJoinedNamespaces+1))
		}
	}
}

// A word is walked once for its calls and folds, whichever namespaces it is read in.
func TestJoinedWordsAreWalkedOnceForCalls(t *testing.T) {
	for _, src := range []string{
		"uplevel 0 DECO proc g v {\n  ::h\n}\n",
		"uplevel 0 DECO proc ::m::g v {\n  ::h\n}\n",
		"eval proc ::m::g v {\n  ::h\n} -ttl 60\n",
		"eval {set y 1;} {eval proc ::m::g v {::h}}\n",
	} {
		calls := 0
		for _, r := range FileRefs(src) {
			if r.Ref.Name == "::h" {
				calls++
			}
		}
		if calls != 1 {
			t.Errorf("FileRefs(%q) has ::h %d times, want 1", src, calls)
		}
		opens := map[int]bool{}
		for _, f := range FileFolds(src) {
			if opens[f.Open] {
				t.Errorf("FileFolds(%q) lists the brace at %d twice", src, f.Open)
			}
			opens[f.Open] = true
		}
	}
}
