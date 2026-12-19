package okf

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/georgebuilds/knopher/frontmatter"
	"github.com/georgebuilds/knopher/mdscan"
)

// LoadOptions configures bundle loading and optional policy evaluation.
type LoadOptions struct {
	AsOf    time.Time
	Workers int
	// SkipBodyScan skips Markdown body scanning (mdscan.Scan), body-link and
	// fragment validation, and body-dependent editorial policies
	// (policy/missing-heading, policy/orphan, policy/unindexed-concept).
	//
	// Frontmatter reference resolution (including canonical Concept.SupersededBy
	// and cycle detection) and frontmatter/staleness/per-rule policy checks
	// still run when SkipBodyScan is true.
	SkipBodyScan bool
	// MaxFileBytes caps the byte size of each Markdown file read during load.
	// Zero uses DefaultMaxFileBytes (16 MiB); negative values disable the cap.
	MaxFileBytes int64
	// SkipPath optionally excludes bundle-relative slash paths (files, symlinks,
	// or whole directories when isDir is true) before scanning or reading.
	// Dot-prefixed entries are always excluded per OKF §3.2 before SkipPath runs.
	SkipPath func(relPath string, isDir bool) bool
	Policy   Policy
	NoPolicy bool
}

// ParseOptions configures in-memory single-document parsing via ParseDocumentBytes.
type ParseOptions struct {
	VersionMode VersionMode
	// SpecVersion optionally supplies a structured specification version.
	// When non-nil, it takes precedence over VersionMode.
	SpecVersion  *SpecVersion
	AsOf         time.Time
	SkipBodyScan bool
}

// Load walks, parses, indexes, and validates an OKF bundle rooted at rootDir
// using context.Background.
func Load(rootDir string, opts LoadOptions) (*Bundle, error) {
	return LoadContext(context.Background(), rootDir, opts)
}

// LoadContext walks, parses, indexes, and validates an OKF bundle rooted at
// rootDir via os.OpenRoot, checking ctx cancellation during directory traversal
// and worker execution. Fatal root I/O errors return *BundleIOError;
// cancellation returns ctx.Err().
func LoadContext(ctx context.Context, rootDir string, opts LoadOptions) (*Bundle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, &BundleIOError{Path: rootDir, Err: err}
	}
	defer root.Close()

	return loadFromSource(ctx, &rootDiskSource{
		rootDir: rootDir,
		root:    root,
	}, opts)
}

// LoadFS walks, parses, indexes, and validates an OKF bundle from any io/fs.FS
// (such as embed.FS, os.DirFS, testing/fstest.MapFS, or archive/zip.Reader).
// It enforces ctx cancellation, MaxFileBytes, dot-prefix exclusion (OKF §3.2),
// SkipPath, case-sensitive path inventory, and policy evaluation identically to
// LoadContext. Fatal root I/O errors return *BundleIOError; cancellation
// returns ctx.Err().
func LoadFS(ctx context.Context, fsys fs.FS, opts LoadOptions) (*Bundle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return loadFromSource(ctx, &fsSource{fsys: fsys}, opts)
}

// LoadMemory parses, indexes, and validates an OKF bundle directly from an
// in-memory map of bundle-relative slash paths to file contents without touching
// the filesystem. File byte slices are copied defensively so caller mutations
// after LoadMemory cannot affect the returned Bundle. It enforces ctx
// cancellation, MaxFileBytes, dot-prefix exclusion (OKF §3.2), SkipPath,
// case-sensitive path inventory, and policy evaluation.
func LoadMemory(ctx context.Context, files map[string][]byte, opts LoadOptions) (*Bundle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return loadFromSource(ctx, &memorySource{rawFiles: files}, opts)
}

