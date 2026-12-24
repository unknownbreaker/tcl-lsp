// Package resolve maps a cursor position to definition sites using the workspace
// index and TCL's name-resolution rules.
package resolve

import (
	"slices"
	"strings"

	"github.com/unknownbreaker/tcl-lsp/internal/index"
	"github.com/unknownbreaker/tcl-lsp/internal/par"
	"github.com/unknownbreaker/tcl-lsp/internal/source"
	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// Resolver resolves symbols to definitions against a workspace index.
type Resolver struct {
	ix *index.Index
}

// New returns a Resolver over the given index.
func New(ix *index.Index) *Resolver {
	return &Resolver{ix: ix}
}

// locKey identifies a location by file and name range, for deduping results.
type locKey struct {
	File      string
	NameStart int
	NameEnd   int
}

func locationKey(loc index.Location) locKey { return locKey{loc.File, loc.NameStart, loc.NameEnd} }

// isLocalBinding reports whether a definition kind binds a proc-local name.
func isLocalBinding(k tcl.DefKind) bool {
	return k == tcl.DefLocal || k == tcl.DefGlobalLink
}

// localAt reports whether offset sits on a proc-local symbol, returning its
// bare name and scope, and whether the site is an array element (a(key)).
// Definition name-ranges (local bindings) are checked first, then FrameProc
// variable references ($x uses).
func (r *Resolver) localAt(file, src string, offset int) (name string, scope int, element, ok bool) {
	for _, d := range source.Defs(file, src) {
		if isLocalBinding(d.Kind) && offset >= d.NameStart && offset < d.NameEnd {
			// An element binding's name range is the base, which `(` follows.
			return d.Name, d.Scope, d.NameEnd < len(src) && src[d.NameEnd] == '(', true
		}
	}
	for _, ref := range source.Refs(file, src) {
		// A QUALIFIED $var in a proc body ($::gvar, $app::x) is never a
		// proc-local in TCL -- it names the namespace variable directly -- so it
		// must fall through to workspace resolution, not be claimed as a local.
		// One that a multi-word eval or uplevel may run in another frame, or never,
		// names nothing certain (ref.JoinedLocal).
		if ref.Ref.Kind == tcl.RefVariable && ref.Frame == tcl.FrameProc && !ref.JoinedLocal &&
			offset >= ref.Ref.Start && offset < ref.Ref.End &&
			!strings.Contains(ref.Ref.Name, "::") {
			return ref.Ref.Name, ref.Scope, ref.Ref.Element, true
		}
	}
	return "", 0, false, false
}

// localBindingAt returns the proc-local binding (name, scope) whose name token holds
// offset, or nil when the cursor is not on one.
func localBindingAt(file, src, name string, scope, offset int) []index.Location {
	for _, d := range source.Defs(file, src) {
		if isLocalBinding(d.Kind) && d.Name == name && d.Scope == scope && offset >= d.NameStart && offset < d.NameEnd {
			return []index.Location{{File: file, Name: name, Kind: tcl.DefLocal, NameStart: d.NameStart, NameEnd: d.NameEnd}}
		}
	}
	return nil
}

// localDefinition returns the definition site(s) for the proc-local (name, scope).
// It first tries context-sensitive reaching definitions for the use at offset: each
// reaching binding is origin-chased when it is a global/upvar link. An empty
// reaching answer is an answer: nothing reaches, so the result is nil and the caller
// may try instance variables. The one exception is a cursor on a binding, such as a
// first `incr x`, which answers itself. The analyzer does not see every binding: it
// keeps those in an unknown command's body out of its reach sets, answering with them
// only when nothing else reaches, and it does not model targets such as `regexp`'s or
// `gets`'s, so a use bound only by one of those goes silent. A use inside an unknown
// command's body is answered from what reaches that command, then through the body. A
// bracket script whose end is unknown (a `]` an expression's braces or quotes may hide,
// or a command word's script that 8.6 and 9.0 may end differently) makes the reaching
// answer empty for the uses it may bind (see ReachingAt), so those stay silent. When
// the analyzer has no answer at all (oversized proc, analysis over its work budget, array
// element access, or a use it did not find), the earliest binding at or before offset answers, so a loop-carried use
// on those paths stays silent.
func (r *Resolver) localDefinition(file, src, name string, scope int, element bool, offset int) []index.Location {
	// Array element sites (e.g. $arr(key)) are excluded from reaching: the engine
	// tracks the base name without subscripts, so it cannot tell arr(a) from arr(b).
	if !element {
		if defs, ok := source.Reaching(file, src, offset); ok {
			if len(defs) == 0 {
				return localBindingAt(file, src, name, scope, offset)
			}
			// A link's chased sites can include a later binding that also reaches
			// (`global a; scan $s %d a`), so each location is listed once.
			seen := map[locKey]bool{}
			var out []index.Location
			add := func(loc index.Location) {
				if key := locationKey(loc); !seen[key] {
					seen[key] = true
					out = append(out, loc)
				}
			}
			for _, d := range defs {
				if d.Origin != "" {
					if locs := r.lookupSide(d.Origin, file, sideVariable); len(locs) > 0 {
						for _, loc := range locs {
							add(loc)
						}
						continue
					}
				}
				add(index.Location{File: file, Name: d.Name, Kind: tcl.DefLocal, NameStart: d.NameStart, NameEnd: d.NameEnd})
			}
			if len(out) > 0 {
				return out
			}
		}
	}

	// Fallback: the earliest binding, when the analyzer gave no answer. A binding
	// after the cursor cannot answer; strictly after, so a cursor on a binding
	// still answers itself.
	firstStart, firstEnd, firstOrigin, have := 0, 0, "", false
	for _, d := range source.Defs(file, src) {
		if !isLocalBinding(d.Kind) || d.Name != name || d.Scope != scope || d.NameStart > offset {
			continue
		}
		if !have || d.NameStart < firstStart {
			firstStart, firstEnd, firstOrigin, have = d.NameStart, d.NameEnd, d.Origin, true
		}
	}
	if !have {
		return nil
	}
	if firstOrigin != "" {
		if locs := r.lookupSide(firstOrigin, file, sideVariable); len(locs) > 0 {
			return locs
		}
	}
	return []index.Location{{File: file, Name: name, Kind: tcl.DefLocal, NameStart: firstStart, NameEnd: firstEnd}}
}

// isJoined reports whether Tcl may never make the definition l.
func isJoined(l index.Location) bool { return l.Joined }

// certain returns locs, the sites of one command or member, or nil when any is
// Joined: Tcl may run that one or not, so which site a use reaches is not certain
// (`proc h {} {...}; eval {set y 1;} {proc h {} {...}}` calls the second h; tclsh
// 8.6 and 9.0).
func certain(locs []index.Location) []index.Location {
	if slices.ContainsFunc(locs, isJoined) {
		return nil
	}
	return locs
}

// withoutJoined returns locs without the Joined ones, for a list of a symbol's
// declarations rather than the one a use reaches.
func withoutJoined(locs []index.Location) []index.Location {
	return slices.DeleteFunc(slices.Clone(locs), isJoined)
}

// methodInClass looks up method name in the class identified by classFQ,
// walking the inheritance chain depth-first (first match wins). Returns the
// method's definition sites, or nil if there are none or they are not certain.
func (r *Resolver) methodInClass(classFQ, name string) []index.Location {
	owner, sure := r.methodOwner(classFQ, name)
	if !sure {
		return nil
	}
	return r.classMethods(owner, name)
}

// classMethods returns the definition sites of method name declared in classFQ
// itself (no inheritance walk), or nil when there are none or one is not certain.
func (r *Resolver) classMethods(classFQ, name string) []index.Location {
	if ci := r.ix.Class(classFQ); ci != nil {
		return certain(ci.Methods[name])
	}
	return nil
}

// methodOwner returns the class that defines the method name seen from classFQ:
// classFQ itself or the first base, depth-first, that declares it. It returns ""
// when no class in the chain does. sure is false when the owner is not certain: it
// is reached through an inherit in a multi-word eval's or uplevel's braced word, or the method
// may be defined in one (index.Location.Joined). A visited set guards against
// inheritance cycles. It only reads the class table, so a parallel scan may call it.
func (r *Resolver) methodOwner(classFQ, name string) (owner string, sure bool) {
	return r.methodOwnerSeen(classFQ, name, map[string]bool{})
}

func (r *Resolver) methodOwnerSeen(classFQ, name string, seen map[string]bool) (owner string, sure bool) {
	classFQ = r.ix.CanonicalClass(classFQ)
	if seen[classFQ] {
		return "", true
	}
	seen[classFQ] = true
	ci := r.ix.Class(classFQ)
	if ci == nil {
		return "", true
	}
	if locs := ci.Methods[name]; len(locs) > 0 {
		return classFQ, certain(locs) != nil
	}
	// Walk bases depth-first; first match wins. The bases that may not be there go
	// first: when they are, a later `inherit` fails, and a match makes it unsure.
	for _, base := range ci.MaybeInherit {
		if owner, _ = r.methodOwnerSeen(base, name, seen); owner != "" {
			return owner, false
		}
	}
	for _, base := range ci.Inherit {
		if owner, sure = r.methodOwnerSeen(base, name, seen); owner != "" {
			return owner, sure
		}
	}
	return "", true
}

// intraClassOwner returns the class whose method a bare command call inside a
// class method body runs, or "" when the call is not one (it then resolves as an
// ordinary command). ambiguous is true when a method of that name exists but the
// call is in a custom command's body (`after 0 {m}`, `uplevel #0 {m}`, a wrapper),
// which may run it in the method or elsewhere, or when the method itself is not
// certain (methodOwner): the call answers nothing. The call
// must run in the class namespace: a method-like body (ref.InClassNS), or a
// qualified proc or `namespace eval` inside one that names the class namespace
// (`proc ::K::r`). One naming another namespace (`proc ::p`, `proc ::K::sub::r`)
// runs ::m (tclsh 8.6 and 9.0), and one with a substituted name
// (`proc [namespace current]::s`) may be either, so it answers nothing.
// Goto-definition, find-references and semantic tokens share it so they agree.
func (r *Resolver) intraClassOwner(ref *tcl.ContextRef) (owner string, ambiguous bool) {
	if ref.Ref.Kind != tcl.RefCommand || ref.Class == "" ||
		(ref.Frame != tcl.FrameProc && ref.Frame != tcl.FrameNamespace) {
		return "", false
	}
	class := r.ix.CanonicalClass(ref.Class)
	inClassNS := (ref.Frame == tcl.FrameProc && ref.InClassNS) || ref.Namespace == class
	if !inClassNS {
		substituted := strings.ContainsAny(ref.Namespace, "$[")
		owner, _ := r.methodOwner(class, ref.Ref.Name)
		return "", substituted && owner != ""
	}
	owner, sure := r.methodOwner(class, ref.Ref.Name)
	if owner != "" && (ref.Wrapped || !sure) {
		return "", true
	}
	return owner, false
}

// ivarInClass looks up instance variable name in the class identified by
// classFQ, walking the inheritance chain depth-first (first match wins).
// Returns the ivar's declaration sites, or nil if there are none or the match is
// not certain (as for methodOwner). A visited set guards against
// inheritance cycles.
func (r *Resolver) ivarInClass(classFQ, name string) []index.Location {
	locs, _ := r.ivarInClassSeen(classFQ, name, map[string]bool{})
	return locs
}

// ivarInClassSeen is ivarInClass's walk. found says a class in the chain has the
// variable, even when no site of it is certain, so the walk stops there.
func (r *Resolver) ivarInClassSeen(classFQ, name string, seen map[string]bool) (locs []index.Location, found bool) {
	classFQ = r.ix.CanonicalClass(classFQ)
	if seen[classFQ] {
		return nil, false
	}
	seen[classFQ] = true
	ci := r.ix.Class(classFQ)
	if ci == nil {
		return nil, false
	}
	if locs := ci.Ivars[name]; len(locs) > 0 {
		return certain(locs), true
	}
	// Walk bases depth-first, as methodOwnerSeen does; first match wins.
	for _, base := range ci.MaybeInherit {
		if _, found := r.ivarInClassSeen(base, name, seen); found {
			return nil, true
		}
	}
	for _, base := range ci.Inherit {
		if locs, found := r.ivarInClassSeen(base, name, seen); found {
			return locs, true
		}
	}
	return nil, false
}

// Definition returns the definition site(s) for the symbol at byte offset in
// src. file is the path of the calling document; page-local (::request::*)
// symbols are scoped to file only. Returns nil if there is no symbol at the
// offset or it resolves to nothing. Candidates are tried in TCL precedence
// order (current namespace, then global); the first candidate that resolves
// wins (a bare name is NOT unioned across namespaces).
func (r *Resolver) Definition(file, src string, offset int) []index.Location {
	if name, scope, element, ok := r.localAt(file, src, offset); ok {
		if locs := r.localDefinition(file, src, name, scope, element, offset); len(locs) > 0 {
			return locs
		}
		// Proc-local resolution found nothing. If the use is inside a class method
		// body, fall back to the class's instance variables (MRO walk). Proc-locals
		// take precedence: this branch is reached only when local resolution fails.
		// Ivar fallback relies on localDefinition returning nil (not a synthetic
		// DefLocal) for a bare ivar use with no local binding; if that ever
		// changes, ivar resolution silently breaks.
		if ref := refAt(file, src, offset); ref != nil && ref.Frame == tcl.FrameProc && ref.Class != "" {
			if locs := r.ivarInClass(ref.Class, name); len(locs) > 0 {
				return locs
			}
		}
		return nil
	}
	// $obj method shape: a command whose head is a lone $var and whose second
	// word (the method name) is at the cursor. Fires regardless of frame — in
	// .rvt pages the $obj method call runs at namespace scope, not proc scope.
	if receiverOff, methodName, ok := source.ObjMethodAt(file, src, offset); ok {
		classes := source.ClassOf(file, src, receiverOff)
		// `$this method`: the receiver is the implicit self, which ClassOf cannot
		// type (there is no `set this [...]` instantiation). Inside a method body,
		// resolve the method on the enclosing class directly (and its bases). This
		// is the dominant intra-class call form in real Itcl code.
		if len(classes) == 0 {
			if rref := refAt(file, src, receiverOff); rref != nil &&
				rref.Ref.Name == "this" && rref.Frame == tcl.FrameProc && rref.Class != "" {
				classes = []string{rref.Class}
			}
		}
		if len(classes) > 0 {
			seen := map[locKey]bool{}
			var out []index.Location
			for _, cls := range classes {
				for _, loc := range r.methodInClass(cls, methodName) {
					key := locationKey(loc)
					if !seen[key] {
						seen[key] = true
						out = append(out, loc)
					}
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		// ClassOf returned nothing (unknown receiver) or method not found.
		// Return nil: no wrong jump.
		return nil
	}

	ref := refAt(file, src, offset)
	if ref == nil {
		return nil
	}
	return r.refDefinition(ref, file)
}

// refDefinition returns the definition sites a command or qualified-variable
// reference binds to, by TCL precedence. Intra-class method resolution comes
// first: a bare command call inside a class method body resolves to a method on
// the current class (or its bases), ahead of the global command path. Definition
// and CommandRefKind share it so a call's color agrees with its jump. A candidate
// that a multi-word eval's or uplevel's braced word may define answers nothing.
func (r *Resolver) refDefinition(ref *tcl.ContextRef, file string) []index.Location {
	if owner, ambiguous := r.intraClassOwner(ref); ambiguous {
		return nil
	} else if owner != "" {
		return r.classMethods(owner, ref.Ref.Name)
	}
	side := sideOfRef(ref.Ref.Kind)
	for _, name := range r.candidates(ref, file) {
		if locs := r.lookupSide(name, file, side); len(locs) > 0 {
			return certain(locs)
		}
	}
	return nil
}

// refAt returns the innermost reference whose byte range contains offset, parsing
// src through the source seam so .rvt content is extracted to its stitched script
// and reported in source coordinates.
func refAt(file, src string, offset int) *tcl.ContextRef {
	refs := source.Refs(file, src)
	var best *tcl.ContextRef
	for i := range refs {
		rg := refs[i].Ref
		if offset >= rg.Start && offset < rg.End {
			if best == nil || (rg.End-rg.Start) < (best.Ref.End-best.Ref.Start) {
				best = &refs[i]
			}
		}
	}
	return best
}

// candidates returns the fully-qualified names to look up for a reference.
func (r *Resolver) candidates(ref *tcl.ContextRef, file string) []string {
	name := ref.Ref.Name
	if ref.Ref.Kind == tcl.RefCommand {
		return r.commandRefCandidates(ref, file)
	}
	return variableCandidates(name, ref.Namespace, ref.Frame)
}

// commandRefCandidates returns the FQ names a command reference may bind to, from
// the namespace it is looked up in. A wrapper's body inside a method (`after 0 {g}`,
// `uplevel #0 {g}`, `with_lock {g}`) may run in the method or globally, so it is
// answered only when both lookups find the same command, and is silent otherwise.
//
// In a method of a class whose namespace is unknown (tcl.IsUnknownClass), a bare or
// relative call may be an inherited method of a base the walker cannot name, or a
// proc in that namespace, so only an absolute name answers.
func (r *Resolver) commandRefCandidates(ref *tcl.ContextRef, file string) []string {
	if ref.Frame == tcl.FrameProc && tcl.IsUnknownClass(ref.Class) && !strings.HasPrefix(ref.Ref.Name, "::") {
		return nil
	}
	ns := r.commandNamespace(ref)
	cands, sure := r.commandCandidates(ref.Ref.Name, ns, file)
	if !sure {
		return nil
	}
	if r.ix.HasMaybeCommands() {
		// A proc an `itcl::body` with a fallback class key defines may be the
		// command a candidate names (index.MaybeCommand): reaching one before a
		// definition answers nothing.
		for _, name := range cands {
			if len(r.lookupSide(name, file, sideCommand)) > 0 {
				break
			}
			if r.ix.MaybeCommand(name) {
				return nil
			}
		}
	}
	if ref.Wrapped && ns != ref.Namespace {
		global, sure := r.commandCandidates(ref.Ref.Name, "::", file)
		if !sure || r.firstDefined(cands, file) != r.firstDefined(global, file) {
			return nil
		}
	}
	return cands
}

// firstDefined returns the first of cands with a command definition, or "".
func (r *Resolver) firstDefined(cands []string, file string) string {
	for _, name := range cands {
		if len(r.lookupSide(name, file, sideCommand)) > 0 {
			return name
		}
	}
	return ""
}

// commandNamespace returns the namespace a command reference is looked up from.
// An Itcl method, constructor, destructor, class proc or itcl::body runs in its
// class's namespace, not in the namespace that lexically holds the class, so its
// calls try the class namespace, then that namespace's path and imports, then
// global. The enclosing namespace is never searched (tclsh 8.6 and 9.0, Itcl 4.3;
// research/experiments/08_itcl_class_namespace.tcl). A `namespace eval` or a
// qualified proc inside a method runs in its own namespace (ref.InClassNS is false
// there). The class body's own commands (`common c [g]`) run in ::itcl::parser,
// whose path is empty, so they try ::itcl::parser, then global; neither the
// enclosing nor the class namespace is searched (research/experiments/
// 08_itcl_class_body.tcl). Everywhere else it is the reference's own namespace.
// The class is the one the index resolves ref.Class to (index.CanonicalClass).
func (r *Resolver) commandNamespace(ref *tcl.ContextRef) string {
	switch {
	case ref.Frame == tcl.FrameProc && ref.InClassNS && ref.Class != "":
		return r.ix.CanonicalClass(ref.Class)
	case ref.Frame == tcl.FrameClass && ref.Class != "":
		return itclParserNS
	}
	return ref.Namespace
}

// itclParserNS is the namespace an itcl::class body's commands run in.
const itclParserNS = "::itcl::parser"

// commandCandidates returns the FQ command names to try, in TCL precedence
// order: current namespace, imported names, namespace-path entries, then global.
// An absolute name resolves directly. A relative qualified name (`a::b`) takes
// the same order without imports, which bring in commands, not namespaces
// (research/08, miss 1; tclsh 8.6 and 9.0 agree). file is the calling document: in
// a template, a page-local namespace takes only that page's path and imports.
//
// A multi-word eval's or uplevel's braced word may add to the path or imports of ns, or replace
// its path. sure is then false when the first command defined is not the same
// whether or not the word runs. What the word may add is tried ahead of the rest,
// since a plain import after it fails when the name is taken (tclsh 8.6 and 9.0).
func (r *Resolver) commandCandidates(name, ns, file string) (cands []string, sure bool) {
	if strings.HasPrefix(name, "::") {
		return []string{name}, true
	}
	path, imports := r.namespaceDecls(ns, file)
	maybePath, maybeImports, pathUnsure := r.namespaceMaybe(ns, file)
	cands = candidatesIn(name, ns, path, imports)
	if len(maybeImports) == 0 && !pathUnsure {
		return cands, true
	}
	if pathUnsure {
		cands = candidatesIn(name, ns, nil, imports)
	}
	all := candidatesIn(name, ns, slices.Concat(maybePath, path), slices.Concat(maybeImports, imports))
	return cands, r.firstDefined(all, file) == r.firstDefined(cands, file)
}

// candidatesIn is commandCandidates for a relative name, given the path and imports
// of ns.
func candidatesIn(name, ns string, path, imports []string) []string {
	cands := []string{qualify(name, ns)} // current namespace
	if isQualified(name) {
		imports = nil
	}
	// Imported commands behave like commands in the current namespace. A glob
	// import (last == "*") adds srcNs::name even when name is not actually
	// exported by srcNs; Lookup filters non-existent names, so this only
	// over-matches when srcNs::name happens to exist (export patterns are not
	// yet modeled — research OQ6).
	for _, imp := range imports {
		if srcNs, last, ok := splitLastSegment(imp); ok && (last == name || last == "*") {
			if srcNs == "::" {
				cands = append(cands, "::"+name)
			} else {
				cands = append(cands, srcNs+"::"+name)
			}
		}
	}
	// namespace path entries (already fully qualified).
	for _, p := range path {
		cands = append(cands, p+"::"+name)
	}
	// global fallback.
	if ns != "::" {
		cands = append(cands, "::"+name)
	}
	return dedup(cands)
}

// namespaceDecls returns the namespace-path entries and import patterns that apply
// to command lookup in ns from file. The per-request namespace is recreated for each
// page, so a template's ::request (or a child of it) sees only that page's own
// declarations, the way lookupScoped scopes page-local definitions. Everywhere else
// the declarations merge across the workspace.
func (r *Resolver) namespaceDecls(ns, file string) (path, imports []string) {
	if pageLocalNS(file, ns) {
		return r.ix.NamespaceDeclsIn(file, ns)
	}
	return r.ix.Namespace(ns)
}

// namespaceMaybe is namespaceDecls for what a multi-word eval's or uplevel's braced word may set
// (index.NamespaceMaybe).
func (r *Resolver) namespaceMaybe(ns, file string) (path, imports []string, pathUnsure bool) {
	if pageLocalNS(file, ns) {
		return r.ix.NamespaceMaybeIn(file, ns)
	}
	return r.ix.NamespaceMaybe(ns)
}

// pageLocalNS reports whether namespace ns, seen from file, is page-local: file is
// a template and ns is ::request or a child of it. Rivet recreates ::request for
// each page, so its definitions and declarations do not cross pages (see
// research/05-rvt-scope.md V2). A .tcl file that writes into ::request is outside
// the supported model and stays workspace-wide.
func pageLocalNS(file, ns string) bool {
	return source.IsRVT(file) && (ns == "::request" || strings.HasPrefix(ns, "::request::"))
}

// pageLocalName reports whether the fully-qualified name, seen from file, lives in
// a page-local namespace. A global proc named ::request is not page-local.
func pageLocalName(file, name string) bool {
	ns, _, ok := splitLastSegment(name)
	return ok && pageLocalNS(file, ns)
}

// splitLastSegment splits a qualified name into (namespace, lastSegment), e.g.
// "::p::pub" -> ("::p", "pub") and "::pub" -> ("::", "pub"). Returns ok=false
// when there is no "::" separator.
func splitLastSegment(qname string) (nsPart, last string, ok bool) {
	i := strings.LastIndex(qname, "::")
	if i < 0 {
		return "", "", false
	}
	nsPart = qname[:i]
	if nsPart == "" {
		nsPart = "::"
	}
	return nsPart, qname[i+2:], true
}

func dedup(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// variableCandidates: a qualified variable resolves directly; a bare variable at
// namespace-eval top level is the current namespace's own variable. A bare
// variable inside a proc body is local-only and not resolvable via the workspace
// index (frame-local resolution is a later plan) — returns nil. In an unknown
// command's body neither the frame nor the namespace it runs in is known, so only an
// absolute name resolves: even a relative qualified name returns nil.
func variableCandidates(name, ns string, frame tcl.FrameKind) []string {
	if frame == tcl.FrameOpaque && !strings.HasPrefix(name, "::") {
		return nil
	}
	if isQualified(name) {
		return []string{qualify(name, ns)}
	}
	if frame == tcl.FrameNamespace {
		if ns == "::" {
			return []string{"::" + name}
		}
		return []string{ns + "::" + name}
	}
	return nil // bare proc-local — deferred
}

// localReferences returns every occurrence of the proc-local (name, scope) in the
// current file: binding sites and $-use sites. Locals never cross files, so only
// the current document is scanned. Results are deduped by byte range.
func (r *Resolver) localReferences(file, src, name string, scope int) []index.Location {
	seen := map[[2]int]bool{}
	var out []index.Location
	add := func(start, end int) {
		key := [2]int{start, end}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, index.Location{File: file, Name: name, Kind: tcl.DefLocal, NameStart: start, NameEnd: end})
	}
	for _, d := range source.Defs(file, src) {
		if isLocalBinding(d.Kind) && d.Name == name && d.Scope == scope {
			add(d.NameStart, d.NameEnd)
		}
	}
	for _, ref := range source.Refs(file, src) {
		if ref.Ref.Kind == tcl.RefVariable && ref.Frame == tcl.FrameProc && !ref.JoinedLocal &&
			ref.Ref.Name == name && ref.Scope == scope {
			add(ref.Ref.Start, ref.Ref.End)
		}
	}
	return out
}

// References returns all workspace references to the symbol at byte offset in
// src. The current file is parsed from the live src; other files use the
// reference sites precomputed at index time, so a request does not re-parse the
// whole workspace. Only command and namespace/qualified-variable references are
// matched; bare proc-locals and bareword variable-name arguments are not.
func (r *Resolver) References(file, src string, offset int) []index.Location {
	if name, scope, _, ok := r.localAt(file, src, offset); ok {
		return r.localReferences(file, src, name, scope)
	}
	target, ok := r.targetAt(file, src, offset)
	if !ok {
		return nil
	}
	targetKind := r.targetKind(target, file)

	// A page-local (::request) symbol has references only within its own page, so
	// scanning other files would risk matching an identically-named page-local
	// helper elsewhere (their primary candidate name collides). A method is scanned
	// workspace-wide because the class table is: ::request classes from different
	// pages merge there, as they already do for goto-definition.
	pageLocal := target.class == "" && pageLocalName(file, target.name)

	// Build the per-file work list: the current file from live source, the rest
	// from precomputed refs. The current file is first so results stay in the same
	// order as the old sequential scan.
	work := []refScan{{file: file, refs: source.Refs(file, src)}}
	if !pageLocal {
		for _, f := range r.ix.Files() {
			if f == file {
				continue
			}
			work = append(work, refScan{file: f, refs: r.ix.FileRefs(f)})
		}
	}

	// Pre-warm the namespace cache single-threaded. Resolving a command ref calls
	// index.Namespace on its lookup namespace (and on "::" in a method's wrapper body), which WRITES the memoized nsCache on a miss;
	// under the parallel scan below that would be a concurrent map write (a Go
	// fatal panic, not merely a race). Warming every referenced namespace first
	// makes the scan touch nsCache read-only.
	r.warmNamespaces(work)

	// Resolve each file's refs in parallel -- index access is read-only after the
	// warm-up, and this runs while the dispatch loop is blocked on the request.
	// Results concatenate in work order, identical to the sequential scan.
	parts := par.Map(work, func(w refScan) []index.Location {
		var out []index.Location
		for i := range w.refs {
			if r.refBindsTo(&w.refs[i], w.file, target) {
				out = append(out, index.Location{
					File: w.file, Name: target.name, Kind: targetKind,
					NameStart: w.refs[i].Ref.Start, NameEnd: w.refs[i].Ref.End,
				})
			}
		}
		return out
	})

	var out []index.Location
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// refScan pairs a file with its reference sites for a workspace scan.
type refScan struct {
	file string
	refs []tcl.ContextRef
}

// warmNamespaces populates the index's namespace cache for every namespace
// referenced by work, single-threaded. Command resolution only ever queries
// index.Namespace, and index.NamespaceMaybe from the same cache, for
// r.commandNamespace(ref), plus "::" for a wrapper's body in a method
// (commandRefCandidates), so warming that set guarantees the subsequent
// parallel scan finds every entry already cached (read-only).
func (r *Resolver) warmNamespaces(work []refScan) {
	seen := map[string]bool{"::": true}
	r.ix.Namespace("::")
	for _, w := range work {
		for i := range w.refs {
			ns := r.commandNamespace(&w.refs[i])
			if !seen[ns] {
				seen[ns] = true
				r.ix.Namespace(ns)
			}
		}
	}
}

// Declarations returns the definition site(s) of the symbol at offset -- its
// declaration(s), for find-references with includeDeclaration. Unlike Definition
// it resolves from a usage OR from the definition itself (goto-definition is a
// no-op when already at the definition), so `gr` with the cursor on the proc
// name still yields the declaration. Returns nil for an undefined symbol.
func (r *Resolver) Declarations(file, src string, offset int) []index.Location {
	if name, scope, _, ok := r.localAt(file, src, offset); ok {
		var out []index.Location
		for _, d := range source.Defs(file, src) {
			if isLocalBinding(d.Kind) && d.Name == name && d.Scope == scope {
				out = append(out, index.Location{File: file, Name: name, Kind: tcl.DefLocal, NameStart: d.NameStart, NameEnd: d.NameEnd})
			}
		}
		return out
	}
	target, ok := r.targetAt(file, src, offset)
	if !ok {
		return nil
	}
	return r.declarations(target, file)
}

// CommandRefKind returns the definition kind a command reference resolves to (by
// TCL command precedence) and whether it resolves to an indexed definition.
// Semantic tokens use it to color only calls that resolve to known procs/methods
// -- so color means "there is source to jump to" -- leaving builtins (and
// anything without indexed source) to fall back to syntax highlighting. It
// resolves through refDefinition, as goto-definition does, so the color agrees
// with the jump.
// Method-MRO resolution ($obj method) is out of scope here -- those stay
// uncolored.
func (r *Resolver) CommandRefKind(ref *tcl.ContextRef, file string) (tcl.DefKind, bool) {
	if ref.Ref.Kind != tcl.RefCommand {
		return 0, false
	}
	if locs := r.refDefinition(ref, file); len(locs) > 0 {
		return locs[0].Kind, true
	}
	return 0, false
}

// FileHighlights returns every occurrence of the symbol at offset WITHIN file --
// its reference sites and its in-file declaration(s) -- for document highlight.
// Unlike References it never scans other files, so it stays cheap at cursor-move
// frequency (and needs no namespace pre-warm: a single file resolves
// single-threaded). Proc-locals return their in-file bindings and uses.
func (r *Resolver) FileHighlights(file, src string, offset int) []index.Location {
	if name, scope, _, ok := r.localAt(file, src, offset); ok {
		return r.localReferences(file, src, name, scope) // already in-file only
	}
	target, ok := r.targetAt(file, src, offset)
	if !ok {
		return nil
	}
	targetKind := r.targetKind(target, file)

	var out []index.Location
	// In-file reference sites (command / qualified-variable uses).
	refs := source.Refs(file, src)
	for i := range refs {
		if r.refBindsTo(&refs[i], file, target) {
			out = append(out, index.Location{File: file, Name: target.name, Kind: targetKind, NameStart: refs[i].Ref.Start, NameEnd: refs[i].Ref.End})
		}
	}
	// In-file declaration site(s), from live source so an unsaved edit is honored.
	for _, d := range source.Defs(file, src) {
		if r.defSymbol(d) == target {
			out = append(out, index.Location{File: file, Name: target.name, Kind: d.Kind, NameStart: d.NameStart, NameEnd: d.NameEnd})
		}
	}
	return out
}

// symbol is what a definition or reference names: a fully-qualified name on one
// side of the name table, or, when class is set, the Itcl method name declared in
// that class. A method has no FQ name of its own, and calls bind to it through the
// calling class's inheritance chain, so the declaring class identifies it.
type symbol struct {
	name  string
	side  nameSide
	class string
}

// defSymbol returns the symbol a definition declares, or the zero symbol for a
// definition find-references does not target (locals, ivars). A method's class is
// the one the index resolves its key to (index.CanonicalClass).
func (r *Resolver) defSymbol(d tcl.Definition) symbol {
	switch d.Kind {
	case tcl.DefProc, tcl.DefNamespaceVar, tcl.DefClass:
		return symbol{name: d.Name, side: sideOfDef(d.Kind)}
	case tcl.DefMethod:
		if d.Class != "" {
			return symbol{name: d.Name, side: sideCommand, class: r.ix.CanonicalClass(d.Class)}
		}
	}
	return symbol{}
}

// refSymbol resolves a reference to the symbol it binds to, with goto-definition's
// precedence: an intra-class method first, else the reference's FQ name. A call
// whose target is ambiguous binds to the zero symbol, which matches no target.
func (r *Resolver) refSymbol(ref *tcl.ContextRef, file string) symbol {
	owner, ambiguous := r.intraClassOwner(ref)
	if ambiguous {
		return symbol{}
	}
	if owner != "" {
		return symbol{name: ref.Ref.Name, side: sideCommand, class: owner}
	}
	return symbol{name: r.refFQ(ref, file), side: sideOfRef(ref.Ref.Kind)}
}

// refBindsTo reports whether ref binds to target. The side and bare-name checks are
// cheap filters ahead of resolution on the workspace scan.
func (r *Resolver) refBindsTo(ref *tcl.ContextRef, file string, target symbol) bool {
	if sideOfRef(ref.Ref.Kind) != target.side {
		return false
	}
	// A method matches its bare name. An FQ name ends in the ref's name, since
	// every candidate qualifies it into some namespace.
	if (target.class != "" && ref.Ref.Name != target.name) ||
		(target.class == "" && !strings.HasSuffix(target.name, ref.Ref.Name)) {
		return false
	}
	return r.refSymbol(ref, file) == target
}

// targetAt returns the symbol at offset: the one a definition name-range it falls
// within declares, else the one the reference there binds to. file selects the
// document (so .rvt is extracted) and scopes page-local lookups. ok is false when
// there is no resolvable symbol.
func (r *Resolver) targetAt(file, src string, offset int) (symbol, bool) {
	for _, d := range source.Defs(file, src) {
		if sym := r.defSymbol(d); sym.name != "" && offset >= d.NameStart && offset < d.NameEnd {
			return sym, true
		}
	}
	if ref := refAt(file, src, offset); ref != nil {
		sym := r.refSymbol(ref, file)
		return sym, sym.name != ""
	}
	return symbol{}, false
}

// declarations returns the certain definition sites of a symbol: a method's declarations
// in its class (a class-body `method` and any `itcl::body`), else the FQ name's
// definitions on its side.
func (r *Resolver) declarations(target symbol, file string) []index.Location {
	if target.class != "" {
		if ci := r.ix.Class(target.class); ci != nil {
			return withoutJoined(ci.Methods[target.name])
		}
		return nil
	}
	return withoutJoined(r.lookupSide(target.name, file, target.side))
}

// targetKind returns the target's DEFINITION kind for the protocol layer. It is
// the zero value (DefProc) for an undefined symbol; a reference site itself has no
// def-kind.
func (r *Resolver) targetKind(target symbol, file string) tcl.DefKind {
	if defs := r.declarations(target, file); len(defs) > 0 {
		return defs[0].Kind
	}
	return 0
}

// nameSide says which of TCL's two separate name tables a symbol belongs to. A
// proc and a variable can share a fully-qualified name without being related, so a
// call never binds to a variable and a variable use never binds to a proc.
type nameSide int

const (
	sideCommand nameSide = iota
	sideVariable
)

// sideOfRef returns the name table a reference looks its name up in.
func sideOfRef(k tcl.RefKind) nameSide {
	if k == tcl.RefVariable {
		return sideVariable
	}
	return sideCommand
}

// sideOfDef returns the name table a definition adds its name to. A class is on
// the command side because its name is invoked as a command.
func sideOfDef(k tcl.DefKind) nameSide {
	switch k {
	case tcl.DefNamespaceVar, tcl.DefIvar, tcl.DefLocal, tcl.DefGlobalLink:
		return sideVariable
	}
	return sideCommand
}

// lookupSide returns the definition sites of a fully-qualified name on one side of
// the name table, with lookupScoped's page-local scoping. A command's Joined sites
// are included, since a lookup that reaches one must stop there; an answer leaves
// them out (certain). A variable's are left out here: it has one candidate name, and
// each site left does write it.
func (r *Resolver) lookupSide(name, file string, side nameSide) []index.Location {
	var kept []index.Location
	for _, l := range r.lookupScoped(name, file) {
		if sideOfDef(l.Kind) == side && !(l.Joined && side == sideVariable) {
			kept = append(kept, l)
		}
	}
	return kept
}

// lookupScoped returns the definition sites of a fully-qualified name. A
// page-local name (under ::request) resolves only to definitions in file, because
// the per-request namespace is recreated per page and not shared across templates.
// All other names resolve workspace-wide.
func (r *Resolver) lookupScoped(name, file string) []index.Location {
	locs := r.ix.Lookup(name)
	if !pageLocalName(file, name) {
		return locs
	}
	var kept []index.Location
	for _, l := range locs {
		if l.File == file {
			kept = append(kept, l)
		}
	}
	return kept
}

// refFQ resolves a reference to the fully-qualified name it binds to, using the
// same first-match precedence as goto-definition. file is the document the ref
// lives in (used for page-local scoping in lookups). Only definitions on the ref's
// own side count. If no candidate is defined, the primary candidate is used so
// undefined references still group together.
func (r *Resolver) refFQ(ref *tcl.ContextRef, file string) string {
	cands := r.candidates(ref, file)
	side := sideOfRef(ref.Ref.Kind)
	for _, name := range cands {
		if len(r.lookupSide(name, file, side)) > 0 {
			return name
		}
	}
	if len(cands) > 0 {
		return cands[0]
	}
	return ""
}

func isQualified(name string) bool { return strings.Contains(name, "::") }

// qualify resolves name against ns: a leading "::" is absolute; otherwise the
// name is qualified into ns.
func qualify(name, ns string) string {
	if strings.HasPrefix(name, "::") {
		return name
	}
	if ns == "::" {
		return "::" + name
	}
	return ns + "::" + name
}
