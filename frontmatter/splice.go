package frontmatter

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrNoFrontmatter is returned by SpliceScalar when a Markdown document does
// not begin with a delimited frontmatter block.
var ErrNoFrontmatter = errors.New("document has no frontmatter")

// HeaderField represents an ordered key-value entry passed to FormatHeader.
//
// Supported Value types are nil, string, bool, int, int64, float64, []string,
// []any, []HeaderField (ordered nested mapping), and map[string]any (sorted by
// key). All string values are encoded as YAML 1.2 double-quoted scalars.
type HeaderField struct {
	Key   string
	Value any
}

// QuoteString encodes s as a YAML 1.2 double-quoted string scalar.
// Every valid UTF-8 string round-trips identically through Parse with
// ScalarKind == ScalarString.
func QuoteString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case 0:
			b.WriteString(`\0`)
		case '\a':
			b.WriteString(`\a`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\v':
			b.WriteString(`\v`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		case 0x1b:
			b.WriteString(`\e`)
		case 0x85, 0x2028, 0x2029:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteString(s[i : i+size])
			}
		}
		i += size
	}
	b.WriteByte('"')
	return b.String()
}

// FormatHeader renders ordered YAML 1.2 frontmatter delimited by "---\n" lines.
// String scalars are double-quoted so values such as "0.3", "true", or RFC 3339
// timestamps always parse back as YAML 1.2 strings.
func FormatHeader(fields []HeaderField) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("---\n")
	if err := writeHeaderMapping(&buf, fields, 0); err != nil {
		return nil, err
	}
	buf.WriteString("---\n")

	out := buf.Bytes()
	if _, err := Parse(out); err != nil {
		return nil, fmt.Errorf("formatted header failed validation: %w", err)
	}
	return out, nil
}