// loadFromSource executes the six composable bundle loading phases:
// (a) source enumeration & bounded reads,
// (b) root index.md & policy parsing,
// (c) parallel document frontmatter/concept parsing,
// (d) frontmatter reference resolution & superseded_by cycle detection,
// (e) optional Markdown body scanning & body-link graph validation, and
// (f) policy evaluation & per-rule severity overrides.
func loadFromSource(ctx context.Context, src bundleSource, opts LoadOptions) (*Bundle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if opts.AsOf.IsZero() {
		opts.AsOf = time.Now().UTC()
	} else {
		opts.AsOf = opts.AsOf.UTC()
	}

	maxFileBytes := opts.MaxFileBytes
	if maxFileBytes == 0 {
		maxFileBytes = DefaultMaxFileBytes
	}

	// Phase (a): Enumerate source inventory (case-sensitive files, dirs, symlinks).
	inv, err := src.enumerate(ctx, opts.SkipPath)
	if err != nil {
		return nil, err
	}

	defaultSpecVer := ParseSpecVersion("")
	b := &Bundle{
		RootDir:            inv.rootDir,
		AsOf:               opts.AsOf,
		VersionMode:        defaultSpecVer.Mode(),
		SpecVersion:        defaultSpecVer,
		DocByPath:          make(map[string]*Document),
		ConceptByPath:      make(map[string]*Concept),
		Files:              inv.files,
		Dirs:               inv.dirs,
		SymlinkToCanonical: inv.symlinkToCanonical,
		skipBodyScan:       opts.SkipBodyScan,
		noPolicy:           opts.NoPolicy,
		maxFileBytes:       maxFileBytes,
		callerPolicy:       clonePolicy(opts.Policy),
		walkDiags:          inv.walkDiagnostics,
		docParseDiags:      make(map[string][]Diagnostic),
	}

	// Phase (b): Load root index.md (if present) for okf_version, bundle metadata, and x-knopher policy.
	if err := loadRootIndex(ctx, b, src, opts, maxFileBytes); err != nil {
		return nil, err
	}

	// Phase (c): Fan out bounded reads and frontmatter/concept parsing across workers.
	if err := parseBundleDocuments(ctx, b, src, inv.regularFiles, opts, maxFileBytes); err != nil {
		return nil, err
	}

	// Phase (d): Resolve frontmatter references (including canonical SupersededBy and cycles).
	eg := newEdgeGraph()
	b.resolveFrontmatterRefs(eg)

	// Phase (e): Optional parallel Markdown body scanning & body-link graph validation.
	if !opts.SkipBodyScan {
		if err := scanBundleBodies(ctx, b, opts.Workers); err != nil {
			return nil, err
		}
		b.validateBodyLinks(eg)
	}

	b.finalizeEdges()
	b.assembleRawDiagnostics()

	// Phase (f): Policy evaluation and per-rule tri-state overrides.
	b.applyPolicy()
	return b, nil
}

func loadRootIndex(ctx context.Context, b *Bundle, src bundleSource, opts LoadOptions, maxFileBytes int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var bundlePolicy Policy
	if b.Files["index.md"] {
		raw, tooLarge, err := src.readFile("index.md", maxFileBytes)
		if tooLarge {
			b.docParseDiags["index.md"] = []Diagnostic{{
				Code:     CodeFileTooLarge,
				Severity: SeverityError,
				Path:     "index.md",
				Line:     1,
				Message:  fmt.Sprintf("file exceeds maximum size limit of %d bytes", maxFileBytes),
			}}
		} else if err != nil {
			b.docParseDiags["index.md"] = []Diagnostic{{
				Code:     CodeIOError,
				Severity: SeverityError,
				Path:     "index.md",
				Message:  fmt.Sprintf("cannot read index.md: %v", err),
			}}
		} else {
			rootDoc, meta, specVer, rootDiags := parseRootIndexBytes(raw, false)
			b.Meta = meta
			b.SpecVersion = specVer
			b.VersionMode = specVer.Mode()
			if len(rootDiags) > 0 {
				b.docParseDiags["index.md"] = rootDiags
			}
			if !opts.NoPolicy && rootDoc.HasFrontmatter && rootDoc.Frontmatter != nil {
				var policyDiags []Diagnostic
				bundlePolicy, policyDiags = ParsePolicy(rootDoc)
				b.policyParseDiags = policyDiags
			}
			b.Docs = append(b.Docs, rootDoc)
			b.DocByPath["index.md"] = rootDoc
		}
	}
	b.bundlePolicy = clonePolicy(bundlePolicy)
	b.EffectivePolicy = MergePolicy(b.bundlePolicy, b.callerPolicy)
	return nil
}

func resolveWorkerCount(requested, itemCount int) int {
	workers := requested
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if workers > itemCount {
		workers = itemCount
	}
	if workers < 1 {
		workers = 1
	}
	return workers
}

