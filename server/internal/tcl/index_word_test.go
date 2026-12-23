package tcl

import (
	"reflect"
	"testing"
)

// A bare word's `$name(` index runs to its `)`, across spaces, tabs, newlines,
// `;`, `#` and `]`, as Tcl_ParseVarName reads it (#174). Verified on tclsh 8.6
// and 9.0 from files: `w $y(a b) c`, with each of those bytes in the index, is
// two words, and `w x$y(a b)z c` is too. A `(` with no `$name` before it opens
// no index (`w a(b c) d` is three words), nor does one after a `${name}`. The
// first `)` closes the index: `w $y(a(b c) d` is two words. A `{`, `"` or `(` in
// an index is literal in 8.6, and 9.0 rejects the command ("invalid character in
// array index"), so these read as 8.6 reads them.
func TestScanBareReadsIndexToClose(t *testing.T) {
	type tok struct {
		T          string
		Start, End int
	}
	cases := []struct {
		name, src string
		want      []tok
	}{
		{"space", "puts $y(a b) c", []tok{{"puts", 0, 4}, {"$y(a b)", 5, 12}, {"c", 13, 14}}},
		{"tab", "puts $y(a\tb) c", []tok{{"puts", 0, 4}, {"$y(a\tb)", 5, 12}, {"c", 13, 14}}},
		{"newline", "set z $q(c\n)", []tok{{"set", 0, 3}, {"z", 4, 5}, {"$q(c\n)", 6, 12}}},
		{"crlf", "puts $y(a\r\nb) c", []tok{{"puts", 0, 4}, {"$y(a\r\nb)", 5, 13}, {"c", 14, 15}}},
		{"semicolon", "puts $y(a;b) c", []tok{{"puts", 0, 4}, {"$y(a;b)", 5, 12}, {"c", 13, 14}}},
		{"hash", "puts $y(a #b) c", []tok{{"puts", 0, 4}, {"$y(a #b)", 5, 13}, {"c", 14, 15}}},
		{"close bracket", "puts $y(a]b) c", []tok{{"puts", 0, 4}, {"$y(a]b)", 5, 12}, {"c", 13, 14}}},
		{"nested", "puts $y(a $y(b c) d) e", []tok{{"puts", 0, 4}, {"$y(a $y(b c) d)", 5, 20}, {"e", 21, 22}}},
		{"substitution", "puts $y(a [x y] b) c", []tok{{"puts", 0, 4}, {"$y(a [x y] b)", 5, 18}, {"c", 19, 20}}},
		{"around", "puts x$y(a b)z c", []tok{{"puts", 0, 4}, {"x$y(a b)z", 5, 14}, {"c", 15, 16}}},
		{"two indexes", "puts $y(a b)$y(c d) e", []tok{{"puts", 0, 4}, {"$y(a b)$y(c d)", 5, 19}, {"e", 20, 21}}},
		{"empty array name", "puts $(a b) c", []tok{{"puts", 0, 4}, {"$(a b)", 5, 11}, {"c", 12, 13}}},
		{"qualified name", "puts $::y(a b) c", []tok{{"puts", 0, 4}, {"$::y(a b)", 5, 14}, {"c", 15, 16}}},
		{"escaped close", "puts $y(a\\) b) c", []tok{{"puts", 0, 4}, {"$y(a\\) b)", 5, 14}, {"c", 15, 16}}},
		{"first close ends it", "puts $y(a(b c) d", []tok{{"puts", 0, 4}, {"$y(a(b c)", 5, 14}, {"d", 15, 16}}},
		{"brace in index", "puts $y(a{b c) d", []tok{{"puts", 0, 4}, {"$y(a{b c)", 5, 14}, {"d", 15, 16}}},
		{"quote in index", "puts $y(a\"b c) d", []tok{{"puts", 0, 4}, {"$y(a\"b c)", 5, 14}, {"d", 15, 16}}},
		{"braced name", "puts ${y}(a b) c", []tok{{"puts", 0, 4}, {"${y}(a", 5, 11}, {"b)", 12, 14}, {"c", 15, 16}}},
		{"plain paren", "puts a(b c) d", []tok{{"puts", 0, 4}, {"a(b", 5, 8}, {"c)", 9, 11}, {"d", 12, 13}}},
		{"lone colon", "puts $a:(b c)", []tok{{"puts", 0, 4}, {"$a:(b", 5, 10}, {"c)", 11, 13}}},
		{"in substitution", "w [w $y(a ]b) c] d", []tok{{"w", 0, 1}, {"[w $y(a ]b) c]", 2, 16}, {"d", 17, 18}}},
		// Tcl rejects an index that never closes ("missing )") and runs nothing
		// after it, so the word runs to the end and no later text is read as
		// words or commands, as with an unclosed `[`.
		{"unclosed", "puts $y(a b\nproc foo {} {}", []tok{{"puts", 0, 4}, {"$y(a b\nproc foo {} {}", 5, 26}}},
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

// A newline or `;` in an open index separates no commands: Tcl runs
// `set z $q(c<newline>)` as one command, and `puts $y(a;foo b)` runs no foo.
// Commands before an unclosed index stay; nothing after it is a command.
func TestParseIndexSeparatesNoCommands(t *testing.T) {
	cases := []struct {
		src  string
		want [][]string
	}{
		{"set z $q(c\n)\nputs ok", [][]string{{"set", "z", "$q(c\n)"}, {"puts", "ok"}}},
		{"puts $y(a;foo b)", [][]string{{"puts", "$y(a;foo b)"}}},
		{"puts a\nputs $y(a b\nproc foo {} {}", [][]string{{"puts", "a"}, {"puts", "$y(a b\nproc foo {} {}"}}},
	}
	for _, c := range cases {
		var got [][]string
		for _, cmd := range Parse(c.src) {
			var words []string
			for _, w := range cmd.Words {
				words = append(words, w.Text)
			}
			got = append(got, words)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("Parse(%q)\n got: %q\nwant: %q", c.src, got, c.want)
		}
	}
}

// A bare word whose `$name(` index never closes is incomplete: Tcl rejects the
// command ("missing )" on 8.6 and 9.0), so the Checks skip it as half-typed.
func TestWordCompleteNeedsIndexClosed(t *testing.T) {
	for text, want := range map[string]bool{
		"$y(a b)":        true,
		"x$y(a)$z(b c)d": true,
		"$y(a(b)":        true, // the first `)` closes it
		"${y}(a":         true, // a `${name}` takes no index
		"a(b":            true, // nor does a plain word
		"$y(a b":         false,
		"x$y(a $z(b) c":  false,
		"$y(${a) b":      false,
		"{*}$y(a b":      false,
		"$y(a\\)":        false,
		"$y([f] b\nputs": false,
	} {
		w := wordFromToken(Token{Kind: KindWord, Text: text})
		if got := wordComplete(w); got != want {
			t.Errorf("wordComplete(%q) = %v, want %v", text, got, want)
		}
	}
}
