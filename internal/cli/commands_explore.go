package cli

import (
	"errors"
	"flag"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/georgebuilds/knopher/internal/okf"
)

// --- list ---

type listEntryJSON struct {
	Path                 string   `json:"path"`
	Type                 string   `json:"type"`
	Title                string   `json:"title"`
	Description          string   `json:"description,omitempty"`
	Tags                 []string `json:"tags,omitempty"`
	Status               string   `json:"status"`
	Active               bool     `json:"active"`
	Stale                bool     `json:"stale"`
	StaleAfter           string   `json:"stale_after,omitempty"`
	TrustTier            string   `json:"trust_tier"`
	VerifiedBeforeChange bool     `json:"verified_before_change,omitempty"`
	GeneratedBy          string   `json:"generated_by,omitempty"`
	GeneratedAt          string   `json:"generated_at,omitempty"`
	SupersededBy         string   `json:"superseded_by,omitempty"`
}

type listJSONEnvelope struct {
	Total    int             `json:"total"`
	Concepts []listEntryJSON `json:"concepts"`
}

func runList(cfg globalConfig, args []string, env Env) int {
	fs := flag.NewFlagSet(cfg.prog+" list", flag.ContinueOnError)
	fs.SetOutput(env.Err)

	prefix := ""
	filterType := ""
	var filterTags stringListFlag
	filterStatus := ""
	activeOnly := false
	deprecatedOnly := false
	staleOnly := false
	freshOnly := false
	unverifiedOnly := false
	groupBy := "none"
	pathsOnly := false
	asJSON := false

	fs.StringVar(&prefix, "prefix", "", "Restrict to directory prefix")
	fs.StringVar(&filterType, "type", "", "Filter by concept type")
	fs.Var(&filterTags, "tag", "Filter by tag (repeatable)")
	fs.StringVar(&filterStatus, "status", "", "Filter by exact status")
	fs.BoolVar(&activeOnly, "active", false, "Only stable and draft concepts (orthogonal to --stale)")
	fs.BoolVar(&deprecatedOnly, "deprecated", false, "Only deprecated concepts")
	fs.BoolVar(&staleOnly, "stale", false, "Only stale concepts")
	fs.BoolVar(&freshOnly, "fresh", false, "Only non-stale concepts")
	fs.BoolVar(&unverifiedOnly, "unverified", false, "Only unverified concepts")
	fs.StringVar(&groupBy, "group-by", "none", "Group output by: none, dir, or type")
	fs.BoolVar(&pathsOnly, "paths-only", false, "Print matching paths only")
	fs.BoolVar(&asJSON, "json", false, "Emit JSON output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if !requireSingleRoot(cfg, "list", env) {
		return ExitUsage
	}
	if len(fs.Args()) > 0 {
		fmt.Fprintf(env.Err, "usage: %s list [flags]\n", cfg.prog)
		return ExitUsage
	}

	groupBy = strings.ToLower(strings.TrimSpace(groupBy))
	if groupBy != "none" && groupBy != "dir" && groupBy != "type" {
		fmt.Fprintf(env.Err, "%s list: invalid --group-by %q (expected none, dir, or type)\n", cfg.prog, groupBy)
		return ExitUsage
	}

	b, code := loadBundleWithOpts(cfg, okf.LoadOptions{
		SkipBodyScan: true,
		NoPolicy:     true,
	}, env)
	if code != ExitOK {
		return code
	}

	var matched []*okf.Concept
	for _, c := range b.Concepts {
		if !matchesPrefix(c.Path, prefix) {
			continue
		}
		if filterType != "" && !strings.EqualFold(c.Type, filterType) {
			continue
		}
		if !hasAllTags(c.Tags, filterTags) {
			continue
		}
		if filterStatus != "" && !strings.EqualFold(c.Status, filterStatus) {
			continue
		}
		if activeOnly && !c.IsActive() {
			continue
		}
		if deprecatedOnly && c.Status != "deprecated" {
			continue
		}
		if staleOnly && !c.Stale {
			continue
		}
		if freshOnly && c.Stale {
			continue
		}
		if unverifiedOnly && c.TrustTier != okf.TrustUnverified {
			continue
		}
		matched = append(matched, c)
	}

	if asJSON {
		entries := make([]listEntryJSON, len(matched))
		for i, c := range matched {
			ent := listEntryJSON{
				Path:                 c.Path,
				Type:                 c.Type,
				Title:                c.DisplayTitle(),
				Description:          c.Description,
				Tags:                 c.Tags,
				Status:               c.Status,
				Active:               c.IsActive(),
				Stale:                c.Stale,
				StaleAfter:           c.StaleAfterRaw,
				TrustTier:            c.TrustTier,
				VerifiedBeforeChange: c.VerifiedBeforeChange,
				SupersededBy:         c.SupersededByRaw,
			}
			if c.SupersededBy != "" {
				ent.SupersededBy = c.SupersededBy
			}
			if c.Generated != nil {
				ent.GeneratedBy = c.Generated.By
				if c.Generated.HasAt {
					ent.GeneratedAt = c.Generated.At.Format(time.RFC3339)
				}
			}
			entries[i] = ent
		}
		return writeJSON(env.Out, env.Err, cfg.prog, listJSONEnvelope{
			Total:    len(entries),
			Concepts: entries,
		})
	}

	if len(matched) == 0 {
		if !pathsOnly {
			fmt.Fprintln(env.Out, "No concepts match.")
		}
		return ExitOK
	}

	if pathsOnly {
		for _, c := range matched {
			fmt.Fprintln(env.Out, c.Path)
		}
		return ExitOK
	}

	switch groupBy {
	case "dir":
		groups := make(map[string][]*okf.Concept)
		var dirs []string
		for _, c := range matched {
			d := path.Dir(c.Path)
			if d == "." {
				d = ""
			}
			if _, ok := groups[d]; !ok {
				dirs = append(dirs, d)
			}
			groups[d] = append(groups[d], c)
		}
		sort.Strings(dirs)
		for idx, d := range dirs {
			if idx > 0 {
				fmt.Fprintln(env.Out)
			}
			if d == "" {
				for _, c := range groups[d] {
					printTOCConceptLine(env.Out, c, "")
				}
				continue
			}
			header := d + "/"
			if idxDoc, ok := b.DocByPath[d+"/index.md"]; ok {
				title := idxDoc.DisplayTitle()
				if title != idxDoc.Path {
					header = fmt.Sprintf("%s/ - %s", d, title)
				}
			}
			fmt.Fprintln(env.Out, header)
			for _, c := range groups[d] {
				printTOCConceptLine(env.Out, c, "  ")
			}
		}
	case "type":
		groups := make(map[string][]*okf.Concept)
		var types []string
		for _, c := range matched {
			if _, ok := groups[c.Type]; !ok {
				types = append(types, c.Type)
			}
			groups[c.Type] = append(groups[c.Type], c)
		}
		sort.Strings(types)
		for idx, t := range types {
			if idx > 0 {
				fmt.Fprintln(env.Out)
			}
			fmt.Fprintf(env.Out, "%s (%d)\n", t, len(groups[t]))
			for _, c := range groups[t] {
				printListConceptLine(env.Out, c, "  ")
			}
		}
	default:
		for _, c := range matched {
			printListConceptLine(env.Out, c, "")
		}
	}
	return ExitOK
}