func parseBundleDocuments(ctx context.Context, b *Bundle, src bundleSource, regularFiles []string, opts LoadOptions, maxFileBytes int64) error {
	var mdFiles []string
	for _, p := range regularFiles {
		if strings.HasSuffix(p, ".md") && p != "index.md" {
			mdFiles = append(mdFiles, p)
		}
	}

	type fileResult struct {
		path        string
		doc         *Document
		diagnostics []Diagnostic
	}
	results := make([]fileResult, len(mdFiles))

	if len(mdFiles) > 0 {
		workers := resolveWorkerCount(opts.Workers, len(mdFiles))
		var nextIdx atomic.Int64
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for {
					if ctx.Err() != nil {
						return
					}
					idx := int(nextIdx.Add(1) - 1)
					if idx >= len(mdFiles) {
						return
					}
					p := mdFiles[idx]
					// Always defer body scanning of non-index documents to Phase (e)
					// so Phase (c) stays purely frontmatter/concept parsing.
					doc, diags := parseMarkdownFromSource(src, p, b.SpecVersion, b.AsOf, true, maxFileBytes)
					results[idx] = fileResult{path: p, doc: doc, diagnostics: diags}
				}
			})
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	for _, r := range results {
		if len(r.diagnostics) > 0 {
			b.docParseDiags[r.path] = append(b.docParseDiags[r.path], r.diagnostics...)
		}
		if r.doc != nil {
			b.Docs = append(b.Docs, r.doc)
			b.DocByPath[r.doc.Path] = r.doc
			if r.doc.Concept != nil {
				b.Concepts = append(b.Concepts, r.doc.Concept)
				b.ConceptByPath[r.doc.Concept.Path] = r.doc.Concept
			}
		}
	}

	sort.Slice(b.Docs, func(i, j int) bool { return b.Docs[i].Path < b.Docs[j].Path })
	sort.Slice(b.Concepts, func(i, j int) bool { return b.Concepts[i].Path < b.Concepts[j].Path })

	return ctx.Err()
}

func scanBundleBodies(ctx context.Context, b *Bundle, requestedWorkers int) error {
	var toScan []*Document
	for _, doc := range b.Docs {
		if !doc.scanned {
			toScan = append(toScan, doc)
		}
	}
	if len(toScan) == 0 {
		return ctx.Err()
	}

	scanDiags := make([][]Diagnostic, len(toScan))
	workers := resolveWorkerCount(requestedWorkers, len(toScan))
	var nextIdx atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for {
				if ctx.Err() != nil {
					return
				}
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(toScan) {
					return
				}
				scanDiags[idx] = scanDocumentBody(toScan[idx])
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}

	for i, diags := range scanDiags {
		if len(diags) > 0 {
			p := toScan[i].Path
			b.docParseDiags[p] = append(b.docParseDiags[p], diags...)
		}
	}
	return nil
}

func (b *Bundle) assembleRawDiagnostics() {
	sortedFiles := make([]string, 0, len(b.Files))
	for p := range b.Files {
		sortedFiles = append(sortedFiles, p)
	}
	sort.Strings(sortedFiles)
	caseDiags := detectCaseCollisions(sortedFiles)

	docDiagKeys := make([]string, 0, len(b.docParseDiags))
	for p := range b.docParseDiags {
		docDiagKeys = append(docDiagKeys, p)
	}
	sort.Strings(docDiagKeys)

	total := len(b.walkDiags) + len(caseDiags) + len(b.policyParseDiags) + len(b.graphDiags)
	for _, k := range docDiagKeys {
		total += len(b.docParseDiags[k])
	}

	raw := make([]Diagnostic, 0, total)
	raw = append(raw, b.walkDiags...)
	raw = append(raw, caseDiags...)
	for _, k := range docDiagKeys {
		raw = append(raw, b.docParseDiags[k]...)
	}
	raw = append(raw, b.policyParseDiags...)
	raw = append(raw, b.graphDiags...)

	b.rawDiagnostics = raw
	b.hasRawDiagnostics = true
}

