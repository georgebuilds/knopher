package frontmatter

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Error codes emitted by the frontmatter parser.
const (
	CodeUnterminated    = "okf/unterminated-frontmatter"
	CodeDuplicateKey    = "okf/duplicate-key"
	CodeUnsupportedYAML = "okf/unsupported-yaml"
	CodeNotMapping      = "okf/frontmatter-not-mapping"
	CodeSyntaxError     = "okf/invalid-frontmatter"
)

const (
	maxFrontmatterBytes = 2 << 20 // 2 MiB safety bound
	maxNestingDepth     = 64
)

// Kind identifies the YAML node type.
type Kind int

const (
	KindNull Kind = iota
	KindScalar
	KindMapping
	KindSequence
)

// ScalarKind identifies the YAML 1.2 Core Schema scalar type.
type ScalarKind int

const (
	ScalarNull ScalarKind = iota
	ScalarString
	ScalarBool
	ScalarInt
	ScalarFloat
)

// Node represents a parsed YAML node with 1-based source location.
type Node struct {
	Kind       Kind
	ScalarKind ScalarKind
	Value      string
	BoolVal    bool
	IntVal     int64
	FloatVal   float64
	Quoted     bool
	Line       int
	Col        int
	Entries    []MapEntry
	Items      []*Node

	flow      bool
	startByte int
	endByte   int
}

// MapEntry is a single key-value pair in a mapping node.
type MapEntry struct {
	Key     string
	KeyLine int
	KeyCol  int
	Value   *Node

	flow         bool
	colonEndByte int
	keyLineNext  int
	endByte      int
}

// Document holds the parsed frontmatter and body byte offset for a Markdown file.
type Document struct {
	HasFrontmatter bool
	Root           *Node
	BodyStart      int
	BodyStartLine  int
	EndLine        int

	closeLineStart int
	eol            string
}

// ParseError is a line-anchored frontmatter parse error with a stable OKF rule code.
type ParseError struct {
	Code    string
	Line    int
	Col     int
	Message string
}

func (e *ParseError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s (%s)", e.Line, e.Message, e.Code)
	}
	return fmt.Sprintf("%s (%s)", e.Message, e.Code)
}

// Lookup finds a key in a mapping node.
func (n *Node) Lookup(key string) (*MapEntry, bool) {
	if n == nil || n.Kind != KindMapping {
		return nil, false
	}
	for i := range n.Entries {
		if n.Entries[i].Key == key {
			return &n.Entries[i], true
		}
	}
	return nil, false
}

// Get returns the value node for key, or nil if absent.
func (n *Node) Get(key string) *Node {
	if e, ok := n.Lookup(key); ok {
		return e.Value
	}
	return nil
}

// IsEmpty reports whether n is absent per OKF §11.2 rule 1:
// nil, null, empty string, or empty list. Empty mappings ({}) are NOT absent.
func (n *Node) IsEmpty() bool {
	if n == nil || n.Kind == KindNull {
		return true
	}
	switch n.Kind {
	case KindScalar:
		return n.ScalarKind == ScalarNull || n.Value == ""
	case KindSequence:
		return len(n.Items) == 0
	default:
		return false
	}
}

// AsString returns the string value ONLY when n is a YAML string scalar
// (ScalarKind == ScalarString). Numbers, booleans, and nulls return ("", false).
func (n *Node) AsString() (string, bool) {
	if n == nil || n.Kind != KindScalar || n.ScalarKind != ScalarString {
		return "", false
	}
	return n.Value, true
}

// ScalarText returns the raw text of any non-null scalar node (string, int, float, or bool).
func (n *Node) ScalarText() (string, bool) {
	if n == nil || n.Kind != KindScalar || n.ScalarKind == ScalarNull {
		return "", false
	}
	return n.Value, true
}

// TypeName returns a human-readable YAML value type name for diagnostics.
func (n *Node) TypeName() string {
	if n == nil || n.Kind == KindNull {
		return "null"
	}
	switch n.Kind {
	case KindMapping:
		return "mapping"
	case KindSequence:
		return "list"
	case KindScalar:
		switch n.ScalarKind {
		case ScalarNull:
			return "null"
		case ScalarString:
			return "string"
		case ScalarBool:
			return "boolean"
		case ScalarInt:
			return "integer"
		case ScalarFloat:
			return "float"
		}
	}
	return "unknown"
}

// LookupPath resolves a dot-separated mapping path (e.g. "generated.at") starting at n.
// Returns the leaf node, the 1-based line number of the matched key, and true if found.
func (n *Node) LookupPath(dotPath string) (*Node, int, bool) {
	if n == nil || dotPath == "" {
		return nil, 0, false
	}
	cur := n
	line := n.Line
	parts := strings.Split(dotPath, ".")
	for _, part := range parts {
		if cur == nil || cur.Kind != KindMapping {
			return nil, 0, false
		}
		entry, ok := cur.Lookup(part)
		if !ok {
			return nil, 0, false
		}
		cur = entry.Value
		line = entry.KeyLine
	}
	return cur, line, true
}

// AsItems returns a sequence's items, or wraps a single non-empty non-sequence node
// as a 1-element slice per OKF §11.2 rule 2.
func (n *Node) AsItems() []*Node {
	if n == nil || n.IsEmpty() {
		return nil
	}
	if n.Kind == KindSequence {
		return n.Items
	}
	return []*Node{n}
}

// ToAny converts n into plain Go values (nil, string, bool, int64, float64,
// []any, or map[string]any) suitable for generic inspection or JSON encoding.
func (n *Node) ToAny() any {
	if n == nil || n.Kind == KindNull {
		return nil
	}
	switch n.Kind {
	case KindScalar:
		switch n.ScalarKind {
		case ScalarNull:
			return nil
		case ScalarString:
			return n.Value
		case ScalarBool:
			return n.BoolVal
		case ScalarInt:
			return n.IntVal
		case ScalarFloat:
			return n.FloatVal
		default:
			return nil
		}
	case KindSequence:
		out := make([]any, len(n.Items))
		for i, item := range n.Items {
			out[i] = item.ToAny()
		}
		return out
	case KindMapping:
		return n.ToMap()
	default:
		return nil
	}
}

// ToMap converts a mapping node into a map[string]any using ToAny for each
// entry's value. Returns nil if n is nil or not a KindMapping.
func (n *Node) ToMap() map[string]any {
	if n == nil || n.Kind != KindMapping {
		return nil
	}
	out := make(map[string]any, len(n.Entries))
	for _, e := range n.Entries {
		out[e.Key] = e.Value.ToAny()
	}
	return out
}

