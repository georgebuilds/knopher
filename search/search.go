package search

import (
	"math"
	"path"
	"sort"
	"strings"
	"unicode"
)

// Document is the in-memory search projection of a concept.
type Document struct {
	Source        int // Optional opaque caller-assigned source index echoed to Hit.Source.
	Path          string
	Title         string
	Type          string
	Description   string
	Tags          []string
	Body          string
	BodyStartLine int // Optional 1-based file line where Body begins (defaults to 1 when <= 0).
	Status        string
	StatusKnown   bool
	Stale         bool
	TrustTier     string
	SupersededBy  string
}

// Options configures filtering, ranking limits, and snippet sizing.
type Options struct {
	Prefix        string
	Type          string
	Tags          []string
	Status        string
	Current       bool
	Limit         int
	MaxSnippetLen int
	// Filter optionally restricts candidate hits using a caller-supplied
	// predicate evaluated after corpus IDF statistics are computed.
	Filter func(Document) bool
}

// Hit is a single ranked search result.
type Hit struct {
	Source       int     `json:"-"`
	Path         string  `json:"path"`
	Title        string  `json:"title"`
	Type         string  `json:"type"`
	Status       string  `json:"status"`
	Stale        bool    `json:"stale"`
	TrustTier    string  `json:"trust_tier"`
	SupersededBy string  `json:"superseded_by"`
	Score        float64 `json:"score"`
	Line         int     `json:"line,omitempty"`
	Snippet      string  `json:"snippet"`
}

// Response holds ranked hits and the total match count before truncation.
type Response struct {
	Total int
	Hits  []Hit
}

const (
	numFields = 5
	fPath     = 0
	fTitle    = 1
	fTags     = 2
	fDesc     = 3
	fBody     = 4

	bm25K1 = 1.2

	deprecatedDemotion = 0.35
	unknownDemotion    = 0.50
	staleDemotion      = 0.60
)

var fieldWeights = [numFields]float64{
	fPath:  6.0,
	fTitle: 4.5,
	fTags:  3.5,
	fDesc:  2.2,
	fBody:  1.0,
}

var fieldB = [numFields]float64{
	fPath:  0.30,
	fTitle: 0.40,
	fTags:  0.30,
	fDesc:  0.45,
	fBody:  0.65,
}

type indexedDoc struct {
	doc      Document
	fieldLen [numFields]int
	tf       [numFields]map[string]int
}

