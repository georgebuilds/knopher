package okf

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Sentinel errors returned via *RefError from Bundle.ResolveRef.
var (
	ErrRefNotFound  = errors.New("reference not found")
	ErrRefAmbiguous = errors.New("ambiguous reference")
	ErrDirNoIndex   = errors.New("directory has no index.md")
)

// RefError describes why Bundle.ResolveRef could not resolve a reference.
// Callers can match ErrRefNotFound, ErrRefAmbiguous, or ErrDirNoIndex with
// errors.Is, or inspect Candidates and Dir with errors.As.
type RefError struct {
	Ref        string
	Err        error
	Candidates []string // Sorted canonical paths when Err == ErrRefAmbiguous.
	Dir        string   // Bundle-relative directory path when Err == ErrDirNoIndex.
}

func (e *RefError) Error() string {
	if e == nil {
		return "<nil>"
	}
	switch {
	case errors.Is(e.Err, ErrRefAmbiguous):
		return fmt.Sprintf("ambiguous reference %q; matching concepts: %s", e.Ref, strings.Join(e.Candidates, ", "))
	case errors.Is(e.Err, ErrDirNoIndex):
		return fmt.Sprintf("directory %q has no index.md", e.Dir)
	default:
		if strings.TrimSpace(e.Ref) == "" {
			return "empty target reference"
		}
		if e.Err == nil {
			return fmt.Sprintf("reference error: %s", e.Ref)
		}
		return fmt.Sprintf("%s: %s", e.Err.Error(), e.Ref)
	}
}

func (e *RefError) Unwrap() error { return e.Err }

// ResolveOptions configures forgiving target resolution in Bundle.ResolveRef.
type ResolveOptions struct {
	// AllowReserved permits resolving non-concept bundle documents (index.md,
	// log.md, other) and directory paths (dir -> dir/index.md). When false, only
	// concepts resolve.
	AllowReserved bool

	// WorkDir optionally enables stripping b.RootDir from filesystem paths
	// relative to WorkDir (or absolute paths) pointing inside the bundle.
	WorkDir string
}

// Direction controls traversal direction in Bundle.Neighbors.
type Direction string

const (
	DirectionBoth     Direction = "both"
	DirectionOutbound Direction = "outbound"
	DirectionInbound  Direction = "inbound"
)

// NeighborOptions configures multi-hop concept traversal in Bundle.Neighbors.
type NeighborOptions struct {
	Depth     int       // Maximum hop distance from startPath (0 returns only startPath).
	Direction Direction // DirectionBoth (default when empty), DirectionOutbound, or DirectionInbound.
	EdgeKinds []string  // Optional provenance kind filter; empty allows all edge kinds.
}

// Neighbor is a concept reached during Bundle.Neighbors traversal.
type Neighbor struct {
	Concept  *Concept
	Distance int
}

type targetResolution struct {
	external   bool
	escaping   bool
	invalidURI bool
	isDir      bool
	exists     bool
	resolved   string // canonical bundle-relative slash path if exists
	fragment   string
	isSelfOnly bool
}

// hasURIScheme checks RFC 3986 §3.1 scheme: ALPHA *( ALPHA / DIGIT / "+" / "-" / "." ) ":"
func hasURIScheme(s string) bool {
	if len(s) < 2 {
		return false
	}
	c0 := s[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= 'A' && c0 <= 'Z')) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == ':' {
			return true
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.') {
			return false
		}
	}
	return false
}

// isScopeDescriptor reports whether a sources[].resource value looks like a
// human scope descriptor (e.g. "all queries in BigQuery project X") rather than a URI/path.
func isScopeDescriptor(s string) bool {
	return strings.ContainsAny(s, " \t")
}

