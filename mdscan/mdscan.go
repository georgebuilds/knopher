package mdscan

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sentinel errors returned by ResolveHeading.
var (
	ErrHeadingNotFound  = errors.New("heading not found")
	ErrAmbiguousHeading = errors.New("ambiguous heading")
)

// Heading describes a Markdown heading and its byte-exact section span (including nested subsections).
type Heading struct {
	Level       int
	RawText     string
	Text        string
	BaseSlug    string
	Slug        string
	SectionPath string
	StartByte   int
	EndByte     int
	Line        int
	EndLine     int
	LineCount   int
}

// Anchor describes a hand-written HTML anchor (`id="..."` or `name="..."`),
// kept separate from Headings so it never alters heading duplicate numbering or section slicing.
type Anchor struct {
	Name string
	Line int
}

// Link describes an inline or resolved reference-style Markdown link (or image).
type Link struct {
	Target      string
	Text        string
	Line        int
	IsImage     bool
	IsReference bool
}

// FootnoteRef describes an inline [^label] citation.
type FootnoteRef struct {
	Label string
	Line  int
}

// FootnoteDef describes a [^label]: definition.
type FootnoteDef struct {
	Label string
	Line  int
}

// CodeBlock describes a fenced code block.
type CodeBlock struct {
	Info      string
	StartByte int
	EndByte   int
	StartLine int
	EndLine   int
}

// Table describes a GFM pipe table span.
type Table struct {
	StartLine int
	EndLine   int
	RowCount  int
}

// Result contains all structural elements extracted from a Markdown body.
type Result struct {
	Headings     []Heading
	Anchors      []Anchor
	Links        []Link
	FootnoteRefs []FootnoteRef
	FootnoteDefs []FootnoteDef
	CodeBlocks   []CodeBlock
	Tables       []Table
}

// HasFragment reports whether frag (with or without leading '#') matches a heading
// anchor (slug, base slug, or section path) or a manual HTML anchor in r.
func (r *Result) HasFragment(frag string) bool {
	q := strings.TrimPrefix(strings.TrimSpace(frag), "#")
	if q == "" {
		return false
	}
	for _, a := range r.Anchors {
		if a.Name == q {
			return true
		}
	}
	qLower := strings.ToLower(q)
	for _, h := range r.Headings {
		if h.Slug == qLower || h.BaseSlug == qLower || strings.ToLower(h.SectionPath) == qLower {
			return true
		}
	}
	return false
}

// LineText returns the 1-based line from src with any trailing '\r' stripped.
// Returns "" if line is less than 1 or past the end of src.
func LineText(src []byte, line int) string {
	if line < 1 || len(src) == 0 {
		return ""
	}
	cur := 1
	pos := 0
	for pos < len(src) {
		nl := bytes.IndexByte(src[pos:], '\n')
		var end, next int
		if nl == -1 {
			end = len(src)
			next = len(src)
		} else {
			end = pos + nl
			next = pos + nl + 1
		}
		if cur == line {
			raw := src[pos:end]
			if len(raw) > 0 && raw[len(raw)-1] == '\r' {
				raw = raw[:len(raw)-1]
			}
			return string(raw)
		}
		pos = next
		cur++
	}
	return ""
}

// SectionBody returns the raw Markdown section slice for heading h from src.
// Returns "" if h's byte span is out of bounds for src.
func SectionBody(src []byte, h Heading) string {
	if h.StartByte < 0 || h.EndByte < h.StartByte || h.EndByte > len(src) {
		return ""
	}
	return string(src[h.StartByte:h.EndByte])
}

type pendingRefLink struct {
	label   string
	text    string
	line    int
	isImage bool
}

type scanLine struct {
	start int
	next  int
	num   int
	text  string
}

type inlineRunLine struct {
	num  int
	text string
}