// Search ranks docs against query using field-weighted BM25F, lifecycle demotion,
// metadata filters, and deterministic path tie-breaking.
func Search(docs []Document, query string, opts Options) Response {
	if opts.Limit <= 0 {
		opts.Limit = 8
	}
	if opts.MaxSnippetLen <= 0 {
		opts.MaxSnippetLen = 200
	}

	rawQueryTerms := Tokenize(query)
	if len(rawQueryTerms) == 0 || len(docs) == 0 {
		return Response{Total: 0, Hits: []Hit{}}
	}

	// Deduplicate query terms while preserving order.
	qTerms := make([]string, 0, len(rawQueryTerms))
	qSet := make(map[string]bool, len(rawQueryTerms))
	for _, t := range rawQueryTerms {
		if !qSet[t] {
			qSet[t] = true
			qTerms = append(qTerms, t)
		}
	}

	// Index corpus fields and compute average field lengths (over non-empty fields)
	// and document frequencies.
	n := len(docs)
	indexed := make([]indexedDoc, n)
	var totalLen [numFields]float64
	var nonEmptyCount [numFields]int
	df := make(map[string]int, len(qTerms))

	for i, d := range docs {
		id := indexedDoc{doc: d}
		pathText := strings.TrimSuffix(d.Path, ".md")
		fields := [numFields][]string{
			fPath:  Tokenize(pathText),
			fTitle: Tokenize(d.Title),
			fTags:  Tokenize(strings.Join(d.Tags, " ")),
			fDesc:  Tokenize(d.Description),
			fBody:  Tokenize(d.Body),
		}
		seenInDoc := make(map[string]bool, len(qTerms))
		for f := 0; f < numFields; f++ {
			toks := fields[f]
			id.fieldLen[f] = len(toks)
			if len(toks) == 0 {
				continue
			}
			totalLen[f] += float64(len(toks))
			nonEmptyCount[f]++
			// Only track term frequencies for terms in the query (fast on large vaults).
			for _, tok := range toks {
				if !qSet[tok] {
					continue
				}
				if id.tf[f] == nil {
					id.tf[f] = make(map[string]int, len(qTerms))
				}
				id.tf[f][tok]++
				seenInDoc[tok] = true
			}
		}
		for tok := range seenInDoc {
			df[tok]++
		}
		indexed[i] = id
	}

	var avgLen [numFields]float64
	for f := 0; f < numFields; f++ {
		if nonEmptyCount[f] > 0 {
			avgLen[f] = totalLen[f] / float64(nonEmptyCount[f])
		}
	}

	// Precompute strictly positive BM25+ / Lucene-style IDF per query term.
	idf := make(map[string]float64, len(qTerms))
	nf := float64(n)
	for _, t := range qTerms {
		dft := float64(df[t])
		idf[t] = math.Log(1.0 + (nf-dft+0.5)/(dft+0.5))
	}

	type rankedDoc struct {
		doc   *Document
		score float64
	}
	var ranked []rankedDoc
	for i := range indexed {
		id := &indexed[i]
		if !matchesFilters(&id.doc, opts) {
			continue
		}

		var score float64
		for _, t := range qTerms {
			var pseudoTF float64
			for f := 0; f < numFields; f++ {
				tf := id.tf[f][t]
				if tf == 0 || avgLen[f] == 0 {
					continue
				}
				norm := (1.0 - fieldB[f]) + fieldB[f]*(float64(id.fieldLen[f])/avgLen[f])
				if norm < 0.6 {
					norm = 0.6
				}
				pseudoTF += fieldWeights[f] * (float64(tf) / norm)
			}
			if pseudoTF > 0 {
				score += idf[t] * ((pseudoTF * (bm25K1 + 1.0)) / (pseudoTF + bm25K1))
			}
		}
		if score <= 0 {
			continue
		}

		// Demote deprecated, unknown-status, and stale concepts by default.
		if id.doc.Status == "deprecated" {
			score *= deprecatedDemotion
		} else if !id.doc.StatusKnown {
			score *= unknownDemotion
		}
		if id.doc.Stale {
			score *= staleDemotion
		}

		score = math.Round(score*10000) / 10000

		ranked = append(ranked, rankedDoc{doc: &id.doc, score: score})
	}

	// Stable sorting preserves input order (e.g. CLI --root order) on exact ties.
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].doc.Path < ranked[j].doc.Path
	})

	total := len(ranked)
	if len(ranked) > opts.Limit {
		ranked = ranked[:opts.Limit]
	}
	hits := make([]Hit, 0, len(ranked))
	for _, candidate := range ranked {
		doc := candidate.doc
		snippet, line := extractSnippetWithLine(doc.Body, doc.BodyStartLine, doc.Description, qSet, opts.MaxSnippetLen)
		hits = append(hits, Hit{
			Source:       doc.Source,
			Path:         doc.Path,
			Title:        doc.Title,
			Type:         doc.Type,
			Status:       doc.Status,
			Stale:        doc.Stale,
			TrustTier:    doc.TrustTier,
			SupersededBy: doc.SupersededBy,
			Score:        candidate.score,
			Line:         line,
			Snippet:      snippet,
		})
	}
	return Response{Total: total, Hits: hits}
}

