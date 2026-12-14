package okf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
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
	AsOf         time.Time
	Workers      int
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
	VersionMode  VersionMode
	AsOf         time.Time
	SkipBodyScan bool
}

// Load walks, parses, indexes, and validates an OKF bundle rooted at rootDir
// using context.Background.
func Load(rootDir string, opts LoadOptions) (*Bundle, error) {
	return LoadContext(context.Background(), rootDir, opts)
}

// LoadContext walks, parses, indexes, and validates an OKF bundle rooted at
// rootDir, checking ctx cancellation during directory traversal and worker
// execution. Fatal root I/O errors return *BundleIOError; cancellation returns
// ctx.Err().
func LoadContext(ctx context.Context, rootDir string, opts LoadOptions) (*Bundle, error) {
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

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, &BundleIOError{Path: rootDir, Err: err}
	}
	defer root.Close()

	b := &Bundle{
		RootDir:            rootDir,
		AsOf:               opts.AsOf,
		DocByPath:          make(map[string]*Document),
		ConceptByPath:      make(map[string]*Concept),
		Files:              make(map[string]bool),
		Dirs:               make(map[string]bool),
		SymlinkToCanonical: make(map[string]string),
	}

	// Phase 1: Walk bundle tree using root.FS(), building a case-sensitive inventory.
	var regularFiles []string
	var symlinks []string

	walkErr := fs.WalkDir(root.FS(), ".", func(relPath string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if relPath == "." {
				return err
			}
			b.Diagnostics = append(b.Diagnostics, Diagnostic{
				Code:     CodeSymlinkBroken,
				Severity: SeverityWarning,
				Path:     relPath,
				Message:  fmt.Sprintf("cannot read entry: %v", err),
			})
			return nil
		}
		if relPath == "." {
			return nil
		}

		name := d.Name()
		// OKF §3.2 rule 4: Files and directories whose names start with '.' are not part of the bundle.
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if opts.SkipPath != nil && opts.SkipPath(relPath, d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		typ := d.Type()
		if typ&fs.ModeSymlink != 0 {
			symlinks = append(symlinks, relPath)
			return nil
		}
		if d.IsDir() {
			b.Dirs[relPath] = true
			return nil
		}
		if typ.IsRegular() {
			b.Files[relPath] = true
			regularFiles = append(regularFiles, relPath)
		}
		return nil
	})
	if walkErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &BundleIOError{Path: rootDir, Err: walkErr}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	sort.Strings(regularFiles)
	sort.Strings(symlinks)

	// Detect case collisions (possible on case-sensitive filesystems; warned per OKF §6).
	lowerSeen := make(map[string]string, len(regularFiles))
	for _, p := range regularFiles {
		lp := strings.ToLower(p)
		if first, dup := lowerSeen[lp]; dup {
			b.Diagnostics = append(b.Diagnostics, Diagnostic{
				Code:     CodeCaseCollision,
				Severity: SeverityWarning,
				Path:     p,
				Message:  fmt.Sprintf("path differs from %q only by case", first),
			})
		} else {
			lowerSeen[lp] = p
		}
	}

	// Resolve symlinks safely via os.Root.
	regularInfoCache := make(map[string]os.FileInfo)
	getRegularInfo := func(p string) (os.FileInfo, bool) {
		if fi, ok := regularInfoCache[p]; ok {
			return fi, true
		}
		fi, err := root.Lstat(p)
		if err != nil {
			return nil, false
		}
		regularInfoCache[p] = fi
		return fi, true
	}

	for _, symPath := range symlinks {
		info, statErr := root.Stat(symPath)
		if statErr != nil {
			target, rlErr := root.Readlink(symPath)
			if rlErr == nil && isEscapingTarget(symPath, target) {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodeSymlinkEscaping,
					Severity: SeverityWarning,
					Path:     symPath,
					Message:  fmt.Sprintf("symlink %q escapes bundle root", target),
				})
			} else {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodeSymlinkBroken,
					Severity: SeverityWarning,
					Path:     symPath,
					Message:  fmt.Sprintf("broken symlink: %v", statErr),
				})
			}
			continue
		}

		if info.IsDir() {
			b.Diagnostics = append(b.Diagnostics, Diagnostic{
				Code:     CodeSymlinkDirSkipped,
				Severity: SeverityWarning,
				Path:     symPath,
				Message:  "directory symlink skipped during bundle walk",
			})
			continue
		}

		canonPath, ok := resolveCanonicalSymlink(root, symPath, b.Files, info, getRegularInfo)
		if ok {
			b.SymlinkToCanonical[symPath] = canonPath
		}
	}

	// Phase 2: Load root index.md first (if present) to determine okf_version, bundle metadata, and x-knopher policy.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var bundlePolicy Policy
	if b.Files["index.md"] {
		raw, tooLarge, err := readFileBounded(root, "index.md", maxFileBytes)
		if tooLarge {
			b.Diagnostics = append(b.Diagnostics, Diagnostic{
				Code:     CodeFileTooLarge,
				Severity: SeverityError,
				Path:     "index.md",
				Line:     1,
				Message:  fmt.Sprintf("file exceeds maximum size limit of %d bytes", maxFileBytes),
			})
		} else if err != nil {
			b.Diagnostics = append(b.Diagnostics, Diagnostic{
				Code:     frontmatter.CodeSyntaxError,
				Severity: SeverityError,
				Path:     "index.md",
				Line:     1,
				Message:  fmt.Sprintf("cannot read index.md: %v", err),
			})
		} else {
			rootDoc, meta, mode, rootDiags := parseRootIndexBytes(raw, false)
			b.Meta = meta
			b.VersionMode = mode
			b.Diagnostics = append(b.Diagnostics, rootDiags...)
			if !opts.NoPolicy && rootDoc.HasFrontmatter && rootDoc.Frontmatter != nil {
				bundlePolicy = ParsePolicyFromRootIndex(rootDoc.Frontmatter)
			}
			b.Docs = append(b.Docs, rootDoc)
			b.DocByPath["index.md"] = rootDoc
		}
	}

	b.EffectivePolicy = MergePolicy(bundlePolicy, opts.Policy)

	// Phase 3: Fan out reading and parsing of all remaining .md files across a bounded worker pool.
	var mdFiles []string
	for _, p := range regularFiles {
		if strings.HasSuffix(p, ".md") && p != "index.md" {
			mdFiles = append(mdFiles, p)
		}
	}

	type fileResult struct {
		doc         *Document
		diagnostics []Diagnostic
	}
	results := make([]fileResult, len(mdFiles))

	workers := opts.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if workers > len(mdFiles) {
		workers = len(mdFiles)
	}
	if workers < 1 {
		workers = 1
	}

	if len(mdFiles) > 0 {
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
					doc, diags := parseMarkdownFile(root, p, b.VersionMode, b.AsOf, opts.SkipBodyScan, maxFileBytes)
					results[idx] = fileResult{doc: doc, diagnostics: diags}
				}
			})
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	for _, r := range results {
		if len(r.diagnostics) > 0 {
			b.Diagnostics = append(b.Diagnostics, r.diagnostics...)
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

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Phase 4: Build document + concept edge graphs and evaluate opt-in policy checks.
	if !opts.SkipBodyScan {
		b.buildGraphAndValidateLinks()
		b.applyPolicy()
	}

	SortDiagnostics(b.Diagnostics)
	return b, nil
}

func isEscapingTarget(symPath, target string) bool {
	if filepath.IsAbs(target) || strings.HasPrefix(target, "/") {
		return true
	}
	fromDir := path.Dir(symPath)
	if fromDir == "." {
		fromDir = ""
	}
	_, escaped := resolveLexical(fromDir, filepath.ToSlash(target), false)
	return escaped
}

func resolveCanonicalSymlink(
	root *os.Root,
	symPath string,
	regularFiles map[string]bool,
	symInfo os.FileInfo,
	getRegularInfo func(string) (os.FileInfo, bool),
) (string, bool) {
	cur := symPath
	for hops := 0; hops < 16; hops++ {
		target, err := root.Readlink(cur)
		if err != nil {
			break
		}
		if isEscapingTarget(cur, target) {
			return "", false
		}
		fromDir := path.Dir(cur)
		if fromDir == "." {
			fromDir = ""
		}
		next, escaped := resolveLexical(fromDir, filepath.ToSlash(target), false)
		if escaped || next == "" {
			return "", false
		}
		if regularFiles[next] {
			return next, true
		}
		if lfi, err := root.Lstat(next); err == nil && lfi.Mode()&os.ModeSymlink != 0 {
			cur = next
			continue
		}
		break
	}
	for p := range regularFiles {
		if fi, ok := getRegularInfo(p); ok && os.SameFile(symInfo, fi) {
			return p, true
		}
	}
	return "", false
}

func parseBundleMeta(root *frontmatter.Node) (BundleMeta, VersionMode, []Diagnostic) {
	var meta BundleMeta
	var diags []Diagnostic

	if e, ok := root.Lookup("okf_version"); ok && !e.Value.IsEmpty() {
		if v, ok := e.Value.AsString(); ok {
			meta.OKFVersion = strings.TrimSpace(v)
		} else {
			if txt, ok := e.Value.ScalarText(); ok {
				meta.OKFVersion = strings.TrimSpace(txt)
			}
			diags = append(diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     "index.md",
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("okf_version reads as %s, not a string; quote it (e.g. okf_version: \"0.3\")", e.Value.TypeName()),
			})
		}
	}
	if v, ok := root.Get("title").AsString(); ok {
		meta.Title = strings.TrimSpace(v)
	}
	if v, ok := root.Get("description").AsString(); ok {
		meta.Description = strings.TrimSpace(v)
	}
	if v, ok := root.Get("license").AsString(); ok {
		meta.License = strings.TrimSpace(v)
	}

	mode := classifyVersion(meta.OKFVersion)
	return meta, mode, diags
}

