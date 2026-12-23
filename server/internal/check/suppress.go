package check

import (
	"strings"

	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// A suppression is a comment line `# tcl-lsp: ignore <check-id>` directly above
// a command (tcl.Command.Comments). Suppressions may be stacked, one Check
// each, with only suppressions between them and the command. One silences its
// Check's findings on that command and on the commands of the [scripts]
// substituted into its words, which are part of the command wherever they
// break lines. A body the command runs, there or in one of those scripts, is a
// script of its own, whose commands take their own suppressions. There is no
// ignore-everything form, and an id no Check has silences nothing.

// suppressedID returns the Check id comment, a comment token's text, names, or
// "" when comment is no suppression: `#`, `tcl-lsp:`, `ignore` and the id, each
// part separated from the next by spaces or tabs, and then only spaces, tabs or
// the carriage return of a CRLF line. An id holds no backslash, so a comment
// continued onto the next line names none.
func suppressedID(comment string) string {
	rest, ok := strings.CutPrefix(comment, "#")
	for _, part := range []string{"tcl-lsp:", "ignore", ""} {
		if !ok {
			return ""
		}
		rest, ok = cutSpaced(rest, part)
	}
	if !ok {
		return "" // `ignoreX` names no id
	}
	id := strings.TrimRight(rest, " \t\r")
	if id == "" || strings.ContainsAny(id, " \t\r\n\\") {
		return ""
	}
	return id
}

// cutSpaced returns s after one or more spaces or tabs and then part.
func cutSpaced(s, part string) (string, bool) {
	t := strings.TrimLeft(s, " \t")
	if len(t) == len(s) {
		return "", false
	}
	return strings.CutPrefix(t, part)
}

// enclosing is a command the visit is inside (tcl.Visit.Enter).
type enclosing struct {
	ids   []string       // inside its [scripts]: the Checks its suppressions name
	saved map[string]int // inside a body: the enclosing counts, restored on Leave
	body  bool           // the visit is inside one of its bodies, not its [scripts]
}

// Enter records that the visit goes inside c. Inside its [scripts] (subst),
// c's suppressions hold too; a body is a script of its own, where none of the
// enclosing ones do. It is a tcl.Visit's Enter.
func (col *Collector) Enter(c tcl.Command, base int, subst bool) {
	if !subst {
		col.enclosing = append(col.enclosing, enclosing{saved: col.active, body: true})
		col.active = nil
		return
	}
	var ids []string
	col.suppressions(c, base, func(id string) bool {
		if col.active == nil {
			col.active = map[string]int{}
		}
		col.active[id]++
		ids = append(ids, id)
		return false
	})
	col.enclosing = append(col.enclosing, enclosing{ids: ids})
}

// Leave ends the latest Enter. It is a tcl.Visit's Leave.
func (col *Collector) Leave() {
	e := col.enclosing[len(col.enclosing)-1]
	col.enclosing = col.enclosing[:len(col.enclosing)-1]
	if e.body {
		col.active = e.saved
		return
	}
	for _, id := range e.ids {
		col.active[id]--
	}
}

// ignores reports whether a suppression above c, whose word offsets are
// relative to base, or above a command whose [scripts] hold c in the same
// script, names id.
func (col *Collector) ignores(c tcl.Command, base int, id string) bool {
	return col.active[id] > 0 || col.suppressions(c, base, func(got string) bool { return got == id })
}

// suppressions calls yield with the id of each suppression stacked directly
// above c, whose word offsets are relative to base, nearest first, until yield
// returns true, and reports whether it did. The stack ends at the first
// comment line that is no suppression, or that does not apply to c
// (CommentApplies).
func (col *Collector) suppressions(c tcl.Command, base int, yield func(id string) bool) bool {
	for k := len(c.Comments) - 1; k >= 0; k-- {
		cm := c.Comments[k]
		if cm.Kind != tcl.KindComment {
			continue // a newline between two comment lines
		}
		id := suppressedID(cm.Text)
		if id == "" || col.CommentApplies != nil && !col.CommentApplies(base+cm.Start, base+c.Words[0].Start) {
			return false
		}
		if yield(id) {
			return true
		}
	}
	return false
}

// owner returns the command of cmds, whose word offsets are relative to base,
// that holds offset off: a script Check's finding belongs to the command it
// starts in.
func owner(cmds []tcl.Command, base, off int) (tcl.Command, bool) {
	for _, c := range cmds {
		if start, end := commandSpan(c, base); start <= off && off < end {
			return c, true
		}
	}
	return tcl.Command{}, false
}