func printTOCConceptLine(w interface{ Write([]byte) (int, error) }, c *okf.Concept, indent string) {
	statusNote := ""
	if c.Status != "stable" {
		statusNote = fmt.Sprintf(" (%s)", c.Status)
	}
	if c.Stale {
		statusNote += " [stale]"
	}
	fmt.Fprintf(w, "%s%-36s [%s] %s%s\n", indent, c.Path, c.Type, c.DisplayTitle(), statusNote)
}

func printListConceptLine(w interface{ Write([]byte) (int, error) }, c *okf.Concept, indent string) {
	var meta []string
	meta = append(meta, c.Status, c.TrustTier)
	if c.Stale {
		meta = append(meta, "stale")
	}
	if c.SupersededBy != "" {
		meta = append(meta, "superseded_by="+c.SupersededBy)
	} else if c.SupersededByRaw != "" {
		meta = append(meta, "superseded_by="+c.SupersededByRaw)
	}
	fmt.Fprintf(w, "%s%s  [%s]  %s\n", indent, c.Path, c.Type, c.DisplayTitle())
	if c.Description != "" {
		fmt.Fprintf(w, "%s    %s\n", indent, c.Description)
	}
	fmt.Fprintf(w, "%s    (%s)\n", indent, strings.Join(meta, " | "))
}

