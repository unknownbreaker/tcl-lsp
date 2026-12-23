package check

import (
	"strings"

	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// A suppression is a comment line `# tcl-lsp: ignore <check-id>` directly above
// a command (tcl.Command.Comments). It silences that one Check's findings on
// that command, and on the commands of the [scripts] substituted into its
// words, which share its line. A body the command runs, there or in one of
// those scripts, is a script of its own, whose commands take their own
// suppressions. There is no ignore-everything
// form, one comment names one Check, and an id no Check has silences nothing.

// suppressedID returns the Check id comment names, or "" when comment is no
// suppression: `#`, `tcl-lsp:`, `ignore` and the id, each part separated from
// the next by spaces or tabs, and then only spaces, tabs or the carriage
// return of a CRLF line.
func suppressedID(comment string) string {
	rest, ok := strings.CutPrefix(comment, "#")
	for _, part := range []string{"tcl-lsp:", "ignore"} {
		if rest, ok = cutSpaced(rest, part); !ok {
			return ""
		}
	}
	id := strings.TrimLeft(rest, " \t")
	if len(id) == len(rest) {
		return "" // `ignoreX` names no id
	}
	id = strings.TrimRight(id, " \t\r")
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

// scope is a command the visit is inside (tcl.Visit.Enter).
type scope struct {
	ids   []string       // the Checks the command's suppressions name, inside its [scripts]
	saved map[string]int // inside a body: the enclosing counts, restored on Leave
	body  bool
}

// Enter records that the visit goes inside c. Inside its [scripts] (subst),
// c's suppressions hold too; a body is a script of its own, where none of the
// enclosing ones do. It is a tcl.Visit's Enter.
func (col *Collector) Enter(c tcl.Command, base int, subst bool) {
	if !subst {
		col.scopes = append(col.scopes, scope{saved: col.active, body: true})
		col.active = nil
		return
	}
	var ids []string
	for _, cm := range c.Comments {
		if id := col.suppression(c, base, cm); id != "" {
			if col.active == nil {
				col.active = map[string]int{}
			}
			col.active[id]++
			ids = append(ids, id)
		}
	}
	col.scopes = append(col.scopes, scope{ids: ids})
}

// Leave ends the latest Enter. It is a tcl.Visit's Leave.
func (col *Collector) Leave() {
	sc := col.scopes[len(col.scopes)-1]
	col.scopes = col.scopes[:len(col.scopes)-1]
	if sc.body {
		col.active = sc.saved
		return
	}
	for _, id := range sc.ids {
		col.active[id]--
	}
}

// ignores reports whether a suppression above c, whose word offsets are
// relative to base, or above a command whose [scripts] hold c in the same
// script, names id.
func (col *Collector) ignores(c tcl.Command, base int, id string) bool {
	if col.active[id] > 0 {
		return true
	}
	for _, cm := range c.Comments {
		if col.suppression(c, base, cm) == id {
			return true
		}
	}
	return false
}

// suppression returns the Check id cm, a token of c.Comments, names, or "" when
// it is no suppression or does not apply to c (CommentApplies).
func (col *Collector) suppression(c tcl.Command, base int, cm tcl.Token) string {
	if cm.Kind != tcl.KindComment {
		return ""
	}
	id := suppressedID(cm.Text)
	if id == "" || col.CommentApplies != nil && !col.CommentApplies(base+cm.Start, base+c.Words[0].Start) {
		return ""
	}
	return id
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