// resolveLexical resolves rawPath relative to fromDir (or bundle root if fromRoot).
// Returns (cleanedPath, escapedRoot).
func resolveLexical(fromDir, rawPath string, fromRoot bool) (string, bool) {
	var parts []string
	if !fromRoot && fromDir != "" && fromDir != "." {
		parts = strings.Split(fromDir, "/")
	}
	trimmed := strings.TrimPrefix(rawPath, "/")
	for _, seg := range strings.Split(trimmed, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(parts) == 0 {
				return "", true
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, seg)
		}
	}
	return strings.Join(parts, "/"), false
}

// resolveTarget resolves a Markdown link or frontmatter path field against the bundle's
// case-sensitive inventory per OKF §6 and §12.1.
func (b *Bundle) resolveTarget(fromPath, raw string, isPathField bool) targetResolution {
	s := strings.TrimSpace(raw)
	if s == "" && isPathField {
		return targetResolution{}
	}

	var fragment string
	if hash := strings.IndexByte(s, '#'); hash >= 0 {
		fragment = s[hash+1:]
		s = s[:hash]
	}
	if q := strings.IndexByte(s, '?'); q >= 0 {
		s = s[:q]
	}

	// A Markdown destination with an empty path refers to the current document.
	if s == "" {
		return targetResolution{
			exists:     true,
			resolved:   fromPath,
			fragment:   fragment,
			isSelfOnly: true,
		}
	}

	// External URL with URI scheme or protocol-relative URL.
	if hasURIScheme(s) || strings.HasPrefix(s, "//") {
		return targetResolution{external: true, fragment: fragment}
	}

	// Percent-decode URI reference path component (RFC 3986).
	decoded, err := url.PathUnescape(s)
	if err != nil {
		return targetResolution{invalidURI: true, fragment: fragment}
	}

	hasLeadingSlash := strings.HasPrefix(decoded, "/")
	hasTrailingSlash := strings.HasSuffix(decoded, "/")
	fromDir := path.Dir(fromPath)
	if fromDir == "." {
		fromDir = ""
	}

	cleaned, escaped := resolveLexical(fromDir, decoded, hasLeadingSlash)
	if escaped {
		return targetResolution{external: true, escaping: true, fragment: fragment}
	}

	if res, ok := b.lookupInventory(cleaned, hasTrailingSlash); ok {
		res.fragment = fragment
		return res
	}

	// OKF §6.2 & §12.1 fallback: in 0.2/earlier or unversioned bundles,
	// a bare frontmatter path field without leading '/' may resolve from the bundle root.
	if isPathField && !hasLeadingSlash && b.SpecVersion.AllowsBareRootPathFallback() {
		rootCleaned, rootEscaped := resolveLexical("", decoded, true)
		if !rootEscaped {
			if res, ok := b.lookupInventory(rootCleaned, hasTrailingSlash); ok {
				res.fragment = fragment
				return res
			}
		}
	}

	return targetResolution{
		exists:   false,
		resolved: cleaned,
		fragment: fragment,
	}
}

func (b *Bundle) lookupInventory(cleaned string, trailingSlash bool) (targetResolution, bool) {
	if cleaned == "" {
		return targetResolution{exists: true, isDir: true, resolved: "."}, true
	}
	if canonical, isSym := b.SymlinkToCanonical[cleaned]; isSym {
		return targetResolution{exists: true, resolved: canonical}, true
	}
	if b.Files[cleaned] {
		return targetResolution{exists: true, resolved: cleaned}, true
	}
	if b.Dirs[cleaned] {
		return targetResolution{exists: true, isDir: true, resolved: cleaned}, true
	}
	if trailingSlash && b.Dirs[strings.TrimSuffix(cleaned, "/")] {
		return targetResolution{exists: true, isDir: true, resolved: strings.TrimSuffix(cleaned, "/")}, true
	}
	return targetResolution{}, false
}

type edgeKey struct {
	from string
	to   string
	kind string
}

type edgeGraph struct {
	seenConceptEdges map[edgeKey]bool
	seenDocEdges     map[edgeKey]bool
}