// Parse splits and parses an optional OKF v0.3 YAML 1.2 frontmatter block from src.
func Parse(src []byte) (Document, error) {
	if len(src) == 0 {
		return Document{HasFrontmatter: false, BodyStart: 0, BodyStartLine: 1}, nil
	}

	// Read first line without mutating src.
	firstEnd := bytes.IndexByte(src, '\n')
	var firstLine []byte
	var afterFirst int
	if firstEnd == -1 {
		firstLine = src
		afterFirst = len(src)
	} else {
		firstLine = src[:firstEnd]
		afterFirst = firstEnd + 1
	}
	if !isDelimiterLine(firstLine) {
		return Document{HasFrontmatter: false, BodyStart: 0, BodyStartLine: 1}, nil
	}

	eol := "\n"
	if len(firstLine) > 0 && firstLine[len(firstLine)-1] == '\r' {
		eol = "\r\n"
	}

	// Scan for closing `---` line.
	pos := afterFirst
	lineNum := 2
	var lines []srcLine
	foundClose := false
	closeLineStart := 0
	bodyStart := len(src)
	endLine := 0

	for pos <= len(src) {
		if pos == len(src) {
			break
		}
		nl := bytes.IndexByte(src[pos:], '\n')
		var raw []byte
		var nextPos int
		if nl == -1 {
			raw = src[pos:]
			nextPos = len(src)
		} else {
			raw = src[pos : pos+nl]
			nextPos = pos + nl + 1
		}
		if isDelimiterLine(raw) {
			foundClose = true
			closeLineStart = pos
			bodyStart = nextPos
			endLine = lineNum
			break
		}
		if nextPos-afterFirst > maxFrontmatterBytes {
			return Document{}, &ParseError{
				Code:    CodeSyntaxError,
				Line:    lineNum,
				Col:     1,
				Message: "frontmatter exceeds maximum size limit",
			}
		}
		clean := stripCR(raw)
		lines = append(lines, srcLine{
			text:  string(clean),
			num:   lineNum,
			start: pos,
			end:   pos + len(clean),
			next:  nextPos,
		})
		pos = nextPos
		lineNum++
	}

	if !foundClose {
		return Document{}, &ParseError{
			Code:    CodeUnterminated,
			Line:    1,
			Col:     1,
			Message: "unterminated frontmatter block: missing closing ---",
		}
	}

	doc := Document{
		HasFrontmatter: true,
		BodyStart:      bodyStart,
		BodyStartLine:  endLine + 1,
		EndLine:        endLine,
		closeLineStart: closeLineStart,
		eol:            eol,
	}

	p := &parser{lines: lines}
	root, err := p.parseRoot()
	if err != nil {
		return Document{}, err
	}
	doc.Root = root
	return doc, nil
}

func stripCR(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\r' {
		return b[:len(b)-1]
	}
	return b
}

func isDelimiterLine(b []byte) bool {
	b = stripCR(b)
	return len(b) == 3 && b[0] == '-' && b[1] == '-' && b[2] == '-'
}

type srcLine struct {
	text  string
	num   int
	start int
	end   int
	next  int
}

type parser struct {
	lines []srcLine
	idx   int
	depth int
}

func (p *parser) enterDepth(line, col int) error {
	p.depth++
	if p.depth > maxNestingDepth {
		return &ParseError{
			Code:    CodeSyntaxError,
			Line:    line,
			Col:     col,
			Message: "frontmatter exceeds maximum nesting depth",
		}
	}
	return nil
}

func (p *parser) leaveDepth() {
	p.depth--
}

func (p *parser) parseRoot() (*Node, error) {
	if err := p.skipIgnorable(); err != nil {
		return nil, err
	}
	if p.idx >= len(p.lines) {
		return &Node{Kind: KindMapping, Line: 1, Col: 1}, nil
	}

	ln := p.lines[p.idx]
	indent, err := lineIndent(ln)
	if err != nil {
		return nil, err
	}
	trimmed := ln.text[indent:]
	if err := checkUnsupportedLinePrefix(trimmed, ln.num, indent+1); err != nil {
		return nil, err
	}

	if strings.HasPrefix(trimmed, "{") {
		node, err := p.parseFlowFromCurrentLine(indent)
		if err != nil {
			return nil, err
		}
		if err := p.skipIgnorable(); err != nil {
			return nil, err
		}
		if p.idx < len(p.lines) {
			extra := p.lines[p.idx]
			return nil, &ParseError{
				Code:    CodeSyntaxError,
				Line:    extra.num,
				Col:     1,
				Message: "unexpected trailing content after root flow mapping",
			}
		}
		if node.Kind != KindMapping {
			return nil, &ParseError{
				Code:    CodeNotMapping,
				Line:    node.Line,
				Col:     node.Col,
				Message: "frontmatter root must be a YAML mapping",
			}
		}
		return node, nil
	}

	if strings.HasPrefix(trimmed, "[") || isSeqIndicator(trimmed) {
		return nil, &ParseError{
			Code:    CodeNotMapping,
			Line:    ln.num,
			Col:     indent + 1,
			Message: "frontmatter root must be a YAML mapping, not a sequence",
		}
	}

	// Verify it looks like a mapping entry rather than a bare scalar.
	if _, _, _, ok := splitMappingLine(trimmed); !ok {
		return nil, &ParseError{
			Code:    CodeNotMapping,
			Line:    ln.num,
			Col:     indent + 1,
			Message: "frontmatter root must be a YAML mapping",
		}
	}

	node, err := p.parseBlockMapping(indent)
	if err != nil {
		return nil, err
	}
	if err := p.skipIgnorable(); err != nil {
		return nil, err
	}
	if p.idx < len(p.lines) {
		extra := p.lines[p.idx]
		return nil, &ParseError{
			Code:    CodeSyntaxError,
			Line:    extra.num,
			Col:     1,
			Message: "unexpected content or bad indentation in frontmatter",
		}
	}
	return node, nil
}

func (p *parser) skipIgnorable() error {
	for p.idx < len(p.lines) {
		ln := p.lines[p.idx]
		trimmed := strings.TrimLeft(ln.text, " \t")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			p.idx++
			continue
		}
		if strings.HasPrefix(ln.text, "%") {
			return &ParseError{
				Code:    CodeUnsupportedYAML,
				Line:    ln.num,
				Col:     1,
				Message: "YAML directives are not supported in frontmatter",
			}
		}
		if trimmed == "..." {
			return &ParseError{
				Code:    CodeSyntaxError,
				Line:    ln.num,
				Col:     1,
				Message: "unexpected document end marker '...' inside frontmatter",
			}
		}
		break
	}
	return nil
}

func lineIndent(ln srcLine) (int, error) {
	for i := 0; i < len(ln.text); i++ {
		if ln.text[i] == ' ' {
			continue
		}
		if ln.text[i] == '\t' {
			return 0, &ParseError{
				Code:    CodeSyntaxError,
				Line:    ln.num,
				Col:     i + 1,
				Message: "tabs are not allowed for YAML indentation",
			}
		}
		return i, nil
	}
	return len(ln.text), nil
}

func isSeqIndicator(s string) bool {
	if len(s) == 0 || s[0] != '-' {
		return false
	}
	return len(s) == 1 || s[1] == ' ' || s[1] == '\t'
}

