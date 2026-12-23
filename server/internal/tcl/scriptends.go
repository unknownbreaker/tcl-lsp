package tcl

import "unsafe"

// Script ends found once. Finding where a [script] ends reads every script nested
// in it, and each nested script is then parsed and walked in turn, which finds
// the ends inside it again: n levels of `[list a [list a ...]]` cost n² (#84).
// A scriptEnds remembers each end it finds, so a walk that threads one through
// the scanner and the substitution walk reads each byte a bounded number of times.
//
// An end is keyed by the address of the script's first interior byte, and a span
// (below) by the address of its opening `[` or `{`, not by an offset, so it can never answer for different text: Go strings are immutable,
// and the entry keeps the string it was found in alive, so that memory is not
// reused while the memo lives. A memo serves one walk on one goroutine and is
// dropped with it. A nil *scriptEnds remembers nothing; a zero one is ready.
//
// scriptClose(s, i) depends only on the bytes from i to the end of s, and a
// shorter s can only fail sooner: an end found at e answers any s that holds
// the byte at e, and is "none" for one that stops before it. A failure answers
// any s that stops no later than the one that failed.
type scriptEnds struct {
	ends   map[uintptr]scriptEnd
	depths map[uintptr]spanEnd // [script] spans by depth count, by their `[`
	braces map[uintptr]spanEnd // {braced} spans, by their `{`
}

type scriptEnd struct {
	keep  string  // the text the end was found in, held so its memory stays put
	at    uintptr // address of the closing `]`, or of the end of keep on failure
	found bool
}

// addr returns the address of s[i]; i < len(s).
func addr(s string, i int) uintptr {
	return uintptr(unsafe.Pointer(unsafe.StringData(s))) + uintptr(i)
}

// lookup returns the remembered answer for scriptClose(s, i), and false when
// there is none that applies.
func (m *scriptEnds) lookup(s string, i int) (end int, found, hit bool) {
	if m == nil || i >= len(s) {
		return 0, false, false
	}
	e, ok := m.ends[addr(s, i)]
	if !ok {
		return 0, false, false
	}
	start := addr(s, 0)
	limit := start + uintptr(len(s))
	switch {
	case e.found && e.at < limit:
		return int(e.at - start), true, true
	case e.found:
		return 0, false, true // s stops before the `]` that closes it
	case limit <= e.at:
		return 0, false, true // a longer text already failed
	}
	return 0, false, false
}

// store remembers the answer scriptClose(s, i) returned.
func (m *scriptEnds) store(s string, i, end int, found bool) {
	if m == nil || i >= len(s) {
		return
	}
	if m.ends == nil {
		m.ends = map[uintptr]scriptEnd{}
	}
	e := scriptEnd{keep: s, found: found}
	if found {
		e.at = addr(s, end)
	} else {
		e.at = addr(s, 0) + uintptr(len(s))
	}
	m.ends[addr(s, i)] = e
}

// Spans found once. The depth count of a [script] in an expression
// (skipBracketSpan), the trust check over that span (bracesHideBrackets) and a
// braced word's span (skipBraceSpan) each read the whole span, and so the spans
// nested in it, at every level: n levels of `[expr {1+[expr {1+ ...}]}]` cost n²
// (#95). Each is remembered by the address of its opening byte, as script ends
// are, and each jumps over the spans nested in it through the memo, so every
// span is read once per walk.
//
// A span's end depends only on the bytes from its opening to its closing byte,
// and its trust only on the bytes between them, so a span that closed answers any
// text that holds its closing byte, and is "open" for one that stops before it.
// A span that stays open answers any text that stops no later than the one it
// was found in. The trust of an open span depends on where the text stops, so it
// is not remembered.
type spanEnd struct {
	keep  string  // the text the span was found in, held so its memory stays put
	at    uintptr // address of the closing byte, or of the end of keep when open
	open  bool
	trust int8 // a [script] span's trust: 0 unknown, 1 trusted, -1 not
	// A [script] span's braces between its `[` and `]`: the net count of `{`
	// over `}`, and the lowest running count, as bracesHideBrackets counts them
	// inside braces. trust and these are unused for a {braced} span.
	braceNet, braceLow int
}

