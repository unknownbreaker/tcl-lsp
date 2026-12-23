package lsp

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"reflect"
	"time"

	"github.com/unknownbreaker/tcl-lsp/internal/check"
	"github.com/unknownbreaker/tcl-lsp/internal/index"
	"github.com/unknownbreaker/tcl-lsp/internal/resolve"
	"github.com/unknownbreaker/tcl-lsp/internal/source"
)

// Server is a single-goroutine LSP server: it reads and dispatches messages
// sequentially, so the index/resolver need no locking.
type Server struct {
	conn   *Conn
	ix     *index.Index
	res    *resolve.Resolver
	docs   map[string]string // uri -> live text
	nextID int               // id for server-initiated requests (registerCapability)
	// diagnostics is the Checks' master switch (InitializationOptions.Diagnostics).
	diagnostics bool
	// checks turns single Checks off (InitializationOptions.Checks).
	checks CheckToggles
	// found holds each open .tcl/.rvt document's findings before the filter for
	// redefined builtins, and shown what was last published for it, so a change
	// to the index anywhere republishes exactly the documents it affects.
	found map[string][]check.Finding
	shown map[string][]check.Finding
}

// isIndexable reports whether a path is a workspace file the index tracks.
// The suffix rule lives in one place: index.IsIndexable.
func isIndexable(path string) bool {
	return index.IsIndexable(path)
}

// NewServer builds a server over conn with an empty index.
func NewServer(conn *Conn) *Server {
	ix := index.New()
	return &Server{conn: conn, ix: ix, res: resolve.New(ix), docs: map[string]string{}, diagnostics: true,
		found: map[string][]check.Finding{}, shown: map[string][]check.Finding{}}
}

// Run reads and dispatches messages until exit or the stream ends.
func (s *Server) Run() error {
	for {
		m, err := s.conn.Read()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if s.dispatch(m) {
			return nil
		}
	}
}

// dispatch handles one message; returns true to stop the server (exit).
func (s *Server) dispatch(m *Message) (stop bool) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic in dispatch(%s): %v", m.Method, r)
			if len(m.ID) > 0 {
				s.reply(m.ID, nil) // avoid leaving a request unanswered
			}
		}
	}()
	// A message with no method but an id is a RESPONSE to a server-initiated
	// request (e.g. the client's reply to registerCapability). It is not ours to
	// answer; ignore it so we don't reply to a reply.
	if m.Method == "" {
		return false
	}
	if len(m.ID) > 0 && s.asksUncertainPositions(m) {
		s.reply(m.ID, nil)
		return false
	}
	switch m.Method {
	case "initialize":
		var p InitializeParams
		_ = json.Unmarshal(m.Params, &p)
		if d := p.InitializationOptions.Diagnostics; d != nil {
			s.diagnostics = *d
		}
		s.checks = p.InitializationOptions.Checks
		root := p.RootPath
		if root == "" && p.RootURI != "" {
			root = uriToPath(p.RootURI)
		}
		// Reply first so the client finishes initializing, THEN index — wrapped in
		// $/progress so the (possibly multi-second) workspace index shows an
		// "indexing…/ready" indicator. The single-goroutine loop processes no
		// feature request until indexWorkspace returns, so the index is still ready
		// before the first goto-def/references/etc.
		s.reply(m.ID, InitializeResult{Capabilities: ServerCapabilities{
			TextDocumentSync: 1, DefinitionProvider: true, ReferencesProvider: true,
			DocumentSymbolProvider: true, WorkspaceSymbolProvider: true,
			CallHierarchyProvider: true, FoldingRangeProvider: true,
			DocumentHighlightProvider: true, SelectionRangeProvider: true,
			SemanticTokensProvider: &SemanticTokensOptions{
				Legend: SemanticTokensLegend{TokenTypes: semanticTokenTypes, TokenModifiers: []string{}},
				Full:   true,
			},
		}})
		s.indexWorkspace(root, p.Capabilities.Window.WorkDoneProgress)
		s.indexExtraPaths(p.InitializationOptions.ExtraIndexPaths)
	case "initialized":
		// Per the spec, dynamic registration happens after initialized. Register
		// for file watching so the client reports on-disk .tcl/.rvt changes; this
		// keeps the index fresh for files that are never opened in the editor.
		s.registerFileWatchers()
	case "workspace/didChangeWatchedFiles":
		var p DidChangeWatchedFilesParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			log.Printf("didChangeWatchedFiles: bad params: %v", err)
			break
		}
		s.applyWatchedChanges(p.Changes)
	case "shutdown":
		s.reply(m.ID, nil)
	case "textDocument/didOpen":
		var p DidOpenParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			log.Printf("didOpen: bad params: %v", err)
			break
		}
		s.setDoc(p.TextDocument.URI, p.TextDocument.Text)
	case "textDocument/didChange":
		var p DidChangeParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			log.Printf("didChange: bad params: %v", err)
			break
		}
		if n := len(p.ContentChanges); n > 0 {
			s.setDoc(p.TextDocument.URI, p.ContentChanges[n-1].Text)
		}
	case "textDocument/didClose":
		var p DidCloseParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			log.Printf("didClose: bad params: %v", err)
			break
		}
		delete(s.docs, p.TextDocument.URI)
		if _, ok := s.found[p.TextDocument.URI]; ok {
			delete(s.found, p.TextDocument.URI)
			delete(s.shown, p.TextDocument.URI)
			s.publishDiagnostics(p.TextDocument.URI, "", nil)
		}
	case "textDocument/definition":
		var p TextDocumentPositionParams
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, s.handleDefinition(p))
	case "textDocument/references":
		var p ReferenceParams
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, s.handleReferences(p))
	case "textDocument/documentHighlight":
		var p DocumentHighlightParams
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, s.documentHighlight(p))
	case "textDocument/selectionRange":
		var p SelectionRangeParams
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, s.selectionRanges(p))
	case "textDocument/semanticTokens/full":
		var p SemanticTokensParams
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, s.semanticTokens(p))
	case "textDocument/documentSymbol":
		var p DocumentSymbolParams
		_ = json.Unmarshal(m.Params, &p)
		path := uriToPath(p.TextDocument.URI)
		src := s.sourceOf(path)
		s.reply(m.ID, buildDocumentSymbolsIn(source.Defs(path, src), src, source.IsRVT(path), s.ix.CanonicalClass))
	case "workspace/symbol":
		var p WorkspaceSymbolParams
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, buildWorkspaceSymbols(s.ix.AllSymbols(), p.Query, s.sourceOf))
	case "textDocument/foldingRange":
		var p FoldingRangeParams
		_ = json.Unmarshal(m.Params, &p)
		path := uriToPath(p.TextDocument.URI)
		src := s.sourceOf(path)
		s.reply(m.ID, buildFoldingRanges(source.Folds(path, src), src))
	case "textDocument/prepareCallHierarchy":
		var p CallHierarchyPrepareParams
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, s.prepareCallHierarchy(p))
	case "callHierarchy/incomingCalls":
		var p CallHierarchyIncomingCallsParams
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, s.incomingCalls(p))
	case "callHierarchy/outgoingCalls":
		var p CallHierarchyOutgoingCallsParams
		_ = json.Unmarshal(m.Params, &p)
		s.reply(m.ID, s.outgoingCalls(p))
	case "exit":
		return true
	default:
		// Unknown request: reply null so the client does not hang. Unknown
		// notifications (no id) are ignored. Document-sync and feature methods
		// are added in the next task.
		if len(m.ID) > 0 {
			s.reply(m.ID, nil)
		}
	}
	return false
}