// Scan scans src starting at bodyStart (with 1-based line number bodyStartLine)
// in a single pass, recording exact byte offsets into src.
func Scan(src []byte, bodyStart int, bodyStartLine int) Result {
	if bodyStart < 0 {
		bodyStart = 0
	}
	if bodyStart > len(src) {
		bodyStart = len(src)
	}
	if bodyStartLine < 1 {
		bodyStartLine = 1
	}

	// Pre-slice lines with exact byte offsets into src (zero copy of raw bytes).
	var lines []scanLine
	pos := bodyStart
	lnNum := bodyStartLine
	for pos < len(src) {
		lineStart := pos
		nl := bytes.IndexByte(src[pos:], '\n')
		var lineEnd, nextPos int
		if nl == -1 {
			lineEnd = len(src)
			nextPos = len(src)
		} else {
			lineEnd = pos + nl
			nextPos = pos + nl + 1
		}
		rawBytes := src[lineStart:lineEnd]
		if len(rawBytes) > 0 && rawBytes[len(rawBytes)-1] == '\r' {
			rawBytes = rawBytes[:len(rawBytes)-1]
		}
		lines = append(lines, scanLine{
			start: lineStart,
			next:  nextPos,
			num:   lnNum,
			text:  string(rawBytes),
		})
		pos = nextPos
		lnNum++
	}

	var res Result
	refDefs := make(map[string]string)
	var pendingRefs []pendingRefLink

	// Block & container state (CommonMark §4.4, §4.5, §5.1, §5.2).
	inFence := false
	var fenceChar byte
	fenceLen := 0
	fenceQuotes := 0
	fenceBaseCol := 0
	var curBlock CodeBlock

	inHTMLComment := false
	quoteDepth := 0
	var listCols []int

	// Paragraph state for Setext headings & multi-line inline runs.
	inParagraph := false
	paraStartByte := 0
	paraStartLine := 0
	var paraLines []string
	var runLines []inlineRunLine

	inTable := false
	var curTable Table

	flushRun := func() {
		if len(runLines) == 0 {
			return
		}
		inHTMLComment = scanInlineRun(runLines, &res, &pendingRefs)
		runLines = nil
	}

	lastLineNum := bodyStartLine - 1
	for idx := 0; idx < len(lines); idx++ {
		sl := lines[idx]
		line := sl.text
		lineNum := sl.num
		lastLineNum = lineNum

		// 1. Active fenced code block (aware of enclosing blockquotes and list items).
		if inFence {
			qDepth, content := stripQuoteMarkers(line, fenceQuotes)
			ind := leadingIndentColumns(content)
			stillInContainer := qDepth == fenceQuotes && (isBlank(content) || ind >= fenceBaseCol)
			if stillInContainer {
				relInd := ind - fenceBaseCol
				if !isBlank(content) && relInd <= 3 && isClosingFence(trimLeadingIndent(content), fenceChar, fenceLen) {
					curBlock.EndByte = sl.next
					curBlock.EndLine = lineNum
					res.CodeBlocks = append(res.CodeBlocks, curBlock)
					inFence = false
				}
				continue
			}
			// Container ended before closing fence -> close fence at previous line end.
			curBlock.EndByte = sl.start
			curBlock.EndLine = lineNum - 1
			res.CodeBlocks = append(res.CodeBlocks, curBlock)
			inFence = false
		}

		// 2. Active multi-line HTML comment.
		if inHTMLComment {
			if endIdx := strings.Index(line, "-->"); endIdx >= 0 {
				inHTMLComment = false
				rem := line[endIdx+3:]
				if !isBlank(rem) {
					inHTMLComment = scanInlineRun([]inlineRunLine{{num: lineNum, text: rem}}, &res, &pendingRefs)
				}
			}
			continue
		}

		// 3. Strip blockquote markers and compute container indentation.
		qDepth, content := stripQuoteMarkers(line, -1)
		if qDepth != quoteDepth {
			flushRun()
			listCols = nil
			quoteDepth = qDepth
			inParagraph = false
			paraLines = nil
			if inTable {
				res.Tables = append(res.Tables, curTable)
				inTable = false
			}
		}

		// 4. Blank line.
		if isBlank(content) {
			flushRun()
			inParagraph = false
			paraLines = nil
			if inTable {
				res.Tables = append(res.Tables, curTable)
				inTable = false
			}
			continue
		}

		ind := leadingIndentColumns(content)
		for len(listCols) > 0 && ind < listCols[len(listCols)-1] {
			listCols = listCols[:len(listCols)-1]
		}
		baseCol := 0
		if len(listCols) > 0 {
			baseCol = listCols[len(listCols)-1]
		}
		relInd := ind - baseCol
		rest := trimLeadingIndent(content)

		// 5. Indented code block (4+ columns relative to container when not in a paragraph).
		if relInd >= 4 && !inParagraph {
			flushRun()
			if inTable {
				res.Tables = append(res.Tables, curTable)
				inTable = false
			}
			continue
		}

		// 6. Fenced code block opening (within 0..3 spaces of container).
		if relInd <= 3 {
			if fc, fl, info, ok := parseOpeningFence(rest); ok {
				flushRun()
				inParagraph = false
				paraLines = nil
				if inTable {
					res.Tables = append(res.Tables, curTable)
					inTable = false
				}
				inFence = true
				fenceChar = fc
				fenceLen = fl
				fenceQuotes = qDepth
				fenceBaseCol = baseCol
				curBlock = CodeBlock{
					Info:      strings.TrimSpace(info),
					StartByte: sl.start,
					StartLine: lineNum,
				}
				continue
			}
		}

		// 7. Setext heading underline (only when in a top-level paragraph, not inside list/quote).
		if qDepth == 0 && len(listCols) == 0 && inParagraph && len(paraLines) > 0 && relInd <= 3 {
			if lvl, ok := parseSetextUnderline(rest); ok {
				flushRun()
				rawText := strings.TrimSpace(strings.Join(paraLines, " "))
				rendered, plain := renderHeading(rawText)
				res.Headings = append(res.Headings, Heading{
					Level:     lvl,
					RawText:   rawText,
					Text:      plain,
					BaseSlug:  GitHubSlug(rendered),
					StartByte: paraStartByte,
					Line:      paraStartLine,
				})
				inParagraph = false
				paraLines = nil
				continue
			}
		}

		// 8. List item opening (may itself immediately open a fenced code block or ATX heading).
		if relInd <= 3 {
			if newCol, afterItem, ok := parseListItemStart(content, ind); ok {
				flushRun()
				inParagraph = false
				paraLines = nil
				if inTable {
					res.Tables = append(res.Tables, curTable)
					inTable = false
				}
				listCols = append(listCols, newCol)
				afterTrim := trimLeadingIndent(afterItem)
				afterInd := leadingIndentColumns(afterItem)
				if afterInd <= 3 {
					if fc, fl, info, ok := parseOpeningFence(afterTrim); ok {
						inFence = true
						fenceChar = fc
						fenceLen = fl
						fenceQuotes = qDepth
						fenceBaseCol = newCol
						curBlock = CodeBlock{
							Info:      strings.TrimSpace(info),
							StartByte: sl.start,
							StartLine: lineNum,
						}
						continue
					}
					if lvl, rawText, ok := parseATXHeading(afterTrim); ok {
						rendered, plain := renderHeading(rawText)
						res.Headings = append(res.Headings, Heading{
							Level:     lvl,
							RawText:   rawText,
							Text:      plain,
							BaseSlug:  GitHubSlug(rendered),
							StartByte: sl.start,
							Line:      lineNum,
						})
						inHTMLComment = scanInlineRun([]inlineRunLine{{num: lineNum, text: rawText}}, &res, &pendingRefs)
						continue
					}
				}
				if !isBlank(afterItem) {
					runLines = append(runLines, inlineRunLine{num: lineNum, text: afterItem})
				}
				continue
			}
		}

		// 9. ATX heading (allowed at top level or inside blockquotes/list items).
		if relInd <= 3 {
			if lvl, rawText, ok := parseATXHeading(rest); ok {
				flushRun()
				inParagraph = false
				paraLines = nil
				if inTable {
					res.Tables = append(res.Tables, curTable)
					inTable = false
				}
				rendered, plain := renderHeading(rawText)
				res.Headings = append(res.Headings, Heading{
					Level:     lvl,
					RawText:   rawText,
					Text:      plain,
					BaseSlug:  GitHubSlug(rendered),
					StartByte: sl.start,
					Line:      lineNum,
				})
				inHTMLComment = scanInlineRun([]inlineRunLine{{num: lineNum, text: rawText}}, &res, &pendingRefs)
				continue
			}
		}

		// 10. Thematic break (---, ***, ___).
		if relInd <= 3 && isThematicBreak(rest) {
			flushRun()
			inParagraph = false
			paraLines = nil
			if inTable {
				res.Tables = append(res.Tables, curTable)
				inTable = false
			}
			continue
		}

		// 11. Footnote definition `[^label]: ...`.
		if relInd <= 3 {
			if label, afterColon, ok := parseFootnoteDef(rest); ok {
				flushRun()
				inParagraph = false
				paraLines = nil
				if inTable {
					res.Tables = append(res.Tables, curTable)
					inTable = false
				}
				res.FootnoteDefs = append(res.FootnoteDefs, FootnoteDef{
					Label: label,
					Line:  lineNum,
				})
				if !isBlank(afterColon) {
					inHTMLComment = scanInlineRun([]inlineRunLine{{num: lineNum, text: afterColon}}, &res, &pendingRefs)
				}
				continue
			}
		}

		// 12. Reference-style link definition `[label]: target` (single-line or 2-line).
		if !inParagraph && relInd <= 3 {
			if label, target, ok := parseRefLinkDef(rest); ok {
				flushRun()
				norm := normalizeRefLabel(label)
				if _, exists := refDefs[norm]; !exists {
					refDefs[norm] = target
				}
				continue
			}
			// 2-line reference definition: `[label]:` on this line, destination on the next line.
			if label, ok := parseRefLinkLabelOnly(rest); ok && idx+1 < len(lines) {
				nextLine := lines[idx+1]
				nq, nContent := stripQuoteMarkers(nextLine.text, -1)
				if nq == qDepth && !isBlank(nContent) {
					if target, ok := parseRefDestLine(trimLeadingIndent(nContent)); ok {
						flushRun()
						norm := normalizeRefLabel(label)
						if _, exists := refDefs[norm]; !exists {
							refDefs[norm] = target
						}
						idx++
						lastLineNum = nextLine.num
						continue
					}
				}
			}
		}

		// 13. Block HTML comment starting at line start.
		if relInd <= 3 && strings.HasPrefix(rest, "<!--") {
			flushRun()
			inParagraph = false
			paraLines = nil
			if inTable {
				res.Tables = append(res.Tables, curTable)
				inTable = false
			}
			if endIdx := strings.Index(rest[4:], "-->"); endIdx >= 0 {
				rem := rest[4+endIdx+3:]
				if !isBlank(rem) {
					inHTMLComment = scanInlineRun([]inlineRunLine{{num: lineNum, text: rem}}, &res, &pendingRefs)
				}
			} else {
				inHTMLComment = true
			}
			continue
		}

		// 14. GFM Table row (each row scanned independently so links never cross rows).
		if isTableRow(rest) {
			flushRun()
			inParagraph = false
			paraLines = nil
			if !inTable {
				inTable = true
				curTable = Table{StartLine: lineNum, EndLine: lineNum, RowCount: 1}
			} else {
				curTable.EndLine = lineNum
				curTable.RowCount++
			}
			inHTMLComment = scanInlineRun([]inlineRunLine{{num: lineNum, text: content}}, &res, &pendingRefs)
			continue
		}

		if inTable {
			res.Tables = append(res.Tables, curTable)
			inTable = false
		}

		// 15. Paragraph / continuation inline run.
		if qDepth == 0 && len(listCols) == 0 && relInd < 4 && !startsHTMLBlock(rest) {
			if !inParagraph {
				inParagraph = true
				paraStartByte = sl.start
				paraStartLine = lineNum
				paraLines = []string{strings.TrimSpace(rest)}
			} else {
				paraLines = append(paraLines, strings.TrimSpace(rest))
			}
		} else {
			inParagraph = false
			paraLines = nil
		}

		runLines = append(runLines, inlineRunLine{num: lineNum, text: content})
	}

	flushRun()

	// Close unterminated fence or active table at EOF.
	if inFence {
		curBlock.EndByte = len(src)
		curBlock.EndLine = lastLineNum
		res.CodeBlocks = append(res.CodeBlocks, curBlock)
	}
	if inTable {
		res.Tables = append(res.Tables, curTable)
	}

	// Resolve pending reference-style links against collected definitions.
	// Unused definitions are ignored (OKF §6.1 / CommonMark §4.7).
	for _, pr := range pendingRefs {
		if target, ok := refDefs[normalizeRefLabel(pr.label)]; ok {
			res.Links = append(res.Links, Link{
				Target:      target,
				Text:        pr.text,
				Line:        pr.line,
				IsImage:     pr.isImage,
				IsReference: true,
			})
		}
	}

	// Finalize heading slugs, disambiguated section paths, and byte/line spans.
	finalizeHeadings(res.Headings, len(src), lastLineNum)

	return res
}

