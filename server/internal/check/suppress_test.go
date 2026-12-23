package check

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// visitAll runs every Check in col over src.
func visitAll(src string, col *Collector) {
	tcl.VisitCommands(src, col.Visitor())
}

// A `# tcl-lsp: ignore <check-id>` comment on the line directly above a
// command silences that one Check on that command, and nothing else.
func TestSuppression(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string // "check-id flagged text", in report order
	}{
		{"silences the named Check", "# tcl-lsp: ignore self-assignment\nset a $a\n", nil},
		{"not a different Check", "# tcl-lsp: ignore self-comparison\nset a $a\n",
			[]string{"self-assignment set a $a"}},
		{"not the command after next", "# tcl-lsp: ignore self-assignment\nset c 1\nset c $c\n",
			[]string{"self-assignment set c $c"}},
		{"not the same Check elsewhere", "# tcl-lsp: ignore self-assignment\nset a $a\nset b $b\n",
			[]string{"self-assignment set b $b"}},
		{"not across a blank line", "# tcl-lsp: ignore self-assignment\n\nset a $a\n",
			[]string{"self-assignment set a $a"}},
		{"not across a line of spaces", "# tcl-lsp: ignore self-assignment\n   \t\nset a $a\n",
			[]string{"self-assignment set a $a"}},
		{"not a later command on the next line", "# tcl-lsp: ignore self-assignment\nset z 1; set a $a\n",
			[]string{"self-assignment set a $a"}},
		{"not from a comment after a command", "set z 1 ;# tcl-lsp: ignore self-assignment\nset a $a\n",
			[]string{"self-assignment set a $a"}},
		{"not the command a comment follows", "set a $a ;# tcl-lsp: ignore self-assignment\n",
			[]string{"self-assignment set a $a"}},
		{"stacked suppressions all count", "# tcl-lsp: ignore self-assignment\n# tcl-lsp: ignore unknown-id\nset a $a\n", nil},
		{"a stack ends at an ordinary comment", "# tcl-lsp: ignore self-assignment\n# why it is fine\nset a $a\n# why it is fine\n# tcl-lsp: ignore self-assignment\nset b $b\n",
			[]string{"self-assignment set a $a"}},
		{"into a substitution over several lines", "# tcl-lsp: ignore self-assignment\nset x [\n    set y $y\n]\n", nil},
		{"two Checks, two comments", "# tcl-lsp: ignore duplicate-logic\n# tcl-lsp: ignore constant-condition\nif {1 == 1} {set x 1} else {set x 1}\n", nil},
		{"one of two Checks", "# tcl-lsp: ignore duplicate-logic\nif {1 == 1} {set x 1} else {set x 1}\n",
			[]string{"constant-condition {1 == 1}"}},
		{"no ignore-everything form", "# tcl-lsp: ignore\nset a $a\n# tcl-lsp: ignore *\nset b $b\n# tcl-lsp: ignore all\nset c $c\n",
			[]string{"self-assignment set a $a", "self-assignment set b $b", "self-assignment set c $c"}},
		{"an unknown id silences nothing", "# tcl-lsp: ignore bogus\nset a $a\n",
			[]string{"self-assignment set a $a"}},
		{"one id only", "# tcl-lsp: ignore self-assignment self-comparison\nset a $a\n",
			[]string{"self-assignment set a $a"}},
		{"ids match exactly", "# tcl-lsp: ignore self-assign\nset a $a\n# tcl-lsp: ignore Self-Assignment\nset b $b\n",
			[]string{"self-assignment set a $a", "self-assignment set b $b"}},
		{"spacing and CRLF", "#  tcl-lsp:\tignore\tself-assignment \r\nset a $a\r\n", nil},
		{"a space after each part", "#tcl-lsp: ignore self-assignment\nset a $a\n# tcl-lsp:ignore self-assignment\nset b $b\n# tcl-lsp: ignoreself-assignment\nset c $c\n",
			[]string{"self-assignment set a $a", "self-assignment set b $b", "self-assignment set c $c"}},
		{"a continuation line between", "# tcl-lsp: ignore self-assignment\n\\\nset a $a\n", nil},
		{"a continued comment hides the next line", "# tcl-lsp: ignore self-assignment \\\nset a $a\nset b $b\n",
			[]string{"self-assignment set b $b"}},
		{"a prose mention is not a suppression", "# see tcl-lsp: ignore self-assignment\nset a $a\n",
			[]string{"self-assignment set a $a"}},
		{"in a proc body", "proc p {} {\n    # tcl-lsp: ignore self-assignment\n    set x $x\n    set y $y\n}\n",
			[]string{"self-assignment set y $y"}},
		{"at a body's start", "proc p {} {# tcl-lsp: ignore self-assignment\n    set x $x\n}\n", nil},
		{"after a body's brace on its line", "if {$c} { # tcl-lsp: ignore self-assignment\n    set x $x\n}\n", nil},
		{"in a nested if body", "proc p {c} {\n    if {$c} {\n        # tcl-lsp: ignore self-assignment\n        set x $x\n    }\n}\n", nil},
		{"not into a body", "# tcl-lsp: ignore self-assignment\nif {$c} {\n    set x $x\n}\n",
			[]string{"self-assignment set x $x"}},
		{"into the command's substitutions", "# tcl-lsp: ignore self-comparison\nset y [string equal $a $a]\nset z [string equal $b $b]\n",
			[]string{"self-comparison string equal $b $b"}},
		{"into nested substitutions", "# tcl-lsp: ignore self-comparison\nputs [list [string equal $a $a]]\n", nil},
		{"into an expression's substitutions", "# tcl-lsp: ignore self-comparison\nif {[string equal $a $a]} {puts x}\n", nil},
		{"not into a body run from a substitution", "# tcl-lsp: ignore self-assignment\nset ok [catch {\n    set a $a\n} err]\nset r [if {$c} {set b $b}]\n",
			[]string{"self-assignment set a $a", "self-assignment set b $b"}},
		{"not into a proc body defined in a substitution", "# tcl-lsp: ignore self-assignment\nset y [proc q {} {set z $z}]\n",
			[]string{"self-assignment set z $z"}},
		{"a body's substitutions keep the body's own suppression", "# tcl-lsp: ignore self-comparison\nset ok [catch {\n    # tcl-lsp: ignore self-assignment\n    set a [set a $a]\n    set b [string equal $b $b]\n}]\n",
			[]string{"self-comparison string equal $b $b"}},
		{"a substitution's own suppression ends with it", "puts [# tcl-lsp: ignore self-assignment\nset a $a] [set b $b]\n",
			[]string{"self-assignment set b $b"}},
		{"a substituted command's own Check stays", "# tcl-lsp: ignore self-comparison\nset y [set a $a]\n",
			[]string{"self-assignment set a $a"}},
		{"unreachable code, above the first dead command", "proc p {} {\n    return\n    # tcl-lsp: ignore unreachable-code\n    puts a\n    puts b\n}\n", nil},
		{"unreachable code, not above the exit", "proc p {} {\n    # tcl-lsp: ignore unreachable-code\n    return\n    puts a\n}\n",
			[]string{"unreachable-code puts a"}},
	}
	for _, tc := range cases {
		var got []string
		for _, f := range findings(tc.src) {
			got = append(got, f.Check+" "+tc.src[f.Start:f.End])
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n%s\ngot  %q\nwant %q", tc.name, tc.src, got, tc.want)
		}
	}
}