func hasAllTags(docTags, wantTags []string) bool {
	for _, want := range wantTags {
		if want == "" {
			continue
		}
		found := false
		for _, dt := range docTags {
			if strings.EqualFold(dt, want) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// --- read (bounded BFS agent context pack) ---

type readConceptJSON struct {
	Path         string `json:"path"`
	Distance     int    `json:"distance"`
	Type         string `json:"type"`
	Title        string `json:"title"`
	Description  string `json:"description,omitempty"`
	Status       string `json:"status"`
	Stale        bool   `json:"stale"`
	TrustTier    string `json:"trust_tier"`
	SupersededBy string `json:"superseded_by,omitempty"`
	Body         string `json:"body,omitempty"`
}

type deprecatedOmittedJSON struct {
	Path         string `json:"path"`
	SupersededBy string `json:"superseded_by,omitempty"`
}

type readJSONEnvelope struct {
	Root              string                  `json:"root"`
	Depth             int                     `json:"depth"`
	Truncated         bool                    `json:"truncated"`
	OmittedCount      int                     `json:"omitted_count,omitempty"`
	Concepts          []readConceptJSON       `json:"concepts"`
	DeprecatedOmitted []deprecatedOmittedJSON `json:"deprecated_omitted"`
}

func runRead(cfg globalConfig, args []string, env Env) int {
	fs := flag.NewFlagSet(cfg.prog+" read", flag.ContinueOnError)
	fs.SetOutput(env.Err)

	depth := 1
	fullBodies := false
	maxChars := 60000
	includeDeprecated := false
	var edgeKinds stringListFlag
	asJSON := false

	fs.IntVar(&depth, "depth", 1, "Outbound hop depth to include")
	fs.BoolVar(&fullBodies, "full", false, "Include full bodies of linked neighbors")
	fs.IntVar(&maxChars, "max-chars", 60000, "Maximum character budget (0 for unlimited)")
	fs.BoolVar(&includeDeprecated, "include-deprecated", false, "Include deprecated neighbors")
	fs.Var(&edgeKinds, "edge-kind", "Restrict traversal to provenance kind(s) (repeatable)")
	fs.BoolVar(&asJSON, "json", false, "Emit JSON output")

	reordered := reorderFlags(args, map[string]bool{
		"depth":     true,
		"max-chars": true,
		"edge-kind": true,
	})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if !requireSingleRoot(cfg, "read", env) {
		return ExitUsage
	}

	if depth < 0 {
		fmt.Fprintf(env.Err, "%s read: --depth must be >= 0\n", cfg.prog)
		return ExitUsage
	}
	if maxChars < 0 {
		fmt.Fprintf(env.Err, "%s read: --max-chars must be >= 0\n", cfg.prog)
		return ExitUsage
	}

	posArgs := fs.Args()
	if len(posArgs) != 1 {
		fmt.Fprintf(env.Err, "usage: %s read [flags] REF\n", cfg.prog)
		return ExitUsage
	}
	if strings.Contains(posArgs[0], "#") {
		fmt.Fprintf(env.Err, "%s read: takes a concept, not a heading (use '%s show %s' for one section)\n", cfg.prog, cfg.prog, posArgs[0])
		return ExitUsage
	}

	b, code := loadBundle(cfg, env)
	if code != ExitOK {
		return code
	}

	startDoc, err := resolveDocRef(b, cfg, posArgs[0], true)
	if err != nil {
		fmt.Fprintf(env.Err, "%s read: %v\n", cfg.prog, err)
		return ExitFail
	}

	kindSet := makeKindSet(edgeKinds)

	// BFS over outbound concept-to-concept edges (deduplicating (from, to) pairs!).
	type qItem struct {
		path string
		dist int
	}
	seen := map[string]int{startDoc.Path: 0}
	queue := []qItem{{path: startDoc.Path, dist: 0}}
	order := []string{startDoc.Path}
	var deprecatedSkipped []deprecatedOmittedJSON

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.dist >= depth {
			continue
		}
		for _, neighbor := range b.UniqueOutboundConcepts(cur.path, kindSet) {
			if _, ok := seen[neighbor]; ok {
				continue
			}
			seen[neighbor] = cur.dist + 1
			nc := b.ConceptByPath[neighbor]
			if nc == nil {
				continue
			}
			if nc.Status == "deprecated" && !includeDeprecated {
				deprecatedSkipped = append(deprecatedSkipped, deprecatedOmittedJSON{
					Path:         nc.Path,
					SupersededBy: nc.SupersededBy,
				})
				continue
			}
			order = append(order, neighbor)
			queue = append(queue, qItem{path: neighbor, dist: cur.dist + 1})
		}
	}

	// Build entries while respecting --max-chars (0 = unlimited).
	var entries []readConceptJSON
	usedChars := 0
	truncated := false
	omittedCount := 0

	for i, p := range order {
		c := b.ConceptByPath[p]
		includeBody := (p == startDoc.Path) || fullBodies
		body := ""
		if includeBody && c.BodyStart < len(c.RawBytes) {
			body = strings.TrimSpace(string(c.RawBytes[c.BodyStart:]))
		}
		ent := readConceptJSON{
			Path:         c.Path,
			Distance:     seen[p],
			Type:         c.Type,
			Title:        c.DisplayTitle(),
			Description:  c.Description,
			Status:       c.Status,
			Stale:        c.Stale,
			TrustTier:    c.TrustTier,
			SupersededBy: c.SupersededBy,
			Body:         body,
		}
		chunkLen := estimateReadChunkLen(ent)
		if maxChars > 0 && i > 0 && usedChars+chunkLen > maxChars {
			truncated = true
			omittedCount = len(order) - i
			break
		}
		usedChars += chunkLen
		entries = append(entries, ent)
	}

	if deprecatedSkipped == nil {
		deprecatedSkipped = []deprecatedOmittedJSON{}
	}

	if asJSON {
		return writeJSON(env.Out, env.Err, cfg.prog, readJSONEnvelope{
			Root:              startDoc.Path,
			Depth:             depth,
			Truncated:         truncated,
			OmittedCount:      omittedCount,
			Concepts:          entries,
			DeprecatedOmitted: deprecatedSkipped,
		})
	}

	// Text output: clean Markdown pack on stdout; truncation & skipped-deprecated advisories on stderr!
	for i, ent := range entries {
		statusBadge := ""
		if ent.Status != "stable" {
			statusBadge = fmt.Sprintf(" (%s", ent.Status)
			if ent.SupersededBy != "" {
				statusBadge += "; superseded by " + ent.SupersededBy
			}
			statusBadge += ")"
		}
		if ent.Stale {
			statusBadge += " [stale]"
		}
		if ent.Body != "" {
			if i > 0 {
				fmt.Fprintln(env.Out)
			}
			fmt.Fprintf(env.Out, "=== %s  [%s]  %s%s ===\n\n%s\n", ent.Path, ent.Type, ent.Title, statusBadge, ent.Body)
		} else {
			if i == 1 && !fullBodies {
				fmt.Fprintf(env.Out, "\nLinked concepts (run '%s show <path>' for full text or '%s read --full %s'):\n\n", cfg.prog, cfg.prog, startDoc.Path)
			}
			fmt.Fprintf(env.Out, "- %s  [%s]  %s%s\n", ent.Path, ent.Type, ent.Title, statusBadge)
			if ent.Description != "" {
				fmt.Fprintf(env.Out, "  %s\n", ent.Description)
			}
		}
	}

	if truncated {
		fmt.Fprintf(env.Err, "advisory: stopped at --max-chars %d (%d concept(s) omitted)\n", maxChars, omittedCount)
	}
	for _, d := range deprecatedSkipped {
		if d.SupersededBy != "" {
			fmt.Fprintf(env.Err, "advisory: omitted deprecated neighbor %s (superseded by %s; pass --include-deprecated to include)\n", d.Path, d.SupersededBy)
		} else {
			fmt.Fprintf(env.Err, "advisory: omitted deprecated neighbor %s (pass --include-deprecated to include)\n", d.Path)
		}
	}
	return ExitOK
}

func estimateReadChunkLen(e readConceptJSON) int {
	n := len(e.Path) + len(e.Type) + len(e.Title) + len(e.Description) + 32
	if e.Body != "" {
		n += len(e.Body)
	}
	return n
}

// --- neighbors (alias: related) ---

type neighborEntryJSON struct {
	Path     string `json:"path"`
	Distance int    `json:"distance"`
	Title    string `json:"title"`
	Type     string `json:"type"`
	Status   string `json:"status"`
}

type neighborsJSONEnvelope struct {
	Root      string              `json:"root"`
	Depth     int                 `json:"depth"`
	Direction string              `json:"direction"`
	Neighbors []neighborEntryJSON `json:"neighbors"`
}

func runNeighbors(cfg globalConfig, args []string, env Env) int {
	fs := flag.NewFlagSet(cfg.prog+" neighbors", flag.ContinueOnError)
	fs.SetOutput(env.Err)

	depth := 1
	direction := "both"
	var edgeKinds stringListFlag
	pathsOnly := false
	asJSON := false

	fs.IntVar(&depth, "depth", 1, "Maximum hop distance")
	fs.StringVar(&direction, "direction", "both", "Traversal direction: inbound, outbound, or both")
	fs.Var(&edgeKinds, "edge-kind", "Restrict traversal to provenance kind(s) (repeatable)")
	fs.BoolVar(&pathsOnly, "paths-only", false, "Print concept paths only")
	fs.BoolVar(&asJSON, "json", false, "Emit JSON output")

	reordered := reorderFlags(args, map[string]bool{
		"depth":     true,
		"direction": true,
		"edge-kind": true,
	})
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if !requireSingleRoot(cfg, "neighbors", env) {
		return ExitUsage
	}

	if depth < 0 {
		fmt.Fprintf(env.Err, "%s neighbors: --depth must be >= 0\n", cfg.prog)
		return ExitUsage
	}
	direction = strings.ToLower(strings.TrimSpace(direction))
	if direction != "inbound" && direction != "outbound" && direction != "both" {
		fmt.Fprintf(env.Err, "%s neighbors: invalid --direction %q (expected inbound, outbound, or both)\n", cfg.prog, direction)
		return ExitUsage
	}

	posArgs := fs.Args()
	if len(posArgs) != 1 {
		fmt.Fprintf(env.Err, "usage: %s neighbors [flags] REF\n", cfg.prog)
		return ExitUsage
	}

	b, code := loadBundle(cfg, env)
	if code != ExitOK {
		return code
	}

	startDoc, err := resolveDocRef(b, cfg, posArgs[0], true)
	if err != nil {
		fmt.Fprintf(env.Err, "%s neighbors: %v\n", cfg.prog, err)
		return ExitFail
	}

	kindSet := makeKindSet(edgeKinds)

	type qItem struct {
		path string
		dist int
	}
	seen := map[string]int{startDoc.Path: 0}
	queue := []qItem{{path: startDoc.Path, dist: 0}}
	order := []string{startDoc.Path}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.dist >= depth {
			continue
		}
		adjSet := make(map[string]bool)
		if direction == "outbound" || direction == "both" {
			for _, to := range b.UniqueOutboundConcepts(cur.path, kindSet) {
				adjSet[to] = true
			}
		}
		if direction == "inbound" || direction == "both" {
			for _, from := range b.UniqueInboundConcepts(cur.path, kindSet) {
				adjSet[from] = true
			}
		}
		adj := make([]string, 0, len(adjSet))
		for p := range adjSet {
			adj = append(adj, p)
		}
		sort.Strings(adj)
		for _, n := range adj {
			if _, ok := seen[n]; !ok {
				seen[n] = cur.dist + 1
				order = append(order, n)
				queue = append(queue, qItem{path: n, dist: cur.dist + 1})
			}
		}
	}

	if asJSON {
		entries := make([]neighborEntryJSON, len(order))
		for i, p := range order {
			c := b.ConceptByPath[p]
			entries[i] = neighborEntryJSON{
				Path:     c.Path,
				Distance: seen[p],
				Title:    c.DisplayTitle(),
				Type:     c.Type,
				Status:   c.Status,
			}
		}
		return writeJSON(env.Out, env.Err, cfg.prog, neighborsJSONEnvelope{
			Root:      startDoc.Path,
			Depth:     depth,
			Direction: direction,
			Neighbors: entries,
		})
	}

	if pathsOnly {
		for _, p := range order {
			fmt.Fprintln(env.Out, p)
		}
		return ExitOK
	}

	for _, p := range order {
		c := b.ConceptByPath[p]
		marker := "*"
		if seen[p] > 0 {
			marker = fmt.Sprintf("%d", seen[p])
		}
		fmt.Fprintf(env.Out, "[%s] %-44s %s\n", marker, c.Path, c.DisplayTitle())
	}
	return ExitOK
}

// --- graph ---

type graphNodeJSON struct {
	Path   string `json:"path"`
	Title  string `json:"title"`
	Type   string `json:"type"`
	Status string `json:"status"`
	Stale  bool   `json:"stale"`
}

type graphEdgeJSON struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Kinds []string `json:"kinds"`
}