func matchesFilters(d *Document, opts Options) bool {
	if opts.Prefix != "" {
		pfx := strings.ReplaceAll(strings.TrimSpace(opts.Prefix), "\\", "/")
		pfx = strings.TrimPrefix(pfx, "/")
		if pfx != "" {
			pfx = path.Clean(pfx)
			if pfx == ".." || strings.HasPrefix(pfx, "../") {
				return false
			}
			if pfx != "." {
				if !strings.HasSuffix(pfx, "/") {
					pfx += "/"
				}
				if !strings.HasPrefix(d.Path, pfx) {
					return false
				}
			}
		}
	}
	if opts.Current {
		if d.Stale || d.Status == "deprecated" || !d.StatusKnown {
			return false
		}
	}
	if opts.Type != "" && !strings.EqualFold(d.Type, opts.Type) {
		return false
	}
	if opts.Status != "" && !strings.EqualFold(d.Status, opts.Status) {
		return false
	}
	for _, wantTag := range opts.Tags {
		if wantTag == "" {
			continue
		}
		found := false
		for _, dt := range d.Tags {
			if strings.EqualFold(dt, wantTag) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if opts.Filter != nil && !opts.Filter(*d) {
		return false
	}
	return true
}

// Tokenize splits text into lowercase alphanumeric tokens.
func Tokenize(s string) []string {
	if s == "" {
		return nil
	}
	var tokens []string
	var cur strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(unicode.ToLower(r))
		} else if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

type flatLine struct {
	start int
	line  int
}

// extractSnippetWithLine returns a bounded single-line snippet centered around
// the densest match window in body along with the 1-based source file line of
// the match anchor. When body contains no matched terms, it falls back to
// description (or the start of body) with line 1.
func extractSnippetWithLine(body string, bodyStartLine int, description string, qSet map[string]bool, maxLen int) (string, int) {
	cleanBody, spans := flattenMarkdownWithLines(body, bodyStartLine)
	if cleanBody != "" {
		if win, anchor, found := bestMatchWindow(cleanBody, qSet, maxLen); found {
			return win, lineAtOffset(spans, anchor)
		}
	}
	if desc := collapseWS(description); desc != "" {
		return truncateRunes(desc, maxLen), 1
	}
	if cleanBody != "" {
		return truncateRunes(cleanBody, maxLen), 1
	}
	return "", 1
}

func lineAtOffset(spans []flatLine, offset int) int {
	if len(spans) == 0 {
		return 1
	}
	idx := sort.Search(len(spans), func(i int) bool {
		return spans[i].start > offset
	}) - 1
	if idx < 0 {
		return spans[0].line
	}
	return spans[idx].line
}

func bestMatchWindow(text string, qSet map[string]bool, maxLen int) (string, int, bool) {
	type tokSpan struct {
		start int
		end   int
		tok   string
	}
	var matches []tokSpan
	inTok := false
	tokStart := 0
	var cur strings.Builder

	for idx, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if !inTok {
				inTok = true
				tokStart = idx
			}
			cur.WriteRune(unicode.ToLower(r))
		} else if inTok {
			t := cur.String()
			if qSet[t] {
				matches = append(matches, tokSpan{start: tokStart, end: idx, tok: t})
			}
			cur.Reset()
			inTok = false
		}
	}
	if inTok {
		t := cur.String()
		if qSet[t] {
			matches = append(matches, tokSpan{start: tokStart, end: len(text), tok: t})
		}
	}
	if len(matches) == 0 {
		return "", 0, false
	}

	// Pick the match anchor whose window covers the highest count of distinct + total matched terms.
	bestAnchor := matches[0].start
	bestScore := -1
	for i := range matches {
		anchor := matches[i].start
		winEnd := anchor + maxLen
		distinct := make(map[string]bool)
		count := 0
		for j := i; j < len(matches) && matches[j].start < winEnd; j++ {
			distinct[matches[j].tok] = true
			count++
		}
		sc := len(distinct)*10 + count
		if sc > bestScore {
			bestScore = sc
			bestAnchor = anchor
		}
	}

	// Center window slightly before bestAnchor so surrounding context is visible.
	lead := maxLen / 4
	start := bestAnchor - lead
	if start < 0 {
		start = 0
	}
	// Advance start to a UTF-8 rune boundary and word boundary if we cut mid-text.
	if start > 0 {
		for start < len(text) && !isRuneStart(text[start]) {
			start++
		}
		if sp := strings.IndexByte(text[start:], ' '); sp >= 0 && start+sp+1 < bestAnchor {
			start = start + sp + 1
		}
	}

	end := start + maxLen
	if end >= len(text) {
		end = len(text)
	} else {
		for end > start && !isRuneStart(text[end]) {
			end--
		}
		// Snap end back to a space so we don't slice a word in half.
		if sp := strings.LastIndexByte(text[start:end], ' '); sp > maxLen/2 {
			end = start + sp
		}
	}

	slice := strings.TrimSpace(text[start:end])
	if start > 0 {
		slice = "..." + slice
	}
	if end < len(text) {
		slice = slice + "..."
	}
	return slice, bestAnchor, true
}

func isRuneStart(b byte) bool {
	return (b & 0xC0) != 0x80
}

func flattenMarkdownWithLines(body string, bodyStartLine int) (string, []flatLine) {
	if bodyStartLine <= 0 {
		bodyStartLine = 1
	}
	lines := strings.Split(body, "\n")
	var sb strings.Builder
	var spans []flatLine
	inFence := false
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if t == "" {
			continue
		}
		// Strip leading ATX heading hashes.
		if !inFence && strings.HasPrefix(t, "#") {
			t = strings.TrimSpace(strings.TrimLeft(t, "#"))
		}
		collapsed := collapseWS(t)
		if collapsed == "" {
			continue
		}
		if sb.Len() > 0 {
			sb.WriteByte(' ')
		}
		spans = append(spans, flatLine{start: sb.Len(), line: bodyStartLine + i})
		sb.WriteString(collapsed)
	}
	return sb.String(), spans
}

func collapseWS(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	end := maxLen
	for end > 0 && !isRuneStart(s[end]) {
		end--
	}
	if sp := strings.LastIndexByte(s[:end], ' '); sp > maxLen/2 {
		end = sp
	}
	return strings.TrimSpace(s[:end]) + "..."
}
