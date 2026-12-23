package check

import "testing"

// An index that never closes runs its word to the end of the script, and Tcl
// rejects the command ("missing )" on 8.6 and 9.0), so it gives no finding
// (#174). Each case is its own script: one swallows everything after it.
func TestSelfComparisonOpenIndex(t *testing.T) {
	for _, src := range []string{
		"string equal $x( $x(",
		"string equal $y(a$z(b) $y(a$z(b)",
		"string equal $y(a $y(a\nputs b",
	} {
		if fs := only(findings(src), selfComparisonID); len(fs) != 0 {
			t.Errorf("%q: got %+v, want no finding", src, fs)
		}
	}
}