// asksUncertainPositions reports whether request m is about a document, or a call
// hierarchy item in one, where no position is certain (source.PositionsUncertain).
// Every such request takes positions or returns them, so it is answered null.
func (s *Server) asksUncertainPositions(m *Message) bool {
	var p struct {
		TextDocument TextDocumentIdentifier `json:"textDocument"`
		Item         TextDocumentIdentifier `json:"item"`
	}
	_ = json.Unmarshal(m.Params, &p)
	for _, uri := range []string{p.TextDocument.URI, p.Item.URI} {
		if uri != "" && source.PositionsUncertain(s.sourceOf(uriToPath(uri))) {
			return true
		}
	}
	return false
}

// reply writes a JSON-RPC response for the given id. A nil result is sent as
// JSON null. A marshal failure is logged and reported as an internal error so
// the client does not hang.
func (s *Server) reply(id json.RawMessage, result any) {
	raw := json.RawMessage("null")
	if result != nil {
		b, err := json.Marshal(result)
		if err != nil {
			log.Printf("reply: marshal error for id %s: %v", string(id), err)
			_ = s.conn.Write(&Message{ID: id, Error: &ResponseError{Code: -32603, Message: "internal error"}})
			return
		}
		raw = b
	}
	_ = s.conn.Write(&Message{ID: id, Result: raw})
}

// setDoc stores a document's live text and re-indexes it. For a .tcl or .rvt
// document it publishes the Checks' findings too, from the same parse.
func (s *Server) setDoc(uri, text string) {
	s.docs[uri] = text
	path := uriToPath(uri)
	if !s.diagnostics || !isIndexable(path) {
		s.ix.IndexFile(path, text)
		s.refreshDiagnostics("")
		return
	}
	s.found[uri] = s.ix.IndexFileChecked(path, text)
	s.refreshDiagnostics(uri)
}

