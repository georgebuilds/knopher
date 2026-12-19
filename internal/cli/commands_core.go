package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/georgebuilds/knopher/mdscan"
	"github.com/georgebuilds/knopher/okf"
	"github.com/georgebuilds/knopher/search"
)

// --- search ---

type cliSearchHit struct {
	Path         string  `json:"path"`
	Title        string  `json:"title"`
	Type         string  `json:"type"`
	Status       string  `json:"status"`
	Stale        bool    `json:"stale"`
	TrustTier    string  `json:"trust_tier"`
	SupersededBy string  `json:"superseded_by"`
	Score        float64 `json:"score"`
	Snippet      string  `json:"snippet"`
}

func toCLISearchHit(h search.Hit) cliSearchHit {
	return cliSearchHit{
		Path:         h.Path,
		Title:        h.Title,
		Type:         h.Type,
		Status:       h.Status,
		Stale:        h.Stale,
		TrustTier:    h.TrustTier,
		SupersededBy: h.SupersededBy,
		Score:        h.Score,
		Snippet:      h.Snippet,
	}
}

type searchJSONEnvelope struct {
	Query   string         `json:"query"`
	Total   int            `json:"total"`
	Results []cliSearchHit `json:"results"`
}

type multiRootHit struct {
	Root string `json:"root"`
	cliSearchHit
}

type multiRootSearchJSON struct {
	Query   string         `json:"query"`
	Roots   []string       `json:"roots"`
	Total   int            `json:"total"`
	Results []multiRootHit `json:"results"`
}

func hasMisplacedRootFlag(args []string, valueFlags map[string]bool) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || a == "-h" || a == "-help" || a == "--help" {
			return false
		}
		if a == "-root" || a == "--root" || strings.HasPrefix(a, "-root=") || strings.HasPrefix(a, "--root=") {
			return true
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
				i++
			}
		}
	}
	return false
}

