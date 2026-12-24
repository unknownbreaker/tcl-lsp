// Package source produces definitions, references, and namespace declarations for
// a workspace file in SOURCE coordinates, dispatching on file type: .tcl is parsed
// directly; .rvt is extracted to a stitched ::request script (package rvt), parsed,
// and each offset translated back to .rvt coordinates. Both the index and the
// resolver use this seam so neither needs to know about templates.
package source

import (
	"strings"

	"github.com/unknownbreaker/tcl-lsp/internal/check"
	"github.com/unknownbreaker/tcl-lsp/internal/rvt"
	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// sourceLineEnds returns content with the line ends Tcl reads in a script file:
// source, package require and a channel's default translation turn each CRLF and
// each lone CR into LF (tclsh 8.6 and 9.0, #184). So a lone CR ends a command and
// a comment, and a backslash before a CRLF continues the line. Every byte keeps
// its offset. A lone CR becomes LF. A CRLF stays as it is: between words package
// tcl reads its CR as a word space, and in a string any stand-in for it would
// equal some other string, which a Check could then call a repeat. Only a CRLF a
// backslash escapes becomes "\n ", whose space the continuation takes. Every
// entry below reads its content through this; package tcl reads a string as eval
// does.
func sourceLineEnds(content string) string {
	i := strings.IndexByte(content, '\r')
	if i < 0 {
		return content
	}
	b := []byte(content)
	for ; i < len(b); i++ {
		if b[i] != '\r' {
			continue
		}
		if i+1 == len(b) || b[i+1] != '\n' {
			b[i] = '\n'
			continue
		}
		slashes := 0
		for j := i - 1; j >= 0 && b[j] == '\\'; j-- {
			slashes++
		}
		if slashes%2 == 1 {
			b[i], b[i+1] = '\n', ' '
		}
		i++
	}
	return string(b)
}

// PositionsUncertain reports whether no line number in content is certain: its
// only line ends are lone CRs. Neovim shows such a file as one line under
// fileformat=unix (its default) and as many under fileformat=mac, and sends the
// same text for both. The index still holds the file's definitions, so a name
// resolves to the right one, but nothing reports a position in it.
func PositionsUncertain(content string) bool {
	return strings.IndexByte(content, '\r') >= 0 && strings.IndexByte(content, '\n') < 0
}

// IsRVT reports whether path is a Rivet template, by extension.
func IsRVT(path string) bool { return strings.HasSuffix(path, ".rvt") }

// translateDefs maps definitions from stitched-script offsets back to .rvt
// source coordinates, dropping wrapper-synthetic entries (which map to -1).
// Shared by Defs and IndexUnit so the translation rule exists exactly once.
func translateDefs(doc rvt.Document, in []tcl.Definition) []tcl.Definition {
	var out []tcl.Definition
	for _, d := range in {
		s := doc.ToSource(d.NameStart)
		if s < 0 {
			continue
		}
		d.NameStart, d.NameEnd = s, s+(d.NameEnd-d.NameStart)
		if fs := doc.ToSource(d.FullStart); fs >= 0 {
			d.FullEnd = fs + (d.FullEnd - d.FullStart)
			d.FullStart = fs
		} else {
			d.FullStart, d.FullEnd = d.NameStart, d.NameEnd // fall back to name range
		}
		out = append(out, d)
	}
	return out
}

// translateRefs maps references from stitched-script offsets back to .rvt
// source coordinates, dropping wrapper-synthetic entries (see translateDefs).
func translateRefs(doc rvt.Document, in []tcl.ContextRef) []tcl.ContextRef {
	var out []tcl.ContextRef
	for _, r := range in {
		s := doc.ToSource(r.Ref.Start)
		if s < 0 {
			continue
		}
		r.Ref.Start, r.Ref.End = s, s+(r.Ref.End-r.Ref.Start)
		out = append(out, r)
	}
	return out
}

// Defs returns the definitions declared in content, in source coordinates. For
// .rvt, name ranges are translated from the stitched script back to the .rvt;
// wrapper-synthetic definitions (which map to -1) are dropped.
func Defs(path, content string) []tcl.Definition {
	content = sourceLineEnds(content)
	if !IsRVT(path) {
		return tcl.FileDefs(content)
	}
	doc := rvt.Extract(content)
	return translateDefs(doc, tcl.FileDefs(doc.Script))
}

// DefsJoined is Defs with the definitions in a multi-word eval's or uplevel's braced word kept
// (tcl.Definition.Joined), for callers that ask which body holds an offset.
func DefsJoined(path, content string) []tcl.Definition {
	content = sourceLineEnds(content)
	if !IsRVT(path) {
		return tcl.FileDefsJoined(content)
	}
	doc := rvt.Extract(content)
	return translateDefs(doc, tcl.FileDefsJoined(doc.Script))
}

// IndexUnit returns every per-file analysis the index needs (tcl.FileIndex) for
// content in SOURCE coordinates, from a SINGLE parse -- and, for .rvt, a single
// Extract. It is the workspace index's entry point (index.IndexFile); callers
// that need only one analysis use Defs/Refs/Namespaces/Classes. The .rvt branch
// translates def/ref offsets back to .rvt coordinates and drops wrapper-synthetic
// entries (which map to -1), exactly as Defs/Refs do; the other analyses carry
// names only, so their offsets need no mapping.
func IndexUnit(path, content string) tcl.FileIndex {
	fi, _ := indexUnit(path, content, nil)
	return fi
}

// IndexUnitChecked is IndexUnit plus the findings of every Check, from the same
// parse. Findings are in source coordinates and are not yet filtered for
// redefined builtins (check.Unshadowed needs the whole workspace). For .rvt, a
// finding whose range does not lie within one template code block is dropped,
// a `<?= ?>` block's first command is not checked, since Rivet passes its
// words to `puts -nonewline` (rvt.Document.EchoArgs), and a suppression comment
// covers a command only in its own block, and is no comment when it opens a
// `<?= ?>` block (check.Collector.CommentApplies). Content whose positions are
// uncertain (PositionsUncertain) has no findings.
func IndexUnitChecked(path, content string) (tcl.FileIndex, []check.Finding) {
	fi, findings := indexUnit(path, content, &check.Collector{})
	if PositionsUncertain(content) {
		return fi, nil
	}
	return fi, findings
}

// indexUnit is IndexUnit, running the Checks into col when it is not nil.
func indexUnit(path, content string, col *check.Collector) (tcl.FileIndex, []check.Finding) {
	content = sourceLineEnds(content)
	var v *tcl.Visit
	if col != nil {
		vis := col.Visitor()
		v = &vis
	}
	if !IsRVT(path) {
		fi := tcl.FileAllVisit(content, v)
		if col == nil {
			return fi, nil
		}
		return fi, col.Findings()
	}
	doc := rvt.Extract(content)
	if v != nil {
		v.Data = func(c tcl.Command, base int) bool { return doc.EchoArgs(base + c.Words[0].Start) }
		col.CommentApplies = func(comment, command int) bool {
			return !doc.EchoArgs(comment) && sameBlock(doc, comment, command)
		}
	}
	fi := tcl.FileAllVisit(doc.Script, v)
	fi.Defs = translateDefs(doc, fi.Defs)
	fi.Joined = translateDefs(doc, fi.Joined)
	fi.Refs = translateRefs(doc, fi.Refs)
	if col == nil {
		return fi, nil
	}
	return fi, translateFindings(doc, col.Findings())
}

// sameBlock reports whether offsets a and b of doc.Script lie in one template
// code block. Blocks are copied verbatim, and the joins between them hold fewer
// bytes than the template text between them, so two offsets share a block
// exactly when both map to the source and lie as far apart there.
func sameBlock(doc rvt.Document, a, b int) bool {
	sa, sb := doc.ToSource(a), doc.ToSource(b)
	return sa >= 0 && sb >= 0 && sb-sa == b-a
}

// translateFindings maps findings from stitched-script offsets back to .rvt
// source coordinates. A range whose ends fall in different code blocks, or in
// the synthetic wrapper, has no single place in the template, so it is dropped.
func translateFindings(doc rvt.Document, in []check.Finding) []check.Finding {
	var out []check.Finding
	for _, f := range in {
		if f.End <= f.Start {
			continue
		}
		s, last := doc.ToSource(f.Start), doc.ToSource(f.End-1)
		if s < 0 || last < 0 || last-s != f.End-1-f.Start {
			continue
		}
		f.Start, f.End = s, last+1
		out = append(out, f)
	}
	return out
}

// Refs returns the contextual references in content, in source coordinates (see
// Defs). The synthetic `namespace eval ::request` wrapper produces a `namespace`
// command-ref at a wrapper offset that maps to -1; such refs are dropped.
func Refs(path, content string) []tcl.ContextRef {
	content = sourceLineEnds(content)
	if !IsRVT(path) {
		return tcl.FileRefs(content)
	}
	doc := rvt.Extract(content)
	return translateRefs(doc, tcl.FileRefs(doc.Script))
}

// Namespaces returns per-namespace declarations for content. NamespaceInfo holds
// names only, so there are no offsets to map; for .rvt the stitched
// script is parsed directly.
func Namespaces(path, content string) map[string]*tcl.NamespaceInfo {
	content = sourceLineEnds(content)
	if !IsRVT(path) {
		return tcl.FileNamespaces(content)
	}
	return tcl.FileNamespaces(rvt.Extract(content).Script)
}

// Classes returns per-class inherit edges for content (classFQ -> []baseFQ).
// Names only, so there are no offsets to map; for .rvt the stitched
// script is parsed directly.
func Classes(path, content string) map[string][]string {
	content = sourceLineEnds(content)
	if !IsRVT(path) {
		return tcl.FileClasses(content)
	}
	return tcl.FileClasses(rvt.Extract(content).Script)
}

// Folds returns the foldable braced script bodies in content, in SOURCE
// coordinates. For .tcl the parsed offsets are already source offsets. For .rvt
// both endpoints are translated from the stitched script back to the .rvt; a fold
// is dropped if either endpoint maps outside a real region (-1) — which discards
// the synthetic ::request wrapper body. A fold whose endpoints land in different
// regions (a construct opened in one <? ?> block and closed in a later one)
// survives and spans the intervening markup.
func Folds(path, content string) []tcl.FoldRange {
	content = sourceLineEnds(content)
	if !IsRVT(path) {
		return tcl.FileFolds(content)
	}
	doc := rvt.Extract(content)
	var out []tcl.FoldRange
	for _, f := range tcl.FileFolds(doc.Script) {
		open := doc.ToSource(f.Open)
		closing := doc.ToSource(f.Close)
		if open < 0 || closing < 0 {
			continue
		}
		out = append(out, tcl.FoldRange{Open: open, Close: closing})
	}
	return out
}

// Reaching returns the local bindings that may reach the variable use at byte
// offset in content, in SOURCE coordinates. For .rvt the offset is mapped into the
// stitched ::request script and each result range is translated back to the .rvt;
// ranges that map outside a real region are dropped. ok is false when there is no
// reaching set (caller falls back), including when every binding in it was dropped.
// ok with no definitions means the analyzer visited the use and nothing reaches it.
func Reaching(path, content string, offset int) ([]tcl.Definition, bool) {
	content = sourceLineEnds(content)
	if !IsRVT(path) {
		return tcl.ReachingAt(content, offset)
	}
	doc := rvt.Extract(content)
	vOff, ok := doc.ToVirtual(offset)
	if !ok {
		return nil, false
	}
	defs, ok := tcl.ReachingAt(doc.Script, vOff)
	if !ok {
		return nil, false
	}
	if len(defs) == 0 {
		return nil, true
	}
	var out []tcl.Definition
	for _, d := range defs {
		s := doc.ToSource(d.NameStart)
		if s < 0 {
			continue
		}
		d.NameStart, d.NameEnd = s, s+(d.NameEnd-d.NameStart)
		out = append(out, d)
	}
	return out, len(out) > 0
}

// ClassOf returns the class set for a receiver variable at offset in content,
// in SOURCE coordinates. For .rvt the offset is mapped into the stitched ::request
// script; no translation is needed on the result (class names are plain strings).
func ClassOf(path, content string, offset int) []string {
	content = sourceLineEnds(content)
	if !IsRVT(path) {
		return tcl.ClassOf(content, offset)
	}
	doc := rvt.Extract(content)
	vOff, ok := doc.ToVirtual(offset)
	if !ok {
		return nil
	}
	return tcl.ClassOf(doc.Script, vOff)
}

// ObjMethodAt detects the "$var method" command shape at byte offset in
// content, in SOURCE coordinates. Returns (receiverSourceOff, methodName, true)
// when offset falls on the second word of a "$var method" command; the receiver
// offset points to the variable name byte (after '$') in source coordinates.
// For .rvt, offset is translated into the stitched script, the shape is
// detected there, and the receiver offset is translated back to source.
func ObjMethodAt(path, content string, offset int) (receiverOff int, methodName string, ok bool) {
	content = sourceLineEnds(content)
	if !IsRVT(path) {
		return tcl.ObjMethodAt(content, offset)
	}
	doc := rvt.Extract(content)
	vOff, mapped := doc.ToVirtual(offset)
	if !mapped {
		return 0, "", false
	}
	vReceiverOff, mn, found := tcl.ObjMethodAt(doc.Script, vOff)
	if !found {
		return 0, "", false
	}
	// Translate the receiver offset from virtual (stitched-script) to source.
	srcReceiverOff := doc.ToSource(vReceiverOff)
	if srcReceiverOff < 0 {
		return 0, "", false
	}
	return srcReceiverOff, mn, true
}