// spanLookup returns the remembered entry for the span opening at s[i] and, when
// it applies to s, whether the span closes in s, with end just past its closing
// byte, or len(s) when it does not close.
func spanLookup(tab map[uintptr]spanEnd, s string, i int) (e spanEnd, end int, closed, hit bool) {
	e, ok := tab[addr(s, i)]
	if !ok {
		return e, 0, false, false
	}
	start := addr(s, 0)
	limit := start + uintptr(len(s))
	switch {
	case !e.open && e.at < limit:
		return e, int(e.at-start) + 1, true, true
	case !e.open, limit <= e.at:
		return e, len(s), false, true // s stops before the span could close
	}
	return e, 0, false, false // a shorter text stayed open; s may close it
}

// lookupSpan is spanLookup in *tab, for the span opening at s[i]. A nil tab, from
// a nil m, holds nothing.
func lookupSpan(tab *map[uintptr]spanEnd, s string, i int) (e spanEnd, end int, closed, hit bool) {
	if tab == nil {
		return e, 0, false, false
	}
	return spanLookup(*tab, s, i)
}

// spanStore remembers in *tab that the span opening at s[i] closes at s[end-1],
// with e's counts, or, when !closed, that it stays open in s. A miss on an open
// entry means s runs past where a shorter text stopped, so this entry, from the
// longer s, replaces it. A nil tab, from a nil m, remembers nothing.
func spanStore(tab *map[uintptr]spanEnd, s string, i int, e spanEnd, end int, closed bool) {
	if tab == nil {
		return
	}
	if *tab == nil {
		*tab = map[uintptr]spanEnd{}
	}
	e.keep = s
	if closed {
		e.at = addr(s, end-1)
	} else {
		e.open, e.at = true, addr(s, 0)+uintptr(len(s))
	}
	(*tab)[addr(s, i)] = e
}

// markOpen remembers every span opening at an offset in open as staying open
// in s.
func markOpen(tab *map[uintptr]spanEnd, s string, open []int) {
	for _, i := range open {
		spanStore(tab, s, i, spanEnd{}, len(s), false)
	}
}

// spanStackBuf is how many nested spans, scripts, quoted words and indexes the
// readers hold before their stacks move to the heap.
const spanStackBuf = 16

// depthSpan is skipBracketSpan(s, i) for the `[` at i, and whether the span
// closes in s.
func (m *scriptEnds) depthSpan(s string, i int) (end int, closed bool) {
	_, end, closed = m.depthScan(s, i)
	return end, closed
}

// depthFrame is a [script] span depthScan is reading: the offset of its `[`, and
// its braces so far, as spanEnd counts them.
type depthFrame struct{ at, net, low int }

// depthScan is depthSpan, with the span's brace counts when it closes. A nested
// span is jumped over: the depth count returns to this level exactly where that
// span's own count closes. The spans being read wait on a stack, not in nested
// calls, so a million unclosed `[` cost no more Go stack than one (#154). Each
// is remembered as it closes; when one stays open, so does every span around it.
func (m *scriptEnds) depthScan(s string, i int) (spanEnd, int, bool) {
	var tab *map[uintptr]spanEnd
	if m != nil {
		tab = &m.depths
	}
	if e, end, closed, hit := lookupSpan(tab, s, i); hit {
		return e, end, closed
	}
	var buf [spanStackBuf]depthFrame // ordinary nesting reads without allocating
	open := append(buf[:0], depthFrame{at: i})
	for j := i + 1; j < len(s); {
		top := &open[len(open)-1]
		switch c := s[j]; {
		case c == '\\' && j+1 < len(s):
			j += 2
		case c == '[':
			e, end, closed, hit := lookupSpan(tab, s, j)
			switch {
			case !hit:
				open = append(open, depthFrame{at: j})
				j++
			case !closed:
				return markDepthsOpen(tab, s, open)
			default:
				top.low = min(top.low, top.net+e.braceLow)
				top.net += e.braceNet
				j = end
			}
		case c == ']':
			e := spanEnd{braceNet: top.net, braceLow: top.low}
			spanStore(tab, s, top.at, e, j+1, true)
			open = open[:len(open)-1]
			j++
			if len(open) == 0 {
				return e, j, true
			}
			up := &open[len(open)-1]
			up.low = min(up.low, up.net+e.braceLow)
			up.net += e.braceNet
		case c == '{':
			top.net++
			j++
		case c == '}':
			top.net--
			top.low = min(top.low, top.net)
			j++
		default:
			j++
		}
	}
	return markDepthsOpen(tab, s, open)
}