func classifyVersion(v string) VersionMode {
	if v == "" {
		return VersionUnversioned
	}
	if v == "0.1" || v == "0.2" || strings.HasPrefix(v, "0.1.") || strings.HasPrefix(v, "0.2.") {
		return VersionLegacy
	}
	return Version03
}

func readFileBounded(root *os.Root, relPath string, maxBytes int64) ([]byte, bool, error) {
	f, err := root.Open(relPath)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	return readBounded(f, maxBytes)
}

func readBounded(f *os.File, maxBytes int64) ([]byte, bool, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if maxBytes > 0 && fi.Size() > maxBytes {
		return nil, true, nil
	}

	if maxBytes <= 0 {
		raw, err := io.ReadAll(f)
		return raw, false, err
	}

	// Compute an overflow-safe upper cap in int (at most maxBytes+1 so we can
	// detect a file growing past maxBytes without unbounded allocation, clamped
	// to math.MaxInt for 32-bit platforms and maxBytes == math.MaxInt64).
	var maxCap int
	if maxBytes >= int64(math.MaxInt) {
		maxCap = math.MaxInt
	} else {
		maxCap = int(maxBytes) + 1
	}

	// Read directly into a single preallocated buffer (matching os.ReadFile),
	// capping growth at maxCap so files that grow concurrently cannot trigger
	// unbounded allocations.
	size := fi.Size()
	var initCap int
	switch {
	case size <= 0:
		initCap = 512
	case size >= int64(maxCap):
		initCap = maxCap
	default:
		initCap = int(size) + 1
	}
	if initCap < 512 {
		initCap = 512
	}
	if initCap > maxCap {
		initCap = maxCap
	}

	buf := make([]byte, 0, initCap)
	for {
		if len(buf) == cap(buf) {
			if int64(len(buf)) > maxBytes {
				return nil, true, nil
			}
			if cap(buf) >= maxCap {
				var probe [1]byte
				n, rerr := f.Read(probe[:])
				if n > 0 {
					return nil, true, nil
				}
				if rerr == io.EOF {
					return buf, false, nil
				}
				if rerr != nil {
					return nil, false, rerr
				}
				continue
			}
			var nextCap int
			if cap(buf) > maxCap/2 {
				nextCap = maxCap
			} else {
				nextCap = cap(buf) * 2
			}
			grown := make([]byte, len(buf), nextCap)
			copy(grown, buf)
			buf = grown
		}
		n, rerr := f.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if int64(len(buf)) > maxBytes {
			return nil, true, nil
		}
		if rerr == io.EOF {
			return buf, false, nil
		}
		if rerr != nil {
			return nil, false, rerr
		}
	}
}

