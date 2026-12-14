package okf

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/georgebuilds/knopher/frontmatter"
	"github.com/georgebuilds/knopher/mdscan"
)

// Policy defines opt-in, repo-agnostic editorial validation rules.
// Rules may come from `x-knopher:` in bundle-root index.md (unless NoPolicy is set)
// and/or explicit caller options. External Markdown link checks stay strictly
// outside Policy via CheckExternalLinks so untrusted bundles can never trigger
// reads outside the bundle root.
type Policy struct {
	RequireVersion         string
	RequireRootFields      []string
	RequireFields          []string
	ForbidFields           []string
	RequireHeadings        []string
	RequireExtensionPrefix bool
	CheckOrphans           bool
	CheckIndexCoverage     bool
	WarnNonConcepts        bool
	FailOnUnresolved       bool
	CheckStale             bool
}

var (
	knownConceptKeys = map[string]bool{
		"type": true, "title": true, "description": true, "resource": true, "tags": true,
		"sources": true, "usage_window": true, "generated": true, "verified": true,
		"status": true, "superseded_by": true, "stale_after": true,
		"runtime": true, "parameters": true, "computation": true, "executor": true, "attester": true,
	}
	knownRootIndexKeys = map[string]bool{
		"okf_version": true, "title": true, "description": true, "license": true,
	}
)

// ParsePolicyFromRootIndex reads optional `x-knopher:` policy metadata from bundle-root index.md.
func ParsePolicyFromRootIndex(root *frontmatter.Node) Policy {
	var p Policy
	if root == nil || root.Kind != frontmatter.KindMapping {
		return p
	}
	xk := root.Get("x-knopher")
	if xk == nil || xk.Kind != frontmatter.KindMapping {
		return p
	}
	if v, ok := xk.Get("require_version").AsString(); ok {
		p.RequireVersion = strings.TrimSpace(v)
	}
	p.RequireRootFields = readStringList(xk.Get("require_root_fields"))
	p.RequireFields = readStringList(xk.Get("require_fields"))
	p.ForbidFields = readStringList(xk.Get("forbid_fields"))
	p.RequireHeadings = readStringList(xk.Get("require_headings"))
	if n := xk.Get("require_extension_prefix"); n != nil && n.ScalarKind == frontmatter.ScalarBool {
		p.RequireExtensionPrefix = n.BoolVal
	}
	if n := xk.Get("check_orphans"); n != nil && n.ScalarKind == frontmatter.ScalarBool {
		p.CheckOrphans = n.BoolVal
	}
	if n := xk.Get("check_index_coverage"); n != nil && n.ScalarKind == frontmatter.ScalarBool {
		p.CheckIndexCoverage = n.BoolVal
	}
	if n := xk.Get("warn_non_concepts"); n != nil && n.ScalarKind == frontmatter.ScalarBool {
		p.WarnNonConcepts = n.BoolVal
	}
	if n := xk.Get("fail_on_unresolved"); n != nil && n.ScalarKind == frontmatter.ScalarBool {
		p.FailOnUnresolved = n.BoolVal
	}
	if n := xk.Get("check_stale"); n != nil && n.ScalarKind == frontmatter.ScalarBool {
		p.CheckStale = n.BoolVal
	}
	return p
}

// MergePolicy overlays explicit CLI flags onto a base (bundle-declared) policy.
func MergePolicy(base, overlay Policy) Policy {
	out := base
	if overlay.RequireVersion != "" {
		out.RequireVersion = overlay.RequireVersion
	}
	out.RequireRootFields = appendUniqueStrings(out.RequireRootFields, overlay.RequireRootFields)
	out.RequireFields = appendUniqueStrings(out.RequireFields, overlay.RequireFields)
	out.ForbidFields = appendUniqueStrings(out.ForbidFields, overlay.ForbidFields)
	out.RequireHeadings = appendUniqueStrings(out.RequireHeadings, overlay.RequireHeadings)
	if overlay.RequireExtensionPrefix {
		out.RequireExtensionPrefix = true
	}
	if overlay.CheckOrphans {
		out.CheckOrphans = true
	}
	if overlay.CheckIndexCoverage {
		out.CheckIndexCoverage = true
	}
	if overlay.WarnNonConcepts {
		out.WarnNonConcepts = true
	}
	if overlay.FailOnUnresolved {
		out.FailOnUnresolved = true
	}
	if overlay.CheckStale {
		out.CheckStale = true
	}
	return out
}