// refreshDiagnostics publishes the findings of changed, and of every other open
// document whose findings the latest index change altered: a builtin redefined
// or restored in one file silences or revives a finding in another.
func (s *Server) refreshDiagnostics(changed string) {
	for uri, raw := range s.found {
		fs := check.Unshadowed(check.Enabled(raw, s.checks), s.ix.DefinesCommand)
		if uri != changed && reflect.DeepEqual(fs, s.shown[uri]) {
			continue
		}
		s.shown[uri] = fs
		s.publishDiagnostics(uri, s.docs[uri], fs)
	}
}

// publishDiagnostics sends a document's findings, in text's coordinates; none
// clears the document's diagnostics.
func (s *Server) publishDiagnostics(uri, text string, findings []check.Finding) {
	if s.conn == nil {
		return // a server built without a client (in-package tests) has no one to tell
	}
	diags := []Diagnostic{}
	lines := newLineIndex(text)
	for _, f := range findings {
		sev := DiagnosticSeverityWarning
		if f.Severity == check.Hint {
			sev = DiagnosticSeverityHint
		}
		d := Diagnostic{
			Range:    Range{Start: lines.position(f.Start), End: lines.position(f.End)},
			Severity: sev,
			Code:     f.Check,
			Source:   "tcl-lsp",
			Message:  f.Message + " (" + f.Check + ")",
		}
		if f.Unnecessary {
			d.Tags = []int{DiagnosticTagUnnecessary}
		}
		diags = append(diags, d)
	}
	params, _ := json.Marshal(PublishDiagnosticsParams{URI: uri, Diagnostics: diags})
	if err := s.conn.Write(&Message{Method: "textDocument/publishDiagnostics", Params: params}); err != nil {
		log.Printf("publishDiagnostics: %v", err)
	}
}

// indexWorkspace builds the workspace index for root, reporting it via $/progress
// when the client supports work-done progress. It runs synchronously inside the
// initialize handler (after the reply), so by the time the loop reads the first
// feature request the index is complete.
func (s *Server) indexWorkspace(root string, progress bool) {
	if root == "" {
		return
	}
	const token = "tcl-lsp/index"
	var onFile func(int)
	if progress {
		s.progressCreate(token)
		s.progressBegin(token, "Indexing TCL workspace")
		// Report the running count, throttled to ~20/sec (50ms) so the number
		// animates briskly without flooding the client (a counter is unreadable
		// faster than that anyway). Always report the first file so feedback is
		// immediate regardless of how fast indexing runs.
		var last time.Time
		onFile = func(n int) {
			now := time.Now()
			if n == 1 || now.Sub(last) >= 50*time.Millisecond {
				last = now
				s.progressReport(token, fmt.Sprintf("%d files", n))
			}
		}
	}
	// Best-effort: IndexDir continues past unreadable entries and returns an
	// aggregated error, which we log (stderr) rather than fail on.
	if err := s.ix.IndexDirProgress(root, onFile); err != nil {
		log.Printf("workspace index (%s): %v", root, err)
	}
	if progress {
		s.progressEnd(token, fmt.Sprintf("Indexed %d files", len(s.ix.Files())))
	}
}

// indexExtraPaths statically indexes client-configured external source
// locations (extra_index_paths in the editor config) -- the zero-ritual default
// for company package checkouts and library dirs. Read-only: nothing is
// executed, nothing is written. A missing path is skipped silently (a shared
// editor config may name dirs some machines lack). Unlike the workspace walk,
// the tree walk FOLLOWS symlinks (IndexExtraTree): Nix profiles and Homebrew
// opt/ paths are symlink forests that a non-following walk silently skips.
func (s *Server) indexExtraPaths(paths []string) {
	found, files := 0, 0
	seen := map[string]bool{} // shared across roots: overlapping paths dedup to one location
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			continue // not on this machine
		}
		n, err := s.ix.IndexExtraTree(p, seen)
		if err != nil {
			log.Printf("extra index path (%s): %v", p, err)
		}
		found++
		files += n
	}
	if found > 0 {
		log.Printf("extra index paths: indexed %d files from %d of %d configured paths", files, found, len(paths))
	}
}

// progressCreate registers a progress token with the client (a server-initiated
// request). Its reply is ignored by the response guard in dispatch. Sent before
// the $/progress notifications; the client processes messages in order, so the
// token is registered by the time it handles the `begin`.
func (s *Server) progressCreate(token string) {
	s.nextID++
	id, _ := json.Marshal(s.nextID)
	params, _ := json.Marshal(WorkDoneProgressCreateParams{Token: token})
	if err := s.conn.Write(&Message{ID: id, Method: "window/workDoneProgress/create", Params: params}); err != nil {
		log.Printf("progress create: %v", err)
	}
}