func newEdgeGraph() *edgeGraph {
	return &edgeGraph{
		seenConceptEdges: make(map[edgeKey]bool),
		seenDocEdges:     make(map[edgeKey]bool),
	}
}

func (g *edgeGraph) add(b *Bundle, from, to, kind string, line int) {
	if from == "" || to == "" || from == to {
		return
	}
	if _, ok := b.DocByPath[to]; !ok {
		return
	}
	k := edgeKey{from: from, to: to, kind: kind}
	if !g.seenDocEdges[k] {
		g.seenDocEdges[k] = true
		b.DocEdges = append(b.DocEdges, Edge{
			From: from,
			To:   to,
			Kind: kind,
			Line: line,
		})
	}
	// Concept graph includes only concept-to-concept edges.
	if _, fromIsConcept := b.ConceptByPath[from]; fromIsConcept {
		if _, toIsConcept := b.ConceptByPath[to]; toIsConcept {
			if !g.seenConceptEdges[k] {
				g.seenConceptEdges[k] = true
				b.Edges = append(b.Edges, Edge{
					From: from,
					To:   to,
					Kind: kind,
					Line: line,
				})
			}
		}
	}
}

func appendUniqueExternalLink(doc *Document, u string) {
	if u == "" {
		return
	}
	for _, existing := range doc.ExternalLinks {
		if existing == u {
			return
		}
	}
	doc.ExternalLinks = append(doc.ExternalLinks, u)
}

// resolveFrontmatterRefs executes Phase (d): resolving frontmatter path fields
// (including superseded_by canonicalization, computation paths, and cycle
// detection) without requiring Markdown body scanning.
func (b *Bundle) resolveFrontmatterRefs(eg *edgeGraph) {
	for _, doc := range b.Docs {
		c := doc.Concept
		if c == nil {
			continue
		}
		for _, pr := range c.pathRefs {
			if pr.scope && isScopeDescriptor(pr.raw) {
				continue
			}
			res := b.resolveTarget(c.Path, pr.raw, true)
			if res.invalidURI {
				b.graphDiags = append(b.graphDiags, Diagnostic{
					Code:     CodeInvalidURI,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     pr.line,
					Message:  fmt.Sprintf("invalid URI encoding in %s: %q", pr.kind, pr.raw),
				})
				continue
			}
			if res.external {
				if res.escaping {
					if pr.kind == EdgeSupersededBy {
						b.graphDiags = append(b.graphDiags, Diagnostic{
							Code:     CodeDanglingSupersededBy,
							Severity: SeverityWarning,
							Path:     c.Path,
							Line:     pr.line,
							Message:  fmt.Sprintf("superseded_by %q resolves outside the bundle", pr.raw),
						})
					} else {
						b.graphDiags = append(b.graphDiags, Diagnostic{
							Code:     CodeUnresolvedPath,
							Severity: SeverityWarning,
							Path:     c.Path,
							Line:     pr.line,
							Message:  fmt.Sprintf("%s target %q leaves the bundle", pr.kind, pr.raw),
						})
					}
				} else {
					appendUniqueExternalLink(doc, pr.raw)
					if pr.kind == EdgeSupersededBy {
						b.graphDiags = append(b.graphDiags, Diagnostic{
							Code:     CodeDanglingSupersededBy,
							Severity: SeverityWarning,
							Path:     c.Path,
							Line:     pr.line,
							Message:  fmt.Sprintf("superseded_by %q resolves outside the bundle", pr.raw),
						})
					}
				}
				continue
			}
			if !res.exists {
				if pr.kind == EdgeSupersededBy {
					b.graphDiags = append(b.graphDiags, Diagnostic{
						Code:     CodeDanglingSupersededBy,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     pr.line,
						Message:  fmt.Sprintf("superseded_by target %q does not exist in bundle", pr.raw),
					})
				} else {
					b.graphDiags = append(b.graphDiags, Diagnostic{
						Code:     CodeUnresolvedPath,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     pr.line,
						Message:  fmt.Sprintf("%s target %q does not exist in bundle", pr.kind, pr.raw),
					})
				}
				continue
			}

			switch pr.kind {
			case EdgeSupersededBy:
				if _, isConcept := b.ConceptByPath[res.resolved]; !isConcept {
					b.graphDiags = append(b.graphDiags, Diagnostic{
						Code:     CodeDanglingSupersededBy,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     pr.line,
						Message:  fmt.Sprintf("superseded_by target %q is not a concept", pr.raw),
					})
				} else {
					c.SupersededBy = res.resolved
					eg.add(b, c.Path, res.resolved, EdgeSupersededBy, pr.line)
				}
			case EdgeComputation:
				if !res.isDir {
					c.ComputationPath = res.resolved
				}
				eg.add(b, c.Path, res.resolved, EdgeComputation, pr.line)
			default:
				eg.add(b, c.Path, res.resolved, pr.kind, pr.line)
			}
		}

		if c.Type == "Attested Computation" && c.ComputationRaw != "" {
			c.Attestable = b.evaluateAttestable(c)
		}
	}

	// Detect superseded_by cycles across deprecated concepts.
	for _, c := range b.Concepts {
		if c.Status == "deprecated" && c.SupersededBy != "" {
			if _, chain, err := b.FollowSuperseded(c.Path); err == ErrSupersededCycle {
				b.graphDiags = append(b.graphDiags, Diagnostic{
					Code:     CodeSupersededCycle,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     c.SupersededByLine,
					Message:  fmt.Sprintf("superseded_by cycle detected: %s", strings.Join(chain, " -> ")),
				})
			}
		}
	}
}