func checkUnsupportedLinePrefix(s string, line, col int) error {
	if s == "" {
		return nil
	}
	switch s[0] {
	case '&':
		return &ParseError{
			Code:    CodeUnsupportedYAML,
			Line:    line,
			Col:     col,
			Message: "YAML anchors (&) are not supported",
		}
	case '*':
		return &ParseError{
			Code:    CodeUnsupportedYAML,
			Line:    line,
			Col:     col,
			Message: "YAML aliases (*) are not supported",
		}
	case '!':
		return &ParseError{
			Code:    CodeUnsupportedYAML,
			Line:    line,
			Col:     col,
			Message: "custom YAML tags (!) are not supported",
		}
	case '?':
		if len(s) == 1 || s[1] == ' ' || s[1] == '\t' {
			return &ParseError{
				Code:    CodeUnsupportedYAML,
				Line:    line,
				Col:     col,
				Message: "complex YAML mapping keys (?) are not supported",
			}
		}
	case '%':
		return &ParseError{
			Code:    CodeUnsupportedYAML,
			Line:    line,
			Col:     col,
			Message: "YAML directives (%) are not supported",
		}
	}
	return nil
}

func (p *parser) parseBlockMapping(minIndent int) (*Node, error) {
	if err := p.enterDepth(p.lines[p.idx].num, minIndent+1); err != nil {
		return nil, err
	}
	defer p.leaveDepth()

	m := &Node{
		Kind:      KindMapping,
		Line:      p.lines[p.idx].num,
		Col:       minIndent + 1,
		startByte: p.lines[p.idx].start + minIndent,
	}
	seen := make(map[string]int)

	for {
		if err := p.skipIgnorable(); err != nil {
			return nil, err
		}
		if p.idx >= len(p.lines) {
			break
		}
		ln := p.lines[p.idx]
		indent, err := lineIndent(ln)
		if err != nil {
			return nil, err
		}
		if indent < minIndent {
			break
		}
		if indent > minIndent {
			return nil, &ParseError{
				Code:    CodeSyntaxError,
				Line:    ln.num,
				Col:     indent + 1,
				Message: "unexpected indentation in mapping",
			}
		}

		trimmed := ln.text[indent:]
		if isSeqIndicator(trimmed) {
			break
		}
		if err := checkUnsupportedLinePrefix(trimmed, ln.num, indent+1); err != nil {
			return nil, err
		}

		entry, err := p.parseMappingEntry(ln, indent, trimmed, seen)
		if err != nil {
			return nil, err
		}
		m.Entries = append(m.Entries, entry)
	}

	if len(m.Entries) > 0 {
		m.endByte = m.Entries[len(m.Entries)-1].endByte
	}
	return m, nil
}

func (p *parser) parseMappingEntry(ln srcLine, keyIndent int, content string, seen map[string]int) (MapEntry, error) {
	lineNum := ln.num
	rawKey, rest, restOffset, ok := splitMappingLine(content)
	if !ok {
		return MapEntry{}, &ParseError{
			Code:    CodeSyntaxError,
			Line:    lineNum,
			Col:     keyIndent + 1,
			Message: "expected mapping key followed by ':'",
		}
	}

	key, keyQuoted, err := parseMappingKey(rawKey, lineNum, keyIndent+1)
	if err != nil {
		return MapEntry{}, err
	}
	if !keyQuoted && key == "<<" {
		return MapEntry{}, &ParseError{
			Code:    CodeUnsupportedYAML,
			Line:    lineNum,
			Col:     keyIndent + 1,
			Message: "YAML merge keys (<<) are not supported",
		}
	}
	if prevLine, dup := seen[key]; dup {
		return MapEntry{}, &ParseError{
			Code:    CodeDuplicateKey,
			Line:    lineNum,
			Col:     keyIndent + 1,
			Message: fmt.Sprintf("duplicate mapping key %q (first seen on line %d)", key, prevLine),
		}
	}
	seen[key] = lineNum

	colonEndByte := ln.start + keyIndent + restOffset
	valCol := keyIndent + restOffset + 1
	val, err := p.parseValueAfterKey(ln, keyIndent, valCol, colonEndByte, rest)
	if err != nil {
		return MapEntry{}, err
	}

	entryEnd := colonEndByte
	if val != nil && val.endByte > entryEnd {
		entryEnd = val.endByte
	}

	return MapEntry{
		Key:          key,
		KeyLine:      lineNum,
		KeyCol:       keyIndent + 1,
		Value:        val,
		colonEndByte: colonEndByte,
		keyLineNext:  ln.next,
		endByte:      entryEnd,
	}, nil
}

func (p *parser) parseValueAfterKey(ln srcLine, keyIndent, valCol, colonEndByte int, rest string) (*Node, error) {
	lineNum := ln.num
	trimmed := strings.TrimLeft(rest, " \t")
	valCol += len(rest) - len(trimmed)

	// Consume the current line unless a flow parser reads from it.
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		p.idx++
		val, err := p.parseNestedBlockValue(keyIndent, lineNum, valCol, true)
		if err != nil {
			return nil, err
		}
		if val.Kind == KindNull && val.startByte == 0 && val.endByte == 0 {
			val.startByte = colonEndByte
			val.endByte = colonEndByte
		}
		return val, nil
	}

	if err := checkUnsupportedLinePrefix(trimmed, lineNum, valCol); err != nil {
		return nil, err
	}

	valStart := ln.start + valCol - 1
	switch trimmed[0] {
	case '|', '>':
		p.idx++
		return p.parseBlockScalar(trimmed, keyIndent, lineNum, valCol, valStart, ln.end)
	case '{', '[':
		return p.parseFlowFromOffset(lineNum, valCol-1)
	case '"', '\'':
		p.idx++
		val, consumed, err := parseQuotedLineScalarSpan(trimmed, lineNum, valCol)
		if err != nil {
			return nil, err
		}
		val.startByte = valStart
		val.endByte = valStart + consumed
		return val, nil
	default:
		p.idx++
		plain := stripTrailingComment(trimmed)
		val, err := parsePlainScalar(plain, lineNum, valCol)
		if err != nil {
			return nil, err
		}
		val.startByte = valStart
		val.endByte = valStart + len(plain)
		return val, nil
	}
}

func (p *parser) parseNestedBlockValue(parentIndent, keyLine, keyCol int, allowSameIndentSeq bool) (*Node, error) {
	if err := p.skipIgnorable(); err != nil {
		return nil, err
	}
	if p.idx >= len(p.lines) {
		return &Node{Kind: KindNull, ScalarKind: ScalarNull, Line: keyLine, Col: keyCol}, nil
	}
	next := p.lines[p.idx]
	nextIndent, err := lineIndent(next)
	if err != nil {
		return nil, err
	}
	trimmed := next.text[nextIndent:]
	if nextIndent < parentIndent {
		return &Node{Kind: KindNull, ScalarKind: ScalarNull, Line: keyLine, Col: keyCol}, nil
	}
	if nextIndent == parentIndent {
		// YAML allows a block sequence at the same indentation as its parent mapping key,
		// but NOT as a child of an empty sibling sequence item (`- \n- next`).
		if allowSameIndentSeq && isSeqIndicator(trimmed) {
			return p.parseBlockSequence(nextIndent)
		}
		return &Node{Kind: KindNull, ScalarKind: ScalarNull, Line: keyLine, Col: keyCol}, nil
	}

	if err := checkUnsupportedLinePrefix(trimmed, next.num, nextIndent+1); err != nil {
		return nil, err
	}
	if isSeqIndicator(trimmed) {
		return p.parseBlockSequence(nextIndent)
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return p.parseFlowFromCurrentLine(nextIndent)
	}
	if _, _, _, ok := splitMappingLine(trimmed); ok {
		return p.parseBlockMapping(nextIndent)
	}
	if strings.HasPrefix(trimmed, "\"") || strings.HasPrefix(trimmed, "'") {
		p.idx++
		val, consumed, err := parseQuotedLineScalarSpan(trimmed, next.num, nextIndent+1)
		if err != nil {
			return nil, err
		}
		val.startByte = next.start + nextIndent
		val.endByte = val.startByte + consumed
		return val, nil
	}
	// Multi-line or indented plain scalar value.
	return p.parseIndentedPlainScalar(nextIndent)
}