func finalizeHeadings(headings []Heading, totalBytes, lastLine int) {
	if len(headings) == 0 {
		return
	}

	slugCounts := make(map[string]int)
	usedSlugs := make(map[string]bool)
	pathCounts := make(map[string]int)
	usedPaths := make(map[string]bool)
	type stackEntry struct {
		level int
		slug  string
	}
	var stack []stackEntry

	for i := range headings {
		h := &headings[i]
		base := h.BaseSlug
		if base == "" {
			base = GitHubSlug(h.Text)
			h.BaseSlug = base
		}

		slug := base
		if usedSlugs[slug] {
			n := slugCounts[base]
			if n == 0 {
				n = 1
			}
			for {
				cand := fmt.Sprintf("%s-%d", base, n)
				if !usedSlugs[cand] {
					slug = cand
					slugCounts[base] = n + 1
					break
				}
				n++
			}
		} else {
			slugCounts[base] = 1
		}
		usedSlugs[slug] = true
		h.Slug = slug

		for len(stack) > 0 && stack[len(stack)-1].level >= h.Level {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, stackEntry{level: h.Level, slug: base})

		parts := make([]string, len(stack))
		for k, st := range stack {
			parts[k] = st.slug
		}
		basePath := strings.Join(parts, "/")
		secPath := basePath
		if usedPaths[secPath] {
			n := pathCounts[basePath]
			if n == 0 {
				n = 1
			}
			for {
				cand := fmt.Sprintf("%s-%d", basePath, n)
				if !usedPaths[cand] {
					secPath = cand
					pathCounts[basePath] = n + 1
					break
				}
				n++
			}
		} else {
			pathCounts[basePath] = 1
		}
		usedPaths[secPath] = true
		h.SectionPath = secPath
	}

	for i := range headings {
		endByte := totalBytes
		endLine := lastLine
		for j := i + 1; j < len(headings); j++ {
			if headings[j].Level <= headings[i].Level {
				endByte = headings[j].StartByte
				endLine = headings[j].Line - 1
				break
			}
		}
		if endLine < headings[i].Line {
			endLine = headings[i].Line
		}
		headings[i].EndByte = endByte
		headings[i].EndLine = endLine
		headings[i].LineCount = endLine - headings[i].Line + 1
	}
}

