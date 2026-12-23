package tcl

import (
	"reflect"
	"testing"
)

// Where a bare word ends around a backslash-newline, `$name(` indexes and
// `${name}` names (#155). Each case's words are the words tclsh 8.6 and 9.0
// read.
func TestScanContinuationShapes(t *testing.T) {
	cases := []struct {
		name, src string
		want      []string
	}{
		// A ${name} is read to its `}`; a backslash-newline in it is part of
		// the name (Tcl: can't read "a\<nl>b").
		{"braced var holds continuation", "w ${a\\\nb}", []string{"w", "${a\\\nb}"}},
		{"braced var holds continuation, prefixed", "w x${a\\\nb}", []string{"w", "x${a\\\nb}"}},
		{"braced var after index holds continuation", "w $x(a)${q\\\n}", []string{"w", "$x(a)${q\\\n}"}},
		// A `)` inside a ${name} in an index does not close the index.
		{"braced var with paren inside index", "w $x(${a)b}\\\nc)", []string{"w", "$x(${a)b}\\\nc)"}},
		// A `$b(` inside a ${name} is literal, so it opens no index.
		{"braced var holding dollar-paren", "w ${a$b(}\\\nc", []string{"w", "${a$b(}", "c"}},
		// Sanity cases the change should get right.
		{"two indexes", "w $x(a)$y(b\\\nc)", []string{"w", "$x(a)$y(b\\\nc)"}},
		{"bracket with paren in index", "w $x([set q )]\\\nb)", []string{"w", "$x([set q )]\\\nb)"}},
		{"global index", "w $::x(a\\\nb)", []string{"w", "$::x(a\\\nb)"}},
		{"digit name index", "w $1(a\\\nb)", []string{"w", "$1(a\\\nb)"}},
		{"braced var then paren", "w ${x}(b\\\nc)", []string{"w", "${x}(b", "c)"}},
		{"braced var holding paren", "w ${a(}\\\nb", []string{"w", "${a(}", "b"}},
		{"three backslashes", "w a\\\\\\\nb", []string{"w", "a\\\\", "b"}},
		{"lone dollar", "w $\\\nb", []string{"w", "$", "b"}},
		// 8.6 ends the index at the first `)`; 9.0 rejects a `(` in an index.
		{"plain paren in index (8.6)", "w $x(a(b)c\\\nd)", []string{"w", "$x(a(b)c", "d)"}},
		{"non-ascii name is no variable", "w $\u00e9(a\\\nb)", []string{"w", "$\u00e9(a", "b)"}},
		{"paren outside any index", "puts a)\\\nb", []string{"puts", "a)", "b"}},
		// A `[` in a `${name}` is part of the name, not a command.
		{"braced var holding open bracket", "w ${a[}\\\nb", []string{"w", "${a[}", "b"}},
		{"braced var holding brackets", "w ${a[b]}\\\nc", []string{"w", "${a[b]}", "c"}},
		{"double continuation", "w a\\\n\\\nb", []string{"w", "a", "b"}},
	}
	for _, c := range cases {
		var got []string
		for _, tk := range Scan(c.src) {
			if tk.Kind == KindWord {
				got = append(got, tk.Text)
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: Scan(%q)\n got: %q\nwant: %q", c.name, c.src, got, c.want)
		}
	}
}
