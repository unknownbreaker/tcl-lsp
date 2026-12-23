package lsp

import (
	"bytes"
	"testing"
)

// A `# tcl-lsp: ignore <check-id>` comment silences that Check on the next
// command in the editor, as in `tcl-lsp check`, in .tcl files and in a .rvt
// code block, and nowhere else.
func TestDiagnosticsSuppressionComment(t *testing.T) {
	var in bytes.Buffer
	in.Write(frame(t, "initialize", 1, InitializeParams{}))
	open(t, &in, "file:///a.tcl", "# tcl-lsp: ignore self-assignment\nset a $a\nset b $b\n")
	open(t, &in, "file:///page.rvt", "<? # tcl-lsp: ignore self-assignment\nset a $a\nset b $b ?>\n")
	in.Write(frame(t, "exit", nil, nil))

	pubs := published(t, runServer(t, in.Bytes()))
	if len(pubs) != 2 {
		t.Fatalf("got %d publishes, want 2: %+v", len(pubs), pubs)
	}
	for _, p := range pubs {
		d := p.Diagnostics
		if len(d) != 1 || d[0].Code != "self-assignment" || d[0].Range.Start != (Position{Line: 2, Character: 0}) {
			t.Errorf("%s: got %+v, want one self-assignment at 2:0 (`set b $b`)", p.URI, d)
		}
	}
}