func runSearch(cfg globalConfig, args []string, env Env) int {
	fs := flag.NewFlagSet(cfg.prog+" search", flag.ContinueOnError)
	fs.SetOutput(env.Err)

	limit := 8
	prefix := ""
	filterType := ""
	var filterTags stringListFlag
	filterStatus := ""
	currentOnly := false
	pathsOnly := false
	asJSON := false

	fs.IntVar(&limit, "limit", 8, "Maximum results to return")
	fs.StringVar(&prefix, "prefix", "", "Restrict to directory prefix")
	fs.StringVar(&filterType, "type", "", "Filter by concept type")
	fs.Var(&filterTags, "tag", "Filter by tag (repeatable)")
	fs.StringVar(&filterStatus, "status", "", "Filter by status")
	fs.BoolVar(&currentOnly, "current", false, "Exclude deprecated and stale concepts")
	fs.BoolVar(&pathsOnly, "paths-only", false, "Print matching paths only")
	fs.BoolVar(&asJSON, "json", false, "Emit JSON output")

	searchValueFlags := map[string]bool{
		"limit":  true,
		"prefix": true,
		"type":   true,
		"tag":    true,
		"status": true,
	}
	if hasMisplacedRootFlag(args, searchValueFlags) {
		fmt.Fprintf(env.Err, "%s search: --root is a global flag; place it before the command: %s --root A --root B search QUERY\n", cfg.prog, cfg.prog)
		return ExitUsage
	}

	reordered := reorderFlags(args, searchValueFlags)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}

	if limit <= 0 {
		fmt.Fprintf(env.Err, "%s search: --limit must be greater than 0\n", cfg.prog)
		return ExitUsage
	}

	multiRoot := len(cfg.roots) > 1
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		if multiRoot {
			fmt.Fprintf(env.Err, "usage: %s [--root DIR ...] search [flags] QUERY\nHint: for unranked metadata filtering without a query, use '%s --root DIR list'.\n", cfg.prog, cfg.prog)
		} else {
			fmt.Fprintf(env.Err, "usage: %s search [flags] QUERY\nHint: for unranked metadata filtering without a query, use '%s list'.\n", cfg.prog, cfg.prog)
		}
		return ExitUsage
	}

	var specs []rootSpec
	var docs []search.Document
	if multiRoot {
		var err error
		specs, err = resolveSearchRoots(cfg.roots, cfg.wd)
		if err != nil {
			fmt.Fprintf(env.Err, "%s: %v\n", cfg.prog, err)
			return ExitUsage
		}
		for i, r := range specs {
			b, err := okf.Load(r.path, okf.LoadOptions{
				AsOf:         cfg.asOf,
				SkipBodyScan: true,
				NoPolicy:     true,
			})
			if err != nil {
				fmt.Fprintf(env.Err, "%s: %v\n", cfg.prog, err)
				return ExitUsage
			}
			docs = append(docs, b.SearchDocuments(i)...)
		}
	} else {
		b, code := loadBundleWithOpts(cfg, okf.LoadOptions{
			SkipBodyScan: true,
			NoPolicy:     true,
		}, env)
		if code != ExitOK {
			return code
		}
		docs = b.SearchDocuments(0)
	}

	resp := search.Search(docs, query, search.Options{
		Prefix:  prefix,
		Type:    filterType,
		Tags:    filterTags,
		Status:  filterStatus,
		Current: currentOnly,
		Limit:   limit,
	})

	if asJSON {
		if multiRoot {
			rootPaths := make([]string, len(specs))
			for i, r := range specs {
				rootPaths[i] = filepath.ToSlash(r.path)
			}
			results := make([]multiRootHit, len(resp.Hits))
			for i, h := range resp.Hits {
				results[i] = multiRootHit{
					Root:         rootPaths[h.Source],
					cliSearchHit: toCLISearchHit(h),
				}
			}
			return writeJSON(env.Out, env.Err, cfg.prog, multiRootSearchJSON{
				Query:   query,
				Roots:   rootPaths,
				Total:   resp.Total,
				Results: results,
			})
		}
		results := make([]cliSearchHit, len(resp.Hits))
		for i, h := range resp.Hits {
			results[i] = toCLISearchHit(h)
		}
		return writeJSON(env.Out, env.Err, cfg.prog, searchJSONEnvelope{
			Query:   query,
			Total:   resp.Total,
			Results: results,
		})
	}

	if len(resp.Hits) == 0 {
		if !pathsOnly {
			fmt.Fprintf(env.Out, "No results for %q.\n", query)
		}
		return ExitOK
	}

	if pathsOnly {
		for _, h := range resp.Hits {
			if multiRoot {
				fmt.Fprintln(env.Out, joinDisplay(specs[h.Source].display, h.Path))
			} else {
				fmt.Fprintln(env.Out, h.Path)
			}
		}
		return ExitOK
	}

	for i, h := range resp.Hits {
		var meta []string
		meta = append(meta, h.Type, h.Status, h.TrustTier)
		if h.Stale {
			meta = append(meta, "stale")
		}
		if h.SupersededBy != "" {
			meta = append(meta, "superseded_by="+h.SupersededBy)
		}
		if multiRoot {
			fmt.Fprintf(env.Out, "%d. [%s] %s  (%.4f)\n", i+1, specs[h.Source].display, h.Path, h.Score)
		} else {
			fmt.Fprintf(env.Out, "%d. %s  (%.4f)\n", i+1, h.Path, h.Score)
		}
		fmt.Fprintf(env.Out, "   %s  [%s]\n", h.Title, strings.Join(meta, " | "))
		if h.Snippet != "" {
			fmt.Fprintf(env.Out, "   %s\n", h.Snippet)
		}
	}
	if resp.Total > len(resp.Hits) {
		fmt.Fprintf(env.Out, "\nShowing %d of %d matches.\n", len(resp.Hits), resp.Total)
	}
	return ExitOK
}

// --- show ---

type outlineHeadingJSON struct {
	Level       int    `json:"level"`
	Text        string `json:"text"`
	Slug        string `json:"slug"`
	SectionPath string `json:"section_path"`
	Line        int    `json:"line"`
	EndLine     int    `json:"end_line"`
	LineCount   int    `json:"line_count"`
}