// GitHubSlug computes a canonical GitHub-style anchor slug from rendered heading text.
// Preserves double hyphens when punctuation between spaces is stripped (e.g. "A & B" -> "a--b").
func GitHubSlug(rendered string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(rendered)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-':
			b.WriteRune(r)
		case r == ' ' || r == '\t':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// ResolveHeading matches query (optional leading '#') against headings using
// disambiguated section path, normalized heading text, and GitHub-style anchor slug.
// On ambiguity, it returns ErrAmbiguousHeading and the matching candidates.
// On miss, it returns ErrHeadingNotFound and all available headings.
func ResolveHeading(headings []Heading, query string) (Heading, []Heading, error) {
	q := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(query), "#"))
	if q == "" {
		return Heading{}, headings, ErrHeadingNotFound
	}
	qLower := strings.ToLower(q)
	qNorm := collapseSpaces(qLower)
	qSlug := GitHubSlug(q)

	// 1. Hierarchical disambiguated path match when query contains '/'.
	if strings.Contains(q, "/") {
		var matches []Heading
		for _, h := range headings {
			if strings.ToLower(h.SectionPath) == qLower {
				matches = append(matches, h)
			}
		}
		if len(matches) == 1 {
			return matches[0], nil, nil
		}
		if len(matches) > 1 {
			return Heading{}, matches, ErrAmbiguousHeading
		}
		segs := strings.Split(q, "/")
		for i, s := range segs {
			segs[i] = GitHubSlug(s)
		}
		normPath := strings.Join(segs, "/")
		for _, h := range headings {
			if h.SectionPath == normPath {
				matches = append(matches, h)
			}
		}
		if len(matches) == 1 {
			return matches[0], nil, nil
		}
		if len(matches) > 1 {
			return Heading{}, matches, ErrAmbiguousHeading
		}
	}

	// 2. Match against BaseSlug or normalized Text (detecting duplicates as ambiguous!).
	var baseMatches []Heading
	for _, h := range headings {
		if h.BaseSlug == qLower || h.BaseSlug == qSlug || collapseSpaces(strings.ToLower(h.Text)) == qNorm {
			baseMatches = append(baseMatches, h)
		}
	}
	if len(baseMatches) == 1 {
		return baseMatches[0], nil, nil
	}
	if len(baseMatches) > 1 {
		return Heading{}, baseMatches, ErrAmbiguousHeading
	}

	// 3. Fallback: exact deduped GitHub slug (e.g. "examples-1").
	var slugMatches []Heading
	for _, h := range headings {
		if h.Slug == qLower {
			slugMatches = append(slugMatches, h)
		}
	}
	if len(slugMatches) == 1 {
		return slugMatches[0], nil, nil
	}
	if len(slugMatches) > 1 {
		return Heading{}, slugMatches, ErrAmbiguousHeading
	}

	return Heading{}, headings, ErrHeadingNotFound
}

// --- Container & block helpers ---

func isBlank(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' {
			return false
		}
	}
	return true
}

func leadingIndentColumns(s string) int {
	cols := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			cols++
		} else if s[i] == '\t' {
			cols += 4 - (cols % 4)
		} else {
			break
		}
	}
	return cols
}

func trimLeadingIndent(s string) string {
	return strings.TrimLeft(s, " \t")
}

// stripQuoteMarkers removes up to `limit` blockquote markers (`{0,3}> ?`) if limit >= 0,
// or all markers if limit < 0.
func stripQuoteMarkers(line string, limit int) (int, string) {
	depth := 0
	s := line
	for limit < 0 || depth < limit {
		spaces := 0
		for spaces < len(s) && spaces < 3 && s[spaces] == ' ' {
			spaces++
		}
		if spaces >= len(s) || s[spaces] != '>' {
			break
		}
		s = s[spaces+1:]
		if len(s) > 0 && s[0] == ' ' {
			s = s[1:]
		}
		depth++
	}
	return depth, s
}

// parseListItemStart checks if content[ind:] opens a bullet or ordered list item.
// Returns (contentColumn, remainderAfterMarkerAndGap, ok).
func parseListItemStart(content string, ind int) (int, string, bool) {
	// Find byte index corresponding to leading whitespace.
	i := 0
	for i < len(content) && (content[i] == ' ' || content[i] == '\t') {
		i++
	}
	rest := content[i:]
	if len(rest) == 0 {
		return 0, "", false
	}

	markerLen := 0
	if rest[0] == '-' || rest[0] == '*' || rest[0] == '+' {
		if len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t' {
			markerLen = 1
		}
	} else if rest[0] >= '0' && rest[0] <= '9' {
		d := 0
		for d < len(rest) && d < 9 && rest[d] >= '0' && rest[d] <= '9' {
			d++
		}
		if d > 0 && d < len(rest) && (rest[d] == '.' || rest[d] == ')') {
			if d+1 == len(rest) || rest[d+1] == ' ' || rest[d+1] == '\t' {
				markerLen = d + 1
			}
		}
	}
	if markerLen == 0 {
		return 0, "", false
	}
	// Thematic break like `- - -` or `* * *` takes precedence over list items.
	if isThematicBreak(rest) {
		return 0, "", false
	}

	afterMarker := rest[markerLen:]
	gapSpaces := 0
	gapCols := 0
	for gapSpaces < len(afterMarker) {
		if afterMarker[gapSpaces] == ' ' {
			gapCols++
			gapSpaces++
		} else if afterMarker[gapSpaces] == '\t' {
			gapCols += 4 - ((ind + markerLen + gapCols) % 4)
			gapSpaces++
		} else {
			break
		}
	}
	if gapSpaces == len(afterMarker) {
		return ind + markerLen + 1, "", true
	}
	// CommonMark §5.2: 1..4 spaces belong to the marker; >=5 spaces starts indented code inside the item.
	if gapCols >= 1 && gapCols <= 4 {
		return ind + markerLen + gapCols, afterMarker[gapSpaces:], true
	}
	return ind + markerLen + 1, afterMarker[1:], true
}

func parseOpeningFence(rest string) (fenceChar byte, fenceLen int, info string, ok bool) {
	if len(rest) < 3 {
		return 0, 0, "", false
	}
	ch := rest[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(rest) && rest[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	info = rest[n:]
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	return ch, n, info, true
}

func isClosingFence(rest string, fenceChar byte, minLen int) bool {
	n := 0
	for n < len(rest) && rest[n] == fenceChar {
		n++
	}
	if n < minLen {
		return false
	}
	return isBlank(rest[n:])
}

func parseATXHeading(rest string) (level int, rawText string, ok bool) {
	n := 0
	for n < len(rest) && rest[n] == '#' && n < 7 {
		n++
	}
	if n == 0 || n > 6 {
		return 0, "", false
	}
	if n < len(rest) && rest[n] != ' ' && rest[n] != '\t' {
		return 0, "", false
	}
	content := strings.TrimSpace(rest[n:])
	if content != "" {
		end := len(content)
		for end > 0 && content[end-1] == '#' {
			end--
		}
		if end == 0 {
			content = ""
		} else if end < len(content) && (content[end-1] == ' ' || content[end-1] == '\t') {
			content = strings.TrimSpace(content[:end])
		}
	}
	return n, content, true
}

func parseSetextUnderline(rest string) (level int, ok bool) {
	trimmed := strings.TrimRight(rest, " \t")
	if len(trimmed) == 0 {
		return 0, false
	}
	ch := trimmed[0]
	if ch != '=' && ch != '-' {
		return 0, false
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return 0, false
		}
	}
	if ch == '=' {
		return 1, true
	}
	return 2, true
}

func isThematicBreak(rest string) bool {
	var ch byte
	count := 0
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c != '-' && c != '*' && c != '_' {
			return false
		}
		if ch == 0 {
			ch = c
		} else if c != ch {
			return false
		}
		count++
	}
	return count >= 3
}