func readStringList(n *frontmatter.Node) []string {
	if n == nil || n.IsEmpty() {
		return nil
	}
	var out []string
	for _, item := range n.AsItems() {
		if s, ok := item.AsString(); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func appendUniqueStrings(base, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	var out []string
	for _, s := range base {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range extra {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// applyPolicy evaluates all opt-in policy checks on b using b.EffectivePolicy.
func (b *Bundle) applyPolicy() {
	p := b.EffectivePolicy

	// 1. Optional --fail-on-unresolved: promote unresolved link/fragment/path warnings to errors.
	if p.FailOnUnresolved {
		for i := range b.Diagnostics {
			switch b.Diagnostics[i].Code {
			case CodeUnresolvedLink, CodeUnresolvedFragment, CodeUnresolvedPath, CodeDanglingSupersededBy:
				b.Diagnostics[i].Severity = SeverityError
			}
		}
	}

	// 2. Optional --check-stale: emit okf/stale-concept warnings for stale concepts (decoupled from default validate).
	if p.CheckStale {
		for _, c := range b.Concepts {
			if c.Stale && !c.StaleMalformed {
				line := 1
				if c.Frontmatter != nil {
					if e, ok := c.Frontmatter.Lookup("stale_after"); ok {
						line = e.KeyLine
					}
				}
				msg := "concept is stale"
				if c.StaleAfter != nil {
					msg = fmt.Sprintf("concept is stale (as-of %s >= stale_after %s)", b.AsOf.Format(time.RFC3339), c.StaleAfter.Format(time.RFC3339))
				}
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodeStaleConcept,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     line,
					Message:  msg,
				})
			}
		}
	}

	rootIdx := b.DocByPath["index.md"]

	// 3. --require-version: require bundle-root index.md declaring exact okf_version.
	if p.RequireVersion != "" {
		if rootIdx == nil {
			b.Diagnostics = append(b.Diagnostics, Diagnostic{
				Code:     CodePolicyVersionMismatch,
				Severity: SeverityError,
				Path:     ".",
				Message:  fmt.Sprintf("bundle root index.md is required to declare okf_version: %q", p.RequireVersion),
			})
		} else if !rootIdx.HasFrontmatter || rootIdx.Frontmatter == nil {
			b.Diagnostics = append(b.Diagnostics, Diagnostic{
				Code:     CodePolicyVersionMismatch,
				Severity: SeverityError,
				Path:     "index.md",
				Line:     1,
				Message:  fmt.Sprintf("index.md must declare okf_version: %q", p.RequireVersion),
			})
		} else {
			verNode, verLine, found := rootIdx.Frontmatter.LookupPath("okf_version")
			verStr, isStr := verNode.AsString()
			if !found || !isStr || strings.TrimSpace(verStr) != p.RequireVersion {
				if verLine == 0 {
					verLine = 1
				}
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodePolicyVersionMismatch,
					Severity: SeverityError,
					Path:     "index.md",
					Line:     verLine,
					Message:  fmt.Sprintf("okf_version must be quoted string %q", p.RequireVersion),
				})
			}
		}
	}

	// 4. --require-root-field: require fields on bundle-root index.md.
	if len(p.RequireRootFields) > 0 {
		for _, field := range p.RequireRootFields {
			if rootIdx == nil || rootIdx.Frontmatter == nil {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodePolicyMissingRootField,
					Severity: SeverityWarning,
					Path:     "index.md",
					Line:     1,
					Message:  fmt.Sprintf("bundle root index.md is missing required field %q", field),
				})
				continue
			}
			n, _, ok := rootIdx.Frontmatter.LookupPath(field)
			if !ok || n.IsEmpty() {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodePolicyMissingRootField,
					Severity: SeverityWarning,
					Path:     "index.md",
					Line:     1,
					Message:  fmt.Sprintf("bundle root index.md is missing required field %q", field),
				})
			}
		}
	}

	// 5. --require-extension-prefix on root index.md.
	if p.RequireExtensionPrefix && rootIdx != nil && rootIdx.Frontmatter != nil {
		for _, e := range rootIdx.Frontmatter.Entries {
			if !knownRootIndexKeys[e.Key] && !strings.HasPrefix(e.Key, "x-") {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodePolicyUnprefixedExtensionKey,
					Severity: SeverityWarning,
					Path:     "index.md",
					Line:     e.KeyLine,
					Message:  fmt.Sprintf("unknown bundle metadata key %q should use an x- extension prefix", e.Key),
				})
			}
		}
	}

	// 6. --warn-non-concepts: warn on non-reserved .md files without frontmatter/type.
	if p.WarnNonConcepts {
		for _, doc := range b.Docs {
			if doc.Kind == DocOther && !doc.ParseErr {
				// Avoid duplicating okf/non-string-field if type was present with wrong type.
				if doc.Frontmatter != nil {
					if tn := doc.Frontmatter.Get("type"); tn != nil && !tn.IsEmpty() {
						if _, ok := tn.AsString(); !ok {
							continue
						}
					}
				}
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodePolicyNonConcept,
					Severity: SeverityWarning,
					Path:     doc.Path,
					Line:     1,
					Message:  "Markdown file is not a concept (missing frontmatter or 'type')",
				})
			}
		}
	}

	// Parse --require-heading specs once.
	type headingReq struct {
		level int // 0 means any level
		text  string
		raw   string
	}
	var headingReqs []headingReq
	for _, raw := range p.RequireHeadings {
		lvl := 0
		txt := strings.TrimSpace(raw)
		if strings.HasPrefix(txt, "#") {
			n := 0
			for n < len(txt) && txt[n] == '#' && n < 6 {
				n++
			}
			if n > 0 && n < len(txt) && (txt[n] == ' ' || txt[n] == '\t') {
				lvl = n
				txt = strings.TrimSpace(txt[n:])
			}
		}
		if txt != "" {
			headingReqs = append(headingReqs, headingReq{level: lvl, text: txt, raw: raw})
		}
	}

	// 7. Per-concept policy checks.
	for _, c := range b.Concepts {
		for _, field := range p.RequireFields {
			n, _, ok := c.Frontmatter.LookupPath(field)
			if !ok || n.IsEmpty() {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodePolicyMissingField,
					Severity: SeverityWarning,
					Path:     c.Path,
					Line:     1,
					Message:  fmt.Sprintf("missing required frontmatter field %q", field),
				})
			}
		}

		for _, field := range p.ForbidFields {
			if _, line, ok := c.Frontmatter.LookupPath(field); ok {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodePolicyForbiddenField,
					Severity: SeverityError,
					Path:     c.Path,
					Line:     line,
					Message:  fmt.Sprintf("forbidden frontmatter field %q is present", field),
				})
			}
		}

		if p.RequireExtensionPrefix && c.Frontmatter != nil {
			for _, e := range c.Frontmatter.Entries {
				if !knownConceptKeys[e.Key] && !strings.HasPrefix(e.Key, "x-") {
					b.Diagnostics = append(b.Diagnostics, Diagnostic{
						Code:     CodePolicyUnprefixedExtensionKey,
						Severity: SeverityWarning,
						Path:     c.Path,
						Line:     e.KeyLine,
						Message:  fmt.Sprintf("unknown frontmatter key %q should use an x- extension prefix", e.Key),
					})
				}
			}
		}

		for _, hr := range headingReqs {
			found := false
			for _, h := range c.Scan.Headings {
				if (hr.level == 0 || h.Level == hr.level) && strings.EqualFold(strings.TrimSpace(h.Text), hr.text) {
					found = true
					break
				}
			}
			if !found {
				b.Diagnostics = append(b.Diagnostics, Diagnostic{
					Code:     CodePolicyMissingHeading,
					Severity: SeverityWarning,
					Path:     c.Path,
					Message:  fmt.Sprintf("missing required heading %q", hr.raw),
				})
			}
		}

		// --check-orphans uses document-level inbound edges (so links from index.md count!).
		if p.CheckOrphans && len(b.DocInbound[c.Path]) == 0 {
			b.Diagnostics = append(b.Diagnostics, Diagnostic{
				Code:     CodePolicyOrphan,
				Severity: SeverityWarning,
				Path:     c.Path,
				Message:  "orphan concept (no bundle document links to it)",
			})
		}
	}

	// 8. --check-index-coverage: every concept in directory D must be linked from D/index.md when present.
	if p.CheckIndexCoverage {
		for _, doc := range b.Docs {
			if doc.Kind != DocIndex {
				continue
			}
			idxDir := path.Dir(doc.Path)
			if idxDir == "." {
				idxDir = ""
			}
			linked := make(map[string]bool)
			for _, e := range b.DocOutbound[doc.Path] {
				linked[e.To] = true
			}
			for _, c := range b.Concepts {
				cDir := path.Dir(c.Path)
				if cDir == "." {
					cDir = ""
				}
				if cDir == idxDir && !linked[c.Path] {
					b.Diagnostics = append(b.Diagnostics, Diagnostic{
						Code:     CodePolicyUnindexedConcept,
						Severity: SeverityWarning,
						Path:     doc.Path,
						Message:  fmt.Sprintf("index does not link concept %s", c.Path),
					})
				}
			}
		}
	}
}