type showJSONEnvelope struct {
	Path                 string                `json:"path"`
	Kind                 okf.DocKind           `json:"kind"`
	Title                string                `json:"title"`
	Type                 string                `json:"type,omitempty"`
	Description          string                `json:"description,omitempty"`
	Tags                 []string              `json:"tags,omitempty"`
	Status               string                `json:"status,omitempty"`
	Stale                bool                  `json:"stale,omitempty"`
	StaleAfter           string                `json:"stale_after,omitempty"`
	TrustTier            string                `json:"trust_tier,omitempty"`
	VerifiedBeforeChange bool                  `json:"verified_before_change,omitempty"`
	SupersededBy         string                `json:"superseded_by,omitempty"`
	Attestable           *bool                 `json:"attestable,omitempty"`
	OutboundCount        *int                  `json:"outbound_count,omitempty"`
	InboundCount         *int                  `json:"inbound_count,omitempty"`
	FollowedChain        []string              `json:"followed_chain,omitempty"`
	Heading              *outlineHeadingJSON   `json:"heading,omitempty"`
	Headings             *[]outlineHeadingJSON `json:"headings,omitempty"`
	Content              string                `json:"content,omitempty"`
}

func runShow(cfg globalConfig, args []string, env Env) int {
	fs := flag.NewFlagSet(cfg.prog+" show", flag.ContinueOnError)
	fs.SetOutput(env.Err)

	outline := false
	followSuperseded := false
	asJSON := false

	fs.BoolVar(&outline, "outline", false, "Show metadata summary, link counts, and heading outline")
	fs.BoolVar(&followSuperseded, "follow-superseded", false, "Follow superseded_by chain")
	fs.BoolVar(&asJSON, "json", false, "Emit JSON output")

	reordered := reorderFlags(args, nil)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if !requireSingleRoot(cfg, "show", env) {
		return ExitUsage
	}

	posArgs := fs.Args()
	if len(posArgs) != 1 {
		fmt.Fprintf(env.Err, "usage: %s show [flags] REF[#HEADING]\n", cfg.prog)
		return ExitUsage
	}

	rawArg := posArgs[0]
	rawPath := rawArg
	headingQuery := ""
	hasHeading := false
	if hash := strings.IndexByte(rawArg, '#'); hash >= 0 {
		rawPath = rawArg[:hash]
		headingQuery = rawArg[hash+1:]
		hasHeading = true
	}

	b, code := loadBundle(cfg, env)
	if code != ExitOK {
		return code
	}

	doc, err := resolveDocRef(b, cfg, rawPath, false)
	if err != nil {
		fmt.Fprintf(env.Err, "%s show: %v\n", cfg.prog, err)
		return ExitFail
	}

	var followedChain []string
	if followSuperseded && doc.Concept != nil && doc.Concept.Status == "deprecated" && doc.Concept.SupersededBy != "" {
		nextConcept, chain, err := b.FollowSuperseded(doc.Concept.Path)
		if err != nil {
			fmt.Fprintf(env.Err, "%s show: %v: %s\n", cfg.prog, err, strings.Join(chain, " -> "))
			return ExitFail
		}
		if nextDoc, ok := b.DocByPath[nextConcept.Path]; ok {
			doc = nextDoc
		}
		if len(chain) > 1 {
			followedChain = chain
		}
	}

	// Emit text-mode stderr advisories for lifecycle/staleness/superseded hops.
	if !asJSON {
		if len(followedChain) > 1 {
			fmt.Fprintf(env.Err, "advisory: followed superseded_by: %s\n", strings.Join(followedChain, " -> "))
		}
		if c := doc.Concept; c != nil {
			if c.Status == "deprecated" {
				if c.SupersededBy != "" {
					fmt.Fprintf(env.Err, "advisory: %s is deprecated (superseded by %s)\n", c.Path, c.SupersededBy)
				} else {
					fmt.Fprintf(env.Err, "advisory: %s is deprecated\n", c.Path)
				}
			}
			if c.Stale {
				if c.StaleMalformed {
					fmt.Fprintf(env.Err, "advisory: %s is stale (malformed stale_after %q)\n", c.Path, c.StaleAfterRaw)
				} else if c.StaleAfter != nil {
					fmt.Fprintf(env.Err, "advisory: %s is stale (stale_after %s)\n", c.Path, c.StaleAfter.Format(time.RFC3339))
				} else {
					fmt.Fprintf(env.Err, "advisory: %s is stale\n", c.Path)
				}
			}
		}
	}

	var matchedHeading *mdscan.Heading
	if hasHeading {
		h, cands, err := mdscan.ResolveHeading(doc.Scan.Headings, headingQuery)
		if err != nil {
			if errors.Is(err, mdscan.ErrAmbiguousHeading) {
				fmt.Fprintf(env.Err, "%s show: heading #%s is ambiguous in %s; matching sections:\n", cfg.prog, headingQuery, doc.Path)
				for _, cand := range cands {
					fmt.Fprintf(env.Err, "  #%s (%s, line %d)\n", cand.SectionPath, cand.Text, cand.Line)
				}
			} else {
				fmt.Fprintf(env.Err, "%s show: heading #%s not found in %s\n", cfg.prog, headingQuery, doc.Path)
				if len(cands) > 0 {
					fmt.Fprintf(env.Err, "Available headings:\n")
					for _, cand := range cands {
						fmt.Fprintf(env.Err, "  #%s (%s)\n", cand.SectionPath, cand.Text)
					}
				}
				fmt.Fprintf(env.Err, "Hint: run '%s show --outline %s' to inspect all headings.\n", cfg.prog, doc.Path)
			}
			return ExitFail
		}
		matchedHeading = &h
	}

	if outline {
		headings := doc.Scan.Headings
		if matchedHeading != nil {
			var sub []mdscan.Heading
			for _, h := range headings {
				if h.StartByte >= matchedHeading.StartByte && h.StartByte < matchedHeading.EndByte {
					sub = append(sub, h)
				}
			}
			headings = sub
		}

		outCount := len(b.DocOutbound[doc.Path])
		inCount := len(b.DocInbound[doc.Path])
		if doc.Concept != nil {
			outCount = len(b.Outbound[doc.Path])
			inCount = len(b.Inbound[doc.Path])
		}

		if asJSON {
			envObj := buildShowEnvelope(doc, followedChain, matchedHeading)
			envObj.OutboundCount = &outCount
			envObj.InboundCount = &inCount
			oh := toOutlineHeadings(headings)
			envObj.Headings = &oh
			return writeJSON(env.Out, env.Err, cfg.prog, envObj)
		}

		writeOutlineText(env.Out, doc, outCount, inCount, headings)
		return ExitOK
	}

	content := string(doc.RawBytes)
	if matchedHeading != nil {
		content = string(doc.RawBytes[matchedHeading.StartByte:matchedHeading.EndByte])
	}

	if asJSON {
		envObj := buildShowEnvelope(doc, followedChain, matchedHeading)
		envObj.Content = content
		return writeJSON(env.Out, env.Err, cfg.prog, envObj)
	}

	_, _ = io.WriteString(env.Out, content)
	if len(content) > 0 && !strings.HasSuffix(content, "\n") {
		_, _ = io.WriteString(env.Out, "\n")
	}
	return ExitOK
}