func isTableRow(rest string) bool {
	return strings.ContainsRune(rest, '|') && (strings.HasPrefix(rest, "|") || strings.Count(rest, "|") >= 2)
}

func startsHTMLBlock(rest string) bool {
	if !strings.HasPrefix(rest, "<") || len(rest) < 2 {
		return false
	}
	if strings.HasPrefix(rest, "<!--") {
		return true
	}
	s := rest[1:]
	if s[0] == '/' {
		s = s[1:]
	}
	end := 0
	for end < len(s) && ((s[end] >= 'a' && s[end] <= 'z') || (s[end] >= 'A' && s[end] <= 'Z') || (s[end] >= '0' && s[end] <= '9')) {
		end++
	}
	if end == 0 {
		return false
	}
	if end < len(s) && s[end] != ' ' && s[end] != '\t' && s[end] != '>' && s[end] != '/' {
		return false
	}
	switch strings.ToLower(s[:end]) {
	case "address", "article", "aside", "blockquote", "details", "div", "dl",
		"fieldset", "figcaption", "figure", "footer", "form", "h1", "h2", "h3", "h4", "h5", "h6",
		"header", "hr", "li", "main", "nav", "ol", "p", "pre", "section", "summary",
		"table", "tbody", "td", "tfoot", "th", "thead", "tr", "ul":
		return true
	}
	return false
}

func parseFootnoteDef(rest string) (label, afterColon string, ok bool) {
	if !strings.HasPrefix(rest, "[^") {
		return "", "", false
	}
	closeIdx := strings.IndexByte(rest[2:], ']')
	if closeIdx <= 0 {
		return "", "", false
	}
	label = rest[2 : 2+closeIdx]
	if strings.ContainsAny(label, " \t\r\n[]") {
		return "", "", false
	}
	after := rest[2+closeIdx+1:]
	if len(after) == 0 || after[0] != ':' {
		return "", "", false
	}
	return label, after[1:], true
}

func parseRefLinkLabelOnly(rest string) (string, bool) {
	if len(rest) < 4 || rest[0] != '[' || rest[1] == '^' {
		return "", false
	}
	end := -1
	for i := 1; i < len(rest); i++ {
		if rest[i] == '\\' && i+1 < len(rest) {
			i++
			continue
		}
		if rest[i] == '[' {
			return "", false
		}
		if rest[i] == ']' {
			end = i
			break
		}
	}
	if end <= 1 || end+1 >= len(rest) || rest[end+1] != ':' {
		return "", false
	}
	label := strings.TrimSpace(rest[1:end])
	if label == "" {
		return "", false
	}
	if !isBlank(rest[end+2:]) {
		return "", false
	}
	return label, true
}

func parseRefDestLine(rest string) (string, bool) {
	if rest == "" {
		return "", false
	}
	var raw string
	var afterIdx int
	if rest[0] == '<' {
		gt := strings.IndexByte(rest[1:], '>')
		if gt < 0 {
			return "", false
		}
		raw = rest[1 : 1+gt]
		afterIdx = 1 + gt + 1
	} else {
		sp := strings.IndexAny(rest, " \t")
		if sp == -1 {
			raw = rest
			afterIdx = len(rest)
		} else {
			raw = rest[:sp]
			afterIdx = sp
		}
	}
	if raw == "" && rest[0] != '<' {
		return "", false
	}
	tail := strings.TrimSpace(rest[afterIdx:])
	if tail != "" && !isValidLinkTitleOnly(tail) {
		return "", false
	}
	return decodeDestination(raw), true
}

func parseRefLinkDef(rest string) (label, target string, ok bool) {
	if len(rest) < 4 || rest[0] != '[' || rest[1] == '^' {
		return "", "", false
	}
	end := -1
	for i := 1; i < len(rest); i++ {
		if rest[i] == '\\' && i+1 < len(rest) {
			i++
			continue
		}
		if rest[i] == '[' {
			return "", "", false
		}
		if rest[i] == ']' {
			end = i
			break
		}
	}
	if end <= 1 || end+1 >= len(rest) || rest[end+1] != ':' {
		return "", "", false
	}
	label = strings.TrimSpace(rest[1:end])
	if label == "" {
		return "", "", false
	}
	after := strings.TrimLeft(rest[end+2:], " \t")
	if after == "" {
		return "", "", false
	}
	t, ok := parseRefDestLine(after)
	if !ok {
		return "", "", false
	}
	return label, t, true
}

func isValidLinkTitleOnly(s string) bool {
	if len(s) < 2 {
		return false
	}
	closeCh := s[0]
	switch closeCh {
	case '"', '\'':
	case '(':
		closeCh = ')'
	default:
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == closeCh {
			return i == len(s)-1
		}
	}
	return false
}

func normalizeRefLabel(s string) string {
	return collapseSpaces(strings.ToLower(strings.TrimSpace(s)))
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// decodeDestination decodes CommonMark §2.4 backslash ASCII punctuation escapes
// and §2.5 HTML entities inside a link destination.
func decodeDestination(written string) string {
	var b strings.Builder
	b.Grow(len(written))
	for i := 0; i < len(written); i++ {
		if written[i] == '\\' && i+1 < len(written) && isASCIIPunct(written[i+1]) {
			b.WriteByte(written[i+1])
			i++
			continue
		}
		if written[i] == '&' {
			if decoded, adv, ok := decodeHTMLEntity(written[i:]); ok {
				b.WriteString(decoded)
				i += adv - 1
				continue
			}
		}
		b.WriteByte(written[i])
	}
	return b.String()
}

func isASCIIPunct(c byte) bool {
	return (c >= '!' && c <= '/') || (c >= ':' && c <= '@') || (c >= '[' && c <= '`') || (c >= '{' && c <= '~')
}

func decodeHTMLEntity(s string) (string, int, bool) {
	if len(s) < 3 || s[0] != '&' {
		return "", 0, false
	}
	semi := strings.IndexByte(s[1:], ';')
	if semi <= 0 || semi > 33 {
		return "", 0, false
	}
	raw := s[:semi+2]
	inner := s[1 : semi+1]
	valid := false
	if inner[0] == '#' {
		if len(inner) >= 2 && (inner[1] == 'x' || inner[1] == 'X') {
			hex := inner[2:]
			if len(hex) >= 1 && len(hex) <= 6 {
				valid = true
				for i := 0; i < len(hex); i++ {
					c := hex[i]
					if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
						valid = false
						break
					}
				}
			}
		} else {
			dec := inner[1:]
			if len(dec) >= 1 && len(dec) <= 7 {
				valid = true
				for i := 0; i < len(dec); i++ {
					if dec[i] < '0' || dec[i] > '9' {
						valid = false
						break
					}
				}
			}
		}
	} else if (inner[0] >= 'a' && inner[0] <= 'z') || (inner[0] >= 'A' && inner[0] <= 'Z') {
		valid = true
		for i := 1; i < len(inner); i++ {
			c := inner[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
				valid = false
				break
			}
		}
	}
	if !valid {
		return "", 0, false
	}
	decoded := html.UnescapeString(raw)
	if decoded == raw {
		return "", 0, false
	}
	return decoded, len(raw), true
}