func parseRootIndexBytes(raw []byte, skipBodyScan bool) (*Document, BundleMeta, VersionMode, []Diagnostic) {
	fmDoc, fmErr := frontmatter.Parse(raw)
	rootDoc := &Document{
		Path:     "index.md",
		Kind:     DocIndex,
		RawBytes: raw,
	}
	var meta BundleMeta
	mode := VersionUnversioned
	var diags []Diagnostic
	if fmErr != nil {
		rootDoc.ParseErr = true
		diags = append(diags, diagnosticFromParseErr("index.md", fmErr))
		if !skipBodyScan {
			rootDoc.Scan = mdscan.Scan(raw, 0, 1)
		}
		return rootDoc, meta, mode, diags
	}
	rootDoc.HasFrontmatter = fmDoc.HasFrontmatter
	rootDoc.Frontmatter = fmDoc.Root
	rootDoc.BodyStart = fmDoc.BodyStart
	rootDoc.BodyStartLine = fmDoc.BodyStartLine
	if !skipBodyScan {
		rootDoc.Scan = mdscan.Scan(raw, fmDoc.BodyStart, fmDoc.BodyStartLine)
	}
	if fmDoc.HasFrontmatter && fmDoc.Root != nil {
		var metaDiags []Diagnostic
		meta, mode, metaDiags = parseBundleMeta(fmDoc.Root)
		diags = append(diags, metaDiags...)
	}
	return rootDoc, meta, mode, diags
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

	var doc *Document
	var diags []Diagnostic
	if normPath == "index.md" {
		doc, _, _, diags = parseRootIndexBytes(raw, opts.SkipBodyScan)
	} else {
		doc, diags = parseDocumentBytes(normPath, raw, opts.VersionMode, asOf, opts.SkipBodyScan)
	}
	SortDiagnostics(diags)
	return doc, diags
}

