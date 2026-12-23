package resolve

import (
	"strings"
	"testing"

	"github.com/unknownbreaker/tcl-lsp/internal/index"
	"github.com/unknownbreaker/tcl-lsp/internal/source"
	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// `proc foo\<newline> {} {…}` defines `foo` (tclsh 8.6 and 9.0: `info procs
// foo*` is `foo` and `[foo]` runs), so the definition is `::foo` (in .rvt,
// `::request::foo`), named by `foo` alone, and a call to `foo` reaches it, in
// .tcl and .rvt alike (#155).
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

// In Tcl (8.6 and 9.0) `${a\<newline>[foo]}` is one word, the variable named
// `a\<newline>[foo]`: the `[foo]` is part of the braced name and runs nothing.
// So the only reference to proc foo is the real call on the last line.
func TestBracedVarNameHidesCall(t *testing.T) {
	src := "proc foo {} {}\nputs ${a\\\n[foo]}\nfoo\n"
	ix := index.New()
	ix.IndexFile("x.tcl", src)
	def := strings.Index(src, "foo")
	refs := New(ix).References("x.tcl", src, def)
	call := strings.LastIndex(src, "foo")
	for _, r := range refs {
		if r.NameStart != def && r.NameStart != call {
			t.Errorf("References(foo) includes %+v (text %q); Tcl runs no foo there", r, src[r.NameStart:r.NameEnd])
		}
	}
}

// A call at the head, written `foo\<newline> arg`, reaches proc foo.
func TestCallHeadBeforeContinuation(t *testing.T) {
	for _, file := range []string{"x.tcl", "x.rvt"} {
		src := "proc foo {a} {}\nfoo\\\n  1\n"
		if strings.HasSuffix(file, ".rvt") {
			src = "<?\n" + src + "?>\n"
		}
		ix := index.New()
		ix.IndexFile(file, src)
		call := strings.LastIndex(src, "foo")
		locs := New(ix).Definition(file, src, call)
		def := strings.Index(src, "foo")
		if len(locs) != 1 || locs[0].NameStart != def {
			t.Errorf("%s: Definition(call) = %+v, want foo at %d", file, locs, def)
		}
	}
}