// validateBodyLinks executes the link-graph portion of Phase (e): validating
// Markdown body links, #fragments, footnote attributions, and inline Attested
// Computation code blocks across all scanned bundle documents.
func (b *Bundle) validateBodyLinks(eg *edgeGraph) {
	for _, doc := range b.Docs {
		if c := doc.Concept; c != nil {
			sourceIDTarget := make(map[string]string)
			for _, src := range c.Sources {
				if src.ID == "" || src.Resource == "" || isScopeDescriptor(src.Resource) {
					continue
				}
				res := b.resolveTarget(c.Path, src.Resource, true)
				if !res.external && !res.invalidURI && res.exists {
					if _, isConcept := b.ConceptByPath[res.resolved]; isConcept {
						sourceIDTarget[src.ID] = res.resolved
					}
				}
			}

			for _, fn := range doc.Scan.FootnoteRefs {
				if targetPath, ok := sourceIDTarget[fn.Label]; ok {
					eg.add(b, c.Path, targetPath, EdgeFootnoteRef, fn.Line)
				}
			}
		}

		// Markdown body links (for ALL bundle documents: concepts, index.md, log.md, other).
		for _, lnk := range doc.Scan.Links {
			res := b.resolveTarget(doc.Path, lnk.Target, false)
			if res.invalidURI {
				b.graphDiags = append(b.graphDiags, Diagnostic{
					Code:     CodeInvalidURI,
					Severity: SeverityWarning,
					Path:     doc.Path,
					Line:     lnk.Line,
					Message:  fmt.Sprintf("invalid URI encoding in link %q", lnk.Target),
				})
				continue
			}
			if res.external {
				if res.escaping {
					b.graphDiags = append(b.graphDiags, Diagnostic{
						Code:     CodeUnresolvedLink,
						Severity: SeverityWarning,
						Path:     doc.Path,
						Line:     lnk.Line,
						Message:  fmt.Sprintf("link %q leaves the bundle", lnk.Target),
					})
				} else if !lnk.IsImage {
					appendUniqueExternalLink(doc, lnk.Target)
				}
				continue
			}
			if !res.exists {
				b.graphDiags = append(b.graphDiags, Diagnostic{
					Code:     CodeUnresolvedLink,
					Severity: SeverityWarning,
					Path:     doc.Path,
					Line:     lnk.Line,
					Message:  fmt.Sprintf("unresolved link target %q", lnk.Target),
				})
				continue
			}

			// Validate #fragment against ANY target bundle Markdown document (including index.md and log.md!).
			if res.fragment != "" {
				if targetDoc, ok := b.DocByPath[res.resolved]; ok {
					decodedFrag := unescapeFragment(res.fragment)
					if !targetDoc.Scan.HasFragment(decodedFrag) {
						b.graphDiags = append(b.graphDiags, Diagnostic{
							Code:     CodeUnresolvedFragment,
							Severity: SeverityWarning,
							Path:     doc.Path,
							Line:     lnk.Line,
							Message:  fmt.Sprintf("unresolved heading fragment #%s in %s", res.fragment, res.resolved),
						})
					}
				}
			}

			if !lnk.IsImage && !res.isSelfOnly {
				eg.add(b, doc.Path, res.resolved, EdgeMarkdownLink, lnk.Line)
			}
		}

		if c := doc.Concept; c != nil && c.Type == "Attested Computation" {
			c.Attestable = b.evaluateAttestable(c)
		}
	}
}