func readOSFileBounded(absPath string, maxBytes int64) ([]byte, bool, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	return readBounded(f, maxBytes)
}

// CheckExternalLinks validates relative links and #fragments inside host-supplied
// Markdown files located outside (or beside) the bundle (for example a repository's
// AGENTS.md), verifying exact filename case via os.ReadDir so macOS APFS and Linux
// behave identically. Cancellation returns ctx.Err(); per-file read and link issues
// are returned as sorted Diagnostics.
func CheckExternalLinks(ctx context.Context, b *Bundle, files []string) ([]Diagnostic, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b == nil || len(files) == 0 {
		return nil, nil
	}

	absRoot, err := filepath.Abs(b.RootDir)
	if err != nil {
		absRoot = b.RootDir
	}
	if evalRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = evalRoot
	}

	var diags []Diagnostic
	extScanCache := make(map[string]mdscan.Result)

	for _, fileArg := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		absFile, err := filepath.Abs(fileArg)
		if err != nil {
			diags = append(diags, Diagnostic{
				Code:     CodePolicyExternalBrokenLink,
				Severity: SeverityError,
				Path:     filepath.ToSlash(fileArg),
				Message:  fmt.Sprintf("cannot resolve external markdown file: %v", err),
			})
			continue
		}
		raw, tooLarge, err := readOSFileBounded(absFile, DefaultMaxFileBytes)
		if tooLarge {
			diags = append(diags, Diagnostic{
				Code:     CodeFileTooLarge,
				Severity: SeverityError,
				Path:     filepath.ToSlash(fileArg),
				Line:     1,
				Message:  fmt.Sprintf("external markdown file exceeds maximum size limit of %d bytes", DefaultMaxFileBytes),
			})
			continue
		}
		if err != nil {
			diags = append(diags, Diagnostic{
				Code:     CodePolicyExternalBrokenLink,
				Severity: SeverityError,
				Path:     filepath.ToSlash(fileArg),
				Message:  fmt.Sprintf("cannot read external markdown file: %v", err),
			})
			continue
		}

		label := filepath.ToSlash(fileArg)
		docFM, _ := frontmatter.Parse(raw)
		bodyStart, bodyLine := 0, 1
		if docFM.HasFrontmatter {
			bodyStart, bodyLine = docFM.BodyStart, docFM.BodyStartLine
		}
		scan := mdscan.Scan(raw, bodyStart, bodyLine)
		fileDir := filepath.Dir(absFile)
		if evalDir, err := filepath.EvalSymlinks(fileDir); err == nil {
			fileDir = evalDir
		}

		for _, lnk := range scan.Links {
			target := strings.TrimSpace(lnk.Target)
			if target == "" {
				continue
			}
			loc := target
			frag := ""
			if h := strings.IndexByte(loc, '#'); h >= 0 {
				frag = loc[h+1:]
				loc = loc[:h]
			}
			if q := strings.IndexByte(loc, '?'); q >= 0 {
				loc = loc[:q]
			}
			if loc == "" {
				if frag != "" {
					decFrag := unescapeFragment(frag)
					if !scan.HasFragment(decFrag) {
						diags = append(diags, Diagnostic{
							Code:     CodePolicyExternalBrokenFragment,
							Severity: SeverityError,
							Path:     label,
							Line:     lnk.Line,
							Message:  fmt.Sprintf("broken anchor #%s", frag),
						})
					}
				}
				continue
			}
			if hasURIScheme(loc) || strings.HasPrefix(loc, "//") {
				continue
			}
			decoded, err := url.PathUnescape(loc)
			if err != nil {
				diags = append(diags, Diagnostic{
					Code:     CodePolicyExternalBrokenLink,
					Severity: SeverityError,
					Path:     label,
					Line:     lnk.Line,
					Message:  fmt.Sprintf("invalid URI encoding in link %q", lnk.Target),
				})
				continue
			}

			var targetPath string
			if strings.HasPrefix(decoded, "/") {
				cleaned, escaped := resolveLexical("", decoded, true)
				if escaped {
					diags = append(diags, Diagnostic{
						Code:     CodePolicyExternalBrokenLink,
						Severity: SeverityError,
						Path:     label,
						Line:     lnk.Line,
						Message:  fmt.Sprintf("broken link -> %s", lnk.Target),
					})
					continue
				}
				targetPath = filepath.Join(absRoot, filepath.FromSlash(cleaned))
			} else {
				targetPath = filepath.Join(fileDir, filepath.FromSlash(decoded))
			}
			targetPath = filepath.Clean(targetPath)

			// Check exact case-sensitive existence on disk relative to fileDir / absRoot.
			baseForCase := fileDir
			if strings.HasPrefix(decoded, "/") {
				baseForCase = absRoot
			}
			if !existsCaseSensitive(targetPath, baseForCase) {
				diags = append(diags, Diagnostic{
					Code:     CodePolicyExternalBrokenLink,
					Severity: SeverityError,
					Path:     label,
					Line:     lnk.Line,
					Message:  fmt.Sprintf("broken link -> %s", lnk.Target),
				})
				continue
			}

			if frag == "" {
				continue
			}
			decFrag := unescapeFragment(frag)

			// If target is inside the bundle, check its already-scanned document anchors.
			if rel, err := filepath.Rel(absRoot, targetPath); err == nil && !strings.HasPrefix(rel, "..") && rel != ".." {
				relSlash := filepath.ToSlash(rel)
				if canon, isSym := b.SymlinkToCanonical[relSlash]; isSym {
					relSlash = canon
				}
				if bDoc, ok := b.DocByPath[relSlash]; ok {
					if !bDoc.Scan.HasFragment(decFrag) {
						diags = append(diags, Diagnostic{
							Code:     CodePolicyExternalBrokenFragment,
							Severity: SeverityError,
							Path:     label,
							Line:     lnk.Line,
							Message:  fmt.Sprintf("broken anchor -> %s", lnk.Target),
						})
					}
					continue
				}
			}

			// External .md target outside the bundle: scan and cache its anchors.
			if strings.HasSuffix(strings.ToLower(targetPath), ".md") {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				targetScan, cached := extScanCache[targetPath]
				if !cached {
					tRaw, tTooLarge, err := readOSFileBounded(targetPath, DefaultMaxFileBytes)
					if tTooLarge {
						diags = append(diags, Diagnostic{
							Code:     CodeFileTooLarge,
							Severity: SeverityError,
							Path:     label,
							Line:     lnk.Line,
							Message:  fmt.Sprintf("link target %s exceeds maximum size limit of %d bytes", lnk.Target, DefaultMaxFileBytes),
						})
						continue
					}
					if err != nil {
						diags = append(diags, Diagnostic{
							Code:     CodePolicyExternalBrokenLink,
							Severity: SeverityError,
							Path:     label,
							Line:     lnk.Line,
							Message:  fmt.Sprintf("cannot read link target %s: %v", lnk.Target, err),
						})
						continue
					}
					tfm, _ := frontmatter.Parse(tRaw)
					bs, bl := 0, 1
					if tfm.HasFrontmatter {
						bs, bl = tfm.BodyStart, tfm.BodyStartLine
					}
					targetScan = mdscan.Scan(tRaw, bs, bl)
					extScanCache[targetPath] = targetScan
				}
				if !targetScan.HasFragment(decFrag) {
					diags = append(diags, Diagnostic{
						Code:     CodePolicyExternalBrokenFragment,
						Severity: SeverityError,
						Path:     label,
						Line:     lnk.Line,
						Message:  fmt.Sprintf("broken anchor -> %s", lnk.Target),
					})
				}
			}
		}
	}
	SortDiagnostics(diags)
	return diags, nil
}

