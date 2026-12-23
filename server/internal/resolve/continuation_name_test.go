package resolve

import (
	"strings"
	"testing"

	"github.com/unknownbreaker/tcl-lsp/internal/index"
	"github.com/unknownbreaker/tcl-lsp/internal/source"
	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// `proc foo\<newline> {} {…}` defines `foo` (tclsh 8.6 and 9.0: `info procs
// foo*` is `foo` and `[foo]` runs), so the definition is `foo` (in .rvt, `::request::foo`), named by
// `foo` alone, and a call to `foo` reaches it, in .tcl and .rvt alike (#155).
func TestProcNameEndsAtContinuation(t *testing.T) {
	for _, c := range []struct{ file, src, want string }{
		{"x.tcl", "proc foo\\\n {} {}\nfoo\n", "::foo"},
		{"x.rvt", "<?\nproc foo\\\n {} {}\nfoo\n?>\n", "::request::foo"},
	} {
		name := strings.Index(c.src, "foo")
		var procs []tcl.Definition
		for _, d := range source.IndexUnit(c.file, c.src).Defs {
			if d.Kind == tcl.DefProc {
				procs = append(procs, d)
			}
		}
		if len(procs) != 1 || procs[0].Name != c.want || procs[0].NameStart != name || procs[0].NameEnd != name+3 {
			t.Errorf("%s: proc defs = %+v, want %s at [%d,%d)", c.file, procs, c.want, name, name+3)
		}
		ix := index.New()
		ix.IndexFile(c.file, c.src)
		call := strings.LastIndex(c.src, "foo")
		locs := New(ix).Definition(c.file, c.src, call)
		if len(locs) != 1 || locs[0].NameStart != name || locs[0].NameEnd != name+3 {
			t.Errorf("%s: Definition(call) = %+v, want foo at [%d,%d)", c.file, locs, name, name+3)
		}
	}
}