func writeHeaderMapping(buf *bytes.Buffer, fields []HeaderField, indent int) error {
	seen := make(map[string]bool, len(fields))
	pad := strings.Repeat(" ", indent)
	for _, f := range fields {
		if f.Key == "" {
			return errors.New("frontmatter header key must not be empty")
		}
		if seen[f.Key] {
			return fmt.Errorf("duplicate frontmatter header key %q", f.Key)
		}
		seen[f.Key] = true

		keyText := formatYAMLKey(f.Key)
		switch v := f.Value.(type) {
		case nil:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			buf.WriteString(": null\n")
		case string:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			buf.WriteString(": ")
			buf.WriteString(QuoteString(v))
			buf.WriteByte('\n')
		case bool:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			buf.WriteString(": ")
			buf.WriteString(strconv.FormatBool(v))
			buf.WriteByte('\n')
		case int:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			buf.WriteString(": ")
			buf.WriteString(strconv.Itoa(v))
			buf.WriteByte('\n')
		case int64:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			buf.WriteString(": ")
			buf.WriteString(strconv.FormatInt(v, 10))
			buf.WriteByte('\n')
		case float64:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			buf.WriteString(": ")
			buf.WriteString(formatYAMLFloat(v))
			buf.WriteByte('\n')
		case []string:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			if len(v) == 0 {
				buf.WriteString(": []\n")
			} else {
				buf.WriteString(":\n")
				itemPad := strings.Repeat(" ", indent+2)
				for _, s := range v {
					buf.WriteString(itemPad)
					buf.WriteString("- ")
					buf.WriteString(QuoteString(s))
					buf.WriteByte('\n')
				}
			}
		case []HeaderField:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			if len(v) == 0 {
				buf.WriteString(": {}\n")
			} else {
				buf.WriteString(":\n")
				if err := writeHeaderMapping(buf, v, indent+2); err != nil {
					return err
				}
			}
		case map[string]any:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			if len(v) == 0 {
				buf.WriteString(": {}\n")
			} else {
				buf.WriteString(":\n")
				if err := writeHeaderMapping(buf, mapToHeaderFields(v), indent+2); err != nil {
					return err
				}
			}
		case []any:
			buf.WriteString(pad)
			buf.WriteString(keyText)
			if len(v) == 0 {
				buf.WriteString(": []\n")
			} else {
				buf.WriteString(":\n")
				if err := writeHeaderSequence(buf, v, indent+2); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unsupported frontmatter value type %T for key %q", f.Value, f.Key)
		}
	}
	return nil
}

func writeHeaderSequence(buf *bytes.Buffer, items []any, indent int) error {
	pad := strings.Repeat(" ", indent)
	for _, item := range items {
		switch v := item.(type) {
		case nil:
			buf.WriteString(pad)
			buf.WriteString("- null\n")
		case string:
			buf.WriteString(pad)
			buf.WriteString("- ")
			buf.WriteString(QuoteString(v))
			buf.WriteByte('\n')
		case bool:
			buf.WriteString(pad)
			buf.WriteString("- ")
			buf.WriteString(strconv.FormatBool(v))
			buf.WriteByte('\n')
		case int:
			buf.WriteString(pad)
			buf.WriteString("- ")
			buf.WriteString(strconv.Itoa(v))
			buf.WriteByte('\n')
		case int64:
			buf.WriteString(pad)
			buf.WriteString("- ")
			buf.WriteString(strconv.FormatInt(v, 10))
			buf.WriteByte('\n')
		case float64:
			buf.WriteString(pad)
			buf.WriteString("- ")
			buf.WriteString(formatYAMLFloat(v))
			buf.WriteByte('\n')
		case []HeaderField:
			if len(v) == 0 {
				buf.WriteString(pad)
				buf.WriteString("- {}\n")
			} else {
				buf.WriteString(pad)
				buf.WriteString("-\n")
				if err := writeHeaderMapping(buf, v, indent+2); err != nil {
					return err
				}
			}
		case map[string]any:
			if len(v) == 0 {
				buf.WriteString(pad)
				buf.WriteString("- {}\n")
			} else {
				buf.WriteString(pad)
				buf.WriteString("-\n")
				if err := writeHeaderMapping(buf, mapToHeaderFields(v), indent+2); err != nil {
					return err
				}
			}
		case []string:
			if len(v) == 0 {
				buf.WriteString(pad)
				buf.WriteString("- []\n")
			} else {
				buf.WriteString(pad)
				buf.WriteString("-\n")
				nested := make([]any, len(v))
				for i, s := range v {
					nested[i] = s
				}
				if err := writeHeaderSequence(buf, nested, indent+2); err != nil {
					return err
				}
			}
		case []any:
			if len(v) == 0 {
				buf.WriteString(pad)
				buf.WriteString("- []\n")
			} else {
				buf.WriteString(pad)
				buf.WriteString("-\n")
				if err := writeHeaderSequence(buf, v, indent+2); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unsupported frontmatter sequence item type %T", item)
		}
	}
	return nil
}

func mapToHeaderFields(m map[string]any) []HeaderField {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fields := make([]HeaderField, len(keys))
	for i, k := range keys {
		fields[i] = HeaderField{Key: k, Value: m[k]}
	}
	return fields
}

func formatYAMLFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return ".nan"
	case math.IsInf(f, 1):
		return ".inf"
	case math.IsInf(f, -1):
		return "-.inf"
	default:
		s := strconv.FormatFloat(f, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		return s
	}
}

func formatYAMLKey(key string) string {
	if isSimplePlainKey(key) {
		return key
	}
	return QuoteString(key)
}

func isSimplePlainKey(s string) bool {
	if s == "" || s == "<<" || s == "~" || s == "null" || s == "Null" || s == "NULL" ||
		s == "true" || s == "True" || s == "TRUE" || s == "false" || s == "False" || s == "FALSE" {
		return false
	}
	c0 := s[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= 'A' && c0 <= 'Z') || c0 == '_') {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// SpliceScalar patches a single string scalar key (or dot-separated nested path
// such as "generated.at") inside src's frontmatter block, returning a new byte
// slice without mutating src.
//
// Untouched keys, comments, unknown extension fields, key order, line endings,
// and the Markdown body are preserved byte-for-byte. Both block mappings and
// flow mappings (such as `generated: { by: "agent:carlos", at: "..." }`) are
// supported. If the target key does not exist, it is inserted into the deepest
// existing ancestor mapping.
func SpliceScalar(src []byte, dotPath, value string) ([]byte, error) {
	if dotPath == "" {
		return nil, errors.New("frontmatter splice path must not be empty")
	}
	parts := strings.Split(dotPath, ".")
	for _, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("invalid frontmatter splice path %q: empty segment", dotPath)
		}
	}

	doc, err := Parse(src)
	if err != nil {
		return nil, err
	}
	if !doc.HasFrontmatter || doc.Root == nil {
		return nil, ErrNoFrontmatter
	}

	quoted := QuoteString(value)
	eol := doc.eol
	if eol == "" {
		eol = "\n"
	}

	cur := doc.Root
	var curEntry *MapEntry
	depth := 0

	for depth < len(parts) {
		if cur == nil {
			break
		}
		if cur.Kind == KindMapping {
			e, ok := cur.Lookup(parts[depth])
			if !ok {
				break
			}
			curEntry = e
			cur = e.Value
			depth++
			continue
		}
		// Allow inserting child keys under an empty block key (`generated:\n`).
		if cur.Kind == KindNull && curEntry != nil && !curEntry.flow &&
			cur.startByte == curEntry.colonEndByte && cur.endByte == curEntry.colonEndByte {
			childIndent := (curEntry.KeyCol - 1) + 2
			insertPos := curEntry.keyLineNext
			insertion := formatBlockPath(parts[depth:], quoted, childIndent, eol)
			out := spliceBytes(src, insertPos, insertPos, []byte(insertion))
			if _, err := Parse(out); err != nil {
				return nil, fmt.Errorf("spliced frontmatter failed validation: %w", err)
			}
			return out, nil
		}
		return nil, fmt.Errorf("cannot splice %q: %q is %s, not a mapping", dotPath, strings.Join(parts[:depth], "."), cur.TypeName())
	}

	var out []byte
	if depth == len(parts) {
		// Replace existing entry's value in place.
		out = replaceEntryValue(src, curEntry, quoted)
	} else {
		// Insert missing suffix parts[depth:] into ancestor mapping cur.
		if cur == nil || cur.Kind != KindMapping {
			return nil, fmt.Errorf("cannot splice %q: parent %q is not a mapping", dotPath, strings.Join(parts[:depth], "."))
		}
		if cur.flow {
			out = insertIntoFlowMapping(src, cur, parts[depth:], quoted)
		} else {
			out = insertIntoBlockMapping(src, doc, cur, curEntry, parts[depth:], quoted, eol)
		}
	}

	if _, err := Parse(out); err != nil {
		return nil, fmt.Errorf("spliced frontmatter failed validation: %w", err)
	}
	return out, nil
}