func (p *parser) parseIndentedPlainScalar(minIndent int) (*Node, error) {
	start := p.lines[p.idx]
	lastEnd := start.start + minIndent
	var parts []string
	for p.idx < len(p.lines) {
		ln := p.lines[p.idx]
		trimmedAll := strings.TrimLeft(ln.text, " \t")
		if trimmedAll == "" {
			break
		}
		indent, err := lineIndent(ln)
		if err != nil {
			return nil, err
		}
		if indent < minIndent {
			break
		}
		t := stripTrailingComment(ln.text[indent:])
		if t == "" {
			break
		}
		parts = append(parts, t)
		lastEnd = ln.start + indent + len(t)
		p.idx++
	}
	val, err := parsePlainScalar(strings.Join(parts, " "), start.num, minIndent+1)
	if err != nil {
		return nil, err
	}
	val.startByte = start.start + minIndent
	val.endByte = lastEnd
	return val, nil
}

func (p *parser) parseBlockSequence(seqIndent int) (*Node, error) {
	if err := p.enterDepth(p.lines[p.idx].num, seqIndent+1); err != nil {
		return nil, err
	}
	defer p.leaveDepth()

	seq := &Node{
		Kind:      KindSequence,
		Line:      p.lines[p.idx].num,
		Col:       seqIndent + 1,
		startByte: p.lines[p.idx].start + seqIndent,
	}
	lastSeqEnd := seq.startByte

	for {
		if err := p.skipIgnorable(); err != nil {
			return nil, err
		}
		if p.idx >= len(p.lines) {
			break
		}
		ln := p.lines[p.idx]
		indent, err := lineIndent(ln)
		if err != nil {
			return nil, err
		}
		if indent < seqIndent {
			break
		}
		if indent > seqIndent {
			return nil, &ParseError{
				Code:    CodeSyntaxError,
				Line:    ln.num,
				Col:     indent + 1,
				Message: "unexpected indentation in sequence",
			}
		}
		trimmed := ln.text[indent:]
		if !isSeqIndicator(trimmed) {
			break
		}

		afterDash := trimmed[1:]
		spaces := 0
		for spaces < len(afterDash) && afterDash[spaces] == ' ' {
			spaces++
		}
		if spaces < len(afterDash) && afterDash[spaces] == '\t' {
			return nil, &ParseError{
				Code:    CodeSyntaxError,
				Line:    ln.num,
				Col:     indent + 2 + spaces,
				Message: "tabs are not allowed for YAML indentation",
			}
		}

		rest := afterDash[spaces:]
		contentIndent := indent + 1 + spaces

		if rest == "" || strings.HasPrefix(rest, "#") {
			p.idx++
			item, err := p.parseNestedBlockValue(seqIndent, ln.num, indent+1, false)
			if err != nil {
				return nil, err
			}
			if item.endByte > lastSeqEnd {
				lastSeqEnd = item.endByte
			} else if ln.end > lastSeqEnd {
				lastSeqEnd = ln.end
			}
			seq.Items = append(seq.Items, item)
			continue
		}

		if err := checkUnsupportedLinePrefix(rest, ln.num, contentIndent+1); err != nil {
			return nil, err
		}

		var item *Node
		switch {
		case rest[0] == '|' || rest[0] == '>':
			p.idx++
			item, err = p.parseBlockScalar(rest, seqIndent, ln.num, contentIndent+1, ln.start+contentIndent, ln.end)
		case rest[0] == '{' || rest[0] == '[':
			item, err = p.parseFlowFromOffset(ln.num, contentIndent)
		case isSeqIndicator(rest):
			item, err = p.parseInlineSequenceItem(ln.num, contentIndent, rest)
		default:
			if _, _, _, ok := splitMappingLine(rest); ok {
				item, err = p.parseCompactBlockMapping(ln, contentIndent, rest)
			} else if rest[0] == '"' || rest[0] == '\'' {
				p.idx++
				var consumed int
				item, consumed, err = parseQuotedLineScalarSpan(rest, ln.num, contentIndent+1)
				if err == nil {
					item.startByte = ln.start + contentIndent
					item.endByte = item.startByte + consumed
				}
			} else {
				p.idx++
				plain := stripTrailingComment(rest)
				item, err = parsePlainScalar(plain, ln.num, contentIndent+1)
				if err == nil {
					item.startByte = ln.start + contentIndent
					item.endByte = item.startByte + len(plain)
				}
			}
		}
		if err != nil {
			return nil, err
		}
		if item.endByte > lastSeqEnd {
			lastSeqEnd = item.endByte
		} else if ln.end > lastSeqEnd {
			lastSeqEnd = ln.end
		}
		seq.Items = append(seq.Items, item)
	}

	seq.endByte = lastSeqEnd
	return seq, nil
}

func (p *parser) parseInlineSequenceItem(lineNum, contentIndent int, rest string) (*Node, error) {
	// Rewrite the current line prefix with spaces so parseBlockSequence can consume it uniformly.
	orig := p.lines[p.idx].text
	p.lines[p.idx].text = strings.Repeat(" ", contentIndent) + rest
	node, err := p.parseBlockSequence(contentIndent)
	if p.idx < len(p.lines) && p.lines[p.idx].num == lineNum {
		p.lines[p.idx].text = orig
	}
	return node, err
}

func (p *parser) parseCompactBlockMapping(firstLn srcLine, contentIndent int, firstContent string) (*Node, error) {
	lineNum := firstLn.num
	if err := p.enterDepth(lineNum, contentIndent+1); err != nil {
		return nil, err
	}
	defer p.leaveDepth()

	m := &Node{
		Kind:      KindMapping,
		Line:      lineNum,
		Col:       contentIndent + 1,
		startByte: firstLn.start + contentIndent,
	}
	seen := make(map[string]int)

	firstEntry, err := p.parseMappingEntry(firstLn, contentIndent, firstContent, seen)
	if err != nil {
		return nil, err
	}
	m.Entries = append(m.Entries, firstEntry)

	for {
		if err := p.skipIgnorable(); err != nil {
			return nil, err
		}
		if p.idx >= len(p.lines) {
			break
		}
		ln := p.lines[p.idx]
		indent, err := lineIndent(ln)
		if err != nil {
			return nil, err
		}
		if indent < contentIndent {
			break
		}
		if indent > contentIndent {
			return nil, &ParseError{
				Code:    CodeSyntaxError,
				Line:    ln.num,
				Col:     indent + 1,
				Message: "unexpected indentation in sequence item mapping",
			}
		}
		trimmed := ln.text[indent:]
		if isSeqIndicator(trimmed) {
			break
		}
		if err := checkUnsupportedLinePrefix(trimmed, ln.num, indent+1); err != nil {
			return nil, err
		}
		entry, err := p.parseMappingEntry(ln, indent, trimmed, seen)
		if err != nil {
			return nil, err
		}
		m.Entries = append(m.Entries, entry)
	}

	if len(m.Entries) > 0 {
		m.endByte = m.Entries[len(m.Entries)-1].endByte
	}
	return m, nil
}