func (b *Bundle) finalizeEdges() {
	sortEdges(b.Edges)
	sortEdges(b.DocEdges)

	b.Outbound = make(map[string][]Edge)
	b.Inbound = make(map[string][]Edge)
	for _, e := range b.Edges {
		b.Outbound[e.From] = append(b.Outbound[e.From], e)
		b.Inbound[e.To] = append(b.Inbound[e.To], e)
	}

	b.DocOutbound = make(map[string][]Edge)
	b.DocInbound = make(map[string][]Edge)
	for _, e := range b.DocEdges {
		b.DocOutbound[e.From] = append(b.DocOutbound[e.From], e)
		b.DocInbound[e.To] = append(b.DocInbound[e.To], e)
	}
}

func sortEdges(edges []Edge) {
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		if edges[i].To != edges[j].To {
			return edges[i].To < edges[j].To
		}
		if edges[i].Kind != edges[j].Kind {
			return edges[i].Kind < edges[j].Kind
		}
		return edges[i].Line < edges[j].Line
	})
}

// UniqueOutboundConcepts returns sorted, deduplicated outbound target concept paths
// from fromPath, optionally filtered to edgeKinds (if non-empty).
func (b *Bundle) UniqueOutboundConcepts(fromPath string, edgeKinds map[string]bool) []string {
	seen := make(map[string]bool)
	var out []string
	for _, e := range b.Outbound[fromPath] {
		if len(edgeKinds) > 0 && !edgeKinds[e.Kind] {
			continue
		}
		if !seen[e.To] {
			seen[e.To] = true
			out = append(out, e.To)
		}
	}
	sort.Strings(out)
	return out
}

// UniqueInboundConcepts returns sorted, deduplicated inbound source concept paths
// pointing to toPath, optionally filtered to edgeKinds (if non-empty).
func (b *Bundle) UniqueInboundConcepts(toPath string, edgeKinds map[string]bool) []string {
	seen := make(map[string]bool)
	var out []string
	for _, e := range b.Inbound[toPath] {
		if len(edgeKinds) > 0 && !edgeKinds[e.Kind] {
			continue
		}
		if !seen[e.From] {
			seen[e.From] = true
			out = append(out, e.From)
		}
	}
	sort.Strings(out)
	return out
}

func (b *Bundle) evaluateAttestable(c *Concept) bool {
	if c.Runtime == "" || c.AttesterResource == "" {
		return false
	}
	attRes := b.resolveTarget(c.Path, c.AttesterResource, true)
	if attRes.invalidURI || (!attRes.external && (!attRes.exists || attRes.isDir)) {
		return false
	}
	if c.ComputationRaw != "" {
		return c.ComputationPath != ""
	}
	scan := c.Scan
	if c.Doc != nil {
		scan = c.Doc.Scan
	}
	for _, h := range scan.Headings {
		if h.Text == "Computation" {
			for _, cb := range scan.CodeBlocks {
				if cb.StartByte >= h.StartByte && cb.StartByte < h.EndByte {
					return true
				}
			}
		}
	}
	return false
}

