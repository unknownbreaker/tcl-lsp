package tcl

import (
	"reflect"
	"testing"
)

// Parse keeps the comment lines directly above a command, in order, on that
// command: each one starts its line, and no blank line, separator or other
// command comes between them and the command.
func TestParseAttachesCommentsAbove(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want [][]string // each command's comment texts, in order
	}{
		{"none", "set x 1\nputs $x", [][]string{nil, nil}},
		{"one", "# a\nset x 1", [][]string{{"# a"}}},
		{"stacked", "# a\n  # b\nset x 1", [][]string{{"# a", "# b"}}},
		{"only the next command", "# a\nset x 1\nputs $x", [][]string{{"# a"}, nil}},
		{"blank line between", "# a\n\nset x 1", [][]string{nil}},
		{"a blank line splits a stack", "# a\n\n# b\nset x 1", [][]string{{"# b"}}},
		{"after a semicolon", "set z 1 ;# a\nset x 1", [][]string{nil, nil}},
		{"a trailing comment breaks a stack", "# a\nset z 1 ;# b\n# c\nset x 1", [][]string{{"# a"}, {"# c"}}},
		{"a later command on the line", "# a\nset z 1; set x 1", [][]string{{"# a"}, nil}},
		{"empty command between", "# a\n;set x 1", [][]string{nil}},
		{"at script start", "# a\nset x 1", [][]string{{"# a"}}},
		{"CRLF", "# a\r\nset x 1\r\n", [][]string{{"# a\r"}}},
		{"continued comment", "# a \\\nset y 1\nset x 1", [][]string{{"# a \\\nset y 1"}}},
		{"comment at end of input", "set x 1\n# a", [][]string{nil}},
	}
	for _, tc := range cases {
		cmds := Parse(tc.src)
		var got [][]string
		for _, c := range cmds {
			var texts []string
			for k, cm := range c.Comments {
				if tc.src[cm.Start:cm.End] != cm.Text {
					t.Errorf("%s: token %+v does not match the source", tc.name, cm)
				}
				if want := []Kind{KindComment, KindNewline}[k%2]; cm.Kind != want {
					t.Errorf("%s: token %d is %v, want %v (comments with the newlines between)", tc.name, k, cm.Kind, want)
				}
				if cm.Kind == KindComment {
					texts = append(texts, cm.Text)
				}
			}
			if n := len(c.Comments); n > 0 && c.Comments[n-1].Kind != KindComment {
				t.Errorf("%s: comments end with %+v, want a comment", tc.name, c.Comments[n-1])
			}
			got = append(got, texts)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %q\ngot  %q\nwant %q", tc.name, tc.src, got, tc.want)
		}
	}
}

// A body's comments attach to its commands, at offsets relative to the body.
func TestParseAttachesCommentsInBodies(t *testing.T) {
	src := "proc p {} {\n    # a\n    set x 1\n}"
	body := Parse(src)[0].Words[3].Text
	inner := Parse(body[1 : len(body)-1])
	if len(inner) != 1 || len(inner[0].Comments) != 1 || inner[0].Comments[0].Text != "# a" {
		t.Fatalf("got %+v, want one command with comment `# a`", inner)
	}
}