func (p *parser) parseBlockScalar(header string, parentIndent, lineNum, col, startByte, headerEnd int) (*Node, error) {
	style := header[0] // '|' or '>'
	chomp := byte(' ') // default clip; '-' strip; '+' keep
	explicitIndent := 0

	i := 1
	for i < len(header) {
		ch := header[i]
		if ch == '-' || ch == '+' {
			if chomp != ' ' {
				return nil, &ParseError{
					Code:    CodeSyntaxError,
					Line:    lineNum,
					Col:     col + i,
					Message: "duplicate block scalar chomping indicator",
				}
			}
			chomp = ch
			i++
		} else if ch >= '1' && ch <= '9' {
			if explicitIndent != 0 {
				return nil, &ParseError{
					Code:    CodeSyntaxError,
					Line:    lineNum,
					Col:     col + i,
					Message: "duplicate block scalar indentation indicator",
				}
			}
			explicitIndent = int(ch - '0')
			i++
		} else if ch == ' ' || ch == '\t' {
			rest := strings.TrimLeft(header[i:], " \t")
			if rest != "" && !strings.HasPrefix(rest, "#") {
				return nil, &ParseError{
					Code:    CodeSyntaxError,
					Line:    lineNum,
					Col:     col + i,
					Message: "invalid block scalar header",
				}
			}
			break
		} else {
			return nil, &ParseError{
				Code:    CodeSyntaxError,
				Line:    lineNum,
				Col:     col + i,
				Message: "invalid block scalar header",
			}
		}
	}

	blockIndent := -1
	if explicitIndent > 0 {
		blockIndent = parentIndent + explicitIndent
	}

	type rawBlockLine struct {
		text  string
		blank bool
		end   int
	}
	var collected []rawBlockLine
	maxBlankSpaces := 0
	endByte := headerEnd

	for p.idx < len(p.lines) {
		ln := p.lines[p.idx]
		spaces := 0
		for spaces < len(ln.text) && ln.text[spaces] == ' ' {
			spaces++
		}
		isBlank := spaces == len(ln.text)
		if isBlank {
			if blockIndent == -1 && spaces > maxBlankSpaces {
				maxBlankSpaces = spaces
			}
			collected = append(collected, rawBlockLine{text: ln.text, blank: true, end: ln.end})
			p.idx++
			continue
		}

		if blockIndent == -1 {
			if spaces <= parentIndent {
				break
			}
			if spaces < maxBlankSpaces {
				return nil, &ParseError{
					Code:    CodeSyntaxError,
					Line:    ln.num,
					Col:     spaces + 1,
					Message: "leading blank line has more spaces than block scalar indentation",
				}
			}
			blockIndent = spaces
		} else if spaces < blockIndent {
			break
		}

		collected = append(collected, rawBlockLine{text: ln.text[blockIndent:], blank: false, end: ln.end})
		endByte = ln.end
		p.idx++
	}

	// Count trailing blank lines.
	trailingBlanks := 0
	lastTrailingBlankEnd := 0
	for len(collected) > 0 && collected[len(collected)-1].blank {
		if trailingBlanks == 0 {
			lastTrailingBlankEnd = collected[len(collected)-1].end
		}
		trailingBlanks++
		collected = collected[:len(collected)-1]
	}
	if chomp == '+' && trailingBlanks > 0 && lastTrailingBlankEnd > endByte {
		endByte = lastTrailingBlankEnd
	}

	var out strings.Builder
	if len(collected) > 0 {
		if style == '|' {
			for i, cl := range collected {
				if i > 0 {
					out.WriteByte('\n')
				}
				if cl.blank {
					if blockIndent > 0 && len(cl.text) > blockIndent {
						out.WriteString(cl.text[blockIndent:])
					}
				} else {
					out.WriteString(cl.text)
				}
			}
		} else {
			// Folded scalar '>' (YAML 1.2 §8.1.3).
			hasContent := false
			prevMoreIndented := false
			prevBlank := false
			for _, cl := range collected {
				if cl.blank {
					out.WriteByte('\n')
					prevBlank = true
					continue
				}
				moreIndented := len(cl.text) > 0 && (cl.text[0] == ' ' || cl.text[0] == '\t')
				if hasContent {
					if prevBlank {
						if prevMoreIndented || moreIndented {
							out.WriteByte('\n')
						}
					} else if prevMoreIndented || moreIndented {
						out.WriteByte('\n')
					} else {
						out.WriteByte(' ')
					}
				}
				out.WriteString(cl.text)
				hasContent = true
				prevBlank = false
				prevMoreIndented = moreIndented
			}
		}

		switch chomp {
		case '-':
			// strip final newline
		case '+':
			out.WriteByte('\n')
			for i := 0; i < trailingBlanks; i++ {
				out.WriteByte('\n')
			}
		default:
			// clip: single trailing newline
			out.WriteByte('\n')
		}
	} else if chomp == '+' {
		for i := 0; i < trailingBlanks; i++ {
			out.WriteByte('\n')
		}
	}

	return &Node{
		Kind:       KindScalar,
		ScalarKind: ScalarString,
		Value:      out.String(),
		Quoted:     true,
		Line:       lineNum,
		Col:        col,
		startByte:  startByte,
		endByte:    endByte,
	}, nil
}

// --- Flow collection parser ---

func (p *parser) parseFlowFromCurrentLine(colOffset int) (*Node, error) {
	return p.parseFlowFromOffset(p.lines[p.idx].num, colOffset)
}

func (p *parser) parseFlowFromOffset(startLineNum, colOffset int) (*Node, error) {
	fp := &flowParser{
		p:     p,
		line:  p.idx,
		col:   colOffset,
		depth: p.depth,
	}
	node, err := fp.parseValue()
	if err != nil {
		return nil, err
	}
	// Ensure only whitespace or comment remains on the ending line.
	ln := p.lines[fp.line]
	rem := strings.TrimLeft(ln.text[fp.col:], " \t")
	if rem != "" && !strings.HasPrefix(rem, "#") {
		return nil, &ParseError{
			Code:    CodeSyntaxError,
			Line:    ln.num,
			Col:     fp.col + 1,
			Message: fmt.Sprintf("unexpected trailing content %q after flow collection", rem),
		}
	}
	p.idx = fp.line + 1
	return node, nil
}