func replaceEntryValue(src []byte, entry *MapEntry, quoted string) []byte {
	val := entry.Value
	if entry.flow {
		if val == nil || val.startByte == val.endByte {
			return spliceBytes(src, entry.colonEndByte, entry.colonEndByte, []byte(" "+quoted))
		}
		if val.startByte == entry.colonEndByte {
			return spliceBytes(src, val.startByte, val.endByte, []byte(" "+quoted))
		}
		return spliceBytes(src, val.startByte, val.endByte, []byte(quoted))
	}

	if val == nil || (val.Kind == KindNull && val.startByte == entry.colonEndByte && val.endByte == entry.colonEndByte) {
		return spliceBytes(src, entry.colonEndByte, entry.colonEndByte, []byte(" "+quoted))
	}
	if val.Line == entry.KeyLine && val.startByte > entry.colonEndByte && val.endByte >= val.startByte {
		return spliceBytes(src, val.startByte, val.endByte, []byte(quoted))
	}
	return spliceBytes(src, entry.colonEndByte, entry.endByte, []byte(" "+quoted))
}

func insertIntoFlowMapping(src []byte, m *Node, rem []string, quoted string) []byte {
	closePos := m.endByte - 1
	frag := formatFlowPath(rem, quoted)
	wsStart := closePos
	for wsStart > m.startByte+1 && (src[wsStart-1] == ' ' || src[wsStart-1] == '\t') {
		wsStart--
	}
	if len(m.Entries) == 0 {
		return spliceBytes(src, wsStart, wsStart, []byte(frag))
	}
	lastEnd := m.Entries[len(m.Entries)-1].endByte
	if hasFlowTrailingComma(src, lastEnd, closePos) {
		if wsStart > m.startByte+1 && src[wsStart-1] == ',' {
			return spliceBytes(src, wsStart, wsStart, []byte(" "+frag))
		}
		return spliceBytes(src, wsStart, wsStart, []byte(frag))
	}
	return spliceBytes(src, wsStart, wsStart, []byte(", "+frag))
}

