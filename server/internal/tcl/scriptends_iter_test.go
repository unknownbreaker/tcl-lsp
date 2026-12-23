package tcl

import (
	"math/rand"
	"strings"
	"testing"
)

// The span and script-end readers walk nested spans on an explicit stack (#154).
// These tests hold them to the recursive readers they replaced, kept here as
// the oracle: the same answers on every input, with and without a memo, and
// whatever order the memo is filled in.

func refScriptClose(s string, i int) (int, bool) {
	atWord, atCmd := true, true
	for i < len(s) {
		c := s[i]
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
			return i, true
		case c == '[':
			j, ok := refScriptClose(s, i+1)
			if !ok {
				return 0, false
			}
			i = j + 1
			continue
		case c == '{' && wasWord && isExpandPrefix(s, i):
			i += 3
			atWord = true
			continue
		case c == '{' && wasWord:
			j, ok := refBrace(s, i)
			if !ok {
				return 0, false
			}
			i = j
			continue
		case c == '"' && wasWord:
			j, ok := refQuoteClose(s, i+1)
			if !ok {
				return 0, false
			}
			i = j + 1
			continue
		case c == '$':
			j, ok := refVarEnd(s, i)
			if !ok {
				return 0, false
			}
			i = j
			continue
		}
		i++
	}
	return 0, false
}

func refQuoteClose(s string, i int) (int, bool) {
	for i < len(s) {
		switch s[i] {
		case '\\':
			i += 2
		case '"':
			return i, true
		case '[':
			j, ok := refScriptClose(s, i+1)
			if !ok {
				return 0, false
			}
			i = j + 1
		case '$':
			j, ok := refVarEnd(s, i)
			if !ok {
				return 0, false
			}
			i = j
		default:
			i++
		}
	}
	return 0, false
}

func refVarEnd(s string, i int) (int, bool) {
	j := i + 1
	if j < len(s) && s[j] == '{' {
		for k := j + 1; k < len(s); k++ {
			switch s[k] {
			case '}':
				return k + 1, true
			case '{', '\\':
				return 0, false
			}
		}
		return 0, false
	}
	j = nameEnd(s, j)
	if j >= len(s) || s[j] != '(' {
		return max(j, i+1), true
	}
	for j++; j < len(s); {
		switch s[j] {
		case '\\':
			j += 2
		case ')':
			return j + 1, true
		case '[':
			k, ok := refScriptClose(s, j+1)
			if !ok {
				return 0, false
			}
			j = k + 1
		case '$':
			k, ok := refVarEnd(s, j)
			if !ok {
				return 0, false
			}
			j = k
		default:
			j++
		}
	}
	return 0, false
}

func refDepth(s string, i int) (net, low, end int, closed bool) {
	for j := i + 1; j < len(s); {
		switch c := s[j]; {
		case c == '\\' && j+1 < len(s):
			j += 2
		case c == '[':
			n, l, e, ok := refDepth(s, j)
			if !ok {
				return 0, 0, len(s), false
			}
			low = min(low, net+l)
			net += n
			j = e
		case c == ']':
			return net, low, j + 1, true
		case c == '{':
			net++
			j++
		case c == '}':
			net--
			low = min(low, net)
			j++
		default:
			j++
		}
	}
	return 0, 0, len(s), false
}

func refBrace(s string, i int) (int, bool) {
	for j := i + 1; j < len(s); {
		switch c := s[j]; {
		case c == '\\' && j+1 < len(s):
			j += 2
		case c == '{':
			e, ok := refBrace(s, j)
			if !ok {
				return len(s), false
			}
			j = e
		case c == '}':
			return j + 1, true
		default:
			j++
		}
	}
	return len(s), false
}

// checkSpanReaders compares every reader at every offset of s against the
// oracle, reading through m (nil for no memo).
func checkSpanReaders(t *testing.T, m *scriptEnds, s string, order []int) {
	t.Helper()
	for _, i := range order {
		want, wantOK := refScriptClose(s, i)
		if got, ok := m.scriptClose(s, i); ok != wantOK || (ok && got != want) {
			t.Fatalf("scriptClose(%q, %d) = %d, %v, want %d, %v", s, i, got, ok, want, wantOK)
		}
		if s[i] == '[' {
			n, l, end, closed := refDepth(s, i)
			e, gotEnd, gotClosed := m.depthScan(s, i)
			if gotEnd != end || gotClosed != closed || (closed && (e.braceNet != n || e.braceLow != l)) {
				t.Fatalf("depthScan(%q, %d) = %+v, %d, %v, want net %d low %d, %d, %v", s, i, e, gotEnd, gotClosed, n, l, end, closed)
			}
		}
		if s[i] == '{' {
			end, closed := refBrace(s, i)
			if gotEnd, gotClosed := m.braceSpan(s, i); gotEnd != end || gotClosed != closed {
				t.Fatalf("braceSpan(%q, %d) = %d, %v, want %d, %v", s, i, gotEnd, gotClosed, end, closed)
			}
		}
	}
}

func TestSpanReadersMatchRecursiveOracle(t *testing.T) {
	r := rand.New(rand.NewSource(154))
	for n := 0; n < 50000; n++ {
		full := randSpanText(r, r.Intn(24))
		if full == "" {
			continue
		}
		// A prefix shares the full text's memory, as the memo's callers do.
		s := full[:r.Intn(len(full))+1]
		order := r.Perm(len(s))
		checkSpanReaders(t, nil, s, order)
		m := &scriptEnds{}
		checkSpanReaders(t, m, s, order)
		checkSpanReaders(t, m, full, r.Perm(len(full)))
		checkSpanReaders(t, m, s, order)
	}
}

// TestSpanReadersRememberEveryOpenFrame pins what keeps unclosed nesting linear:
// when a span or script has no end, the reader remembers that for every span or
// script around it too, so a later read from any of them answers at once. With
// only the outermost remembered, `[[[...[]` re-reads the rest from each `[`.
func TestSpanReadersRememberEveryOpenFrame(t *testing.T) {
	const n = 40 // past the stack's array, so the heap part is covered too
	cases := []struct {
		name string
		src  string
		read func(m *scriptEnds, s string)
		memo func(m *scriptEnds) int
		want int
	}{
		{"depthScan", strings.Repeat("[", n), func(m *scriptEnds, s string) { m.depthScan(s, 0) }, func(m *scriptEnds) int { return len(m.depths) }, n},
		{"braceSpan", strings.Repeat("{", n), func(m *scriptEnds, s string) { m.braceSpan(s, 0) }, func(m *scriptEnds) int { return len(m.braces) }, n},
		// The interior after the last `[` is empty, and the memo skips an empty text.
		{"scriptClose", strings.Repeat("[", n), func(m *scriptEnds, s string) { m.scriptClose(s, 1) }, func(m *scriptEnds) int { return len(m.ends) }, n - 1},
		{"scriptClose through words and indexes", strings.Repeat(`[x "$a([`, n), func(m *scriptEnds, s string) { m.scriptClose(s, 1) }, func(m *scriptEnds) int { return len(m.ends) }, 2*n - 1},
	}
	for _, c := range cases {
		m := &scriptEnds{}
		c.read(m, c.src)
		if got := c.memo(m); got != c.want {
			t.Errorf("%s: remembered %d open spans, want %d", c.name, got, c.want)
		}
	}
}