type graphJSONEnvelope struct {
	Nodes []graphNodeJSON `json:"nodes"`
	Edges []graphEdgeJSON `json:"edges"`
}

func runGraph(cfg globalConfig, args []string, env Env) int {
	fs := flag.NewFlagSet(cfg.prog+" graph", flag.ContinueOnError)
	fs.SetOutput(env.Err)

	format := "mermaid"
	prefix := ""
	currentOnly := false
	var edgeKinds stringListFlag
	asJSON := false

	fs.StringVar(&format, "format", "mermaid", "Output format: mermaid, dot, or json")
	fs.StringVar(&prefix, "prefix", "", "Restrict nodes to directory prefix")
	fs.BoolVar(&currentOnly, "current", false, "Exclude deprecated and stale concepts")
	fs.Var(&edgeKinds, "edge-kind", "Restrict edges to provenance kind(s) (repeatable)")
	fs.BoolVar(&asJSON, "json", false, "Emit JSON output (alias for --format json)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if !requireSingleRoot(cfg, "graph", env) {
		return ExitUsage
	}
	if len(fs.Args()) > 0 {
		fmt.Fprintf(env.Err, "usage: %s graph [flags]\n", cfg.prog)
		return ExitUsage
	}

	format = strings.ToLower(strings.TrimSpace(format))
	if asJSON {
		format = "json"
	}
	if format != "mermaid" && format != "dot" && format != "json" {
		fmt.Fprintf(env.Err, "%s graph: invalid --format %q (expected mermaid, dot, or json)\n", cfg.prog, format)
		return ExitUsage
	}

	b, code := loadBundle(cfg, env)
	if code != ExitOK {
		return code
	}

	kindSet := makeKindSet(edgeKinds)

	var nodes []*okf.Concept
	nodeAllowed := make(map[string]bool)
	for _, c := range b.Concepts {
		if !matchesPrefix(c.Path, prefix) {
			continue
		}
		if currentOnly && !c.IsCurrent() {
			continue
		}
		nodes = append(nodes, c)
		nodeAllowed[c.Path] = true
	}

	// Deduplicate (from, to) pairs while recording provenance kinds for JSON.
	type pair struct{ from, to string }
	pairKinds := make(map[pair][]string)
	var pairs []pair
	for _, e := range b.Edges {
		if !nodeAllowed[e.From] || !nodeAllowed[e.To] {
			continue
		}
		if len(kindSet) > 0 && !kindSet[e.Kind] {
			continue
		}
		k := pair{from: e.From, to: e.To}
		if _, exists := pairKinds[k]; !exists {
			pairs = append(pairs, k)
		}
		pairKinds[k] = append(pairKinds[k], e.Kind)
	}

	switch format {
	case "json":
		jNodes := make([]graphNodeJSON, len(nodes))
		for i, c := range nodes {
			jNodes[i] = graphNodeJSON{
				Path:   c.Path,
				Title:  c.DisplayTitle(),
				Type:   c.Type,
				Status: c.Status,
				Stale:  c.Stale,
			}
		}
		jEdges := make([]graphEdgeJSON, len(pairs))
		for i, p := range pairs {
			jEdges[i] = graphEdgeJSON{
				From:  p.from,
				To:    p.to,
				Kinds: pairKinds[p],
			}
		}
		return writeJSON(env.Out, env.Err, cfg.prog, graphJSONEnvelope{
			Nodes: jNodes,
			Edges: jEdges,
		})
	case "dot":
		fmt.Fprintln(env.Out, "digraph knopher {")
		fmt.Fprintln(env.Out, "  rankdir=LR; node [shape=box, fontsize=10];")
		for _, p := range pairs {
			fmt.Fprintf(env.Out, "  %s -> %s;\n", dotQuote(p.from), dotQuote(p.to))
		}
		fmt.Fprintln(env.Out, "}")
	default:
		fmt.Fprintln(env.Out, "graph LR")
		ids := make(map[string]string, len(nodes))
		for i, c := range nodes {
			ids[c.Path] = fmt.Sprintf("n%d", i)
		}
		for _, p := range pairs {
			fromTitle := b.ConceptByPath[p.from].DisplayTitle()
			toTitle := b.ConceptByPath[p.to].DisplayTitle()
			fmt.Fprintf(env.Out, "  %s[%s] --> %s[%s]\n", ids[p.from], mermaidLabel(fromTitle), ids[p.to], mermaidLabel(toTitle))
		}
	}
	return ExitOK
}