// renderHeading returns (renderedForGitHubSlug, plainCollapsedText).
// Code spans keep their literal text (with CommonMark §6.1 single space trim);
// outside code spans, links unwrap to text, HTML tags and emphasis markers are stripped,
// and HTML entities are decoded without collapsing spaces so GitHub `--` slugs match.
func renderHeading(raw string) (rendered string, plain string) {
	var b strings.Builder
	i := 0
	for i < len(raw) {
		ch := raw[i]
		if ch == '\\' && i+1 < len(raw) && isASCIIPunct(raw[i+1]) {
			b.WriteByte(raw[i+1])
			i += 2
			continue
		}
		// Inline code span: preserve contents verbatim.
		if ch == '`' {
			run := 0
			for i+run < len(raw) && raw[i+run] == '`' {
				run++
			}
			closePos := findClosingBackticks(raw, i+run, run)
			if closePos >= 0 {
				inner := raw[i+run : closePos]
				if len(inner) >= 2 && inner[0] == ' ' && inner[len(inner)-1] == ' ' && strings.TrimSpace(inner) != "" {
					inner = inner[1 : len(inner)-1]
				}
				b.WriteString(inner)
				i = closePos + run
				continue
			}
			b.WriteString(raw[i : i+run])
			i += run
			continue
		}
		// URI autolink `<scheme:...>` unwrapped to its literal URI text;
		// inline HTML tags `<...>` stripped.
		if ch == '<' {
			if uri, end, ok := parseURIAutolink(raw, i); ok {
				b.WriteString(uri)
				i = end
				continue
			}
			if end, ok := parseHTMLTag(raw, i); ok {
				i = end
				continue
			}
		}
		// Inline/reference link or image unwrapped to its label text.
		isImg := ch == '!' && i+1 < len(raw) && raw[i+1] == '['
		if ch == '[' || isImg {
			brPos := i
			if isImg {
				brPos = i + 1
			}
			if textEnd, ok := findClosingBracket(raw, brPos); ok {
				next := textEnd + 1
				if next < len(raw) && raw[next] == '(' {
					if _, closeParen, ok := parseInlineDestination(raw, next); ok {
						innerRendered, _ := renderHeading(raw[brPos+1 : textEnd])
						b.WriteString(innerRendered)
						i = closeParen + 1
						continue
					}
				}
				if next < len(raw) && raw[next] == '[' {
					if refEnd, ok := findClosingBracket(raw, next); ok {
						innerRendered, _ := renderHeading(raw[brPos+1 : textEnd])
						b.WriteString(innerRendered)
						i = refEnd + 1
						continue
					}
				}
			}
		}
		// Asterisk emphasis markers stripped.
		if ch == '*' {
			i++
			continue
		}
		// Word-boundary underscore emphasis `_word_` / `__word__` stripped; intra-word `foo_bar` kept.
		if ch == '_' {
			prevWord := false
			if i > 0 {
				pr, _ := utf8.DecodeLastRuneInString(raw[:i])
				prevWord = unicode.IsLetter(pr) || unicode.IsDigit(pr) || pr == '_'
			}
			if !prevWord {
				run := 0
				for i+run < len(raw) && raw[i+run] == '_' {
					run++
				}
				if i+run < len(raw) && raw[i+run] != ' ' && raw[i+run] != '\t' {
					if closeIdx := findClosingUnderscoreEmphasis(raw, i+run, run); closeIdx >= 0 {
						innerRendered, _ := renderHeading(raw[i+run : closeIdx])
						b.WriteString(innerRendered)
						i = closeIdx + run
						continue
					}
				}
			}
		}
		// HTML entities decoded outside code spans.
		if ch == '&' {
			if decoded, adv, ok := decodeHTMLEntity(raw[i:]); ok {
				b.WriteString(decoded)
				i += adv
				continue
			}
		}
		b.WriteByte(ch)
		i++
	}
	rendered = strings.TrimSpace(b.String())
	plain = collapseSpaces(rendered)
	return rendered, plain
}

func findClosingUnderscoreEmphasis(s string, start, runLen int) int {
	for i := start; i+runLen <= len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '_' {
			r := 0
			for i+r < len(s) && s[i+r] == '_' {
				r++
			}
			if r == runLen && i > start && s[i-1] != ' ' && s[i-1] != '\t' {
				nextWord := false
				if i+r < len(s) {
					nr, _ := utf8.DecodeRuneInString(s[i+r:])
					nextWord = unicode.IsLetter(nr) || unicode.IsDigit(nr) || nr == '_'
				}
				if !nextWord {
					return i
				}
			}
			i += r - 1
		}
	}
	return -1
}

// --- Inline scanner (supports multi-line links, code spans, HTML comments, manual anchors) ---