// CommentApplies, when set, decides whether a comment is one above the command
// after it; one that says no keeps the finding.
func TestSuppressionCommentApplies(t *testing.T) {
	src := "# tcl-lsp: ignore self-assignment\nset a $a\n"
	for _, same := range []bool{true, false} {
		col := Collector{CommentApplies: func(comment, command int) bool {
			if comment != 0 || command != len("# tcl-lsp: ignore self-assignment\n") {
				t.Errorf("CommentApplies(%d, %d): want the comment's and the command's offsets", comment, command)
			}
			return same
		}}
		visitAll(src, &col)
		if got := len(col.Findings()); got != map[bool]int{true: 0, false: 1}[same] {
			t.Errorf("CommentApplies %v: got %d findings", same, got)
		}
	}
}

// Suppressions cost time linear in the source, however many comments sit above
// a command and however many findings its substitutions hold. Nesting is kept
// shallower: visiting deeply nested substitutions costs superlinear time with
// or without comments. The bounds are loose enough for a loaded machine.
func TestSuppressionScalesLinearly(t *testing.T) {
	const flatN, nestedN = 20000, 1000
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"flat", strings.Repeat("# tcl-lsp: ignore self-comparison\n", flatN) + "list" + strings.Repeat(" [set a $a]", flatN) + "\n", flatN},
		{"nested", "set r " + strings.Repeat("[# tcl-lsp: ignore self-comparison\nlist [set a $a] ", nestedN) + strings.Repeat("]", nestedN) + "\n", nestedN},
	}
	for _, tc := range cases {
		start := time.Now()
		got := len(findings(tc.src))
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s: took %v, want well under 5s (quadratic took 14s)", tc.name, took)
		}
		if got != tc.want {
			t.Errorf("%s: got %d findings, want %d", tc.name, got, tc.want)
		}
	}
}