func dotQuote(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	return "\"" + s + "\""
}

func mermaidLabel(s string) string {
	s = strings.ReplaceAll(s, "#", "#35;")
	s = strings.ReplaceAll(s, "\"", "#quot;")
	return "\"" + s + "\""
}

// --- stats ---

type hubJSON struct {
	Path    string `json:"path"`
	Inbound int    `json:"inbound"`
}

type statsJSONEnvelope struct {
	Root               string         `json:"root"`
	Title              string         `json:"title,omitempty"`
	OKFVersion         string         `json:"okf_version,omitempty"`
	Concepts           int            `json:"concepts"`
	Indexes            int            `json:"indexes"`
	Directories        int            `json:"directories"`
	UniqueConceptEdges int            `json:"unique_concept_edges"`
	AvgLinksPerConcept float64        `json:"avg_links_per_concept"`
	EdgesByKind        map[string]int `json:"edges_by_kind"`
	ApproxWords        int            `json:"approx_words"`
	Status             map[string]int `json:"status"`
	Trust              map[string]int `json:"trust"`
	Types              map[string]int `json:"types"`
	Tags               map[string]int `json:"tags"`
	Stale              []string       `json:"stale"`
	Orphans            []string       `json:"orphans"`
	MostLinkedTo       []hubJSON      `json:"most_linked_to"`
}