func parseMarkdownFile(root *os.Root, relPath string, mode VersionMode, asOf time.Time, skipBodyScan bool, maxFileBytes int64) (*Document, []Diagnostic) {
	raw, tooLarge, err := readFileBounded(root, relPath, maxFileBytes)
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
			Code:     frontmatter.CodeSyntaxError,
			Severity: SeverityError,
			Path:     relPath,
			Line:     1,
			Message:  fmt.Sprintf("cannot read file: %v", err),
		}}
	}
	return parseDocumentBytes(relPath, raw, mode, asOf, skipBodyScan)
}

func parseDocumentBytes(relPath string, raw []byte, mode VersionMode, asOf time.Time, skipBodyScan bool) (*Document, []Diagnostic) {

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
				doc.Scan = mdscan.Scan(raw, 0, 1)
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
			doc.Scan = mdscan.Scan(raw, fmDoc.BodyStart, fmDoc.BodyStartLine)
			var prevDate string
			for _, h := range doc.Scan.Headings {
				if h.Level == 2 {
					heading := strings.TrimSpace(h.Text)
					if _, ok := ParseDateOnly(heading); !ok {
						diags = append(diags, Diagnostic{
							Code:     CodeLogDateHeading,
							Severity: SeverityError,
							Path:     relPath,
							Line:     h.Line,
							Message:  fmt.Sprintf("log.md date heading %q must use ISO 8601 YYYY-MM-DD form", heading),
						})
					} else {
						if prevDate != "" && heading > prevDate {
							diags = append(diags, Diagnostic{
								Code:     CodeLogDateOrder,
								Severity: SeverityWarning,
								Path:     relPath,
								Line:     h.Line,
								Message:  fmt.Sprintf("log.md should list newest date first (%s follows %s)", heading, prevDate),
							})
						}
						prevDate = heading
					}
				}
			}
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
			doc.Scan = mdscan.Scan(raw, 0, 1)
			return doc, diags
		}
		doc.HasFrontmatter = fmDoc.HasFrontmatter
		doc.Frontmatter = fmDoc.Root
		doc.BodyStart = fmDoc.BodyStart
		doc.BodyStartLine = fmDoc.BodyStartLine
		// Scan index.md even under SkipBodyScan so `list --group-by dir` has section titles cheaply.
		doc.Scan = mdscan.Scan(raw, fmDoc.BodyStart, fmDoc.BodyStartLine)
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
		return doc, []Diagnostic{diagnosticFromParseErr(relPath, fmErr)}
	}
	doc.HasFrontmatter = fmDoc.HasFrontmatter
	doc.Frontmatter = fmDoc.Root
	doc.BodyStart = fmDoc.BodyStart
	doc.BodyStartLine = fmDoc.BodyStartLine
	if !skipBodyScan {
		doc.Scan = mdscan.Scan(raw, fmDoc.BodyStart, fmDoc.BodyStartLine)
	}

	if !fmDoc.HasFrontmatter || fmDoc.Root == nil {
		if mode == VersionLegacy {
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
		if mode == VersionLegacy {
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
		return doc, []Diagnostic{{
			Code:     CodeNonStringField,
			Severity: SeverityWarning,
			Path:     relPath,
			Line:     typeEntry.KeyLine,
			Message:  fmt.Sprintf("type reads as %s, not a string; quote it (file skipped as non-concept)", typeEntry.Value.TypeName()),
		}}
	}
	if typeVal == "" {
		if mode == VersionLegacy {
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
		Path:          relPath,
		ID:            strings.TrimSuffix(relPath, ".md"),
		Type:          typeVal,
		Status:        "stable",
		StatusKnown:   true,
		TrustTier:     TrustUnverified,
		RawBytes:      raw,
		BodyStart:     fmDoc.BodyStart,
		BodyStartLine: fmDoc.BodyStartLine,
		Frontmatter:   fmDoc.Root,
		Scan:          doc.Scan,
	}
	doc.Kind = DocConcept
	doc.Concept = c

	var diags []Diagnostic
	extractConceptFields(c, fmDoc.Root, mode, asOf, &diags)
	return doc, diags
}

func extractConceptFields(c *Concept, root *frontmatter.Node, mode VersionMode, asOf time.Time, diags *[]Diagnostic) {
	// Strict string fields with type diagnostics per OKF §4 / §11.2.
	if e, ok := root.Lookup("title"); ok && !e.Value.IsEmpty() {
		if v, ok := e.Value.AsString(); ok {
			c.Title = strings.TrimSpace(v)
		} else {
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("title reads as %s, not a string; quote it", e.Value.TypeName()),
			})
		}
	}
	if e, ok := root.Lookup("description"); ok && !e.Value.IsEmpty() {
		if v, ok := e.Value.AsString(); ok {
			c.Description = strings.TrimSpace(v)
		} else {
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("description reads as %s, not a string; quote it", e.Value.TypeName()),
			})
		}
	}
	if e, ok := root.Lookup("resource"); ok && !e.Value.IsEmpty() {
		if v, ok := e.Value.AsString(); ok && strings.TrimSpace(v) != "" {
			c.Resource = strings.TrimSpace(v)
			c.pathRefs = append(c.pathRefs, pathFieldRef{kind: EdgeResource, raw: c.Resource, line: e.KeyLine})
		} else {
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("resource holds a path or URI; it reads as %s", e.Value.TypeName()),
			})
		}
	}

	// tags (§4.1 & §11.2 rule 2: accept single scalar as 1-item list without comma-splitting, with spec warning).
	if e, ok := root.Lookup("tags"); ok && !e.Value.IsEmpty() {
		if e.Value.Kind == frontmatter.KindScalar {
			if v, ok := e.Value.AsString(); ok && strings.TrimSpace(v) != "" {
				c.Tags = append(c.Tags, strings.TrimSpace(v))
				*diags = append(*diags, Diagnostic{
					Code:     CodeScalarTags,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     e.KeyLine,
					Message:  "write tags as a YAML list; a scalar reads as one tag",
				})
			} else {
				*diags = append(*diags, Diagnostic{
					Code:     CodeNonStringField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     e.KeyLine,
					Message:  fmt.Sprintf("tags must be a list of strings, found %s", e.Value.TypeName()),
				})
			}
		} else if e.Value.Kind == frontmatter.KindSequence {
			nonStringWarned := false
			for _, item := range e.Value.Items {
				if item.IsEmpty() {
					continue
				}
				if v, ok := item.AsString(); ok && strings.TrimSpace(v) != "" {
					c.Tags = append(c.Tags, strings.TrimSpace(v))
				} else if txt, ok := item.ScalarText(); ok && strings.TrimSpace(txt) != "" {
					c.Tags = append(c.Tags, strings.TrimSpace(txt))
					if !nonStringWarned {
						nonStringWarned = true
						*diags = append(*diags, Diagnostic{
							Code:     CodeNonStringField,
							Severity: SeverityWarning,
							Path:     c.Path,
							Line:     item.Line,
							Message:  fmt.Sprintf("tag reads as %s, not a string; quote it", item.TypeName()),
						})
					}
				} else if !nonStringWarned {
					nonStringWarned = true
					*diags = append(*diags, Diagnostic{
						Code:     CodeNonStringField,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     item.Line,
						Message:  fmt.Sprintf("tag must be a string, found %s", item.TypeName()),
					})
				}
			}
		} else {
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("tags must be a YAML list of strings, found %s", e.Value.TypeName()),
			})
		}
	}

	// status (§5.4).
	if e, ok := root.Lookup("status"); ok && !e.Value.IsEmpty() {
		if v, ok := e.Value.AsString(); ok {
			s := strings.TrimSpace(v)
			if s != "" {
				c.Status = s
				switch s {
				case "draft", "stable", "deprecated":
					c.StatusKnown = true
				default:
					c.StatusKnown = false
					*diags = append(*diags, Diagnostic{
						Code:     CodeUnknownStatus,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     e.KeyLine,
						Message:  fmt.Sprintf("unknown status value %q (expected draft, stable, or deprecated)", s),
					})
				}
			}
		} else {
			if txt, ok := e.Value.ScalarText(); ok {
				c.Status = txt
			}
			c.StatusKnown = false
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("status reads as %s, not a string; quote it", e.Value.TypeName()),
			})
		}
	}

	// superseded_by (§5.4).
	if e, ok := root.Lookup("superseded_by"); ok && !e.Value.IsEmpty() {
		if v, ok := e.Value.AsString(); ok && strings.TrimSpace(v) != "" {
			c.SupersededByRaw = strings.TrimSpace(v)
			c.SupersededByLine = e.KeyLine
			if c.Status != "deprecated" {
				*diags = append(*diags, Diagnostic{
					Code:     CodeSupersededNotDeprecated,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     e.KeyLine,
					Message:  fmt.Sprintf("superseded_by is set but status is %q (only meaningful with status: deprecated)", c.Status),
				})
			}
			c.pathRefs = append(c.pathRefs, pathFieldRef{kind: EdgeSupersededBy, raw: c.SupersededByRaw, line: e.KeyLine})
		} else {
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("superseded_by holds a path or URI; it reads as %s", e.Value.TypeName()),
			})
		}
	}

	// stale_after (§5.5 & §11.2: empty mapping {} is NOT empty, and unparseable stale_after is NEVER fresh).
	if e, ok := root.Lookup("stale_after"); ok && !e.Value.IsEmpty() {
		v, ok := e.Value.AsString()
		if !ok {
			c.Stale = true
			c.StaleMalformed = true
			if txt, hasTxt := e.Value.ScalarText(); hasTxt {
				c.StaleAfterRaw = txt
			}
			*diags = append(*diags, Diagnostic{
				Code:     CodeInvalidTimestamp,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("malformed stale_after (%s): treated as stale", e.Value.TypeName()),
			})
		} else {
			c.StaleAfterRaw = strings.TrimSpace(v)
			ts, _, err := ParseTimestamp(c.StaleAfterRaw)
			if err != nil {
				c.Stale = true
				c.StaleMalformed = true
				*diags = append(*diags, Diagnostic{
					Code:     CodeInvalidTimestamp,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     e.KeyLine,
					Message:  fmt.Sprintf("malformed stale_after timestamp %q: treated as stale", c.StaleAfterRaw),
				})
			} else {
				c.StaleAfter = &ts
				if !asOf.Before(ts) {
					// Mark stale unconditionally for search/show/list/stats;
					// okf/stale-concept diagnostic is gated by Policy.CheckStale so CI doesn't time-bomb.
					c.Stale = true
				}
			}
		}
	}

	// generated (§5.2 & §7) with v0.1 `timestamp` fallback (Appendix B.1).
	if e, ok := root.Lookup("generated"); ok && !e.Value.IsEmpty() {
		if e.Value.Kind != frontmatter.KindMapping {
			*diags = append(*diags, Diagnostic{
				Code:     CodeMissingRequiredField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  "generated must be a mapping with required 'by' key",
			})
		} else {
			byNode := e.Value.Get("by")
			byVal, hasBy := byNode.AsString()
			byVal = strings.TrimSpace(byVal)
			if !hasBy || byVal == "" {
				*diags = append(*diags, Diagnostic{
					Code:     CodeMissingRequiredField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     e.KeyLine,
					Message:  "generated is missing required 'by' key",
				})
			} else {
				if !isValidActor(byVal) {
					*diags = append(*diags, Diagnostic{
						Code:     CodeInvalidActor,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     byNode.Line,
						Message:  fmt.Sprintf("generated.by %q is not a valid OKF actor (<producer>/<version> or <scheme>:<id>)", byVal),
					})
				}
				ev := &ActorEvent{By: byVal, Line: e.KeyLine}
				if atEntry, hasAtKey := e.Value.Lookup("at"); hasAtKey && !atEntry.Value.IsEmpty() {
					if atStr, ok := atEntry.Value.AsString(); ok && strings.TrimSpace(atStr) != "" {
						ts, dateOnly, err := ParseTimestamp(atStr)
						if err != nil {
							*diags = append(*diags, Diagnostic{
								Code:     CodeInvalidTimestamp,
								Severity: SeverityWarning,
								Path:     c.Path,
								Line:     atEntry.KeyLine,
								Message:  fmt.Sprintf("invalid generated.at timestamp %q", atStr),
							})
						} else {
							ev.At = ts
							ev.HasAt = true
							if dateOnly {
								*diags = append(*diags, Diagnostic{
									Code:     CodeGeneratedDateOnly,
									Severity: SeverityWarning,
									Path:     c.Path,
									Line:     atEntry.KeyLine,
									Message:  "generated.at should use full RFC 3339 date-time rather than date-only (compared against verified[].at)",
								})
							}
						}
					} else {
						*diags = append(*diags, Diagnostic{
							Code:     CodeInvalidTimestamp,
							Severity: SeverityWarning,
							Path:     c.Path,
							Line:     atEntry.KeyLine,
							Message:  fmt.Sprintf("invalid generated.at (%s)", atEntry.Value.TypeName()),
						})
					}
				}
				c.Generated = ev
			}
		}
	} else if mode != Version03 {
		if e, ok := root.Lookup("timestamp"); ok && !e.Value.IsEmpty() {
			if tsStr, ok := e.Value.AsString(); ok {
				if ts, _, err := ParseTimestamp(tsStr); err == nil {
					c.Generated = &ActorEvent{At: ts, HasAt: true, Line: e.KeyLine}
				}
			}
		}
	}

	// verified (§5.2, §5.3, §7).
	if e, ok := root.Lookup("verified"); ok && !e.Value.IsEmpty() {
		for _, item := range e.Value.AsItems() {
			if item.Kind != frontmatter.KindMapping {
				*diags = append(*diags, Diagnostic{
					Code:     CodeMissingRequiredField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     item.Line,
					Message:  "verified entry must be a mapping with 'by' and 'at'",
				})
				continue
			}
			byNode := item.Get("by")
			byStr, hasBy := byNode.AsString()
			byStr = strings.TrimSpace(byStr)
			atEntry, hasAtKey := item.Lookup("at")
			if !hasBy || byStr == "" || !hasAtKey || atEntry.Value.IsEmpty() {
				*diags = append(*diags, Diagnostic{
					Code:     CodeMissingRequiredField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     item.Line,
					Message:  "verified entry is missing required 'by' or 'at' key",
				})
				continue
			}
			if !isValidActor(byStr) {
				*diags = append(*diags, Diagnostic{
					Code:     CodeInvalidActor,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     byNode.Line,
					Message:  fmt.Sprintf("verified.by %q is not a valid OKF actor (<producer>/<version> or <scheme>:<id>)", byStr),
				})
			}
			atStr, ok := atEntry.Value.AsString()
			if !ok {
				*diags = append(*diags, Diagnostic{
					Code:     CodeInvalidTimestamp,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     atEntry.KeyLine,
					Message:  "verified.at must be a timestamp string",
				})
				continue
			}
			ts, _, err := ParseTimestamp(atStr)
			if err != nil {
				*diags = append(*diags, Diagnostic{
					Code:     CodeInvalidTimestamp,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     atEntry.KeyLine,
					Message:  fmt.Sprintf("invalid verified.at timestamp %q", atStr),
				})
				continue
			}
			c.Verified = append(c.Verified, ActorEvent{
				By:    byStr,
				At:    ts,
				HasAt: true,
				Line:  item.Line,
			})
		}
	}

	c.TrustTier = computeTrustTier(c.Generated, c.Verified)
	c.VerifiedBeforeChange = len(c.Verified) > 0 && c.TrustTier == TrustUnverified

	// usage_window sibling (§5.1).
	if e, ok := root.Lookup("usage_window"); ok && !e.Value.IsEmpty() {
		validateUsageWindow(c.Path, e.Value, diags)
	}

	// sources (§5.1 & §7).
	if e, ok := root.Lookup("sources"); ok && !e.Value.IsEmpty() {
		for _, item := range e.Value.AsItems() {
			if item.Kind != frontmatter.KindMapping {
				*diags = append(*diags, Diagnostic{
					Code:     CodeMissingRequiredField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     item.Line,
					Message:  "sources entry must be a mapping with required 'resource' key",
				})
				continue
			}
			resEntry, hasRes := item.Lookup("resource")
			if !hasRes || resEntry.Value.IsEmpty() {
				*diags = append(*diags, Diagnostic{
					Code:     CodeMissingRequiredField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     item.Line,
					Message:  "sources entry is missing required 'resource' key",
				})
				continue
			}
			resStr, ok := resEntry.Value.AsString()
			resStr = strings.TrimSpace(resStr)
			if !ok || resStr == "" {
				*diags = append(*diags, Diagnostic{
					Code:     CodeNonStringField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     resEntry.KeyLine,
					Message:  fmt.Sprintf("sources[].resource holds a path, URI, or scope descriptor; it reads as %s", resEntry.Value.TypeName()),
				})
				continue
			}

			src := Source{
				Resource: resStr,
				Line:     item.Line,
			}
			if v, ok := item.Get("id").AsString(); ok {
				src.ID = strings.TrimSpace(v)
			}
			if v, ok := item.Get("title").AsString(); ok {
				src.Title = strings.TrimSpace(v)
			}
			if authEntry, hasAuth := item.Lookup("author"); hasAuth && !authEntry.Value.IsEmpty() {
				if v, ok := authEntry.Value.AsString(); ok {
					src.Author = strings.TrimSpace(v)
					if src.Author != "" && !isValidActor(src.Author) {
						*diags = append(*diags, Diagnostic{
							Code:     CodeInvalidActor,
							Severity: SeverityWarning,
							Path:     c.Path,
							Line:     authEntry.KeyLine,
							Message:  fmt.Sprintf("sources[].author %q is not a valid OKF actor", src.Author),
						})
					}
				} else {
					*diags = append(*diags, Diagnostic{
						Code:     CodeInvalidActor,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     authEntry.KeyLine,
						Message:  fmt.Sprintf("sources[].author reads as %s, expected actor string", authEntry.Value.TypeName()),
					})
				}
			}
			if ucNode := item.Get("usage_count"); ucNode != nil && ucNode.ScalarKind == frontmatter.ScalarInt {
				src.UsageCount = ucNode.IntVal
				src.HasUsageCount = true
			}
			if lmEntry, hasLM := item.Lookup("last_modified"); hasLM && !lmEntry.Value.IsEmpty() {
				if lmStr, ok := lmEntry.Value.AsString(); ok && strings.TrimSpace(lmStr) != "" {
					ts, _, err := ParseTimestamp(lmStr)
					if err != nil {
						*diags = append(*diags, Diagnostic{
							Code:     CodeInvalidTimestamp,
							Severity: SeverityWarning,
							Path:     c.Path,
							Line:     lmEntry.KeyLine,
							Message:  fmt.Sprintf("invalid sources[].last_modified timestamp %q", lmStr),
						})
					} else {
						src.LastModified = &ts
					}
				} else {
					*diags = append(*diags, Diagnostic{
						Code:     CodeInvalidTimestamp,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     lmEntry.KeyLine,
						Message:  fmt.Sprintf("invalid sources[].last_modified (%s)", lmEntry.Value.TypeName()),
					})
				}
			}
			if uw := item.Get("usage_window"); uw != nil && !uw.IsEmpty() {
				validateUsageWindow(c.Path, uw, diags)
			}

			c.Sources = append(c.Sources, src)
			c.pathRefs = append(c.pathRefs, pathFieldRef{
				kind:  EdgeSourcesResource,
				raw:   resStr,
				line:  resEntry.KeyLine,
				scope: true,
			})
		}
	}

	// Attested Computation fields (§10.2).
	if v, ok := root.Get("runtime").AsString(); ok {
		c.Runtime = strings.TrimSpace(v)
	}
	if c.Type == "Attested Computation" && c.Runtime == "" {
		*diags = append(*diags, Diagnostic{
			Code:     CodeMissingRuntime,
			Severity: SeverityWarning,
			Path:     c.Path,
			Line:     1,
			Message:  "Attested Computation requires a 'runtime' field",
		})
	}
	if e, ok := root.Lookup("computation"); ok && !e.Value.IsEmpty() {
		if v, ok := e.Value.AsString(); ok && strings.TrimSpace(v) != "" {
			c.ComputationRaw = strings.TrimSpace(v)
			c.pathRefs = append(c.pathRefs, pathFieldRef{kind: EdgeComputation, raw: c.ComputationRaw, line: e.KeyLine})
		} else {
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("computation holds a path or URI; it reads as %s", e.Value.TypeName()),
			})
		}
	}
	if e, ok := root.Lookup("parameters"); ok && !e.Value.IsEmpty() {
		for _, item := range e.Value.AsItems() {
			if item.Kind != frontmatter.KindMapping {
				*diags = append(*diags, Diagnostic{
					Code:     CodeMissingRequiredField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     item.Line,
					Message:  "parameters entry must be a mapping with 'name' and 'type'",
				})
				continue
			}
			nameStr, hasName := item.Get("name").AsString()
			typeStr, hasType := item.Get("type").AsString()
			if !hasName || strings.TrimSpace(nameStr) == "" || !hasType || strings.TrimSpace(typeStr) == "" {
				*diags = append(*diags, Diagnostic{
					Code:     CodeMissingRequiredField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     item.Line,
					Message:  "parameters entry is missing required 'name' or 'type'",
				})
				continue
			}
			req := false
			if reqNode := item.Get("required"); reqNode != nil && reqNode.ScalarKind == frontmatter.ScalarBool {
				req = reqNode.BoolVal
			}
			c.Parameters = append(c.Parameters, Parameter{
				Name:     strings.TrimSpace(nameStr),
				Type:     strings.TrimSpace(typeStr),
				Required: req,
				Line:     item.Line,
			})
		}
	}
	if e, ok := root.Lookup("executor"); ok && !e.Value.IsEmpty() {
		if e.Value.Kind != frontmatter.KindMapping {
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("executor must be a mapping, found %s", e.Value.TypeName()),
			})
		} else {
			if re, hasRes := e.Value.Lookup("resource"); hasRes && !re.Value.IsEmpty() {
				if v, ok := re.Value.AsString(); ok && strings.TrimSpace(v) != "" {
					c.ExecutorResource = strings.TrimSpace(v)
					c.pathRefs = append(c.pathRefs, pathFieldRef{kind: EdgeExecutorResource, raw: c.ExecutorResource, line: re.KeyLine})
				} else {
					*diags = append(*diags, Diagnostic{
						Code:     CodeNonStringField,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     re.KeyLine,
						Message:  fmt.Sprintf("executor.resource holds a path or URI; it reads as %s", re.Value.TypeName()),
					})
				}
			}
			if rec := e.Value.Get("receipt"); rec != nil && !rec.IsEmpty() {
				for _, item := range rec.AsItems() {
					if v, ok := item.AsString(); ok && strings.TrimSpace(v) != "" {
						c.ExecutorReceipt = append(c.ExecutorReceipt, strings.TrimSpace(v))
					}
				}
			}
		}
	}
	if e, ok := root.Lookup("attester"); ok && !e.Value.IsEmpty() {
		if e.Value.Kind != frontmatter.KindMapping {
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     c.Path,
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("attester must be a mapping, found %s", e.Value.TypeName()),
			})
		} else if re, hasRes := e.Value.Lookup("resource"); hasRes && !re.Value.IsEmpty() {
			if v, ok := re.Value.AsString(); ok && strings.TrimSpace(v) != "" {
				c.AttesterResource = strings.TrimSpace(v)
				c.pathRefs = append(c.pathRefs, pathFieldRef{kind: EdgeAttesterResource, raw: c.AttesterResource, line: re.KeyLine})
			} else {
				*diags = append(*diags, Diagnostic{
					Code:     CodeNonStringField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     re.KeyLine,
					Message:  fmt.Sprintf("attester.resource holds a path or URI; it reads as %s", re.Value.TypeName()),
				})
			}
		}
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