// FollowSuperseded follows deprecated concepts' `superseded_by` edges until reaching
// a non-deprecated concept (or a terminal concept without a valid superseded_by).
func (b *Bundle) FollowSuperseded(startPath string) (*Concept, []string, error) {
	cur, ok := b.ConceptByPath[startPath]
	if !ok {
		return nil, nil, fmt.Errorf("concept %q not found", startPath)
	}
	visited := map[string]bool{startPath: true}
	chain := []string{startPath}

	for cur.Status == "deprecated" && cur.SupersededBy != "" {
		nextPath := cur.SupersededBy
		if visited[nextPath] {
			return nil, append(chain, nextPath), ErrSupersededCycle
		}
		next, exists := b.ConceptByPath[nextPath]
		if !exists {
			break
		}
		visited[nextPath] = true
		chain = append(chain, nextPath)
		cur = next
	}
	return cur, chain, nil
}

// ResolveRef resolves a forgiving reference (canonical bundle-relative path,
// optional filesystem path inside b.RootDir, extensionless path, directory
// path when opts.AllowReserved is true, or unique bare concept filename stem)
// to a Document in b.
func (b *Bundle) ResolveRef(rawRef string, opts ResolveOptions) (*Document, error) {
	s := strings.TrimSpace(rawRef)
	if s == "" {
		return nil, &RefError{Ref: rawRef, Err: ErrRefNotFound}
	}
	if b == nil {
		return nil, &RefError{Ref: rawRef, Err: ErrRefNotFound}
	}

	var candidates []string
	addCand := func(p string) {
		p = strings.ReplaceAll(p, "\\", "/")
		p = strings.TrimPrefix(p, "/")
		c := path.Clean(p)
		if c == ".." || strings.HasPrefix(c, "../") {
			return
		}
		candidates = append(candidates, c)
	}

	if b.RootDir != "" {
		if relFromFS, ok := stripBundleRootFromFSPath(b.RootDir, opts.WorkDir, s); ok {
			addCand(relFromFS)
		}
	}
	addCand(s)

	lookup := func(rel string) (*Document, bool) {
		if canon, isSym := b.SymlinkToCanonical[rel]; isSym {
			rel = canon
		}
		doc, ok := b.DocByPath[rel]
		if !ok {
			return nil, false
		}
		if !opts.AllowReserved && doc.Kind != DocConcept {
			return nil, false
		}
		return doc, true
	}

	// 1. Exact match.
	for _, c := range candidates {
		if c == "." {
			if opts.AllowReserved {
				if doc, ok := lookup("index.md"); ok {
					return doc, nil
				}
			}
			continue
		}
		if doc, ok := lookup(c); ok {
			return doc, nil
		}
	}

	// 2. ref + ".md".
	for _, c := range candidates {
		if c == "." || strings.HasSuffix(c, ".md") {
			continue
		}
		if doc, ok := lookup(c + ".md"); ok {
			return doc, nil
		}
	}

	// 3. ref + "/index.md" (when reserved documents are permitted),
	// or a targeted directory-without-index error.
	if opts.AllowReserved {
		for _, c := range candidates {
			if c == "." {
				continue
			}
			idxPath := strings.TrimSuffix(c, "/") + "/index.md"
			if doc, ok := lookup(idxPath); ok {
				return doc, nil
			}
		}
		for _, c := range candidates {
			dirPath := strings.TrimSuffix(c, "/")
			if b.Dirs[dirPath] {
				return nil, &RefError{Ref: rawRef, Dir: dirPath, Err: ErrDirNoIndex}
			}
		}
	}

	// 4. Unique bare filename stem over Concepts only (never matching index.md or log.md).
	norm := strings.ReplaceAll(strings.TrimPrefix(s, "/"), "\\", "/")
	if !strings.Contains(norm, "/") {
		stem := strings.TrimSuffix(norm, ".md")
		if stem != "" && stem != "index" && stem != "log" {
			var matches []*Document
			for _, c := range b.Concepts {
				cStem := strings.TrimSuffix(path.Base(c.Path), ".md")
				if cStem == stem {
					if c.Doc != nil {
						matches = append(matches, c.Doc)
					} else if d, ok := b.DocByPath[c.Path]; ok {
						matches = append(matches, d)
					}
				}
			}
			if len(matches) == 1 {
				return matches[0], nil
			}
			if len(matches) > 1 {
				paths := make([]string, len(matches))
				for i, m := range matches {
					paths[i] = m.Path
				}
				sort.Strings(paths)
				return nil, &RefError{
					Ref:        rawRef,
					Err:        ErrRefAmbiguous,
					Candidates: paths,
				}
			}
		}
	}

	return nil, &RefError{Ref: rawRef, Err: ErrRefNotFound}
}

