package tcl

// WordKind classifies a word by its delimiter.
type WordKind int

const (
	WordBare   WordKind = iota // bareword (may contain $var and [cmd] spans)
	WordBraced                 // {braced} word — opaque literal at this layer
	WordQuoted                 // "quoted" word
)

// Word is one word of a command, with its raw text and byte range [Start,End).
type Word struct {
	Kind  WordKind
	Text  string
	Start int
	End   int
}

// Command is a single TCL command: an ordered list of words.
type Command struct {
	Words []Word
	// Comments holds the comment lines directly above the command, in order,
	// as KindComment tokens with the KindNewline tokens between them: each
	// comment starts its line, and no blank line, separator or other command
	// comes between them and the command's first word. Offsets are those of
	// Words. It shares the scanner's token list, so a run costs no allocation.
	// Nothing but the Checks' suppressions reads it.
	Comments []Token
	// srcHead is the head's first word as written, set only when bareModeledHead
	// spelled the head bare. A call reference names what the source names: `::catch`
	// is the global builtin even in a namespace with its own `catch`, and an
	// expanded head (`{*}::while`) starts with `{*}`, which names no command.
	srcHead *Word
}

// Parse tokenizes src and groups the tokens into commands. A comment is part
// of no command, but the comment lines directly above a command are kept on it
// (Command.Comments); newline and semicolon separate commands; empty commands
// (from blank lines or runs of separators) are omitted.
func Parse(src string) []Command {
	return parseWith(src, nil)
}

// parseWith is Parse, finding script ends through ends (scriptends.go).
func parseWith(src string, ends *scriptEnds) []Command {
	toks := scanWith(src, ends)
	var cmds []Command
	var cur []Word
	// toks[from:to] holds the comment lines directly above the next command
	// (from < 0 for none), and newlines counts the newlines since the last of
	// them: exactly one puts that comment on the line before. lineStart says
	// the last token ended a line, or there is none, so a comment starts its
	// own line.
	var comments []Token
	from, to := -1, -1
	newlines, lineStart := 0, true
	flush := func() {
		if len(cur) > 0 {
			words, src := bareModeledHead(cur)
			cmds = append(cmds, Command{Words: words, Comments: comments, srcHead: src})
			cur, comments = nil, nil
		}
	}
	for i, tk := range toks {
		switch tk.Kind {
		case KindWord:
			if len(cur) == 0 {
				if from >= 0 && newlines == 1 {
					comments = toks[from:to:to]
				}
				from = -1
			}
			cur = append(cur, wordFromToken(tk))
		case KindNewline:
			flush()
			newlines++
		case KindSemicolon, KindEOF:
			flush()
			from = -1
		case KindComment:
			// Not part of any command. One that follows a command on its line
			// starts no run, and one after a blank line starts a new one.
			switch {
			case !lineStart:
				from = -1
			case from < 0 || newlines != 1:
				from, to = i, i+1
			default:
				to = i + 1
			}
			newlines = 0
		}
		lineStart = tk.Kind == KindNewline
	}
	return cmds
}

// wordFromToken maps a scanner Token to a Word. Classifying by the first byte is
// safe because Scan guarantees a KindWord token starts with its delimiter ('{'
// or '"') for braced/quoted words, or a non-delimiter byte for bare words.
func wordFromToken(tk Token) Word {
	k := WordBare
	if len(tk.Text) > 0 {
		switch tk.Text[0] {
		case '{':
			k = WordBraced
		case '"':
			k = WordQuoted
		}
	}
	return Word{Kind: k, Text: tk.Text, Start: tk.Start, End: tk.End}
}

// bareModeledHead returns w with a literal head spelled bare when it names a command
// the analysis models by name (isModeledHead). Tcl names a command by its word's
// value, so `"if"`, `{catch}`, `::foreach` and an expanded single literal
// (`{*}{break}`, `{*}::while`) run the same builtin as the bare word (#117, #126).
// Rewriting the head here decides it once, so reaching, references, folding and
// every word-index check see one shape. The bare word keeps the head's span, and a
// `{*}` before it is dropped: expanding one literal word is that word. src is the
// head's first word as written when it was rewritten, else nil (Command.srcHead).
func bareModeledHead(w []Word) (words []Word, src *Word) {
	name, h, ok := globalHead(w)
	if !ok || !isModeledHead(name) {
		return w, nil
	}
	if h == 0 && w[0].Kind == WordBare && w[0].Text == name {
		return w, nil
	}
	head := Word{Kind: WordBare, Text: name, Start: w[h].Start, End: w[h].End}
	return append([]Word{head}, w[h+1:]...), &w[0]
}

// modeledHeads are the builtins whose scripts run (or, for uplevel, may run) in
// this frame, or whose exits end a path, that the analysis recognizes by a bare
// head. expr is not here: exprHead reads its head by value itself.
var modeledHeads = map[string]bool{
	"if": true, "while": true, "for": true,
	"catch": true, "try": true, "switch": true, "eval": true, "time": true, "timerate": true,
	"foreach": true, "lmap": true, "dict": true,
	"return": true, "break": true, "continue": true, "uplevel": true,
}

// isModeledHead reports whether bareModeledHead spells a head named name bare.
func isModeledHead(name string) bool { return modeledHeads[name] }

// isControlName reports whether name is if, while or for, whose words' roles
// (conditions, bodies, tests) the analysis reads by index.
func isControlName(name string) bool {
	return name == "if" || name == "while" || name == "for"
}

// sourceHead returns c's first word as written, before bareModeledHead.
func (c Command) sourceHead() Word {
	if c.srcHead != nil {
		return *c.srcHead
	}
	return c.Words[0]
}