type flowParser struct {
	p     *parser
	line  int
	col   int
	depth int
}

func (fp *flowParser) byteOffset() int {
	if fp.line < len(fp.p.lines) {
		return fp.p.lines[fp.line].start + fp.col
	}
	return 0
}

func (fp *flowParser) eof() bool {
	return fp.line >= len(fp.p.lines)
}

func (fp *flowParser) lineNum() int {
	if fp.line < len(fp.p.lines) {
		return fp.p.lines[fp.line].num
	}
	if len(fp.p.lines) > 0 {
		return fp.p.lines[len(fp.p.lines)-1].num
	}
	return 1
}

func (fp *flowParser) peek() (byte, bool) {
	if fp.line >= len(fp.p.lines) {
		return 0, false
	}
	txt := fp.p.lines[fp.line].text
	if fp.col >= len(txt) {
		return '\n', true
	}
	return txt[fp.col], true
}

func (fp *flowParser) skipWS() {
	for fp.line < len(fp.p.lines) {
		txt := fp.p.lines[fp.line].text
		for fp.col < len(txt) && (txt[fp.col] == ' ' || txt[fp.col] == '\t') {
			fp.col++
		}
		if fp.col >= len(txt) || txt[fp.col] == '#' {
			fp.line++
			fp.col = 0
			continue
		}
		break
	}
}

func (fp *flowParser) parseValue() (*Node, error) {
	fp.skipWS()
	if fp.eof() {
		return nil, &ParseError{
			Code:    CodeSyntaxError,
			Line:    fp.lineNum(),
			Col:     1,
			Message: "unexpected end of flow value",
		}
	}
	ch, _ := fp.peek()
	ln := fp.lineNum()
	col := fp.col + 1

	switch ch {
	case '&':
		return nil, &ParseError{Code: CodeUnsupportedYAML, Line: ln, Col: col, Message: "YAML anchors (&) are not supported"}
	case '*':
		return nil, &ParseError{Code: CodeUnsupportedYAML, Line: ln, Col: col, Message: "YAML aliases (*) are not supported"}
	case '!':
		return nil, &ParseError{Code: CodeUnsupportedYAML, Line: ln, Col: col, Message: "custom YAML tags (!) are not supported"}
	case '[':
		return fp.parseFlowSeq()
	case '{':
		return fp.parseFlowMap()
	case '"':
		return fp.parseDoubleQuoted()
	case '\'':
		return fp.parseSingleQuoted()
	default:
		return fp.parseFlowPlainScalar(false)
	}
}

func (fp *flowParser) parseFlowSeq() (*Node, error) {
	fp.depth++
	if fp.depth > maxNestingDepth {
		return nil, &ParseError{Code: CodeSyntaxError, Line: fp.lineNum(), Col: fp.col + 1, Message: "frontmatter exceeds maximum nesting depth"}
	}
	defer func() { fp.depth-- }()

	seq := &Node{
		Kind:      KindSequence,
		Line:      fp.lineNum(),
		Col:       fp.col + 1,
		flow:      true,
		startByte: fp.byteOffset(),
	}
	fp.col++ // consume '['

	for {
		fp.skipWS()
		if fp.eof() {
			return nil, &ParseError{Code: CodeSyntaxError, Line: seq.Line, Col: seq.Col, Message: "unterminated flow sequence '['"}
		}
		ch, _ := fp.peek()
		if ch == ']' {
			fp.col++
			seq.endByte = fp.byteOffset()
			return seq, nil
		}

		item, err := fp.parseValue()
		if err != nil {
			return nil, err
		}
		seq.Items = append(seq.Items, item)

		fp.skipWS()
		if fp.eof() {
			return nil, &ParseError{Code: CodeSyntaxError, Line: seq.Line, Col: seq.Col, Message: "unterminated flow sequence '['"}
		}
		ch, _ = fp.peek()
		if ch == ',' {
			fp.col++
			continue
		}
		if ch == ']' {
			fp.col++
			seq.endByte = fp.byteOffset()
			return seq, nil
		}
		return nil, &ParseError{
			Code:    CodeSyntaxError,
			Line:    fp.lineNum(),
			Col:     fp.col + 1,
			Message: fmt.Sprintf("expected ',' or ']' in flow sequence, got %q", ch),
		}
	}
}

func (fp *flowParser) parseFlowMap() (*Node, error) {
	fp.depth++
	if fp.depth > maxNestingDepth {
		return nil, &ParseError{Code: CodeSyntaxError, Line: fp.lineNum(), Col: fp.col + 1, Message: "frontmatter exceeds maximum nesting depth"}
	}
	defer func() { fp.depth-- }()

	m := &Node{
		Kind:      KindMapping,
		Line:      fp.lineNum(),
		Col:       fp.col + 1,
		flow:      true,
		startByte: fp.byteOffset(),
	}
	seen := make(map[string]int)
	fp.col++ // consume '{'

	for {
		fp.skipWS()
		if fp.eof() {
			return nil, &ParseError{Code: CodeSyntaxError, Line: m.Line, Col: m.Col, Message: "unterminated flow mapping '{'"}
		}
		ch, _ := fp.peek()
		if ch == '}' {
			fp.col++
			m.endByte = fp.byteOffset()
			return m, nil
		}

		keyLine := fp.lineNum()
		keyCol := fp.col + 1
		var keyNode *Node
		var err error
		switch ch {
		case '"':
			keyNode, err = fp.parseDoubleQuoted()
		case '\'':
			keyNode, err = fp.parseSingleQuoted()
		case '&':
			return nil, &ParseError{Code: CodeUnsupportedYAML, Line: keyLine, Col: keyCol, Message: "YAML anchors (&) are not supported"}
		case '*':
			return nil, &ParseError{Code: CodeUnsupportedYAML, Line: keyLine, Col: keyCol, Message: "YAML aliases (*) are not supported"}
		case '!':
			return nil, &ParseError{Code: CodeUnsupportedYAML, Line: keyLine, Col: keyCol, Message: "custom YAML tags (!) are not supported"}
		default:
			keyNode, err = fp.parseFlowPlainScalar(true)
		}
		if err != nil {
			return nil, err
		}
		key := keyNode.Value
		if !keyNode.Quoted && key == "<<" {
			return nil, &ParseError{
				Code:    CodeUnsupportedYAML,
				Line:    keyLine,
				Col:     keyCol,
				Message: "YAML merge keys (<<) are not supported",
			}
		}
		if prevLine, dup := seen[key]; dup {
			return nil, &ParseError{
				Code:    CodeDuplicateKey,
				Line:    keyLine,
				Col:     keyCol,
				Message: fmt.Sprintf("duplicate mapping key %q (first seen on line %d)", key, prevLine),
			}
		}
		seen[key] = keyLine

		fp.skipWS()
		if fp.eof() {
			return nil, &ParseError{Code: CodeSyntaxError, Line: keyLine, Col: keyCol, Message: "expected ':' after flow mapping key"}
		}
		ch, _ = fp.peek()
		if ch != ':' {
			return nil, &ParseError{
				Code:    CodeSyntaxError,
				Line:    fp.lineNum(),
				Col:     fp.col + 1,
				Message: fmt.Sprintf("expected ':' after flow mapping key %q", key),
			}
		}
		fp.col++ // consume ':'
		colonEnd := fp.byteOffset()

		fp.skipWS()
		if fp.eof() {
			return nil, &ParseError{Code: CodeSyntaxError, Line: m.Line, Col: m.Col, Message: "unterminated flow mapping '{'"}
		}
		ch, _ = fp.peek()
		var val *Node
		if ch == ',' || ch == '}' {
			pos := fp.byteOffset()
			val = &Node{
				Kind:       KindNull,
				ScalarKind: ScalarNull,
				Line:       fp.lineNum(),
				Col:        fp.col + 1,
				startByte:  pos,
				endByte:    pos,
			}
		} else {
			val, err = fp.parseValue()
			if err != nil {
				return nil, err
			}
		}

		m.Entries = append(m.Entries, MapEntry{
			Key:          key,
			KeyLine:      keyLine,
			KeyCol:       keyCol,
			Value:        val,
			flow:         true,
			colonEndByte: colonEnd,
			endByte:      val.endByte,
		})

		fp.skipWS()
		if fp.eof() {
			return nil, &ParseError{Code: CodeSyntaxError, Line: m.Line, Col: m.Col, Message: "unterminated flow mapping '{'"}
		}
		ch, _ = fp.peek()
		if ch == ',' {
			fp.col++
			continue
		}
		if ch == '}' {
			fp.col++
			m.endByte = fp.byteOffset()
			return m, nil
		}
		return nil, &ParseError{
			Code:    CodeSyntaxError,
			Line:    fp.lineNum(),
			Col:     fp.col + 1,
			Message: fmt.Sprintf("expected ',' or '}' in flow mapping, got %q", ch),
		}
	}
}