func stripBundleRootFromFSPath(rootDir, wd, rawRef string) (string, bool) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", false
	}
	if evalRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = evalRoot
	}

	var candidate string
	if filepath.IsAbs(rawRef) {
		candidate = filepath.Clean(rawRef)
	} else if wd != "" {
		candidate = filepath.Clean(filepath.Join(wd, rawRef))
	} else {
		return "", false
	}
	if evalCand, err := filepath.EvalSymlinks(candidate); err == nil {
		candidate = evalCand
	}

	rel, err := filepath.Rel(absRoot, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// Neighbors performs a deterministic breadth-first traversal of the concept
// graph starting from canonical concept path startPath up to opts.Depth hops.
// The returned slice begins with startPath at Distance 0, or is nil if
// startPath is not a concept in b.
func (b *Bundle) Neighbors(startPath string, opts NeighborOptions) []Neighbor {
	if b == nil {
		return nil
	}
	start, ok := b.ConceptByPath[startPath]
	if !ok {
		return nil
	}

	depth := opts.Depth
	if depth < 0 {
		depth = 0
	}
	dir := opts.Direction
	if dir == "" {
		dir = DirectionBoth
	}

	var kindSet map[string]bool
	if len(opts.EdgeKinds) > 0 {
		kindSet = make(map[string]bool, len(opts.EdgeKinds))
		for _, k := range opts.EdgeKinds {
			if t := strings.TrimSpace(k); t != "" {
				kindSet[t] = true
			}
		}
	}

	type qItem struct {
		path string
		dist int
	}
	seen := map[string]bool{start.Path: true}
	queue := []qItem{{path: start.Path, dist: 0}}
	out := []Neighbor{{Concept: start, Distance: 0}}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.dist >= depth {
			continue
		}
		adjSet := make(map[string]bool)
		if dir == DirectionOutbound || dir == DirectionBoth {
			for _, to := range b.UniqueOutboundConcepts(cur.path, kindSet) {
				adjSet[to] = true
			}
		}
		if dir == DirectionInbound || dir == DirectionBoth {
			for _, from := range b.UniqueInboundConcepts(cur.path, kindSet) {
				adjSet[from] = true
			}
		}
		adj := make([]string, 0, len(adjSet))
		for p := range adjSet {
			adj = append(adj, p)
		}
		sort.Strings(adj)
		for _, nPath := range adj {
			if seen[nPath] {
				continue
			}
			nc := b.ConceptByPath[nPath]
			if nc == nil {
				continue
			}
			seen[nPath] = true
			out = append(out, Neighbor{Concept: nc, Distance: cur.dist + 1})
			queue = append(queue, qItem{path: nPath, dist: cur.dist + 1})
		}
	}
	return out
}