func buildShowEnvelope(doc *okf.Document, followedChain []string, matched *mdscan.Heading) showJSONEnvelope {
	env := showJSONEnvelope{
		Path:          doc.Path,
		Kind:          doc.Kind,
		Title:         doc.DisplayTitle(),
		FollowedChain: followedChain,
	}
	if c := doc.Concept; c != nil {
		env.Type = c.Type
		env.Description = c.Description
		env.Tags = c.Tags
		env.Status = c.Status
		env.Stale = c.Stale
		env.StaleAfter = c.StaleAfterRaw
		env.TrustTier = c.TrustTier
		env.VerifiedBeforeChange = c.VerifiedBeforeChange
		env.SupersededBy = c.SupersededBy
		if c.Type == "Attested Computation" {
			att := c.Attestable
			env.Attestable = &att
		}
	}
	if matched != nil {
		env.Heading = &outlineHeadingJSON{
			Level:       matched.Level,
			Text:        matched.Text,
			Slug:        matched.Slug,
			SectionPath: matched.SectionPath,
			Line:        matched.Line,
			EndLine:     matched.EndLine,
			LineCount:   matched.LineCount,
		}
	}
	return env
}

func toOutlineHeadings(hs []mdscan.Heading) []outlineHeadingJSON {
	out := make([]outlineHeadingJSON, len(hs))
	for i, h := range hs {
		out[i] = outlineHeadingJSON{
			Level:       h.Level,
			Text:        h.Text,
			Slug:        h.Slug,
			SectionPath: h.SectionPath,
			Line:        h.Line,
			EndLine:     h.EndLine,
			LineCount:   h.LineCount,
		}
	}
	return out
}