func hasFlowTrailingComma(src []byte, start, end int) bool {
	if start < 0 {
		start = 0
	}
	if end > len(src) {
		end = len(src)
	}
	for i := start; i < end; i++ {
		if src[i] == '#' {
			for i < end && src[i] != '\n' {
				i++
			}
			continue
		}
		if src[i] == ',' {
			return true
		}
	}
	return false
}

func insertIntoBlockMapping(src []byte, doc Document, m *Node, parentEntry *MapEntry, rem []string, quoted, eol string) []byte {
	indent := 0
	if len(m.Entries) > 0 {
		indent = m.Entries[0].KeyCol - 1
	} else if parentEntry != nil {
		indent = (parentEntry.KeyCol - 1) + 2
	}

	insertPos := doc.closeLineStart
	if m != doc.Root && len(m.Entries) > 0 {
		insertPos = lineEndNext(src, m.endByte, doc.closeLineStart)
	}

	var insertion string
	if insertPos > 0 && src[insertPos-1] != '\n' {
		insertion = eol + formatBlockPath(rem, quoted, indent, eol)
	} else {
		insertion = formatBlockPath(rem, quoted, indent, eol)
	}
	return spliceBytes(src, insertPos, insertPos, []byte(insertion))
}

func lineEndNext(src []byte, pos, limit int) int {
	if pos > limit {
		return limit
	}
	if nl := bytes.IndexByte(src[pos:limit], '\n'); nl >= 0 {
		return pos + nl + 1
	}
	return limit
}

func formatBlockPath(parts []string, quoted string, baseIndent int, eol string) string {
	var b strings.Builder
	for i, part := range parts {
		b.WriteString(strings.Repeat(" ", baseIndent+i*2))
		b.WriteString(formatYAMLKey(part))
		if i == len(parts)-1 {
			b.WriteString(": ")
			b.WriteString(quoted)
			b.WriteString(eol)
		} else {
			b.WriteByte(':')
			b.WriteString(eol)
		}
	}
	return b.String()
}

func formatFlowPath(parts []string, quoted string) string {
	var b strings.Builder
	for i, part := range parts {
		b.WriteString(formatYAMLKey(part))
		b.WriteString(": ")
		if i == len(parts)-1 {
			b.WriteString(quoted)
		} else {
			b.WriteString("{ ")
		}
	}
	for i := 0; i < len(parts)-1; i++ {
		b.WriteString(" }")
	}
	return b.String()
}

func spliceBytes(src []byte, start, end int, replacement []byte) []byte {
	out := make([]byte, 0, len(src)-(end-start)+len(replacement))
	out = append(out, src[:start]...)
	out = append(out, replacement...)
	out = append(out, src[end:]...)
	return out
}
