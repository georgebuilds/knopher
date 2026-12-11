package okf

import (
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"
)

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
	if isPathField && !hasLeadingSlash && b.VersionMode != Version03 {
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

// buildGraphAndValidateLinks resolves Markdown links across ALL bundle documents
// (concepts, index.md, log.md, other), frontmatter path fields on concepts,
// footnote attributions, superseded_by chains, and Attested Computation contracts.
func (b *Bundle) buildGraphAndValidateLinks() {
	type edgeKey struct {
		from string
		to   string
		kind string
	}
	seenConceptEdges := make(map[edgeKey]bool)
	seenDocEdges := make(map[edgeKey]bool)

	addDocEdge := func(from, to, kind string, line int) {
		if from == "" || to == "" || from == to {
			return
		}
		if _, ok := b.DocByPath[to]; !ok {
			return
		}
		k := edgeKey{from: from, to: to, kind: kind}
		if !seenDocEdges[k] {
			seenDocEdges[k] = true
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
				if !seenConceptEdges[k] {
					seenConceptEdges[k] = true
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

	// 1. Validate & index links across ALL scanned bundle documents (concepts, index.md, log.md, other).
	for _, doc := range b.Docs {
		seenExt := make(map[string]bool)
		addExt := func(u string) {
			if u != "" && !seenExt[u] {
				seenExt[u] = true
				doc.ExternalLinks = append(doc.ExternalLinks, u)
			}
		}

		// Frontmatter path fields & footnote refs (concepts only).
		if c := doc.Concept; c != nil {
			sourceIDTarget := make(map[string]string)

			for _, pr := range c.pathRefs {
				if pr.scope && isScopeDescriptor(pr.raw) {
					continue
				}
				res := b.resolveTarget(c.Path, pr.raw, true)
				if res.invalidURI {
					b.Diagnostics = append(b.Diagnostics, Diagnostic{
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
							b.Diagnostics = append(b.Diagnostics, Diagnostic{
								Code:     CodeDanglingSupersededBy,
								Severity: SeverityWarning,
								Path:     c.Path,
								Line:     pr.line,
								Message:  fmt.Sprintf("superseded_by %q resolves outside the bundle", pr.raw),
							})
						} else {
							b.Diagnostics = append(b.Diagnostics, Diagnostic{
								Code:     CodeUnresolvedPath,
								Severity: SeverityWarning,
								Path:     c.Path,
								Line:     pr.line,
								Message:  fmt.Sprintf("%s target %q leaves the bundle", pr.kind, pr.raw),
							})
						}
					} else {
						addExt(pr.raw)
						if pr.kind == EdgeSupersededBy {
							b.Diagnostics = append(b.Diagnostics, Diagnostic{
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
						b.Diagnostics = append(b.Diagnostics, Diagnostic{
							Code:     CodeDanglingSupersededBy,
							Severity: SeverityWarning,
							Path:     c.Path,
							Line:     pr.line,
							Message:  fmt.Sprintf("superseded_by target %q does not exist in bundle", pr.raw),
						})
					} else {
						b.Diagnostics = append(b.Diagnostics, Diagnostic{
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
						b.Diagnostics = append(b.Diagnostics, Diagnostic{
							Code:     CodeDanglingSupersededBy,
							Severity: SeverityWarning,
							Path:     c.Path,
							Line:     pr.line,
							Message:  fmt.Sprintf("superseded_by target %q is not a concept", pr.raw),
						})
					} else {
						c.SupersededBy = res.resolved
						addDocEdge(c.Path, res.resolved, EdgeSupersededBy, pr.line)
					}
				case EdgeComputation:
					if !res.isDir {
						c.ComputationPath = res.resolved
					}
					addDocEdge(c.Path, res.resolved, EdgeComputation, pr.line)
				default:
					addDocEdge(c.Path, res.resolved, pr.kind, pr.line)
				}
			}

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

			for _, fn := range c.Scan.FootnoteRefs {
				if targetPath, ok := sourceIDTarget[fn.Label]; ok {
					addDocEdge(c.Path, targetPath, EdgeFootnoteRef, fn.Line)
				}
			}
		}

		// Markdown body links (for ALL bundle documents: concepts, index.md, log.md, other).
		for _, lnk := range doc.Scan.Links {
			res := b.resolveTarget(doc.Path, lnk.Target, false)
			if res.invalidURI {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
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
					b.Diagnostics = append(b.Diagnostics, Diagnostic{
						Code:     CodeUnresolvedLink,
						Severity: SeverityWarning,
						Path:     doc.Path,
						Line:     lnk.Line,
						Message:  fmt.Sprintf("link %q leaves the bundle", lnk.Target),
					})
				} else if !lnk.IsImage {
					addExt(lnk.Target)
				}
				continue
			}
			if !res.exists {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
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
						b.Diagnostics = append(b.Diagnostics, Diagnostic{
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
				addDocEdge(doc.Path, res.resolved, EdgeMarkdownLink, lnk.Line)
			}
		}

		if c := doc.Concept; c != nil && c.Type == "Attested Computation" {
			c.Attestable = b.evaluateAttestable(c)
		}
	}

	// 2. Detect superseded_by cycles across deprecated concepts.
	for _, c := range b.Concepts {
		if c.Status == "deprecated" && c.SupersededBy != "" {
			if _, chain, err := b.FollowSuperseded(c.Path); err == ErrSupersededCycle {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodeSupersededCycle,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     c.SupersededByLine,
					Message:  fmt.Sprintf("superseded_by cycle detected: %s", strings.Join(chain, " -> ")),
				})
			}
		}
	}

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
	for _, h := range c.Scan.Headings {
		if h.Text == "Computation" {
			for _, cb := range c.Scan.CodeBlocks {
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
