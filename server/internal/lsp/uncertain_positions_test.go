package lsp

import (
	"strings"
	"testing"
)

const (
	crURI   = "file:///w/cr.tcl"
	baseURI = "file:///w/b.tcl"
	mainURI = "file:///w/m.tcl"
)

// crSession opens cr as a file beside a global f and a caller of ::n::f, sends
// reqs, and returns the raw result of each by its index. Ids start at 10.
func crSession(t *testing.T, cr string, reqs []*Message) []string {
	t.Helper()
	msgs := []*Message{
		attackInit("", nil),
		attackOpen(baseURI, "proc f {} {}\n"),
		attackOpen(crURI, cr),
		attackOpen(mainURI, "namespace eval ::n {\n f\n proc caller {} { f }\n}\n"),
	}
	got := attackSession(t, append(msgs, reqs...))
	out := make([]string, len(reqs))
	for i, r := range reqs {
		resp := responseByID(got, string(r.ID))
		if resp == nil {
			t.Fatalf("no response to %s", r.Method)
		}
		out[i] = string(resp.Result)
	}
	return out
}

func at(uri string, line, character int) map[string]any {
	return map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": line, "character": character},
		"positions":    []any{map[string]any{"line": line, "character": character}},
		"context":      map[string]any{"includeDeclaration": true},
	}
}

// No request reports a position in a file whose only line ends are lone CRs, and
// a name it defines never resolves to another file's command instead (#184).
func TestUncertainPositionsAreNeverReported(t *testing.T) {
	const cr = "namespace eval ::n {\r proc f {} { caller }\r}\r"
	item := map[string]any{"item": map[string]any{
		"name": "caller", "uri": mainURI,
		"range":          map[string]any{"start": map[string]any{"line": 2, "character": 6}, "end": map[string]any{"line": 2, "character": 12}},
		"selectionRange": map[string]any{"start": map[string]any{"line": 2, "character": 6}, "end": map[string]any{"line": 2, "character": 12}},
	}}
	reqs := []*Message{
		attackReq(10, "textDocument/definition", at(mainURI, 1, 1)),
		attackReq(11, "textDocument/references", at(mainURI, 2, 7)),
		attackReq(12, "workspace/symbol", map[string]any{"query": ""}),
		attackReq(13, "textDocument/prepareCallHierarchy", at(mainURI, 1, 1)),
		attackReq(14, "callHierarchy/incomingCalls", item),
		attackReq(15, "callHierarchy/outgoingCalls", item),
		attackReq(16, "textDocument/definition", at(crURI, 0, 35)),
		attackReq(17, "textDocument/documentSymbol", at(crURI, 0, 0)),
		attackReq(18, "textDocument/foldingRange", at(crURI, 0, 0)),
		attackReq(19, "textDocument/selectionRange", at(crURI, 0, 28)),
		attackReq(20, "textDocument/semanticTokens/full", at(crURI, 0, 0)),
		attackReq(21, "textDocument/documentHighlight", at(crURI, 0, 27)),
	}
	for i, res := range crSession(t, cr, reqs) {
		if strings.Contains(res, crURI) {
			t.Errorf("%s reports a position in the CR-only file: %s", reqs[i].Method, res)
		}
		if m := reqs[i].Method; i != 2 && strings.Contains(res, baseURI) {
			t.Errorf("%s resolves ::n::f to the global f: %s", m, res)
		}
		if i >= 6 && res != "null" {
			t.Errorf("%s on the CR-only file = %s, want null", reqs[i].Method, res)
		}
	}

	// The same file with an LF at its end has positions again.
	res := crSession(t, cr+"\n", reqs)
	for _, i := range []int{0, 1, 2, 3, 4, 5} {
		if !strings.Contains(res[i], crURI) {
			t.Errorf("control: %s with an LF = %s, want a position in %s", reqs[i].Method, res[i], crURI)
		}
	}
	for i := 6; i < len(reqs); i++ {
		if res[i] == "null" {
			t.Errorf("control: %s with an LF = %s", reqs[i].Method, res[i])
		}
	}
}