func (fp *flowParser) parseDoubleQuoted() (*Node, error) {
	startLine := fp.lineNum()
	startCol := fp.col + 1
	startByte := fp.byteOffset()
	txt := fp.p.lines[fp.line].text
	val, consumed, err := decodeDoubleQuoted(txt[fp.col:], startLine, startCol)
	if err != nil {
		return nil, err
	}
	fp.col += consumed
	return &Node{
		Kind:       KindScalar,
		ScalarKind: ScalarString,
		Value:      val,
		Quoted:     true,
		Line:       startLine,
		Col:        startCol,
		startByte:  startByte,
		endByte:    fp.byteOffset(),
	}, nil
}

func (fp *flowParser) parseSingleQuoted() (*Node, error) {
	startLine := fp.lineNum()
	startCol := fp.col + 1
	startByte := fp.byteOffset()
	txt := fp.p.lines[fp.line].text
	val, consumed, err := decodeSingleQuoted(txt[fp.col:], startLine, startCol)
	if err != nil {
		return nil, err
	}
	fp.col += consumed
	return &Node{
		Kind:       KindScalar,
		ScalarKind: ScalarString,
		Value:      val,
		Quoted:     true,
		Line:       startLine,
		Col:        startCol,
		startByte:  startByte,
		endByte:    fp.byteOffset(),
	}, nil
}

func (fp *flowParser) parseFlowPlainScalar(isKey bool) (*Node, error) {
	startLine := fp.lineNum()
	startCol := fp.col + 1
	lineStart := fp.p.lines[fp.line].start
	txt := fp.p.lines[fp.line].text
	start := fp.col
	for fp.col < len(txt) {
		ch := txt[fp.col]
		if ch == ',' || ch == ']' || ch == '}' || ch == '[' || ch == '{' {
			break
		}
		if ch == '#' && fp.col > start && (txt[fp.col-1] == ' ' || txt[fp.col-1] == '\t') {
			break
		}
		if ch == ':' {
			// YAML 1.2 §7.3.3: in flow context, ':' followed by whitespace, a flow indicator, or EOL ends a plain scalar.
			if fp.col+1 >= len(txt) || txt[fp.col+1] == ' ' || txt[fp.col+1] == '\t' || txt[fp.col+1] == ',' || txt[fp.col+1] == '}' || txt[fp.col+1] == ']' || txt[fp.col+1] == '[' || txt[fp.col+1] == '{' {
				break
			}
		}
		fp.col++
	}
	seg := txt[start:fp.col]
	trimmedLeft := strings.TrimLeft(seg, " \t")
	lead := len(seg) - len(trimmedLeft)
	raw := strings.TrimRight(trimmedLeft, " \t")
	if raw == "" {
		return nil, &ParseError{
			Code:    CodeSyntaxError,
			Line:    startLine,
			Col:     startCol,
			Message: "empty flow scalar",
		}
	}
	node, err := parsePlainScalar(raw, startLine, startCol)
	if err != nil {
		return nil, err
	}
	node.startByte = lineStart + start + lead
	node.endByte = node.startByte + len(raw)
	return node, nil
}

// --- Mapping line and scalar helpers ---

// splitMappingLine splits "key: value" into rawKey, restAfterColon, and the byte offset of restAfterColon.
func splitMappingLine(s string) (rawKey, rest string, restOffset int, ok bool) {
	if s == "" {
		return "", "", 0, false
	}
	switch s[0] {
	case '"':
		_, consumed, err := decodeDoubleQuoted(s, 0, 0)
		if err != nil {
			return "", "", 0, false
		}
		i := consumed
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && s[i] == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
			return s[:consumed], s[i+1:], i + 1, true
		}
		return "", "", 0, false
	case '\'':
		_, consumed, err := decodeSingleQuoted(s, 0, 0)
		if err != nil {
			return "", "", 0, false
		}
		i := consumed
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && s[i] == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
			return s[:consumed], s[i+1:], i + 1, true
		}
		return "", "", 0, false
	default:
		for i := 0; i < len(s); i++ {
			if s[i] == '#' && i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
				return "", "", 0, false
			}
			if s[i] == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
				key := strings.TrimRight(s[:i], " \t")
				if key == "" {
					return "", "", 0, false
				}
				return key, s[i+1:], i + 1, true
			}
		}
		return "", "", 0, false
	}
}

func parseMappingKey(raw string, line, col int) (string, bool, error) {
	if len(raw) == 0 {
		return "", false, &ParseError{Code: CodeSyntaxError, Line: line, Col: col, Message: "empty mapping key"}
	}
	if raw[0] == '"' {
		v, _, err := decodeDoubleQuoted(raw, line, col)
		return v, true, err
	}
	if raw[0] == '\'' {
		v, _, err := decodeSingleQuoted(raw, line, col)
		return v, true, err
	}
	return raw, false, nil
}

