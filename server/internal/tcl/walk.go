package tcl

import (
	"slices"
	"strings"
)

// This file is the single traversal that every per-file analysis shares. The
// four File* entry points (FileDefs, FileRefs, FileNamespaces, FileClasses) used
// to each Parse the source and walk it independently -- four full token-tree
// walks per file (and four per nested braced body). They all descend the *same*
// bodies via childBodies (bodies.go) and differ only in what they collect per
// command, so they are unified here: one parse, one walk, collectors toggled.
// FileAll runs them all at once for the workspace index; the individual File*
// functions enable a single collector for request-time callers.

// FileIndex bundles every per-file analysis the workspace index needs, produced
// by a single parse + traversal. Each field equals the result of the matching
// File* function.
type FileIndex struct {
	Defs       []Definition
	Refs       []ContextRef
	Namespaces map[string]*NamespaceInfo
	Classes    map[string][]string
	// Joined and MaybeClasses hold the definitions and inherit edges written in a
	// multi-word eval's or uplevel's braced word, which Tcl may never run (Definition.Joined).
	// Defs and Classes leave them out.
	Joined       []Definition
	MaybeClasses map[string][]string
	// MaybeCommands names the commands a proc or class defined in an
	// `itcl::body` with a fallback class key may create (fallbackNestedNames).
	MaybeCommands []string
	// Created holds the last name segments of the commands the file may create,
	// redefine or rename away (createdNames), in any body, run or not.
	Created []string
}

// collectors holds the optional output sinks for a walkAll traversal. A nil sink
// (nil pointer / nil map) disables that collector.
type collectors struct {
	defs    *[]Definition             // proc/var/class/method/ivar definitions
	refs    *[]ContextRef             // contextual references
	ns      map[string]*NamespaceInfo // namespace declarations (non-nil to collect)
	classes map[string][]string       // class inherit edges (non-nil to collect)
	// maybeClasses takes the inherit edges in a multi-word eval's or uplevel's braced word.
	maybeClasses map[string][]string
	maybe        *[]string // commands a fallback body may define
	// visit receives every command certain to run as Tcl (visit.go). It is nil
	// in a body that may be data or deferred code, and in every body below one.
	// assumes lists the builtins whose bodies the walk trusted to reach here.
	visit   *Visit
	assumes []string
	// loop says a break or continue in these commands ends a loop (scriptLoop).
	loop bool
	// created collects the tails of the command names commands may create
	// (createdNames), in every body, run or not.
	created *[]string
	// joined says the commands are inside a multi-word eval's or uplevel's braced word
	// (joinsWords). joinedScope is the scope an eval's word runs in, or noScope in an
	// uplevel's, which may run in another frame.
	joined      bool
	joinedScope int
	// nsUnsure says the commands may run in either of two namespaces: they are in
	// the words of an eval or uplevel that spell a proc of another namespace
	// (spelledProc), so only an absolute name has a certain meaning, and a proc's $x.
	nsUnsure bool
	// joinedIn lists, by offset, the namespaces each joined word was read in so far
	// (firstJoinedIn). A word's first reading, for its calls, always comes first. It is
	// made at the outermost joined command, and only when declarations are collected.
	joinedIn map[int][]string
	// ends serves the whole walk, so script ends found while parsing a body are
	// not found again for its references (scriptends.go). nil remembers nothing.
	ends *scriptEnds
}

// noScope is no proc's scope (a scope is an offset in the source).
const noScope = -1

// walkFile walks the whole of src with the collectors in c, giving the walk one
// memo of script ends (scriptends.go). It is the entry point of every File*.
func walkFile(src string, c collectors) {
	c.ends = &scriptEnds{}
	walkAll(parseWith(src, c.ends), 0, "::", FrameNamespace, 0, "", false, false, c)
}