func scanInlineRun(runLines []inlineRunLine, res *Result, pendingRefs *[]pendingRefLink) bool {
	if len(runLines) == 0 {
		return false
	}
	var sb strings.Builder
	lineOffsets := make([]int, len(runLines))
	for i, rl := range runLines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		lineOffsets[i] = sb.Len()
		sb.WriteString(rl.text)
	}
	text := sb.String()

	lineAt := func(offset int) int {
		lo, hi := 0, len(lineOffsets)-1
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if lineOffsets[mid] <= offset {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		return runLines[lo].num
	}

	i := 0
	for i < len(text) {
		ch := text[i]

		// Backslash escape.
		if ch == '\\' && i+1 < len(text) {
			i += 2
			continue
		}

		// Inline HTML comment.
		if ch == '<' && strings.HasPrefix(text[i:], "<!--") {
			endIdx := strings.Index(text[i+4:], "-->")
			if endIdx < 0 {
				return true
			}
			i = i + 4 + endIdx + 3
			continue
		}

		// URI autolink `<https://...>` (CommonMark §6.5).
		if ch == '<' {
			if uri, end, ok := parseURIAutolink(text, i); ok {
				res.Links = append(res.Links, Link{
					Target: uri,
					Text:   uri,
					Line:   lineAt(i),
				})
				i = end
				continue
			}
		}

		// Inline HTML open tag: extract manual `id="..."` or `name="..."` anchor if present.
		if ch == '<' {
			if end, tagBody, ok := parseHTMLOpenTag(text, i); ok {
				if anchorName, ok := extractHTMLAnchorAttr(tagBody); ok {
					res.Anchors = append(res.Anchors, Anchor{
						Name: anchorName,
						Line: lineAt(i),
					})
				}
				i = end
				continue
			}
		}

		// Inline code span (may wrap across lines inside the paragraph run).
		if ch == '`' {
			run := 0
			for i+run < len(text) && text[i+run] == '`' {
				run++
			}
			if closePos := findClosingBackticks(text, i+run, run); closePos >= 0 {
				i = closePos + run
				continue
			}
			i += run
			continue
		}

		// Skip wikilinks `[[...]]` explicitly (OKF §6.1: not links).
		if ch == '[' && i+1 < len(text) && text[i+1] == '[' {
			if endWiki, ok := parseWikilink(text, i); ok {
				i = endWiki
				continue
			}
		}

		// Image or Link or FootnoteRef.
		isImage := false
		bracketPos := i
		if ch == '!' && i+1 < len(text) && text[i+1] == '[' {
			isImage = true
			bracketPos = i + 1
		}

		if text[bracketPos] == '[' {
			// Footnote citation `[^label]` (not image).
			if !isImage && bracketPos+1 < len(text) && text[bracketPos+1] == '^' {
				if closeBr := strings.IndexByte(text[bracketPos+2:], ']'); closeBr > 0 {
					label := text[bracketPos+2 : bracketPos+2+closeBr]
					afterBr := bracketPos + 2 + closeBr + 1
					if !strings.ContainsAny(label, " \t\r\n[]") && (afterBr >= len(text) || (text[afterBr] != '(' && text[afterBr] != ':')) {
						res.FootnoteRefs = append(res.FootnoteRefs, FootnoteRef{
							Label: label,
							Line:  lineAt(bracketPos),
						})
						i = afterBr
						continue
					}
				}
			}

			textEnd, ok := findClosingBracket(text, bracketPos)
			if ok {
				labelText := collapseSpaces(text[bracketPos+1 : textEnd])
				next := textEnd + 1
				ln := lineAt(bracketPos)

				// Inline link: `[text](dest)`.
				if next < len(text) && text[next] == '(' {
					if dest, closeParen, ok := parseInlineDestination(text, next); ok {
						res.Links = append(res.Links, Link{
							Target:  decodeDestination(dest),
							Text:    labelText,
							Line:    ln,
							IsImage: isImage,
						})
						i = closeParen + 1
						continue
					}
				}

				// Full or collapsed reference link: `[text][label]` or `[label][]`.
				if next < len(text) && text[next] == '[' {
					if refEnd, ok := findClosingBracket(text, next); ok {
						refLabel := text[next+1 : refEnd]
						if refLabel == "" {
							refLabel = labelText
						}
						*pendingRefs = append(*pendingRefs, pendingRefLink{
							label:   refLabel,
							text:    labelText,
							line:    ln,
							isImage: isImage,
						})
						i = refEnd + 1
						continue
					}
				}

				// Shortcut reference link: `[label]` (resolved later only if a refDef matches).
				// CommonMark §4.7 forbids unescaped '[' in link labels; avoid swallowing nested links.
				rawLabel := text[bracketPos+1 : textEnd]
				if strings.TrimSpace(labelText) != "" && !containsUnescapedOpenBracket(rawLabel) && (next >= len(text) || text[next] != ':') {
					*pendingRefs = append(*pendingRefs, pendingRefLink{
						label:   labelText,
						text:    labelText,
						line:    ln,
						isImage: isImage,
					})
					i = next
					continue
				}
			}
		}

		i++
	}
	return false
}

// parseWikilink matches single-line `[[target]]` spans without nested brackets
// and not immediately followed by `(` or `[` (which form regular Markdown links).
func parseWikilink(s string, start int) (int, bool) {
	if start+4 > len(s) || s[start] != '[' || s[start+1] != '[' {
		return 0, false
	}
	for i := start + 2; i < len(s); i++ {
		ch := s[i]
		if ch == '\n' || ch == '[' {
			return 0, false
		}
		if ch == ']' {
			if i > start+2 && i+1 < len(s) && s[i+1] == ']' {
				after := i + 2
				if after < len(s) && (s[after] == '(' || s[after] == '[') {
					return 0, false
				}
				return after, true
			}
			return 0, false
		}
	}
	return 0, false
}

func containsUnescapedOpenBracket(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '`' {
			run := 0
			for i+run < len(s) && s[i+run] == '`' {
				run++
			}
			if closePos := findClosingBackticks(s, i+run, run); closePos >= 0 {
				i = closePos + run - 1
				continue
			}
			i += run - 1
			continue
		}
		if s[i] == '[' {
			return true
		}
	}
	return false
}

// parseURIAutolink parses a CommonMark §6.5 URI autolink `<scheme:path>`.
func parseURIAutolink(s string, start int) (uri string, end int, ok bool) {
	if start+4 > len(s) || s[start] != '<' {
		return "", 0, false
	}
	i := start + 1
	if !isASCIILetter(s[i]) {
		return "", 0, false
	}
	i++
	schemeLen := 1
	for i < len(s) && schemeLen < 32 && (isASCIILetter(s[i]) || (s[i] >= '0' && s[i] <= '9') || s[i] == '+' || s[i] == '.' || s[i] == '-') {
		i++
		schemeLen++
	}
	if schemeLen < 2 || i >= len(s) || s[i] != ':' {
		return "", 0, false
	}
	i++
	for i < len(s) {
		ch := s[i]
		if ch == '>' {
			return s[start+1 : i], i + 1, true
		}
		if ch <= 0x20 || ch == 0x7f || ch == '<' {
			return "", 0, false
		}
		i++
	}
	return "", 0, false
}

// parseHTMLOpenTag validates a CommonMark §6.6 HTML open tag starting at s[start] == '<'.
func parseHTMLOpenTag(s string, start int) (end int, tagBody string, ok bool) {
	if start+2 >= len(s) || s[start] != '<' || !isASCIILetter(s[start+1]) {
		return 0, "", false
	}
	i := start + 2
	for i < len(s) && (isASCIILetter(s[i]) || (s[i] >= '0' && s[i] <= '9') || s[i] == '-') {
		i++
	}
	for i < len(s) {
		ws := 0
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
			i++
			ws++
		}
		if i >= len(s) {
			return 0, "", false
		}
		if s[i] == '>' {
			return i + 1, s[start+1 : i], true
		}
		if s[i] == '/' {
			if i+1 < len(s) && s[i+1] == '>' {
				return i + 2, s[start+1 : i+1], true
			}
			return 0, "", false
		}
		if ws == 0 {
			return 0, "", false
		}
		// Attribute name: [a-zA-Z_:][a-zA-Z0-9_.:-]*
		if !(isASCIILetter(s[i]) || s[i] == '_' || s[i] == ':') {
			return 0, "", false
		}
		i++
		for i < len(s) && (isASCIILetter(s[i]) || (s[i] >= '0' && s[i] <= '9') || s[i] == '_' || s[i] == '.' || s[i] == ':' || s[i] == '-') {
			i++
		}
		// Optional attribute value specification.
		save := i
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
			i++
		}
		if i < len(s) && s[i] == '=' {
			i++
			for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
				i++
			}
			if i >= len(s) {
				return 0, "", false
			}
			if s[i] == '"' || s[i] == '\'' {
				q := s[i]
				i++
				for i < len(s) && s[i] != q {
					i++
				}
				if i >= len(s) {
					return 0, "", false
				}
				i++
			} else {
				valStart := i
				for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '"' && s[i] != '\'' && s[i] != '=' && s[i] != '<' && s[i] != '>' && s[i] != '`' {
					i++
				}
				if i == valStart {
					return 0, "", false
				}
			}
		} else {
			i = save
		}
	}
	return 0, "", false
}

