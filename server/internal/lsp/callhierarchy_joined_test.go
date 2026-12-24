package lsp

import (
	"io"
	"slices"
	"strings"
	"testing"
)

// A call in the body of a proc written in a multi-word eval's braced word belongs to
// that proc if anything, never to the proc or file around it (#151): p never calls g
// in `proc p {} {eval {set y 1;} {proc h {} {g}}}` (tclsh 8.6 and 9.0).
func TestCallHierarchyInAMultiWordEvalWord(t *testing.T) {
	for _, c := range []struct {
		name, src          string
		incoming, outgoing []string
	}{
		{"proc in the word", "proc g {} {}\nproc p {} {\n eval {set y 1;} {proc h {} {g}}\n}\n", nil, nil},
		{"proc in the word at top level", "proc g {} {}\nproc p {} {}\neval {set y 1;} {proc h {} {g}}\n", nil, nil},
		{"method in the word", "proc g {} {}\nproc p {} {\n eval {set y 1;} {itcl::class K {method m {} {g}}}\n}\n", nil, nil},
		{"call in the word itself", "proc g {} {}\nproc p {} {\n eval list {g}\n}\n", []string{"p"}, []string{"g"}},
		{"one-word eval", "proc g {} {}\nproc p {} {\n eval {proc h {} {g}}\n}\n", []string{"h"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := NewServer(NewConn(strings.NewReader(""), io.Discard))
			s.setDoc("file:///a.tcl", c.src)
			item := func(line int) CallHierarchyItem {
				items := s.prepareCallHierarchy(CallHierarchyPrepareParams{TextDocument: TextDocumentIdentifier{URI: "file:///a.tcl"}, Position: Position{Line: line, Character: 5}})
				if len(items) != 1 {
					t.Fatalf("no item on line %d", line)
				}
				return items[0]
			}
			var in, out []string
			for _, call := range s.incomingCalls(CallHierarchyIncomingCallsParams{Item: item(0)}) {
				in = append(in, call.From.Name)
			}
			for _, call := range s.outgoingCalls(CallHierarchyOutgoingCallsParams{Item: item(1)}) {
				out = append(out, call.To.Name)
			}
			if !slices.Equal(in, c.incoming) || !slices.Equal(out, c.outgoing) {
				t.Errorf("g incoming from %v, want %v; p outgoing to %v, want %v", in, c.incoming, out, c.outgoing)
			}
		})
	}
}