// walkAll visits every command in cmds once, runs each enabled collector, and
// recurses into the command's script bodies via the shared childBodies so all
// collectors descend exactly the same bodies and cannot drift. base offsets a
// re-parsed braced body's defs/refs back to absolute source coordinates.
// wrapped says the commands are inside a custom command's body in this proc frame
// (see bodyScope.Wrapped); bodies that keep the frame inherit it, and so does the
// body of an unqualified proc a wrapper defines in a class-namespace frame. classNS says the
// commands are looked up from class's namespace (see bodyScope.InClassNS).
func walkAll(cmds []Command, base int, ns string, frame FrameKind, scope int, class string, wrapped, inClassNS bool, c collectors) {
	var refs []Reference
	// An unterminated last word means Tcl rejects the last command, so neither
	// it nor anything in it runs. Found once, for the visitor's two uses.
	lastOpen := false
	if c.visit != nil && len(cmds) > 0 {
		lw := cmds[len(cmds)-1].Words
		lastOpen = !wordComplete(lw[len(lw)-1])
		if c.visit.Script != nil && frame != FrameClass {
			visitScript(cmds, base, lastOpen, c)
		}
	}
	for i, cmd := range cmds {
		w := cmd.Words
		bodies := childBodies(cmd, base, ns, frame, scope, class)

		if c.defs != nil {
			emitDefs(cmd, base, ns, frame, scope, class, wrapped, inClassNS, c.defs)
			// A proc's parameters are local definitions; emit them alongside the
			// proc itself, as the former recurseDefBodies did before recursing.
			if isCmd(w, "proc") && len(w) >= 4 && w[len(w)-1].Kind == WordBraced {
				_, bodyBase := bracedInner(w[len(w)-1], base)
				emitProcParams(w[2], base, ns, bodyBase, class, c.defs)
			} else if _, args, body, ok := decoratedProcDef(w); ok {
				_, bodyBase := bracedInner(body, base)
				emitProcParams(args, base, ns, bodyBase, class, c.defs)
			} else if args, ok := methodArgs(w, frame); ok && len(bodies) > 0 {
				// Parameters belong to the main body, which is listed first.
				emitProcParams(args, base, ns, bodies[0].Base, bodies[0].Class, c.defs)
			}
		}

		if c.maybe != nil {
			*c.maybe = append(*c.maybe, fallbackNestedNames(cmd, frame, class, wrapped, inClassNS)...)
		}

		if c.refs != nil {
			refs = refs[:0]
			commandRefs(cmd, base, c.ends, &refs)
			for _, r := range refs {
				local := r.Kind == RefVariable && frame == FrameProc && !strings.Contains(r.Name, "::")
				if c.nsUnsure && !local && !strings.HasPrefix(r.Name, "::") {
					continue
				}
				*c.refs = append(*c.refs, ContextRef{Ref: r, Namespace: ns, Frame: frame, Scope: scope, Class: class, Wrapped: wrapped, InClassNS: inClassNS,
					JoinedLocal: c.joined && frame == FrameProc && scope != c.joinedScope})
			}
		}

		if c.ns != nil {
			recordNSDecl(cmd, ns, c.joined, c.ns)
		}

		if c.created != nil {
			collectCreated(cmd, base, ns, c.ends, c.created)
		}

		bc := c
		if c.visit != nil {
			bc.visit, bc.assumes = visitCommand(cmd, base, lastOpen && i == len(cmds)-1, ns, frame, scope, class, wrapped, inClassNS, c)
		}

		if c.classes != nil && frame == FrameClass && class != "" {
			recordInherit(cmd, class, c.classes)
		}

		// An itcl::class body's class is the name its definition takes. When that
		// is not certain (a wrapper's body in a method), its body is wrapped and
		// keyed by unknownClassKey, so no name lookup or `inherit` reaches it.
		if isItclClassCmd(w) && len(bodies) > 0 {
			name, ok := nestedDefName(w[1].Text, ns, frame, class, wrapped, inClassNS)
			for i := range bodies {
				if bodies[i].Frame != FrameClass {
					continue
				}
				if ok {
					bodies[i].Class = name
				} else {
					bodies[i].Class = unknownClassKey(bodies[i].Class, bodies[i].Base)
					bodies[i].Wrapped = true
				}
			}
		}

		// A multi-word eval or uplevel joins its words into one script, so a
		// command in one of its braced words may be argument text (`eval list {proc h
		// {} {}}` runs `list proc h {} {}`) or may run (`eval {set y 1;} {proc h {}
		// {}}`). Nothing in the word is certain (#151): no local is kept, and the other
		// definitions, inherit edges and namespace declarations are recorded apart
		// from the certain ones, so that a lookup reaching one stops there and answers
		// nothing instead of going on to another command, class or variable.
		joinedFrom, joins := -1, joinsWords(w)
		// The words run in the namespace around the command, a class's in its members,
		// or in that of a proc they spell. spelledIn lists what the latter may be.
		aroundNS := ns
		inClass := inClassNS && class != ""
		if inClass {
			aroundNS = class
		}
		var spelledIn []string
		if joins {
			if c.joinedIn == nil && c.declares() {
				c.joinedIn = map[int][]string{}
				bc.joinedIn = c.joinedIn
			}
			if isCmd(w, "uplevel") {
				bc.joinedScope = noScope
			} else if !c.joined {
				bc.joinedScope = scope
			}
			bc.joined = true
			bc.classes = c.maybeClasses
			if c.defs != nil {
				joinedFrom = len(*c.defs)
			}
			if name, _, _, ok := spelledProc(w); ok {
				if strings.Contains(name.Text, "::") {
					spelledIn = []string{procBodyNS(name.Text, ns)}
					bc.nsUnsure = c.nsUnsure || spelledIn[0] != aroundNS
				} else if inClass {
					spelledIn = classNamespaces(class)
				}
			}
		} else if namesAbsoluteScope(w) {
			bc.nsUnsure = false
		}
		for _, b := range bodies {
			if joins && !c.firstJoinedIn(b.Base, aroundNS, inClass) {
				continue
			}
			// A body keeping the frame inherits wrapped. So does an unqualified proc
			// defined in a wrapper's body in a class-namespace frame: Tcl creates it
			// wherever the wrapper runs it, so its body's namespace is not known
			// either. A wrapped class body (only an itcl::class a wrapper defines in
			// a method) passes it to every member body: its namespace is unknown.
			inherit := wrapped && ((b.Frame == frame && b.Scope == scope) ||
				(inClassNS && b.Frame == FrameProc && b.InClassNS == classNSInherit) ||
				frame == FrameClass)
			bodyInClassNS := inClassNS
			if b.InClassNS != classNSInherit {
				bodyInClassNS = b.InClassNS == classNSOn
			}
			entered := bc.visit != nil && bc.visit.Enter != nil
			if bc.visit != nil {
				bc.loop = scriptLoop(cmd, base, b, c.loop)
			}
			if entered {
				bc.visit.Enter(cmd, base, false)
			}
			walkAll(parseWith(b.Inner, c.ends), b.Base, b.NS, b.Frame, b.Scope, b.Class, b.Wrapped || inherit, bodyInClassNS, bc)
			if entered {
				bc.visit.Leave()
			}
		}
		// The words may run as the spelled proc's body too, in its namespace.
		// In a class member that differs from the reading above, which cannot name what
		// a wrapper's body there declares, even when the namespace is the same.
		if c.declares() {
			for _, in := range spelledIn {
				for _, b := range bodies {
					if c.firstJoinedIn(b.Base, in, false) {
						walkAll(parseWith(b.Inner, c.ends), b.Base, in, FrameProc, b.Base, "", false, false, bc.declarationsOnly())
					}
				}
			}
		}
		if joinedFrom >= 0 {
			*c.defs = append((*c.defs)[:joinedFrom], markJoined((*c.defs)[joinedFrom:])...)
		}
	}
}

