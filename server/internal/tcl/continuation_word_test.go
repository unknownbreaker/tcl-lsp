package tcl

import (
	"reflect"
	"testing"
)

// A backslash-newline ends a bare word, as it does in Tcl, which replaces it and
// the whitespace after it with one space (#155). Verified on tclsh 8.6 and 9.0:
// `proc foo\<newline> {} {…}` defines `foo`, `list a\<newline>b` has two
// elements, and `x\<CR><LF>` is the word `x\<CR>` (a backslash-CR is no
// continuation, so the LF still ends the command).
func TestScanBareEndsAtContinuation(t *testing.T) {
	type tok struct {
		T          string
		Start, End int
	}
	cases := []struct {
		name, src string
		want      []tok
	}{
		{"before indent", "set a b\\\n  c", []tok{{"set", 0, 3}, {"a", 4, 5}, {"b", 6, 7}, {"c", 11, 12}}},
		{"abutting", "list a\\\nb", []tok{{"list", 0, 4}, {"a", 5, 6}, {"b", 8, 9}}},
		{"proc name", "proc foo\\\n {} {}", []tok{{"proc", 0, 4}, {"foo", 5, 8}, {"{}", 11, 13}, {"{}", 14, 16}}},
		{"at end", "puts x\\\n", []tok{{"puts", 0, 4}, {"x", 5, 6}}},
		{"escaped backslash", "puts a\\\\\nb", []tok{{"puts", 0, 4}, {"a\\\\", 5, 8}, {"b", 9, 10}}},
		{"crlf stays", "puts x\\\r\nb", []tok{{"puts", 0, 4}, {"x\\\r", 5, 8}, {"b", 9, 10}}},
		{"after substitution", "set a [x]\\\nb", []tok{{"set", 0, 3}, {"a", 4, 5}, {"[x]", 6, 9}, {"b", 11, 12}}},
		{"inside substitution", "set a [x\\\ny]z", []tok{{"set", 0, 3}, {"a", 4, 5}, {"[x\\\ny]z", 6, 13}}},
		{"after variable", "puts $v\\\nb", []tok{{"puts", 0, 4}, {"$v", 5, 7}, {"b", 9, 10}}},
		// Inside a `$name(` index the continuation is part of the index, so the
		// word goes on (Tcl reads `$x(a\<newline>b)` as one word).
		{"inside index", "puts $x(a\\\nb)", []tok{{"puts", 0, 4}, {"$x(a\\\nb)", 5, 13}}},
		{"after index", "puts $x(a)\\\nb", []tok{{"puts", 0, 4}, {"$x(a)", 5, 10}, {"b", 12, 13}}},
		{"nested index", "puts $x($y(a)\\\nb)", []tok{{"puts", 0, 4}, {"$x($y(a)\\\nb)", 5, 17}}},
		{"empty array name", "puts $(a\\\nb)", []tok{{"puts", 0, 4}, {"$(a\\\nb)", 5, 12}}},
		{"escaped paren in index", "puts $x(a\\)\\\nb)", []tok{{"puts", 0, 4}, {"$x(a\\)\\\nb)", 5, 15}}},
		{"plain paren", "puts a(b\\\nc)", []tok{{"puts", 0, 4}, {"a(b", 5, 8}, {"c)", 10, 12}}},
		{"lone colon", "puts $a:(b\\\nc)", []tok{{"puts", 0, 4}, {"$a:(b", 5, 10}, {"c)", 12, 14}}},
	}
	for _, c := range cases {
		var got []tok
		for _, tk := range Scan(c.src) {
			if tk.Kind == KindWord {
				got = append(got, tok{tk.Text, tk.Start, tk.End})
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: Scan(%q)\n got: %q\nwant: %q", c.name, c.src, got, c.want)
		}
	}
}

// A backslash-newline inside braces or quotes stays part of that word.
func TestScanContinuationInsideBracesAndQuotes(t *testing.T) {
	for _, src := range []string{"set a {x\\\ny}", "set a \"x\\\ny\""} {
		toks := Scan(src)
		if len(toks) != 4 || toks[2].Text != src[6:] {
			t.Errorf("Scan(%q) = %q, want the third word %q", src, summarize(toks), src[6:])
		}
	}
}