func parseQuotedLineScalarSpan(s string, line, col int) (*Node, int, error) {
	var (
		val      string
		consumed int
		err      error
	)
	if s[0] == '"' {
		val, consumed, err = decodeDoubleQuoted(s, line, col)
	} else {
		val, consumed, err = decodeSingleQuoted(s, line, col)
	}
	if err != nil {
		return nil, 0, err
	}
	rem := strings.TrimLeft(s[consumed:], " \t")
	if rem != "" && !strings.HasPrefix(rem, "#") {
		return nil, 0, &ParseError{
			Code:    CodeSyntaxError,
			Line:    line,
			Col:     col + consumed,
			Message: fmt.Sprintf("unexpected trailing characters %q after quoted scalar", rem),
		}
	}
	return &Node{
		Kind:       KindScalar,
		ScalarKind: ScalarString,
		Value:      val,
		Quoted:     true,
		Line:       line,
		Col:        col,
	}, consumed, nil
}

func decodeDoubleQuoted(s string, line, col int) (string, int, error) {
	if len(s) == 0 || s[0] != '"' {
		return "", 0, &ParseError{Code: CodeSyntaxError, Line: line, Col: col, Message: "expected '\"'"}
	}
	var b strings.Builder
	i := 1
	for i < len(s) {
		ch := s[i]
		if ch == '"' {
			return b.String(), i + 1, nil
		}
		if ch == '\\' {
			i++
			if i >= len(s) {
				return "", 0, &ParseError{Code: CodeSyntaxError, Line: line, Col: col + i, Message: "unterminated escape in double-quoted string"}
			}
			esc := s[i]
			switch esc {
			case '0':
				b.WriteByte(0)
			case 'a':
				b.WriteByte('\a')
			case 'b':
				b.WriteByte('\b')
			case 't', '\t':
				b.WriteByte('\t')
			case 'n':
				b.WriteByte('\n')
			case 'v':
				b.WriteByte('\v')
			case 'f':
				b.WriteByte('\f')
			case 'r':
				b.WriteByte('\r')
			case 'e':
				b.WriteByte(0x1b)
			case ' ':
				b.WriteByte(' ')
			case '"':
				b.WriteByte('"')
			case '/':
				b.WriteByte('/')
			case '\\':
				b.WriteByte('\\')
			case 'x':
				r, adv, err := decodeHexEscape(s[i+1:], 2, line, col+i)
				if err != nil {
					return "", 0, err
				}
				b.WriteRune(r)
				i += adv
			case 'u':
				r, adv, err := decodeHexEscape(s[i+1:], 4, line, col+i)
				if err != nil {
					return "", 0, err
				}
				b.WriteRune(r)
				i += adv
			case 'U':
				r, adv, err := decodeHexEscape(s[i+1:], 8, line, col+i)
				if err != nil {
					return "", 0, err
				}
				b.WriteRune(r)
				i += adv
			default:
				return "", 0, &ParseError{
					Code:    CodeSyntaxError,
					Line:    line,
					Col:     col + i,
					Message: fmt.Sprintf("invalid escape sequence \\%c", esc),
				}
			}
			i++
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return "", 0, &ParseError{Code: CodeSyntaxError, Line: line, Col: col, Message: "unterminated double-quoted string"}
}

func decodeHexEscape(s string, digits, line, col int) (rune, int, error) {
	if len(s) < digits {
		return 0, 0, &ParseError{Code: CodeSyntaxError, Line: line, Col: col, Message: "truncated hex escape sequence"}
	}
	v, err := strconv.ParseUint(s[:digits], 16, 32)
	if err != nil || !utf8.ValidRune(rune(v)) {
		return 0, 0, &ParseError{Code: CodeSyntaxError, Line: line, Col: col, Message: "invalid hex escape sequence"}
	}
	return rune(v), digits, nil
}

func decodeSingleQuoted(s string, line, col int) (string, int, error) {
	if len(s) == 0 || s[0] != '\'' {
		return "", 0, &ParseError{Code: CodeSyntaxError, Line: line, Col: col, Message: "expected '\\''"}
	}
	var b strings.Builder
	i := 1
	for i < len(s) {
		if s[i] == '\'' {
			if i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i += 2
				continue
			}
			return b.String(), i + 1, nil
		}
		b.WriteByte(s[i])
		i++
	}
	return "", 0, &ParseError{Code: CodeSyntaxError, Line: line, Col: col, Message: "unterminated single-quoted string"}
}

func stripTrailingComment(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimRight(s[:i], " \t")
		}
	}
	return strings.TrimRight(s, " \t")
}

// parsePlainScalar classifies an unquoted scalar using the YAML 1.2 Core Schema.
func parsePlainScalar(raw string, line, col int) (*Node, error) {
	if raw == "" || raw == "~" || raw == "null" || raw == "Null" || raw == "NULL" {
		return &Node{
			Kind:       KindNull,
			ScalarKind: ScalarNull,
			Line:       line,
			Col:        col,
		}, nil
	}

	switch raw {
	case "true", "True", "TRUE":
		return &Node{
			Kind:       KindScalar,
			ScalarKind: ScalarBool,
			Value:      raw,
			BoolVal:    true,
			Line:       line,
			Col:        col,
		}, nil
	case "false", "False", "FALSE":
		return &Node{
			Kind:       KindScalar,
			ScalarKind: ScalarBool,
			Value:      raw,
			BoolVal:    false,
			Line:       line,
			Col:        col,
		}, nil
	}

	if iv, ok := parseCoreInt(raw); ok {
		return &Node{
			Kind:       KindScalar,
			ScalarKind: ScalarInt,
			Value:      raw,
			IntVal:     iv,
			Line:       line,
			Col:        col,
		}, nil
	}

	if fv, ok := parseCoreFloat(raw); ok {
		return &Node{
			Kind:       KindScalar,
			ScalarKind: ScalarFloat,
			Value:      raw,
			FloatVal:   fv,
			Line:       line,
			Col:        col,
		}, nil
	}

	return &Node{
		Kind:       KindScalar,
		ScalarKind: ScalarString,
		Value:      raw,
		Line:       line,
		Col:        col,
	}, nil
}

func parseCoreInt(s string) (int64, bool) {
	if strings.HasPrefix(s, "0x") && len(s) > 2 {
		for i := 2; i < len(s); i++ {
			c := s[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return 0, false
			}
		}
		v, err := strconv.ParseInt(s[2:], 16, 64)
		return v, err == nil
	}
	if strings.HasPrefix(s, "0o") && len(s) > 2 {
		for i := 2; i < len(s); i++ {
			if s[i] < '0' || s[i] > '7' {
				return 0, false
			}
		}
		v, err := strconv.ParseInt(s[2:], 8, 64)
		return v, err == nil
	}
	start := 0
	if s[0] == '+' || s[0] == '-' {
		start = 1
	}
	if start >= len(s) {
		return 0, false
	}
	for i := start; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

func parseCoreFloat(s string) (float64, bool) {
	switch s {
	case ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF":
		return math.Inf(1), true
	case "-.inf", "-.Inf", "-.INF":
		return math.Inf(-1), true
	case ".nan", ".NaN", ".NAN":
		return math.NaN(), true
	}
	// Must contain '.' or 'e'/'E' (integers already handled).
	if !strings.ContainsAny(s, ".eE") {
		return 0, false
	}
	// Reject non-core forms like underscores or hex floats.
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || c == '.' || c == '+' || c == '-' || c == 'e' || c == 'E') {
			return 0, false
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}