// declares reports whether c collects declarations: definitions, inherit edges,
// namespace declarations or the commands a fallback body may define.
func (c collectors) declares() bool {
	return c.defs != nil || c.ns != nil || c.classes != nil || c.maybe != nil
}

// declarationsOnly returns the collectors for reading a joined word again in another
// namespace. The first reading collects its calls.
func (c collectors) declarationsOnly() collectors {
	return collectors{defs: c.defs, ns: c.ns, classes: c.classes, maybeClasses: c.maybeClasses,
		maybe: c.maybe, joined: true, joinedIn: c.joinedIn, ends: c.ends}
}

// namesAbsoluteScope reports whether w is a namespace eval or proc whose name is
// absolute, so its body's namespace is certain wherever w runs.
func namesAbsoluteScope(w []Word) bool {
	if isCmd(w, "namespace") {
		return len(w) >= 4 && w[1].Text == "eval" && strings.HasPrefix(w[2].Text, "::")
	}
	if isCmd(w, "proc") {
		return len(w) >= 4 && strings.HasPrefix(w[1].Text, "::")
	}
	name, _, _, ok := decoratedProcDef(w)
	return ok && strings.HasPrefix(name.Text, "::")
}

// classNamespaces returns the namespaces that may be class's: both of a fallback key's
// (classRefKey), and none when it is unknown (unknownClassKey).
func classNamespaces(class string) []string {
	if local, global, ok := FallbackClass(class); ok {
		return []string{local, global}
	}
	if IsUnknownClass(class) {
		return nil
	}
	return []string{class}
}

// maxJoinedNamespaces bounds the namespaces one joined word is read in, since each
// spelled proc around it with a relative name of its own doubles them. A definition is
// missed only when that many combine: four such procs deep.
const maxJoinedNamespaces = 8

// firstJoinedIn notes that the joined word at offset base is read in ns, as a class
// member's when inClass is set, and reports whether to read it: always when no declarations are collected (joinedIn is nil),
// else when that is new and within maxJoinedNamespaces.
func (c collectors) firstJoinedIn(base int, ns string, inClass bool) bool {
	if c.joinedIn == nil {
		return true
	}
	if inClass {
		ns = "class " + ns // no namespace is spelled so
	}
	seen := c.joinedIn[base]
	if len(seen) >= maxJoinedNamespaces || slices.Contains(seen, ns) {
		return false
	}
	c.joinedIn[base] = append(seen, ns)
	return true
}

// markJoined returns the definitions of a multi-word eval's or uplevel's braced word marked
// Joined, without its locals.
func markJoined(defs []Definition) []Definition {
	var kept []Definition
	for _, d := range defs {
		if d.Kind == DefLocal || d.Kind == DefGlobalLink {
			continue
		}
		d.Joined = true
		kept = append(kept, d)
	}
	return kept
}

// splitJoined parts defs into the certain ones and the Joined ones, in order.
func splitJoined(defs []Definition) (certain, joined []Definition) {
	if !slices.ContainsFunc(defs, func(d Definition) bool { return d.Joined }) {
		return defs, nil
	}
	for _, d := range defs {
		if d.Joined {
			joined = append(joined, d)
		} else {
			certain = append(certain, d)
		}
	}
	return certain, joined
}

// FileAll parses src once and returns every per-file analysis together. It is
// the workspace index's entry point (see index.IndexFile); request-time callers
// that need only one analysis use the individual File* functions.
func FileAll(src string) FileIndex {
	return FileAllVisit(src, nil)
}