func (s *Server) progressNotify(token string, value any) {
	params, _ := json.Marshal(ProgressParams{Token: token, Value: value})
	if err := s.conn.Write(&Message{Method: "$/progress", Params: params}); err != nil {
		log.Printf("progress: %v", err)
	}
}

func (s *Server) progressBegin(token, title string) {
	s.progressNotify(token, WorkDoneProgressBegin{Kind: "begin", Title: title})
}

func (s *Server) progressReport(token, message string) {
	s.progressNotify(token, WorkDoneProgressReport{Kind: "report", Message: message})
}

func (s *Server) progressEnd(token, message string) {
	s.progressNotify(token, WorkDoneProgressEnd{Kind: "end", Message: message})
}

// registerFileWatchers asks the client to watch all workspace .tcl/.rvt files
// and report changes via workspace/didChangeWatchedFiles. The client's reply is
// ignored (handled by the response guard in dispatch).
func (s *Server) registerFileWatchers() {
	s.nextID++
	id, _ := json.Marshal(s.nextID)
	params, _ := json.Marshal(RegistrationParams{Registrations: []Registration{{
		ID:     "watch-tcl-rvt",
		Method: "workspace/didChangeWatchedFiles",
		RegisterOptions: DidChangeWatchedFilesRegistrationOptions{Watchers: []FileSystemWatcher{
			{GlobPattern: "**/*.tcl"},
			{GlobPattern: "**/*.rvt"},
		}},
	}}})
	if err := s.conn.Write(&Message{ID: id, Method: "client/registerCapability", Params: params}); err != nil {
		log.Printf("registerCapability: %v", err)
	}
}

// applyWatchedChanges re-indexes created/changed files and drops deleted ones.
// An open document's live text always wins, so changes to open files are skipped
// (didChange already keeps them fresh, and the on-disk copy may be stale).
func (s *Server) applyWatchedChanges(changes []FileEvent) {
	for _, ch := range changes {
		path := uriToPath(ch.URI)
		if !isIndexable(path) {
			continue
		}
		switch ch.Type {
		case FileChangeCreated, FileChangeChanged:
			if _, open := s.docs[pathToURI(path)]; open {
				continue // live text is authoritative for open docs
			}
			b, err := os.ReadFile(path)
			if err != nil {
				log.Printf("watched file %s: %v", path, err)
				continue
			}
			s.ix.IndexFile(path, string(b))
		case FileChangeDeleted:
			s.ix.RemoveFile(path)
		}
	}
	s.refreshDiagnostics("")
}

// sourceOf returns the best-available source for a path: the live document if
// open, else the indexed copy.
func (s *Server) sourceOf(path string) string {
	if t, ok := s.docs[pathToURI(path)]; ok {
		return t
	}
	return s.ix.Source(path)
}

func (s *Server) handleDefinition(p TextDocumentPositionParams) []Location {
	path := uriToPath(p.TextDocument.URI)
	src := s.sourceOf(path)
	off := ByteOffset(src, p.Position.Line, p.Position.Character)
	return s.toLocations(s.res.Definition(path, src, off))
}

func (s *Server) handleReferences(p ReferenceParams) []Location {
	path := uriToPath(p.TextDocument.URI)
	src := s.sourceOf(path)
	off := ByteOffset(src, p.Position.Line, p.Position.Character)
	locs := s.res.References(path, src, off)
	// includeDeclaration (true by default in most clients): prepend the symbol's
	// declaration site(s), which are not themselves invocation references.
	// Declarations (not Definition) resolves even when the cursor is on the
	// definition, so `gr` on the proc name still lists it.
	if p.Context.IncludeDeclaration {
		locs = mergeLocations(s.res.Declarations(path, src, off), locs)
	}
	return s.toLocations(locs)
}

// mergeLocations concatenates two location lists, declarations first, dropping
// any whose file and name-range already appear (a declaration is never also an
// invocation site, but this keeps the result free of accidental duplicates).
func mergeLocations(decls, refs []index.Location) []index.Location {
	type key struct {
		file       string
		start, end int
	}
	seen := make(map[key]bool, len(decls)+len(refs))
	out := make([]index.Location, 0, len(decls)+len(refs))
	for _, group := range [][]index.Location{decls, refs} {
		for _, l := range group {
			k := key{l.File, l.NameStart, l.NameEnd}
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, l)
		}
	}
	return out
}

// toLocations converts resolver locations (byte ranges) to LSP locations, less
// those in a file where no position is certain.
func (s *Server) toLocations(locs []index.Location) []Location {
	var out []Location
	indexes := lineIndexes{}
	for _, l := range locs {
		lines := indexes.forFile(l.File, s.sourceOf)
		if lines.uncertain {
			continue
		}
		out = append(out, Location{
			URI: pathToURI(l.File),
			Range: Range{
				Start: lines.position(l.NameStart),
				End:   lines.position(l.NameEnd),
			},
		})
	}
	return out
}
