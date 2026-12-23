---
paths:
  - "server/**"
---

# Go Server

## Concurrency invariants

One parse per file feeds every analysis, and for an open document the Checks too
(`index.IndexFileChecked`). The initial index and the workspace
read-scans (find-references, incoming calls, workspace symbols) fan out across
GOMAXPROCS **while the single-goroutine dispatch loop is blocked on the request**,
so the index takes no locks. Preserve that: anything new that reads the index in
parallel runs under the same blocked loop. The one lazily-mutated cache,
`nsCache`, is pre-warmed single-threaded before a parallel scan. Test with
`go test -race`.

## Semantic tokens

Semantic tokens color only defs, `$`-vars and calls that resolve to user procs
or methods. Builtins fall back to the editor's syntax highlighting.

## Line ends

Package `tcl` reads a string as `eval` does: a CR is a word space. Every analysis
reaches it through `internal/source`, whose entry points first read a file's line
ends as `source` does (`sourceLineEnds`: a lone CR ends a command, a backslash
before a CRLF continues the line), keeping every offset. A new entry point there
does too (`TestEveryEntryTranslates`).

A file whose only line ends are lone CRs has no certain line numbers: Neovim sends
the same text for one line and for many (`source.PositionsUncertain`). The index
keeps its definitions, so a name still resolves to the right one, but nothing
reports a position in it: requests on it are answered null, and package `lsp`
skips a result whose `lineIndex` is `uncertain`. New code that turns an offset into
a position checks that too (`TestUncertainPositionsAreNeverReported`).