func unescapeFragment(frag string) string {
	if dec, err := url.PathUnescape(frag); err == nil {
		return dec
	}
	return frag
}

// existsCaseSensitive checks that targetPath exists with every path segment below
// the common ancestor of (targetPath, base) matching exact directory entry case.
func existsCaseSensitive(targetPath, base string) bool {
	if _, err := os.Stat(targetPath); err != nil {
		return false
	}
	common := commonAncestorDir(targetPath, base)
	rel, err := filepath.Rel(common, targetPath)
	if err != nil || rel == "." {
		return true
	}
	cur := common
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		entries, err := os.ReadDir(cur)
		if err != nil {
			return false
		}
		found := false
		for _, e := range entries {
			if e.Name() == part {
				found = true
				break
			}
		}
		if !found {
			return false
		}
		cur = filepath.Join(cur, part)
	}
	return true
}

func commonAncestorDir(a, b string) string {
	aParts := strings.Split(filepath.ToSlash(filepath.Clean(a)), "/")
	bParts := strings.Split(filepath.ToSlash(filepath.Clean(b)), "/")
	n := len(aParts)
	if len(bParts) < n {
		n = len(bParts)
	}
	i := 0
	for i < n && aParts[i] == bParts[i] {
		i++
	}
	if i == 0 {
		return string(filepath.Separator)
	}
	joined := strings.Join(aParts[:i], "/")
	if joined == "" {
		return "/"
	}
	return filepath.FromSlash(joined)
}
