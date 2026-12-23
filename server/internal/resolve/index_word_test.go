package resolve

import (
	"strings"
	"testing"

	"github.com/unknownbreaker/tcl-lsp/internal/index"
)

// A `;` or newline inside a `$name(` index separates no commands (tclsh 8.6 and
// 9.0: `puts $y(a;foo b)` is one command, and runs no foo), so the `foo` in the
// index is no call. The only references to proc foo are its definition and the
// real call on the last line, in .tcl and .rvt alike (#174).
func TestIndexHidesCall(t *testing.T) {
	for _, c := range []struct{ file, src string }{
		{"x.tcl", "proc foo {} {}\nputs $y(a;foo b)\nputs $y(a\nfoo b)\nfoo\n"},
		{"x.rvt", "<?\nproc foo {} {}\nputs $y(a;foo b)\nputs $y(a\nfoo b)\nfoo\n?>\n"},
	} {
		ix := index.New()
		ix.IndexFile(c.file, c.src)
		def := strings.Index(c.src, "foo")
		call := strings.LastIndex(c.src, "foo")
		refs := New(ix).References(c.file, c.src, def)
		var calls int
		for _, r := range refs {
			switch r.NameStart {
			case def:
			case call:
				calls++
			default:
				t.Errorf("%s: References(foo) includes %+v (text %q); Tcl runs no foo there", c.file, r, c.src[r.NameStart:r.NameEnd])
			}
		}
		if calls != 1 {
			t.Errorf("%s: References(foo) = %+v, want the call at %d", c.file, refs, call)
		}
	}
}