// markDepthsOpen remembers every span in open as staying open in s, and is
// depthScan's answer for that.
func markDepthsOpen(tab *map[uintptr]spanEnd, s string, open []depthFrame) (spanEnd, int, bool) {
	for _, f := range open {
		spanStore(tab, s, f.at, spanEnd{}, len(s), false)
	}
	return spanEnd{}, len(s), false
}

// trustedDepthSpan returns the offset just past the `]` the depth count of
// skipBracketSpan pairs with the `[` at i, and whether that span can be trusted:
// it closes and bracesHideBrackets finds nothing in it that may hide its `]`.
func (m *scriptEnds) trustedDepthSpan(text string, i int) (int, bool) {
	end, closed := m.depthSpan(text, i)
	if !closed {
		// Unterminated: the depth count ran to the end of text, which is
		// trusted only when it happens to stop on a `]`.
		if end == i+1 || text[end-1] != ']' || m.bracesHideBrackets(text[i+1:end-1]) {
			return end, false
		}
		return end, true
	}
	if m == nil {
		return end, !m.bracesHideBrackets(text[i+1 : end-1])
	}
	key := addr(text, i)
	e := m.depths[key]
	if e.trust == 0 {
		e.trust = 1
		if m.bracesHideBrackets(text[i+1 : end-1]) {
			e.trust = -1
		}
		m.depths[key] = e
	}
	return end, e.trust > 0
}

// closedTrustedSpan returns the end of the [script] span at i when it closes in
// s and is trusted.
func (m *scriptEnds) closedTrustedSpan(s string, i int) (int, bool) {
	if _, closed := m.depthSpan(s, i); !closed {
		return 0, false
	}
	return m.trustedDepthSpan(s, i)
}

// skipBraceSpan returns the index just past a balanced {..} span starting at i.
// Backslash-aware; tolerant of unterminated input (returns len(text)).
func (m *scriptEnds) skipBraceSpan(s string, i int) int {
	end, _ := m.braceSpan(s, i)
	return end
}

// braceSpan is skipBraceSpan for the `{` at i, and whether the span closes in
// s. A nested span is jumped over, and the spans being read wait on a stack, as
// in depthScan.
func (m *scriptEnds) braceSpan(s string, i int) (end int, closed bool) {
	var tab *map[uintptr]spanEnd
	if m != nil {
		tab = &m.braces
	}
	if _, end, closed, hit := lookupSpan(tab, s, i); hit {
		return end, closed
	}
	var openBuf [spanStackBuf]int
	open := append(openBuf[:0], i) // the `{` of each span being read, outermost first
	for j := i + 1; j < len(s); {
		switch c := s[j]; {
		case c == '\\' && j+1 < len(s):
			j += 2
		case c == '{':
			_, end, closed, hit := lookupSpan(tab, s, j)
			switch {
			case !hit:
				open = append(open, j)
				j++
			case !closed:
				markOpen(tab, s, open)
				return len(s), false
			default:
				j = end
			}
		case c == '}':
			spanStore(tab, s, open[len(open)-1], spanEnd{}, j+1, true)
			open = open[:len(open)-1]
			j++
			if len(open) == 0 {
				return j, true
			}
		default:
			j++
		}
	}
	markOpen(tab, s, open)
	return len(s), false
}