func writeOutlineText(w io.Writer, doc *okf.Document, outCount, inCount int, headings []mdscan.Heading) {
	fmt.Fprintf(w, "Path: %s\n", doc.Path)
	fmt.Fprintf(w, "Kind: %s\n", doc.Kind)
	fmt.Fprintf(w, "Title: %s\n", doc.DisplayTitle())
	if c := doc.Concept; c != nil {
		fmt.Fprintf(w, "Type: %s\n", c.Type)
		fmt.Fprintf(w, "Status: %s\n", c.Status)
		fmt.Fprintf(w, "Trust: %s\n", c.TrustTier)
		if c.VerifiedBeforeChange {
			fmt.Fprintf(w, "Verified-Before-Change: true\n")
		}
		if c.Stale {
			if c.StaleAfterRaw != "" {
				fmt.Fprintf(w, "Stale: true (stale_after: %s)\n", c.StaleAfterRaw)
			} else {
				fmt.Fprintf(w, "Stale: true\n")
			}
		} else if c.StaleAfterRaw != "" {
			fmt.Fprintf(w, "Stale: false (stale_after: %s)\n", c.StaleAfterRaw)
		}
		if c.SupersededBy != "" {
			fmt.Fprintf(w, "Superseded-By: %s\n", c.SupersededBy)
		}
		if len(c.Tags) > 0 {
			fmt.Fprintf(w, "Tags: %s\n", strings.Join(c.Tags, ", "))
		}
		if c.Description != "" {
			fmt.Fprintf(w, "Description: %s\n", c.Description)
		}
	}
	fmt.Fprintf(w, "Links: %d outbound, %d inbound\n", outCount, inCount)
	if len(headings) == 0 {
		fmt.Fprintf(w, "\nOutline: (no headings)\n")
		return
	}
	fmt.Fprintf(w, "\nOutline:\n")
	for _, h := range headings {
		indent := strings.Repeat("  ", h.Level-1)
		ref := "#" + h.Slug
		if h.SectionPath != "" && h.SectionPath != h.Slug {
			ref = fmt.Sprintf("#%s / #%s", h.Slug, h.SectionPath)
		}
		fmt.Fprintf(w, "%s%s %s  [%s] (L%d-L%d, %d lines)\n",
			indent, strings.Repeat("#", h.Level), h.Text, ref, h.Line, h.EndLine, h.LineCount)
	}
}

// --- links ---

type linkEntryJSON struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Line int    `json:"line,omitempty"`
}

type linksJSONEnvelope struct {
	Path      string           `json:"path"`
	Kind      okf.DocKind      `json:"kind"`
	Direction string           `json:"direction"`
	Outbound  *[]linkEntryJSON `json:"outbound,omitempty"`
	Inbound   *[]linkEntryJSON `json:"inbound,omitempty"`
	External  []string         `json:"external,omitempty"`
}

