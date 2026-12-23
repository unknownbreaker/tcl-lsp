package source

import (
	"fmt"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/unknownbreaker/tcl-lsp/internal/tcl"
)

// A file of deeply nested, unterminated brackets must not kill the process (#154).
// Go's stack overflow is fatal, so one such file in a workspace would kill the
// server at every index. The stack is capped well below Go's 1 GB default, so
// a read whose Go stack grows with the nesting overflows here at a depth of tens
// of thousands, whatever its frame size.
func TestDeepUnterminatedNestingReturns(t *testing.T) {
	defer debug.SetMaxStack(debug.SetMaxStack(64 << 20))
	runs := map[string]func(string){
		"Scan":             func(src string) { tcl.Scan(src) },
		"IndexUnit":        func(src string) { IndexUnit("x.tcl", src) },
		"IndexUnitChecked": func(src string) { IndexUnitChecked("x.tcl", src) },
		"rvt":              func(src string) { IndexUnitChecked("x.rvt", "<? "+src) },
	}
	type input struct {
		name string
		src  string
		runs []string
	}
	var inputs []input
	repeat := func(shape string, n int, runs ...string) {
		inputs = append(inputs, input{fmt.Sprintf("%q×%d", shape, n), strings.Repeat(shape, n), runs})
	}
	// The shapes #154 reported, at the depth it reported.
	for _, shape := range []string{"[", `"[`, "[x ", "[{"} {
		repeat(shape, 1000000, "Scan", "IndexUnit")
	}
	// Every way one script, word or index nests another, through every entry.
	for _, shape := range []string{"[", `"[`, "[x ", "[{", "{", "{[", "$a([", "[$a(", `["`, "[{*}"} {
		repeat(shape, 200000, "Scan", "IndexUnit", "IndexUnitChecked", "rvt")
	}
	// A `]` among them: each span still reads once, since the spans around one
	// that stays open are remembered as open too.
	inputs = append(inputs,
		input{`"["×50000+"]"`, strings.Repeat("[", 50000) + "]", []string{"IndexUnit"}},
		input{`"[[]"×50000`, strings.Repeat("[[]", 50000), []string{"IndexUnit"}})
	// The parallel subtests run once this group's function returns, and the
	// group returns only when they finish, so the stack cap holds for all of
	// them: SetMaxStack is process-wide.
	t.Run("group", func(t *testing.T) {
		for _, in := range inputs {
			src := in.src
			for _, name := range in.runs {
				t.Run(name+"/"+in.name, func(t *testing.T) {
					t.Parallel()
					start := time.Now()
					runs[name](src)
					if took := time.Since(start); took > 10*time.Second {
						t.Errorf("took %v, want well under 10s", took)
					}
				})
			}
		}
	})
}