func runStats(cfg globalConfig, args []string, env Env) int {
	fs := flag.NewFlagSet(cfg.prog+" stats", flag.ContinueOnError)
	fs.SetOutput(env.Err)

	facet := ""
	asJSON := false
	fs.StringVar(&facet, "facet", "", "Print frequency table for: tags, types, status, or trust")
	fs.BoolVar(&asJSON, "json", false, "Emit JSON output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	if !requireSingleRoot(cfg, "stats", env) {
		return ExitUsage
	}
	if len(fs.Args()) > 0 {
		fmt.Fprintf(env.Err, "usage: %s stats [flags]\n", cfg.prog)
		return ExitUsage
	}

	facet = strings.ToLower(strings.TrimSpace(facet))
	if facet != "" && facet != "tags" && facet != "types" && facet != "status" && facet != "trust" {
		fmt.Fprintf(env.Err, "%s stats: invalid --facet %q (expected tags, types, status, or trust)\n", cfg.prog, facet)
		return ExitUsage
	}

	b, code := loadBundle(cfg, env)
	if code != ExitOK {
		return code
	}

	statusCounts := make(map[string]int)
	trustCounts := make(map[string]int)
	typeCounts := make(map[string]int)
	tagCounts := make(map[string]int)
	edgesByKind := make(map[string]int)
	stale := []string{}
	orphans := []string{}
	approxWords := 0

	indexes := 0
	for _, d := range b.Docs {
		if d.Kind == okf.DocIndex {
			indexes++
		}
	}

	for _, e := range b.Edges {
		edgesByKind[e.Kind]++
	}

	uniqueEdges := 0
	inboundCounts := make(map[string]int, len(b.Concepts))
	for _, c := range b.Concepts {
		statusCounts[c.Status]++
		trustCounts[c.TrustTier]++
		typeCounts[c.Type]++
		for _, t := range c.Tags {
			tagCounts[t]++
		}
		if c.Stale {
			stale = append(stale, c.Path)
		}
		// Orphan check uses document-level inbound (so links from index.md count!).
		if len(b.DocInbound[c.Path]) == 0 {
			orphans = append(orphans, c.Path)
		}
		if c.BodyStart < len(c.RawBytes) {
			approxWords += len(strings.Fields(string(c.RawBytes[c.BodyStart:])))
		}
		outs := b.UniqueOutboundConcepts(c.Path, nil)
		uniqueEdges += len(outs)
		for _, to := range outs {
			inboundCounts[to]++
		}
	}

	if facet != "" {
		var counts map[string]int
		switch facet {
		case "tags":
			counts = tagCounts
		case "types":
			counts = typeCounts
		case "status":
			counts = statusCounts
		case "trust":
			counts = trustCounts
		}
		if asJSON {
			return writeJSON(env.Out, env.Err, cfg.prog, counts)
		}
		type kv struct {
			k string
			v int
		}
		rows := make([]kv, 0, len(counts))
		for k, v := range counts {
			rows = append(rows, kv{k: k, v: v})
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].v != rows[j].v {
				return rows[i].v > rows[j].v
			}
			return rows[i].k < rows[j].k
		})
		for _, r := range rows {
			fmt.Fprintf(env.Out, "%4d  %s\n", r.v, r.k)
		}
		return ExitOK
	}

	hubs := make([]hubJSON, 0, len(b.Concepts))
	for _, c := range b.Concepts {
		hubs = append(hubs, hubJSON{Path: c.Path, Inbound: inboundCounts[c.Path]})
	}
	sort.Slice(hubs, func(i, j int) bool {
		if hubs[i].Inbound != hubs[j].Inbound {
			return hubs[i].Inbound > hubs[j].Inbound
		}
		return hubs[i].Path < hubs[j].Path
	})
	if len(hubs) > 10 {
		hubs = hubs[:10]
	}

	avgLinks := 0.0
	if len(b.Concepts) > 0 {
		avgLinks = float64(int((float64(uniqueEdges)/float64(len(b.Concepts)))*100+0.5)) / 100
	}

	payload := statsJSONEnvelope{
		Root:               b.RootDir,
		Title:              b.Meta.Title,
		OKFVersion:         b.Meta.OKFVersion,
		Concepts:           len(b.Concepts),
		Indexes:            indexes,
		Directories:        len(b.Dirs),
		UniqueConceptEdges: uniqueEdges,
		AvgLinksPerConcept: avgLinks,
		EdgesByKind:        edgesByKind,
		ApproxWords:        approxWords,
		Status:             statusCounts,
		Trust:              trustCounts,
		Types:              typeCounts,
		Tags:               tagCounts,
		Stale:              stale,
		Orphans:            orphans,
		MostLinkedTo:       hubs,
	}

	if asJSON {
		return writeJSON(env.Out, env.Err, cfg.prog, payload)
	}

	ver := b.Meta.OKFVersion
	if ver == "" {
		ver = "undeclared"
	}
	title := b.Meta.Title
	if title == "" {
		title = b.RootDir
	}
	fmt.Fprintf(env.Out, "bundle               %s (OKF %s)\n", title, ver)
	fmt.Fprintf(env.Out, "concepts             %d (+ %d index files)\n", payload.Concepts, payload.Indexes)
	fmt.Fprintf(env.Out, "directories          %d\n", payload.Directories)
	fmt.Fprintf(env.Out, "concept links        %d (avg %.2f/concept)\n", payload.UniqueConceptEdges, payload.AvgLinksPerConcept)
	fmt.Fprintf(env.Out, "approx words         %d\n", payload.ApproxWords)
	fmt.Fprintf(env.Out, "status               %s\n", formatCountMap(statusCounts))
	fmt.Fprintf(env.Out, "trust                %s\n", formatCountMap(trustCounts))
	fmt.Fprintf(env.Out, "stale                %d\n", len(stale))
	for _, p := range stale {
		fmt.Fprintf(env.Out, "  - %s\n", p)
	}
	fmt.Fprintf(env.Out, "orphans              %d\n", len(orphans))
	for _, p := range orphans {
		fmt.Fprintf(env.Out, "  - %s\n", p)
	}
	if len(hubs) > 0 {
		fmt.Fprintln(env.Out)
		fmt.Fprintln(env.Out, "most linked to:")
		for _, h := range hubs {
			fmt.Fprintf(env.Out, "  %3d  %s\n", h.Inbound, h.Path)
		}
	}
	return ExitOK
}

func formatCountMap(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s %d", k, m[k])
	}
	return strings.Join(parts, ", ")
}