func runLinks(cfg globalConfig, args []string, env Env) int {
	fs := flag.NewFlagSet(cfg.prog+" links", flag.ContinueOnError)
	fs.SetOutput(env.Err)

	direction := "both"
	showExternal := false
	asJSON := false
	fs.StringVar(&direction, "direction", "both", "Edge direction: inbound, outbound, or both")
	fs.BoolVar(&showExternal, "external", false, "Include external URLs in text output")
	fs.BoolVar(&asJSON, "json", false, "Emit JSON output")

	reordered := reorderFlags(args, map[string]bool{"direction": true})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if !requireSingleRoot(cfg, "links", env) {
		return ExitUsage
	}

	direction = strings.ToLower(strings.TrimSpace(direction))
	if direction != "inbound" && direction != "outbound" && direction != "both" {
		fmt.Fprintf(env.Err, "%s links: invalid --direction %q (expected inbound, outbound, or both)\n", cfg.prog, direction)
		return ExitUsage
	}

	posArgs := fs.Args()
	if len(posArgs) != 1 {
		fmt.Fprintf(env.Err, "usage: %s links [flags] REF\n", cfg.prog)
		return ExitUsage
	}

	b, code := loadBundle(cfg, env)
	if code != ExitOK {
		return code
	}

	doc, err := resolveDocRef(b, cfg, posArgs[0], false)
	if err != nil {
		fmt.Fprintf(env.Err, "%s links: %v\n", cfg.prog, err)
		return ExitFail
	}

	// For concepts, show concept-to-concept edges (preserving exact edge provenance contract);
	// for non-concepts (index.md / log.md), show document-level edges.
	outEdges := b.DocOutbound[doc.Path]
	inEdges := b.DocInbound[doc.Path]
	if doc.Concept != nil {
		outEdges = b.Outbound[doc.Path]
		inEdges = b.Inbound[doc.Path]
	}

	if asJSON {
		envObj := linksJSONEnvelope{
			Path:      doc.Path,
			Kind:      doc.Kind,
			Direction: direction,
			External:  doc.ExternalLinks,
		}
		if direction == "outbound" || direction == "both" {
			out := make([]linkEntryJSON, len(outEdges))
			for i, e := range outEdges {
				out[i] = linkEntryJSON{Path: e.To, Kind: e.Kind, Line: e.Line}
			}
			envObj.Outbound = &out
		}
		if direction == "inbound" || direction == "both" {
			in := make([]linkEntryJSON, len(inEdges))
			for i, e := range inEdges {
				in[i] = linkEntryJSON{Path: e.From, Kind: e.Kind, Line: e.Line}
			}
			envObj.Inbound = &in
		}
		return writeJSON(env.Out, env.Err, cfg.prog, envObj)
	}

	if direction == "outbound" || direction == "both" {
		fmt.Fprintf(env.Out, "Outbound (%d):\n", len(outEdges))
		for _, e := range outEdges {
			if e.Line > 0 {
				fmt.Fprintf(env.Out, "  -> %s  [%s] (line %d)\n", e.To, e.Kind, e.Line)
			} else {
				fmt.Fprintf(env.Out, "  -> %s  [%s]\n", e.To, e.Kind)
			}
		}
	}
	if direction == "inbound" || direction == "both" {
		if direction == "both" {
			fmt.Fprintln(env.Out)
		}
		fmt.Fprintf(env.Out, "Inbound (%d):\n", len(inEdges))
		for _, e := range inEdges {
			if e.Line > 0 {
				fmt.Fprintf(env.Out, "  <- %s  [%s] (line %d)\n", e.From, e.Kind, e.Line)
			} else {
				fmt.Fprintf(env.Out, "  <- %s  [%s]\n", e.From, e.Kind)
			}
		}
	}
	if showExternal && len(doc.ExternalLinks) > 0 {
		fmt.Fprintf(env.Out, "\nExternal (%d):\n", len(doc.ExternalLinks))
		for _, u := range doc.ExternalLinks {
			fmt.Fprintf(env.Out, "  -> %s\n", u)
		}
	}
	return ExitOK
}

// --- validate ---

type validateJSONEnvelope struct {
	OK          bool             `json:"ok"`
	OKFVersion  string           `json:"okf_version,omitempty"`
	Concepts    int              `json:"concepts"`
	Errors      int              `json:"errors"`
	Warnings    int              `json:"warnings"`
	Diagnostics []okf.Diagnostic `json:"diagnostics"`
}