// WithFile returns a new Bundle with relPath added or replaced in memory by
// content, re-running link graph resolution, fragment validation, and policy
// evaluation without touching disk or mutating b.
//
// Embedded hosts can use WithFile to dry-run validation on candidate edits
// (for example after frontmatter.SpliceScalar) before persisting changes to
// disk. Unchanged documents reuse their parsed AST and Markdown scan results
// without re-reading disk or re-scanning unchanged bodies.
func (b *Bundle) WithFile(ctx context.Context, relPath string, content []byte) (*Bundle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b == nil {
		return nil, &BundleIOError{Path: relPath, Err: fs.ErrInvalid}
	}

	normPath, isDot, err := normalizeMemoryPath(relPath)
	if err != nil {
		return nil, &BundleIOError{Path: relPath, Err: err}
	}
	if isDot {
		return nil, &BundleIOError{Path: relPath, Err: fmt.Errorf("dot-prefixed path %q is excluded from OKF bundles: %w", relPath, fs.ErrInvalid)}
	}
	if b.Dirs[normPath] {
		return nil, &BundleIOError{Path: relPath, Err: fmt.Errorf("path %q conflicts with existing directory: %w", normPath, fs.ErrInvalid)}
	}
	for dir := path.Dir(normPath); dir != "." && dir != ""; dir = path.Dir(dir) {
		if b.Files[dir] {
			return nil, &BundleIOError{Path: relPath, Err: fmt.Errorf("parent %q conflicts with existing file: %w", dir, fs.ErrInvalid)}
		}
		if _, isSym := b.SymlinkToCanonical[dir]; isSym {
			return nil, &BundleIOError{Path: relPath, Err: fmt.Errorf("parent %q conflicts with existing file symlink: %w", dir, fs.ErrInvalid)}
		}
	}

	raw := make([]byte, len(content))
	copy(raw, content)

	asOf := b.AsOf
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	} else {
		asOf = asOf.UTC()
	}
	maxFileBytes := b.maxFileBytes
	if maxFileBytes == 0 {
		maxFileBytes = DefaultMaxFileBytes
	}

	b2 := &Bundle{
		RootDir:            b.RootDir,
		AsOf:               asOf,
		Meta:               b.Meta,
		VersionMode:        b.VersionMode,
		SpecVersion:        b.SpecVersion,
		EffectivePolicy:    clonePolicy(b.EffectivePolicy),
		DocByPath:          make(map[string]*Document, len(b.DocByPath)+1),
		ConceptByPath:      make(map[string]*Concept, len(b.ConceptByPath)+1),
		Files:              make(map[string]bool, len(b.Files)+1),
		Dirs:               make(map[string]bool, len(b.Dirs)+1),
		SymlinkToCanonical: make(map[string]string, len(b.SymlinkToCanonical)),
		skipBodyScan:       b.skipBodyScan,
		noPolicy:           b.noPolicy,
		maxFileBytes:       maxFileBytes,
		bundlePolicy:       clonePolicy(b.bundlePolicy),
		callerPolicy:       clonePolicy(b.callerPolicy),
		docParseDiags:      make(map[string][]Diagnostic, len(b.docParseDiags)+1),
	}

	for f := range b.Files {
		b2.Files[f] = true
	}
	b2.Files[normPath] = true

	for d := range b.Dirs {
		b2.Dirs[d] = true
	}
	for dir := path.Dir(normPath); dir != "." && dir != ""; dir = path.Dir(dir) {
		b2.Dirs[dir] = true
	}

	for sym, canon := range b.SymlinkToCanonical {
		if sym != normPath {
			b2.SymlinkToCanonical[sym] = canon
		}
	}

	for _, d := range b.walkDiags {
		if d.Path == normPath && (d.Code == CodeSymlinkBroken || d.Code == CodeSymlinkEscaping || d.Code == CodeSymlinkDirSkipped) {
			continue
		}
		b2.walkDiags = append(b2.walkDiags, d)
	}

	for p, diags := range b.docParseDiags {
		if p == normPath {
			continue
		}
		cp := make([]Diagnostic, len(diags))
		copy(cp, diags)
		b2.docParseDiags[p] = cp
	}
	if len(b.policyParseDiags) > 0 {
		b2.policyParseDiags = make([]Diagnostic, len(b.policyParseDiags))
		copy(b2.policyParseDiags, b.policyParseDiags)
	}

	tooLarge := maxFileBytes > 0 && int64(len(raw)) > maxFileBytes

	if normPath == "index.md" {
		if tooLarge {
			b2.docParseDiags["index.md"] = []Diagnostic{{
				Code:     CodeFileTooLarge,
				Severity: SeverityError,
				Path:     "index.md",
				Line:     1,
				Message:  fmt.Sprintf("file exceeds maximum size limit of %d bytes", maxFileBytes),
			}}
			defaultSpec := ParseSpecVersion("")
			b2.Meta = BundleMeta{}
			b2.SpecVersion = defaultSpec
			b2.VersionMode = defaultSpec.Mode()
			b2.bundlePolicy = Policy{}
			b2.policyParseDiags = nil
			b2.EffectivePolicy = MergePolicy(Policy{}, b2.callerPolicy)
		} else {
			rootDoc, meta, specVer, rootDiags := parseRootIndexBytes(raw, false)
			b2.Meta = meta
			b2.SpecVersion = specVer
			b2.VersionMode = specVer.Mode()
			if len(rootDiags) > 0 {
				b2.docParseDiags["index.md"] = rootDiags
			}
			var bundlePolicy Policy
			b2.policyParseDiags = nil
			if !b2.noPolicy && rootDoc.HasFrontmatter && rootDoc.Frontmatter != nil {
				var policyDiags []Diagnostic
				bundlePolicy, policyDiags = ParsePolicy(rootDoc)
				b2.policyParseDiags = policyDiags
			}
			b2.bundlePolicy = bundlePolicy
			b2.EffectivePolicy = MergePolicy(bundlePolicy, b2.callerPolicy)
			b2.DocByPath["index.md"] = rootDoc
		}
	}

	// Clone all unchanged documents (or re-parse from RawBytes if index.md changed SpecVersion).
	reparseAll := normPath == "index.md" && b2.SpecVersion != b.SpecVersion
	for _, origDoc := range b.Docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if origDoc.Path == normPath {
			continue
		}
		var doc *Document
		if reparseAll {
			var diags []Diagnostic
			doc, diags = parseDocumentBytes(origDoc.Path, origDoc.RawBytes, b2.SpecVersion, b2.AsOf, b2.skipBodyScan)
			if len(diags) > 0 {
				b2.docParseDiags[origDoc.Path] = diags
			} else {
				delete(b2.docParseDiags, origDoc.Path)
			}
		} else {
			doc = cloneDocumentForGraph(origDoc)
		}
		b2.DocByPath[doc.Path] = doc
		if doc.Concept != nil {
			b2.ConceptByPath[doc.Concept.Path] = doc.Concept
		}
	}

	// Parse the candidate non-root Markdown file (non-Markdown files only update Files/Dirs).
	if normPath != "index.md" && strings.HasSuffix(normPath, ".md") {
		if tooLarge {
			b2.docParseDiags[normPath] = []Diagnostic{{
				Code:     CodeFileTooLarge,
				Severity: SeverityError,
				Path:     normPath,
				Line:     1,
				Message:  fmt.Sprintf("file exceeds maximum size limit of %d bytes", maxFileBytes),
			}}
		} else {
			newDoc, newDiags := parseDocumentBytes(normPath, raw, b2.SpecVersion, b2.AsOf, b2.skipBodyScan)
			if len(newDiags) > 0 {
				b2.docParseDiags[normPath] = newDiags
			}
			b2.DocByPath[newDoc.Path] = newDoc
			if newDoc.Concept != nil {
				b2.ConceptByPath[newDoc.Concept.Path] = newDoc.Concept
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	b2.Docs = make([]*Document, 0, len(b2.DocByPath))
	for _, d := range b2.DocByPath {
		b2.Docs = append(b2.Docs, d)
	}
	sort.Slice(b2.Docs, func(i, j int) bool { return b2.Docs[i].Path < b2.Docs[j].Path })

	b2.Concepts = make([]*Concept, 0, len(b2.ConceptByPath))
	for _, c := range b2.ConceptByPath {
		b2.Concepts = append(b2.Concepts, c)
	}
	sort.Slice(b2.Concepts, func(i, j int) bool { return b2.Concepts[i].Path < b2.Concepts[j].Path })

	eg := newEdgeGraph()
	b2.resolveFrontmatterRefs(eg)
	if !b2.skipBodyScan {
		b2.validateBodyLinks(eg)
	}
	b2.finalizeEdges()
	b2.assembleRawDiagnostics()
	b2.applyPolicy()
	return b2, nil
}

// cloneDocumentForGraph makes a lightweight copy of doc (and its Concept if
// present), resetting only graph-derived fields (ExternalLinks, SupersededBy,
// ComputationPath, Attestable) while sharing immutable RawBytes, Frontmatter,
// and Scan storage.
func cloneDocumentForGraph(orig *Document) *Document {
	docCopy := *orig
	docCopy.ExternalLinks = nil
	if orig.Concept != nil {
		cCopy := *orig.Concept
		cCopy.Doc = &docCopy
		cCopy.SupersededBy = ""
		cCopy.ComputationPath = ""
		cCopy.Attestable = false
		docCopy.Concept = &cCopy
	}
	return &docCopy
}

func parseRootIndexBytes(raw []byte, skipBodyScan bool) (*Document, BundleMeta, SpecVersion, []Diagnostic) {
	fmDoc, fmErr := frontmatter.Parse(raw)
	rootDoc := &Document{
		Path:     "index.md",
		Kind:     DocIndex,
		RawBytes: raw,
	}
	var meta BundleMeta
	specVer := ParseSpecVersion("")
	var diags []Diagnostic
	if fmErr != nil {
		rootDoc.ParseErr = true
		diags = append(diags, diagnosticFromParseErr("index.md", fmErr))
		if !skipBodyScan {
			rootDoc.setScan(mdscan.Scan(raw, 0, 1))
		}
		return rootDoc, meta, specVer, diags
	}
	rootDoc.HasFrontmatter = fmDoc.HasFrontmatter
	rootDoc.Frontmatter = fmDoc.Root
	rootDoc.BodyStart = fmDoc.BodyStart
	rootDoc.BodyStartLine = fmDoc.BodyStartLine
	if !skipBodyScan {
		rootDoc.setScan(mdscan.Scan(raw, fmDoc.BodyStart, fmDoc.BodyStartLine))
	}
	if fmDoc.HasFrontmatter && fmDoc.Root != nil {
		var metaDiags []Diagnostic
		meta, specVer, metaDiags = parseBundleMeta(fmDoc.Root)
		diags = append(diags, metaDiags...)
	}
	return rootDoc, meta, specVer, diags
}

// ParseDocumentBytes parses and validates a single Markdown document in memory
// without touching the filesystem. relPath is the bundle-relative slash path
// (such as "index.md", "log.md", "sub/index.md", or "tables/orders.md") used
// for OKF reserved-filename rules and diagnostics.
func ParseDocumentBytes(relPath string, raw []byte, opts ParseOptions) (*Document, []Diagnostic) {
	normPath := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	normPath = strings.TrimPrefix(normPath, "/")
	if normPath != "" {
		normPath = path.Clean(normPath)
		if normPath == "." {
			normPath = ""
		}
	}

	asOf := opts.AsOf
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	} else {
		asOf = asOf.UTC()
	}

	specVer := SpecVersionFromMode(opts.VersionMode)
	if opts.SpecVersion != nil {
		specVer = *opts.SpecVersion
	}

	var doc *Document
	var diags []Diagnostic
	if normPath == "index.md" {
		doc, _, _, diags = parseRootIndexBytes(raw, opts.SkipBodyScan)
	} else {
		doc, diags = parseDocumentBytes(normPath, raw, specVer, asOf, opts.SkipBodyScan)
	}
	SortDiagnostics(diags)
	return doc, diags
}

func parseMarkdownFromSource(src bundleSource, relPath string, specVer SpecVersion, asOf time.Time, skipBodyScan bool, maxFileBytes int64) (*Document, []Diagnostic) {
	raw, tooLarge, err := src.readFile(relPath, maxFileBytes)
	if tooLarge {
		return nil, []Diagnostic{{
			Code:     CodeFileTooLarge,
			Severity: SeverityError,
			Path:     relPath,
			Line:     1,
			Message:  fmt.Sprintf("file exceeds maximum size limit of %d bytes", maxFileBytes),
		}}
	}
	if err != nil {
		return nil, []Diagnostic{{
			Code:     CodeIOError,
			Severity: SeverityError,
			Path:     relPath,
			Message:  fmt.Sprintf("cannot read file: %v", err),
		}}
	}
	return parseDocumentBytes(relPath, raw, specVer, asOf, skipBodyScan)
}

func parseDocumentBytes(relPath string, raw []byte, specVer SpecVersion, asOf time.Time, skipBodyScan bool) (*Document, []Diagnostic) {
	base := path.Base(relPath)
	fmDoc, fmErr := frontmatter.Parse(raw)

	// Reserved filename: log.md (§3.1, §9).
	if base == "log.md" {
		doc := &Document{
			Path:     relPath,
			Kind:     DocLog,
			RawBytes: raw,
		}
		var diags []Diagnostic
		if fmErr != nil {
			doc.ParseErr = true
			diags = append(diags, Diagnostic{
				Code:     CodeLogFrontmatter,
				Severity: SeverityError,
				Path:     relPath,
				Line:     1,
				Message:  "log.md must not have frontmatter",
			})
			if !skipBodyScan {
				diags = append(diags, scanDocumentBody(doc)...)
			}
			return doc, diags
		}
		doc.HasFrontmatter = fmDoc.HasFrontmatter
		doc.Frontmatter = fmDoc.Root
		doc.BodyStart = fmDoc.BodyStart
		doc.BodyStartLine = fmDoc.BodyStartLine
		if fmDoc.HasFrontmatter {
			diags = append(diags, Diagnostic{
				Code:     CodeLogFrontmatter,
				Severity: SeverityError,
				Path:     relPath,
				Line:     1,
				Message:  "log.md must not have frontmatter",
			})
		}
		if !skipBodyScan {
			diags = append(diags, scanDocumentBody(doc)...)
		}
		return doc, diags
	}

	// Reserved filename: subdirectory index.md (§3.1, §8).
	if base == "index.md" {
		doc := &Document{
			Path:     relPath,
			Kind:     DocIndex,
			RawBytes: raw,
		}
		var diags []Diagnostic
		if fmErr != nil {
			doc.ParseErr = true
			diags = append(diags, Diagnostic{
				Code:     CodeSubdirIndexFrontmatter,
				Severity: SeverityError,
				Path:     relPath,
				Line:     1,
				Message:  "subdirectory index.md must not have frontmatter",
			})
			doc.setScan(mdscan.Scan(raw, 0, 1))
			return doc, diags
		}
		doc.HasFrontmatter = fmDoc.HasFrontmatter
		doc.Frontmatter = fmDoc.Root
		doc.BodyStart = fmDoc.BodyStart
		doc.BodyStartLine = fmDoc.BodyStartLine
		// Scan index.md even under SkipBodyScan so `list --group-by dir` has section titles cheaply.
		doc.setScan(mdscan.Scan(raw, fmDoc.BodyStart, fmDoc.BodyStartLine))
		if fmDoc.HasFrontmatter {
			msg := "subdirectory index.md must not have frontmatter"
			if fmDoc.Root != nil && fmDoc.Root.Get("okf_version") != nil {
				msg = fmt.Sprintf("subdirectory index.md must not have frontmatter (did you mean --root %s?)", path.Dir(relPath))
			}
			diags = append(diags, Diagnostic{
				Code:     CodeSubdirIndexFrontmatter,
				Severity: SeverityError,
				Path:     relPath,
				Line:     1,
				Message:  msg,
			})
		}
		return doc, diags
	}

	// Non-reserved .md file.
	doc := &Document{
		Path:     relPath,
		Kind:     DocOther,
		RawBytes: raw,
	}
	if fmErr != nil {
		doc.ParseErr = true
		doc.scanned = true
		return doc, []Diagnostic{diagnosticFromParseErr(relPath, fmErr)}
	}
	doc.HasFrontmatter = fmDoc.HasFrontmatter
	doc.Frontmatter = fmDoc.Root
	doc.BodyStart = fmDoc.BodyStart
	doc.BodyStartLine = fmDoc.BodyStartLine

	if !fmDoc.HasFrontmatter || fmDoc.Root == nil {
		if !skipBodyScan {
			scanDocumentBody(doc)
		}
		if specVer.RequiresConceptType() {
			return doc, []Diagnostic{{
				Code:     CodeMissingType,
				Severity: SeverityError,
				Path:     relPath,
				Line:     1,
				Message:  "concept is missing frontmatter and required 'type' field (OKF 0.1/0.2)",
			}}
		}
		return doc, nil
	}

	typeEntry, hasTypeKey := fmDoc.Root.Lookup("type")
	if !hasTypeKey || typeEntry.Value.IsEmpty() {
		if !skipBodyScan {
			scanDocumentBody(doc)
		}
		if specVer.RequiresConceptType() {
			return doc, []Diagnostic{{
				Code:     CodeMissingType,
				Severity: SeverityError,
				Path:     relPath,
				Line:     1,
				Message:  "frontmatter is missing required 'type' field (OKF 0.1/0.2)",
			}}
		}
		return doc, nil
	}

	// OKF §3.2: `type` MUST be a non-empty string scalar; a number/bool/list is NOT a concept.
	typeVal, isTypeStr := typeEntry.Value.AsString()
	typeVal = strings.TrimSpace(typeVal)
	if !isTypeStr {
		if !skipBodyScan {
			scanDocumentBody(doc)
		}
		return doc, []Diagnostic{{
			Code:     CodeNonStringField,
			Severity: SeverityWarning,
			Path:     relPath,
			Line:     typeEntry.KeyLine,
			Message:  fmt.Sprintf("type reads as %s, not a string; quote it (file skipped as non-concept)", typeEntry.Value.TypeName()),
		}}
	}
	if typeVal == "" {
		if !skipBodyScan {
			scanDocumentBody(doc)
		}
		if specVer.RequiresConceptType() {
			return doc, []Diagnostic{{
				Code:     CodeMissingType,
				Severity: SeverityError,
				Path:     relPath,
				Line:     typeEntry.KeyLine,
				Message:  "frontmatter 'type' field is empty (OKF 0.1/0.2)",
			}}
		}
		return doc, nil
	}

	c := &Concept{
		Doc:           doc,
		Path:          relPath,
		ID:            strings.TrimSuffix(relPath, ".md"),
		Type:          typeVal,
		Status:        "stable",
		StatusKnown:   true,
		TrustTier:     TrustUnverified,
		RawBytes:      doc.RawBytes,
		BodyStart:     doc.BodyStart,
		BodyStartLine: doc.BodyStartLine,
		Frontmatter:   doc.Frontmatter,
	}
	doc.Kind = DocConcept
	doc.Concept = c

	if !skipBodyScan {
		scanDocumentBody(doc)
	}

	var diags []Diagnostic
	extractConceptFields(c, fmDoc.Root, specVer, asOf, &diags)
	return doc, diags
}

// scanDocumentBody runs mdscan.Scan on doc (syncing doc.Concept.Scan when
// present) and returns any body-scan conformance diagnostics (log.md date
// heading syntax and ordering).
func scanDocumentBody(doc *Document) []Diagnostic {
	if doc == nil || doc.scanned {
		return nil
	}
	switch doc.Kind {
	case DocOther:
		if doc.ParseErr {
			doc.scanned = true
			return nil
		}
		doc.setScan(mdscan.Scan(doc.RawBytes, doc.BodyStart, doc.BodyStartLine))
		return nil
	case DocIndex:
		if doc.ParseErr {
			doc.setScan(mdscan.Scan(doc.RawBytes, 0, 1))
			return nil
		}
		doc.setScan(mdscan.Scan(doc.RawBytes, doc.BodyStart, doc.BodyStartLine))
		return nil
	case DocLog:
		if doc.ParseErr {
			doc.setScan(mdscan.Scan(doc.RawBytes, 0, 1))
			return nil
		}
		doc.setScan(mdscan.Scan(doc.RawBytes, doc.BodyStart, doc.BodyStartLine))
		var diags []Diagnostic
		var prevDate string
		for _, h := range doc.Scan.Headings {
			if h.Level == 2 {
				heading := strings.TrimSpace(h.Text)
				if _, ok := ParseDateOnly(heading); !ok {
					diags = append(diags, Diagnostic{
						Code:     CodeLogDateHeading,
						Severity: SeverityError,
						Path:     doc.Path,
						Line:     h.Line,
						Message:  fmt.Sprintf("log.md date heading %q must use ISO 8601 YYYY-MM-DD form", heading),
					})
				} else {
					if prevDate != "" && heading > prevDate {
						diags = append(diags, Diagnostic{
							Code:     CodeLogDateOrder,
							Severity: SeverityWarning,
							Path:     doc.Path,
							Line:     h.Line,
							Message:  fmt.Sprintf("log.md should list newest date first (%s follows %s)", heading, prevDate),
						})
					}
					prevDate = heading
				}
			}
		}
		return diags
	default:
		doc.setScan(mdscan.Scan(doc.RawBytes, doc.BodyStart, doc.BodyStartLine))
		return nil
	}
}

// isValidActor checks OKF §7 actor forms: `<producer>/<version>` or `<scheme>:<id>`.
func isValidActor(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	if slash := strings.IndexByte(s, '/'); slash > 0 && slash < len(s)-1 {
		prefix := s[:slash]
		if !isAlphaNum(prefix[0]) {
			return false
		}
		for i := 1; i < len(prefix); i++ {
			c := prefix[i]
			if !(isAlphaNum(c) || c == '_' || c == '.' || c == '-') {
				return false
			}
		}
		return true
	}
	if colon := strings.IndexByte(s, ':'); colon > 0 && colon < len(s)-1 {
		scheme := s[:colon]
		if !isAlpha(scheme[0]) {
			return false
		}
		for i := 1; i < len(scheme); i++ {
			c := scheme[i]
			if !(isAlphaNum(c) || c == '_' || c == '.' || c == '+' || c == '-') {
				return false
			}
		}
		return true
	}
	return false
}

func isAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isAlphaNum(c byte) bool {
	return isAlpha(c) || (c >= '0' && c <= '9')
}

func validateUsageWindow(filePath string, node *frontmatter.Node, diags *[]Diagnostic) {
	if node == nil || node.Kind != frontmatter.KindMapping {
		return
	}
	for _, key := range []string{"from", "to"} {
		if e, ok := node.Lookup(key); ok && !e.Value.IsEmpty() {
			if s, ok := e.Value.AsString(); ok && strings.TrimSpace(s) != "" {
				if _, _, err := ParseTimestamp(s); err != nil {
					*diags = append(*diags, Diagnostic{
						Code:     CodeInvalidTimestamp,
						Severity: SeverityWarning,
						Path:     filePath,
						Line:     e.KeyLine,
						Message:  fmt.Sprintf("invalid usage_window.%s timestamp %q", key, s),
					})
				}
			} else {
				*diags = append(*diags, Diagnostic{
					Code:     CodeInvalidTimestamp,
					Severity: SeverityWarning,
					Path:     filePath,
					Line:     e.KeyLine,
					Message:  fmt.Sprintf("invalid usage_window.%s (%s)", key, e.Value.TypeName()),
				})
			}
		}
	}
}

func computeTrustTier(gen *ActorEvent, verified []ActorEvent) string {
	tier := TrustUnverified
	for _, v := range verified {
		if !v.HasAt {
			continue
		}
		if gen != nil && gen.HasAt && v.At.Before(gen.At) {
			continue
		}
		if strings.HasPrefix(v.By, "human:") {
			return TrustHumanReviewed
		}
		tier = TrustMachineConfirmed
	}
	return tier
}

func diagnosticFromParseErr(relPath string, err error) Diagnostic {
	var pe *frontmatter.ParseError
	if errors.As(err, &pe) {
		return Diagnostic{
			Code:     pe.Code,
			Severity: SeverityError,
			Path:     relPath,
			Line:     pe.Line,
			Message:  pe.Message,
		}
	}
	return Diagnostic{
		Code:     frontmatter.CodeSyntaxError,
		Severity: SeverityError,
		Path:     relPath,
		Line:     1,
		Message:  err.Error(),
	}
}