// parseHTMLTag validates an inline HTML open tag, closing tag, comment, or declaration.
func parseHTMLTag(s string, start int) (int, bool) {
	if start+2 >= len(s) || s[start] != '<' {
		return 0, false
	}
	if strings.HasPrefix(s[start:], "<!--") {
		if endIdx := strings.Index(s[start+4:], "-->"); endIdx >= 0 {
			return start + 4 + endIdx + 3, true
		}
		return 0, false
	}
	if s[start+1] == '!' {
		if gt := strings.IndexByte(s[start+2:], '>'); gt >= 0 {
			return start + 2 + gt + 1, true
		}
		return 0, false
	}
	if s[start+1] == '/' {
		i := start + 2
		if i >= len(s) || !isASCIILetter(s[i]) {
			return 0, false
		}
		i++
		for i < len(s) && (isASCIILetter(s[i]) || (s[i] >= '0' && s[i] <= '9') || s[i] == '-') {
			i++
		}
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
			i++
		}
		if i < len(s) && s[i] == '>' {
			return i + 1, true
		}
		return 0, false
	}
	end, _, ok := parseHTMLOpenTag(s, start)
	return end, ok
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// extractHTMLAnchorAttr extracts the value of an `id="..."` or `name="..."` attribute from an HTML tag body.
func extractHTMLAnchorAttr(tagBody string) (string, bool) {
	// Skip tag name until whitespace.
	i := 0
	for i < len(tagBody) && tagBody[i] != ' ' && tagBody[i] != '\t' && tagBody[i] != '\n' {
		i++
	}
	for i < len(tagBody) {
		for i < len(tagBody) && (tagBody[i] == ' ' || tagBody[i] == '\t' || tagBody[i] == '\n') {
			i++
		}
		if i >= len(tagBody) {
			break
		}
		nameStart := i
		for i < len(tagBody) && tagBody[i] != '=' && tagBody[i] != ' ' && tagBody[i] != '\t' && tagBody[i] != '\n' && tagBody[i] != '/' {
			i++
		}
		attrName := strings.ToLower(tagBody[nameStart:i])
		if i < len(tagBody) && tagBody[i] == '=' {
			i++
			if i < len(tagBody) && (tagBody[i] == '"' || tagBody[i] == '\'') {
				q := tagBody[i]
				i++
				valStart := i
				for i < len(tagBody) && tagBody[i] != q {
					i++
				}
				if i < len(tagBody) {
					val := tagBody[valStart:i]
					i++
					if (attrName == "id" || attrName == "name") && val != "" {
						return val, true
					}
					continue
				}
			}
		}
		// Advance past non-quoted token or delimiter.
		for i < len(tagBody) && tagBody[i] != ' ' && tagBody[i] != '\t' && tagBody[i] != '\n' {
			i++
		}
	}
	return "", false
}

func findClosingBackticks(s string, start, runLen int) int {
	i := start
	for i < len(s) {
		if s[i] == '`' {
			r := 0
			for i+r < len(s) && s[i+r] == '`' {
				r++
			}
			if r == runLen {
				return i
			}
			i += r
			continue
		}
		i++
	}
	return -1
}

func findClosingBracket(s string, openPos int) (int, bool) {
	depth := 0
	i := openPos
	for i < len(s) {
		ch := s[i]
		if ch == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if ch == '`' {
			run := 0
			for i+run < len(s) && s[i+run] == '`' {
				run++
			}
			if closePos := findClosingBackticks(s, i+run, run); closePos >= 0 {
				i = closePos + run
				continue
			}
			i += run
			continue
		}
		if ch == '[' {
			depth++
		} else if ch == ']' {
			depth--
			if depth == 0 {
				return i, true
			}
		}
		i++
	}
	return -1, false
}

// parseInlineDestination parses `(dest)` or `(dest "title")` starting at openParen,
// allowing optional single newline whitespace per CommonMark §6.3.
func parseInlineDestination(s string, openParen int) (dest string, closeParen int, ok bool) {
	if openParen >= len(s) || s[openParen] != '(' {
		return "", -1, false
	}
	i := openParen + 1
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
		i++
	}
	if i >= len(s) {
		return "", -1, false
	}
	if s[i] == ')' {
		return "", i, true
	}

	var b strings.Builder
	if s[i] == '<' {
		i++
		for i < len(s) && s[i] != '>' && s[i] != '\n' {
			if s[i] == '\\' && i+1 < len(s) {
				b.WriteByte('\\')
				b.WriteByte(s[i+1])
				i += 2
				continue
			}
			b.WriteByte(s[i])
			i++
		}
		if i >= len(s) || s[i] != '>' {
			return "", -1, false
		}
		i++ // consume '>'
	} else {
		parenDepth := 0
		for i < len(s) {
			ch := s[i]
			if ch == '\\' && i+1 < len(s) {
				b.WriteByte('\\')
				b.WriteByte(s[i+1])
				i += 2
				continue
			}
			if ch == ' ' || ch == '\t' || ch == '\n' {
				break
			}
			if ch == '(' {
				parenDepth++
				if parenDepth > 32 {
					return "", -1, false
				}
				b.WriteByte(ch)
				i++
				continue
			}
			if ch == ')' {
				if parenDepth == 0 {
					return b.String(), i, true
				}
				parenDepth--
				b.WriteByte(ch)
				i++
				continue
			}
			b.WriteByte(ch)
			i++
		}
		if parenDepth != 0 {
			return "", -1, false
		}
	}

	// Skip whitespace and optional link title before closing ')'.
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
		i++
	}
	if i < len(s) && s[i] == ')' {
		return b.String(), i, true
	}
	if i < len(s) && (s[i] == '"' || s[i] == '\'' || s[i] == '(') {
		closeQuote := s[i]
		if closeQuote == '(' {
			closeQuote = ')'
		}
		i++
		for i < len(s) && s[i] != closeQuote {
			if s[i] == '\\' && i+1 < len(s) {
				i += 2
				continue
			}
			i++
		}
		if i >= len(s) {
			return "", -1, false
		}
		i++ // consume closing quote
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n') {
			i++
		}
		if i < len(s) && s[i] == ')' {
			return b.String(), i, true
		}
	}
	return "", -1, false
}