func runValidate(cfg globalConfig, args []string, env Env) int {
	fs := flag.NewFlagSet(cfg.prog+" validate", flag.ContinueOnError)
	fs.SetOutput(env.Err)

	strict := false
	noPolicy := false
	asJSON := false

	var pol okf.Policy
	var reqRootFields, reqFields, forbidFields, reqHeadings, checkLinksFrom, ruleOverrides stringListFlag

	fs.BoolVar(&strict, "strict", false, "Treat warnings as failures")
	fs.BoolVar(&noPolicy, "no-policy", false, "Ignore x-knopher policy in bundle-root index.md")
	fs.BoolVar(&pol.CheckStale, "check-stale", false, "Emit okf/stale-concept warnings for stale concepts")
	fs.BoolVar(&pol.FailOnUnresolved, "fail-on-unresolved", false, "Promote unresolved links, fragments, and paths to errors")
	fs.StringVar(&pol.RequireVersion, "require-version", "", "Require bundle-root index.md okf_version")
	fs.Var(&reqRootFields, "require-root-field", "Require field in bundle-root index.md (repeatable)")
	fs.Var(&reqFields, "require-field", "Require frontmatter field in concepts (repeatable, dot-path)")
	fs.Var(&forbidFields, "forbid-field", "Forbid frontmatter field in concepts (repeatable, dot-path)")
	fs.Var(&reqHeadings, "require-heading", "Require heading in concepts (repeatable, e.g. '## Related')")
	fs.BoolVar(&pol.RequireExtensionPrefix, "require-extension-prefix", false, "Warn on unknown keys without x- prefix")
	fs.BoolVar(&pol.CheckOrphans, "check-orphans", false, "Warn on concepts with zero inbound bundle links")
	fs.BoolVar(&pol.CheckIndexCoverage, "check-index-coverage", false, "Warn when directory index.md omits a concept")
	fs.BoolVar(&pol.WarnNonConcepts, "warn-non-concepts", false, "Warn on non-reserved .md files without frontmatter or type")
	fs.Var(&ruleOverrides, "rule", "Override a rule's level: CODE=off|warning|error (repeatable)")
	fs.Var(&checkLinksFrom, "check-links-from", "Validate relative links and anchors in external Markdown file (repeatable)")
	fs.BoolVar(&asJSON, "json", false, "Emit JSON output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if !requireSingleRoot(cfg, "validate", env) {
		return ExitUsage
	}

	if len(fs.Args()) > 0 {
		fmt.Fprintf(env.Err, "usage: %s validate [flags]\n", cfg.prog)
		return ExitUsage
	}

	pol.RequireRootFields = reqRootFields
	pol.RequireFields = reqFields
	pol.ForbidFields = forbidFields
	pol.RequireHeadings = reqHeadings
	for _, spec := range ruleOverrides {
		code, rawLvl, hasEq := strings.Cut(spec, "=")
		code = strings.TrimSpace(code)
		if !hasEq || code == "" {
			fmt.Fprintf(env.Err, "%s validate: invalid --rule %q (expected CODE=off|warning|error)\n", cfg.prog, spec)
			return ExitUsage
		}
		if !okf.IsKnownRuleCode(code) {
			fmt.Fprintf(env.Err, "%s validate: unknown rule code %q in --rule %q\n", cfg.prog, code, spec)
			return ExitUsage
		}
		lvl, ok := okf.ParseRuleLevel(rawLvl)
		if !ok {
			fmt.Fprintf(env.Err, "%s validate: invalid level %q in --rule %q (expected off, warning, or error)\n", cfg.prog, rawLvl, spec)
			return ExitUsage
		}
		pol.SetRule(code, lvl)
	}
	var externalFiles []string
	for _, f := range checkLinksFrom {
		if !filepath.IsAbs(f) && cfg.wd != "" {
			f = filepath.Join(cfg.wd, f)
		}
		externalFiles = append(externalFiles, f)
	}

	b, code := loadBundleWithOpts(cfg, okf.LoadOptions{
		Policy:   pol,
		NoPolicy: noPolicy,
	}, env)
	if code != ExitOK {
		return code
	}

	if len(externalFiles) > 0 {
		extDiags, err := okf.CheckExternalLinks(context.Background(), b, externalFiles)
		if err != nil {
			fmt.Fprintf(env.Err, "%s: %v\n", cfg.prog, err)
			return ExitUsage
		}
		extDiags = b.EffectivePolicy.ApplyRuleOverrides(extDiags)
		if len(extDiags) > 0 {
			b.Diagnostics = append(b.Diagnostics, extDiags...)
			okf.SortDiagnostics(b.Diagnostics)
		}
	}

	errCount, warnCount := b.DiagnosticCounts()
	ok := errCount == 0 && (!strict || warnCount == 0)

	diags := b.Diagnostics
	if diags == nil {
		diags = []okf.Diagnostic{}
	}

	if asJSON {
		if c := writeJSON(env.Out, env.Err, cfg.prog, validateJSONEnvelope{
			OK:          ok,
			OKFVersion:  b.Meta.OKFVersion,
			Concepts:    len(b.Concepts),
			Errors:      errCount,
			Warnings:    warnCount,
			Diagnostics: diags,
		}); c != ExitOK {
			return c
		}
		if !ok {
			return ExitFail
		}
		return ExitOK
	}

	for _, d := range diags {
		loc := d.Path
		if d.Line > 0 {
			loc = fmt.Sprintf("%s:%d", d.Path, d.Line)
		}
		fmt.Fprintf(env.Out, "%-7s  %-30s  %s  %s\n", d.Severity, d.Code, loc, d.Message)
	}
	fmt.Fprintf(env.Out, "Validated %d concept(s): %d error(s), %d warning(s).\n", len(b.Concepts), errCount, warnCount)
	if !ok {
		return ExitFail
	}
	return ExitOK
}
