package tcl

import "strings"

// Where a command substitution ends. Tcl reads a [script]'s interior as a script:
// a `]` closes it only where a word or command could go on, so one inside braces
// or quotes that open a word (after a `{*}` too), in a comment, or in a `$name(`
// index does not. The depth count in skipBracketSpan ignores all of that. The
// scanner and the command-word substitution walk use scriptClose; only where it
// fails does the scanner fall back to a trusted depth-count span, and the walk
// then stays silent about what the script binds. scriptends.go remembers the
// ends found, so nested scripts are read once.

// scriptClose returns the offset of the `]` that closes the command substitution
// whose interior starts at i, read as Tcl 8.6 and 9.0 read it. ok is false when
// none closes it (Tcl reports "missing close-bracket") or the two versions may
// disagree: a `${name}` holding `{` or `\`, which 9.0 nests and 8.6 does not.
// An index holding `"` is read as 8.6 reads it; 9.0 rejects it.
func scriptClose(s string, i int) (end int, ok bool) {
	var m *scriptEnds
	return m.scriptClose(s, i)
}

// scriptClose is scriptClose, remembering each end it finds in m (scriptends.go).
func (m *scriptEnds) scriptClose(s string, i int) (end int, ok bool) {
	if end, found, hit := m.lookup(s, i); hit {
		return end, found
	}
	return m.scanScriptClose(s, i)
}

// readKind is what scanScriptClose is reading: a [script], a quoted word, or an
// array index.
type readKind int

const (
	readScript readKind = iota
	readQuote
	readIndex
)

// closeFrame is one script, quoted word or index scanScriptClose is reading. at
// is a script's interior start, which keys its end in the memo; a quoted word or
// index has no memo entry, and leaves it 0.
type closeFrame struct {
	kind readKind
	at   int
}

// scanScriptClose is scriptClose without the lookup for the script at i. The
// scripts, quoted words and `$name(` indexes nested in it wait on a stack, not
// in nested calls, so a million unclosed `[` cost no more Go stack than one
// (#154). Each script's end is remembered as it is found; when one has none, no
// script around it does either.
func (m *scriptEnds) scanScriptClose(s string, i int) (end int, ok bool) {
	var buf [spanStackBuf]closeFrame
	stack := append(buf[:0], closeFrame{readScript, i})
	fail := func() (int, bool) {
		for _, f := range stack {
			if f.kind == readScript {
				m.store(s, f.at, 0, false)
			}
		}
		return 0, false
	}
	// Whether the innermost script is at a word start and at a command start. A
	// script reads on with both false after anything nested in it closes.
	atWord, atCmd := true, true
	for i < len(s) {
		c := s[i]
		switch kind := stack[len(stack)-1].kind; {
		case c == '[':
			// Every kind opens a script here.
			if end, found, hit := m.lookup(s, i+1); hit {
				if !found {
					return fail()
				}
				i, atWord, atCmd = end+1, false, false
				continue
			}
			stack = append(stack, closeFrame{readScript, i + 1})
			i, atWord, atCmd = i+1, true, true
			continue
		case c == '$':
			// Every kind reads a variable here; an index opens a frame.
			next, index, ok := varHead(s, i)
			if !ok {
				return fail()
			}
			if index {
				stack = append(stack, closeFrame{readIndex, 0})
			}
			i, atWord, atCmd = next, false, false
			continue
		case kind == readQuote, kind == readIndex:
			switch {
			case c == '\\':
				i += 2
				continue
			case kind == readQuote && c == '"', kind == readIndex && c == ')':
				stack = stack[:len(stack)-1]
				i, atWord, atCmd = i+1, false, false
				continue
			}
			i++
			continue
		}
		wasWord, wasCmd := atWord, atCmd
		atWord, atCmd = false, false
		switch {
		case c == '\\':
			if i+1 < len(s) && s[i+1] == '\n' {
				atWord, atCmd = true, wasCmd
			}
			i += 2
			continue
		case c == ';' || c == '\n':
			atWord, atCmd = true, true
		case isListSpace(c):
			atWord, atCmd = true, wasCmd
		case c == '#' && wasCmd:
			i = commentEnd(s, i)
			atWord, atCmd = true, true
			continue
		case c == ']':
			at := stack[len(stack)-1].at
			m.store(s, at, i, true)
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return i, true
			}
			i++
			continue
		case c == '{' && wasWord && isExpandPrefix(s, i):
			i += 3 // {*}: the next byte starts the word
			atWord = true
			continue
		case c == '{' && wasWord:
			j, ok := m.braceSpan(s, i)
			if !ok {
				return fail()
			}
			i = j
			continue
		case c == '"' && wasWord:
			stack = append(stack, closeFrame{readQuote, 0})
			i++
			continue
		}
		i++
	}
	return fail()
}

// isExpandPrefix reports whether the `{` at i, at a word start, opens a `{*}`
// expansion prefix: Tcl reads `{*}` so only when a byte that can start a word
// follows. Before a space, separator, `]` or the end, it is the literal word `*`.
func isExpandPrefix(s string, i int) bool {
	if !strings.HasPrefix(s[i:], "{*}") || i+3 >= len(s) {
		return false
	}
	switch c := s[i+3]; {
	case isListSpace(c), c == ';', c == ']':
		return false
	case c == '\\':
		return i+4 >= len(s) || s[i+4] != '\n'
	}
	return true
}

// commentEnd returns the offset of the newline that ends the comment at i, or
// len(s). A backslash-newline continues it.
func commentEnd(s string, i int) int {
	for i < len(s) && s[i] != '\n' {
		if s[i] == '\\' {
			i++
		}
		i++
	}
	return min(i, len(s))
}

// varHead reads the variable substitution at the `$` at i. next is the offset
// just past it, or i+1 when the `$` is literal; when index, the substitution is
// a `$name(` whose index runs from next to its `)`, which the caller reads: only
// `\`, `$` and `[` mean anything in it, so it hides a `]` or `"`. ok is false
// for a `${name}` that does not close, or holds `{` or `\` (8.6 and 9.0 differ).
func varHead(s string, i int) (next int, index, ok bool) {
	j := i + 1
	if j < len(s) && s[j] == '{' {
		for k := j + 1; k < len(s); k++ {
			switch s[k] {
			case '}':
				return k + 1, false, true
			case '{', '\\':
				return 0, false, false
			}
		}
		return 0, false, false
	}
	j = nameEnd(s, j)
	if j >= len(s) || s[j] != '(' {
		return max(j, i+1), false, true
	}
	return j + 1, true, true
}

// nameEnd returns the offset just past the variable name that starts at i:
// letters, digits, `_` and runs of two or more `:`. A lone `:` ends it, so
// `$a:(` is `$a` and the text `:(`.
func nameEnd(s string, i int) int {
	for i < len(s) {
		if isNameByte(s[i]) {
			i++
		} else if s[i] == ':' && i+1 < len(s) && s[i+1] == ':' {
			for i < len(s) && s[i] == ':' {
				i++
			}
		} else {
			break
		}
	}
	return i
}
