package frontmatter

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func TestParseNoFrontmatter(t *testing.T) {
	src := []byte("# Hello\n\nBody text.\n")
	doc, err := Parse(src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if doc.HasFrontmatter {
		t.Fatal("expected HasFrontmatter=false")
	}
	if doc.BodyStart != 0 || doc.BodyStartLine != 1 {
		t.Fatalf("got BodyStart=%d BodyStartLine=%d, want 0, 1", doc.BodyStart, doc.BodyStartLine)
	}
}

func TestParseEmptyFrontmatter(t *testing.T) {
	src := []byte("---\n---\n# Title\n")
	doc, err := Parse(src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !doc.HasFrontmatter {
		t.Fatal("expected HasFrontmatter=true")
	}
	if doc.Root == nil || doc.Root.Kind != KindMapping || len(doc.Root.Entries) != 0 {
		t.Fatalf("expected empty mapping, got %#v", doc.Root)
	}
	if string(src[doc.BodyStart:]) != "# Title\n" {
		t.Fatalf("got body %q, want %q", string(src[doc.BodyStart:]), "# Title\n")
	}
	if doc.BodyStartLine != 3 {
		t.Fatalf("got BodyStartLine=%d, want 3", doc.BodyStartLine)
	}
}

func TestParseOKFSpecFullConcept(t *testing.T) {
	src := []byte(`---
type: Attested Computation
title: Revenue for fiscal year
description: Recognized revenue for a fiscal year, per Finance's definition.
tags: [finance, revenue]
status: stable
runtime: bigquery
parameters:
  - { name: year, type: integer, required: true }
executor:
  resource: /references/skills/run-on-bq.md
  receipt: [job_id, executed_sql, result]
attester:
  resource: /references/attesters/sql-equality.py
generated: { by: reference_agent/gemini-2.5-pro, at: "2026-06-20T14:00:00Z" }
verified:
  - { by: "human:ahormati", at: "2026-06-25T09:00:00Z" }
  - { by: "process:finance-nightly", at: "2026-06-26T02:00:00Z" }
stale_after: "2026-12-31T00:00:00Z"
sources:
  - id: rev-policy
    resource: https://wiki.acme/finance/revenue-recognition
    title: Revenue recognition policy
    author: "team:finance-fpa"
    last_modified: "2026-04-02T00:00:00Z"
  - id: exec-rev-dash
    resource: https://bi.acme.example/dashboards/exec-revenue
    title: Executive revenue dashboard
    author: "team:finance-fpa"
    usage_count: 5000
    last_modified: "2026-06-18T00:00:00Z"
usage_window: { from: "2026-06-01T00:00:00Z", to: "2026-06-30T00:00:00Z" }
x-acme-owner: "team:finance"
---

# Computation
`)

	doc, err := Parse(src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !doc.HasFrontmatter {
		t.Fatal("expected HasFrontmatter=true")
	}
	if got := string(src[doc.BodyStart:]); got != "\n# Computation\n" {
		t.Fatalf("body mismatch: got %q", got)
	}

	root := doc.Root
	if v, ok := root.Get("type").AsString(); !ok || v != "Attested Computation" {
		t.Fatalf("type = %q, %v", v, ok)
	}
	if v, ok := root.Get("x-acme-owner").AsString(); !ok || v != "team:finance" {
		t.Fatalf("x-acme-owner = %q, %v", v, ok)
	}

	tags := root.Get("tags")
	if tags == nil || tags.Kind != KindSequence || len(tags.Items) != 2 {
		t.Fatalf("unexpected tags: %#v", tags)
	}
	if tags.Items[0].Value != "finance" || tags.Items[1].Value != "revenue" {
		t.Fatalf("tags items = %q, %q", tags.Items[0].Value, tags.Items[1].Value)
	}

	params := root.Get("parameters")
	if params == nil || len(params.Items) != 1 {
		t.Fatalf("unexpected parameters: %#v", params)
	}
	reqNode := params.Items[0].Get("required")
	if reqNode == nil || reqNode.ScalarKind != ScalarBool || !reqNode.BoolVal {
		t.Fatalf("expected required=true bool, got %#v", reqNode)
	}

	sources := root.Get("sources")
	if sources == nil || len(sources.Items) != 2 {
		t.Fatalf("expected 2 sources, got %#v", sources)
	}
	uc := sources.Items[1].Get("usage_count")
	if uc == nil || uc.ScalarKind != ScalarInt || uc.IntVal != 5000 {
		t.Fatalf("expected usage_count=5000, got %#v", uc)
	}
	if sources.Items[0].Get("resource").Value != "https://wiki.acme/finance/revenue-recognition" {
		t.Fatalf("unexpected source[0].resource: %q", sources.Items[0].Get("resource").Value)
	}

	gen := root.Get("generated")
	if gen.Get("by").Value != "reference_agent/gemini-2.5-pro" {
		t.Fatalf("unexpected generated.by: %q", gen.Get("by").Value)
	}
	if gen.Get("at").Value != "2026-06-20T14:00:00Z" {
		t.Fatalf("unexpected generated.at: %q", gen.Get("at").Value)
	}
}

func TestParseCoreSchemaAndBlockScalars(t *testing.T) {
	src := []byte("---\r\n" +
		"type: Reference\r\n" +
		"yes_stays_string: yes\r\n" +
		"no_stays_string: no\r\n" +
		"flag_true: true\r\n" +
		"flag_false: FALSE\r\n" +
		"null_tilde: ~\r\n" +
		"null_word: null\r\n" +
		"hex_num: 0x10\r\n" +
		"oct_num: 0o10\r\n" +
		"float_num: 3.14\r\n" +
		"inf_num: .inf\r\n" +
		"nan_num: .nan\r\n" +
		"quoted_bool: \"true\"\r\n" +
		"single_quote: 'it''s ok'\r\n" +
		"zero_indent_list:\r\n" +
		"- first\r\n" +
		"- second\r\n" +
		"literal_block: |-\r\n" +
		"  line 1\r\n" +
		"  line 2\r\n" +
		"folded_block: >\r\n" +
		"  hello\r\n" +
		"  world\r\n" +
		"\r\n" +
		"  next para\r\n" +
		"---\r\n" +
		"Body\r\n")

	doc, err := Parse(src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r := doc.Root

	if r.Get("yes_stays_string").ScalarKind != ScalarString || r.Get("yes_stays_string").Value != "yes" {
		t.Fatalf("YAML 1.2 Core Schema must treat 'yes' as string, got %#v", r.Get("yes_stays_string"))
	}
	if r.Get("no_stays_string").ScalarKind != ScalarString {
		t.Fatalf("YAML 1.2 Core Schema must treat 'no' as string")
	}
	if r.Get("flag_true").ScalarKind != ScalarBool || !r.Get("flag_true").BoolVal {
		t.Fatalf("expected true bool")
	}
	if r.Get("flag_false").ScalarKind != ScalarBool || r.Get("flag_false").BoolVal {
		t.Fatalf("expected false bool")
	}
	if r.Get("null_tilde").Kind != KindNull || r.Get("null_word").Kind != KindNull {
		t.Fatalf("expected null kinds")
	}
	if r.Get("hex_num").IntVal != 16 || r.Get("oct_num").IntVal != 8 {
		t.Fatalf("expected hex=16, oct=8, got %d, %d", r.Get("hex_num").IntVal, r.Get("oct_num").IntVal)
	}
	if math.Abs(r.Get("float_num").FloatVal-3.14) > 1e-9 {
		t.Fatalf("expected 3.14, got %v", r.Get("float_num").FloatVal)
	}
	if !math.IsInf(r.Get("inf_num").FloatVal, 1) || !math.IsNaN(r.Get("nan_num").FloatVal) {
		t.Fatalf("expected +Inf and NaN")
	}
	if r.Get("quoted_bool").ScalarKind != ScalarString || !r.Get("quoted_bool").Quoted {
		t.Fatalf("quoted 'true' must be string")
	}
	if r.Get("single_quote").Value != "it's ok" {
		t.Fatalf("single_quote = %q", r.Get("single_quote").Value)
	}
	zil := r.Get("zero_indent_list")
	if zil == nil || len(zil.Items) != 2 || zil.Items[0].Value != "first" || zil.Items[1].Value != "second" {
		t.Fatalf("zero_indent_list = %#v", zil)
	}
	if got := r.Get("literal_block").Value; got != "line 1\nline 2" {
		t.Fatalf("literal_block = %q", got)
	}
	if got := r.Get("folded_block").Value; got != "hello world\nnext para\n" {
		t.Fatalf("folded_block = %q", got)
	}
	if got := string(src[doc.BodyStart:]); got != "Body\r\n" {
		t.Fatalf("body = %q", got)
	}
}

func TestParseDuplicateKeys(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantLine int
	}{
		{
			name:     "top-level duplicate",
			src:      "---\ntype: Metric\ntitle: A\ntitle: B\n---\n",
			wantLine: 4,
		},
		{
			name:     "nested block mapping duplicate",
			src:      "---\ntype: Metric\nexecutor:\n  resource: /a.md\n  resource: /b.md\n---\n",
			wantLine: 5,
		},
		{
			name:     "flow mapping duplicate",
			src:      "---\ntype: Metric\ngenerated: { by: a, by: b }\n---\n",
			wantLine: 3,
		},
		{
			name:     "sequence compact mapping duplicate",
			src:      "---\ntype: Metric\nsources:\n  - id: a\n    resource: /x.md\n    id: b\n---\n",
			wantLine: 6,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.src))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			var pe *ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("expected *ParseError, got %T: %v", err, err)
			}
			if pe.Code != CodeDuplicateKey {
				t.Fatalf("code = %q, want %q", pe.Code, CodeDuplicateKey)
			}
			if pe.Line != tc.wantLine {
				t.Fatalf("line = %d, want %d", pe.Line, tc.wantLine)
			}
		})
	}
}

func TestParseUnsupportedAndErrors(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode string
		wantLine int
	}{
		{
			name:     "unterminated frontmatter",
			src:      "---\ntype: Metric\n",
			wantCode: CodeUnterminated,
			wantLine: 1,
		},
		{
			name:     "anchor",
			src:      "---\ntype: &ref Metric\n---\n",
			wantCode: CodeUnsupportedYAML,
			wantLine: 2,
		},
		{
			name:     "alias",
			src:      "---\ntype: Metric\ntitle: *ref\n---\n",
			wantCode: CodeUnsupportedYAML,
			wantLine: 3,
		},
		{
			name:     "custom tag",
			src:      "---\ntype: !custom Metric\n---\n",
			wantCode: CodeUnsupportedYAML,
			wantLine: 2,
		},
		{
			name:     "merge key",
			src:      "---\ntype: Metric\n<<: { a: 1 }\n---\n",
			wantCode: CodeUnsupportedYAML,
			wantLine: 3,
		},
		{
			name:     "root sequence not mapping",
			src:      "---\n- item1\n- item2\n---\n",
			wantCode: CodeNotMapping,
			wantLine: 2,
		},
		{
			name:     "tab indentation",
			src:      "---\ntype: Metric\nexecutor:\n\tresource: /a.md\n---\n",
			wantCode: CodeSyntaxError,
			wantLine: 4,
		},
		{
			name:     "anchor in flow",
			src:      "---\ntype: Metric\ntags: [&a foo]\n---\n",
			wantCode: CodeUnsupportedYAML,
			wantLine: 3,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.src))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			var pe *ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("expected *ParseError, got %T: %v", err, err)
			}
			if pe.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q (err: %v)", pe.Code, tc.wantCode, pe)
			}
			if pe.Line != tc.wantLine {
				t.Fatalf("line = %d, want %d", pe.Line, tc.wantLine)
			}
		})
	}
}

func TestStrictAsStringIsEmptyAndLookupPath(t *testing.T) {
	src := []byte(`---
okf_version: 0.3
type: 123
quoted_ver: "0.3"
stale_after: {}
empty_list: []
empty_str: ""
null_val: null
generated:
  by: "team:core"
  at: "2026-06-01T00:00:00Z"
---
`)
	doc, err := Parse(src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r := doc.Root

	if _, ok := r.Get("okf_version").AsString(); ok {
		t.Fatal("unquoted float 0.3 must not pass strict AsString()")
	}
	if v, ok := r.Get("okf_version").ScalarText(); !ok || v != "0.3" {
		t.Fatalf("ScalarText(0.3) = %q, %v", v, ok)
	}
	if _, ok := r.Get("type").AsString(); ok {
		t.Fatal("integer 123 must not pass strict AsString()")
	}
	if v, ok := r.Get("quoted_ver").AsString(); !ok || v != "0.3" {
		t.Fatalf("AsString(\"0.3\") = %q, %v", v, ok)
	}
	if r.Get("stale_after").IsEmpty() {
		t.Fatal("empty mapping {} must NOT be treated as IsEmpty() per OKF §11.2")
	}
	if !r.Get("empty_list").IsEmpty() || !r.Get("empty_str").IsEmpty() || !r.Get("null_val").IsEmpty() {
		t.Fatal("empty list, empty string, and null must be IsEmpty()")
	}
	node, line, ok := r.LookupPath("generated.at")
	if !ok || line != 11 {
		t.Fatalf("LookupPath(generated.at) = ok=%v line=%d, want true, 11", ok, line)
	}
	if v, ok := node.AsString(); !ok || v != "2026-06-01T00:00:00Z" {
		t.Fatalf("generated.at = %q, %v", v, ok)
	}
	if _, _, ok := r.LookupPath("generated.missing"); ok {
		t.Fatal("expected missing path to return false")
	}
	if got := r.Get("stale_after").TypeName(); got != "mapping" {
		t.Fatalf("TypeName({}) = %q", got)
	}
	if got := r.Get("empty_list").TypeName(); got != "list" {
		t.Fatalf("TypeName([]) = %q", got)
	}
	if got := r.Get("null_val").TypeName(); got != "null" {
		t.Fatalf("TypeName(null) = %q", got)
	}
	if got := r.Get("okf_version").TypeName(); got != "float" {
		t.Fatalf("TypeName(0.3) = %q", got)
	}
	if got := r.Get("type").TypeName(); got != "integer" {
		t.Fatalf("TypeName(123) = %q", got)
	}
	if got := r.Get("quoted_ver").TypeName(); got != "string" {
		t.Fatalf("TypeName(\"0.3\") = %q", got)
	}
}

func TestParseFlowRootEscapesNestedSeqAndBlockScalarVariants(t *testing.T) {
	// 1. Root flow mapping + single-quoted flow values + empty flow map value + comments.
	rootFlow := []byte("---\n{\n  type: 'Metric', # inline comment\n  \"a: b\": \"esc\\0\\a\\b\\t\\n\\v\\f\\r\\e\\ \\\"\\/\\\\\\x41\\u0042\\U00000043\",\n  empty_val: ,\n  nested: [ 'one', 'it''s', [1, 2] ],\n}\n---\nBody\n")
	doc, err := Parse(rootFlow)
	if err != nil {
		t.Fatalf("root flow parse failed: %v", err)
	}
	if v, _ := doc.Root.Get("type").AsString(); v != "Metric" {
		t.Fatalf("type = %q", v)
	}
	wantEsc := "esc\x00\a\b\t\n\v\f\r\x1b \"/\\ABC"
	if v, _ := doc.Root.Get("a: b").AsString(); v != wantEsc {
		t.Fatalf("escapes = %q, want %q", v, wantEsc)
	}
	if doc.Root.Get("empty_val").Kind != KindNull {
		t.Fatalf("expected null empty_val, got %#v", doc.Root.Get("empty_val"))
	}
	if items := doc.Root.Get("nested").AsItems(); len(items) != 3 || items[1].Value != "it's" {
		t.Fatalf("unexpected nested flow seq: %#v", items)
	}
	if single := doc.Root.Get("type").AsItems(); len(single) != 1 {
		t.Fatalf("AsItems on scalar should wrap as 1 item")
	}

	// 2. Indented plain scalar, nested inline sequences, block scalar in sequence, keep chomping, explicit indent, quoted keys.
	rich := []byte("---\n" +
		"'quoted: key': value\n" +
		"\"dq: key\":\n" +
		"  multi line\n" +
		"  indented plain\n" +
		"matrix:\n" +
		"  - - a\n" +
		"    - b\n" +
		"  - |+\n" +
		"    kept\n" +
		"\n" +
		"  - \n" +
		"  - \"quoted item\"\n" +
		"explicit_indent: |2-\n" +
		"    two extra spaces\n" +
		"folded_more: >\n" +
		"  para1\n" +
		"    indented\n" +
		"\n" +
		"  para2\n" +
		"bool_val: true\n" +
		"---\n")
	doc2, err := Parse(rich)
	if err != nil {
		t.Fatalf("rich YAML parse failed: %v", err)
	}
	r := doc2.Root
	if v, _ := r.Get("quoted: key").AsString(); v != "value" {
		t.Fatalf("quoted: key = %q", v)
	}
	if v, _ := r.Get("dq: key").AsString(); v != "multi line indented plain" {
		t.Fatalf("indented plain = %q", v)
	}
	mat := r.Get("matrix")
	if mat == nil || len(mat.Items) != 4 {
		t.Fatalf("matrix len = %d", len(mat.Items))
	}
	if mat.Items[0].Kind != KindSequence || len(mat.Items[0].Items) != 2 {
		t.Fatalf("nested inline seq = %#v", mat.Items[0])
	}
	if mat.Items[1].Value != "kept\n\n" {
		t.Fatalf("keep chomp = %q", mat.Items[1].Value)
	}
	if mat.Items[2].Kind != KindNull {
		t.Fatalf("expected null seq item, got %#v", mat.Items[2])
	}
	if mat.Items[3].Value != "quoted item" {
		t.Fatalf("quoted seq item = %q", mat.Items[3].Value)
	}
	if r.Get("explicit_indent").Value != "  two extra spaces" {
		t.Fatalf("explicit_indent = %q", r.Get("explicit_indent").Value)
	}
	if r.Get("folded_more").Value != "para1\n  indented\n\npara2\n" {
		t.Fatalf("folded_more = %q", r.Get("folded_more").Value)
	}
	if got := r.Get("bool_val").TypeName(); got != "boolean" {
		t.Fatalf("TypeName(true) = %q", got)
	}
}

func TestParseErrorMessagesAndEdgeErrors(t *testing.T) {
	badInputs := []struct {
		name string
		src  string
		code string
	}{
		{"directive", "---\n%YAML 1.2\ntype: A\n---\n", CodeUnsupportedYAML},
		{"doc-end", "---\ntype: A\n...\n---\n", CodeSyntaxError},
		{"complex-key", "---\n? key\n---\n", CodeUnsupportedYAML},
		{"bad-escape", "---\na: \"\\z\"\n---\n", CodeSyntaxError},
		{"truncated-hex", "---\na: \"\\u00\"\n---\n", CodeSyntaxError},
		{"unterminated-dq", "---\na: \"unterminated\n---\n", CodeSyntaxError},
		{"unterminated-sq", "---\na: 'unterminated\n---\n", CodeSyntaxError},
		{"trailing-after-quoted", "---\na: \"ok\" extra\n---\n", CodeSyntaxError},
		{"unterminated-flow-seq", "---\na: [1, 2\n---\n", CodeSyntaxError},
		{"unterminated-flow-map", "---\na: {k: 1\n---\n", CodeSyntaxError},
		{"trailing-after-flow", "---\na: [1] extra\n---\n", CodeSyntaxError},
		{"flow-merge-key", "---\na: {<<: 1}\n---\n", CodeUnsupportedYAML},
		{"bad-block-header", "---\na: |+-\n  x\n---\n", CodeSyntaxError},
		{"bad-block-indent-dup", "---\na: |23\n  x\n---\n", CodeSyntaxError},
		{"bad-block-header-char", "---\na: |foo\n  x\n---\n", CodeSyntaxError},
		{"scalar-root", "---\njust a string\n---\n", CodeNotMapping},
		{"flow-seq-root", "---\n[1, 2]\n---\n", CodeNotMapping},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.src))
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			var pe *ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("expected *ParseError, got %T", err)
			}
			if pe.Code != tc.code {
				t.Fatalf("code = %q, want %q (err=%s)", pe.Code, tc.code, pe.Error())
			}
			if pe.Error() == "" {
				t.Fatal("empty error string")
			}
		})
	}
}

func TestParseComprehensiveCoverageEdges(t *testing.T) {
	// Empty input, single-line no-newline, closing --- at EOF without trailing newline.
	if doc, err := Parse(nil); err != nil || doc.HasFrontmatter {
		t.Fatalf("Parse(nil) = %+v, %v", doc, err)
	}
	if doc, err := Parse([]byte("plain line without newline")); err != nil || doc.HasFrontmatter {
		t.Fatalf("Parse(single line) = %+v, %v", doc, err)
	}
	if doc, err := Parse([]byte("---\na: 1\n---")); err != nil || !doc.HasFrontmatter || doc.BodyStart != 12 {
		t.Fatalf("Parse(no trailing nl) = %+v, %v", doc, err)
	}

	// Nil / helper edge cases.
	var nilNode *Node
	if _, ok := nilNode.Lookup("a"); ok {
		t.Fatal("nil.Lookup should be false")
	}
	if nilNode.Get("a") != nil {
		t.Fatal("nil.Get should be nil")
	}
	if _, ok := nilNode.ScalarText(); ok {
		t.Fatal("nil.ScalarText should be false")
	}
	if nilNode.AsItems() != nil {
		t.Fatal("nil.AsItems should be nil")
	}
	if _, _, ok := nilNode.LookupPath(""); ok {
		t.Fatal("LookupPath empty should be false")
	}
	if got := (&Node{Kind: KindScalar, ScalarKind: ScalarNull}).TypeName(); got != "null" {
		t.Fatalf("ScalarNull TypeName = %q", got)
	}
	if got := (&Node{Kind: Kind(99)}).TypeName(); got != "unknown" {
		t.Fatalf("unknown Kind TypeName = %q", got)
	}
	if got := (&ParseError{Code: CodeSyntaxError, Message: "oops"}).Error(); got != "oops (okf/invalid-frontmatter)" {
		t.Fatalf("ParseError without line = %q", got)
	}

	// Oversized frontmatter (>2 MiB).
	big := make([]byte, maxFrontmatterBytes+64)
	copy(big, "---\na: ")
	for i := 7; i < len(big)-5; i++ {
		big[i] = 'x'
	}
	copy(big[len(big)-5:], "\n---\n")
	if _, err := Parse(big); err == nil {
		t.Fatal("expected error for oversized frontmatter")
	}

	// Valid edge constructs: nested flow/quoted under key, block scalar comments & keep empty,
	// literal blank line with extra spaces, single-quoted flow map keys, inline flow comments,
	// plain scalar trailing comments, negative inf, signs, malformed float falling back to string,
	// key followed by less-indented sibling, trailing null key at EOF, comments-only lines.
	src := []byte("---\n" +
		"# leading comment\n" +
		"empty_at_sibling:\n" +
		"nested_flow:\n" +
		"  [1, 2]\n" +
		"nested_quoted:\n" +
		"  \"quoted under key\"\n" +
		"indented_plain:\n" +
		"  first line # trailing comment\n" +
		"\n" +
		"trailing_comment: hello # comment here\n" +
		"block_comment: |- # strip comment\n" +
		"  line1\n" +
		"    \n" +
		"  line2\n" +
		"empty_keep: |+\n" +
		"\n" +
		"\n" +
		"neg_inf: -.inf\n" +
		"plus_str: +\n" +
		"semver: 1.2.3\n" +
		"flow_extras: { 'sqk': 'sqv', a: [ x # c\n, y ] }\n" +
		"nested_map:\n" +
		"  inner: 1\n" +
		"  null_inner:\n" +
		"seq_with_flow_and_block:\n" +
		"  - [a, b]\n" +
		"  - { k: v }\n" +
		"  - plain item\n" +
		"  - k1: 1\n" +
		"    k2: 2\n" +
		"eof_null:\n" +
		"---\n")
	doc, err := Parse(src)
	if err != nil {
		t.Fatalf("valid edge YAML failed: %v", err)
	}
	r := doc.Root
	if _, _, ok := r.LookupPath("nested_quoted.sub"); ok {
		t.Fatal("LookupPath through scalar should return false")
	}
	if v, _ := r.Get("trailing_comment").AsString(); v != "hello" {
		t.Fatalf("trailing_comment = %q", v)
	}
	if v, _ := r.Get("block_comment").AsString(); v != "line1\n  \nline2" {
		t.Fatalf("block_comment = %q", v)
	}
	if v, _ := r.Get("empty_keep").AsString(); v != "\n\n" {
		t.Fatalf("empty_keep = %q", v)
	}
	if !math.IsInf(r.Get("neg_inf").FloatVal, -1) {
		t.Fatalf("expected -Inf, got %v", r.Get("neg_inf").FloatVal)
	}
	if v, _ := r.Get("plus_str").AsString(); v != "+" {
		t.Fatalf("plus_str = %q", v)
	}
	if v, _ := r.Get("semver").AsString(); v != "1.2.3" {
		t.Fatalf("semver = %q", v)
	}
	if r.Get("eof_null").Kind != KindNull {
		t.Fatalf("eof_null = %#v", r.Get("eof_null"))
	}

	// Comprehensive error paths across block, flow, quoted, and depth limits.
	deepBlock := "---\n"
	for i := 0; i < 70; i++ {
		deepBlock += strings.Repeat(" ", i*2) + "k:\n"
	}
	deepBlock += "---\n"

	deepSeq := "---\na:\n"
	for i := 0; i < 70; i++ {
		deepSeq += strings.Repeat(" ", (i+1)*2) + "-\n"
	}
	deepSeq += "---\n"

	deepFlowSeq := "---\na: " + strings.Repeat("[", 70) + strings.Repeat("]", 70) + "\n---\n"
	deepFlowMap := "---\na: " + strings.Repeat("{k: ", 70) + "1" + strings.Repeat("}", 70) + "\n---\n"

	errCases := []struct {
		name string
		src  string
	}{
		{"deep-block-map", deepBlock},
		{"deep-block-seq", deepSeq},
		{"deep-flow-seq", deepFlowSeq},
		{"deep-flow-map", deepFlowMap},
		{"trailing-after-root-flow", "---\n{ a: 1 }\nextra: 2\n---\n"},
		{"root-flow-error", "---\n{ a: [ }\n---\n"},
		{"root-extra-after-block", "---\n  a: 1\nb: 2\n---\n"},
		{"block-map-over-indent", "---\na: 1\n  b: 2\n---\n"},
		{"block-map-no-colon", "---\na: 1\nnot a key\n---\n"},
		{"block-map-seq-break", "---\na:\n  b: 1\n  - item\n---\n"},
		{"block-map-unsupported-child", "---\na: 1\n&anc b: 2\n---\n"},
		{"block-seq-over-indent", "---\na:\n  - 1\n    - 2\n---\n"},
		{"block-seq-tab-after-dash", "---\na:\n  -\t1\n---\n"},
		{"block-seq-unsupported", "---\na:\n  - *alias\n---\n"},
		{"compact-map-over-indent", "---\na:\n  - k: 1\n      bad: 2\n---\n"},
		{"compact-map-unsupported", "---\na:\n  - k: 1\n    !tag v: 2\n---\n"},
		{"block-scalar-leading-blank-too-deep", "---\na: |\n      \n  hi\n---\n"},
		{"block-scalar-trailing-junk", "---\na: | junk\n  hi\n---\n"},
		{"flow-alias-val", "---\na: [*x]\n---\n"},
		{"flow-tag-val", "---\na: [!t x]\n---\n"},
		{"flow-empty-val", "---\na: [,]\n---\n"},
		{"flow-seq-missing-comma", "---\na: [\"1\" \"2\"]\n---\n"},
		{"flow-seq-eof", "---\na: [\n---\n"},
		{"flow-map-anchor-key", "---\na: {&x k: 1}\n---\n"},
		{"flow-map-alias-key", "---\na: {*x: 1}\n---\n"},
		{"flow-map-tag-key", "---\na: {!t k: 1}\n---\n"},
		{"flow-map-missing-colon", "---\na: {k 1}\n---\n"},
		{"flow-map-eof-after-key", "---\na: {k\n---\n"},
		{"flow-map-eof-after-colon", "---\na: {k:\n---\n"},
		{"flow-map-missing-comma", "---\na: {k: 1 m: 2}\n---\n"},
		{"flow-map-bad-sq", "---\na: {'unterm: 1}\n---\n"},
		{"flow-map-bad-dq", "---\na: {\"unterm: 1}\n---\n"},
		{"flow-val-eof", "---\na: [1,\n---\n"},
		{"bad-dq-key", "---\n\"unterm: 1\n---\n"},
		{"bad-sq-key", "---\n'unterm: 1\n---\n"},
		{"dq-key-no-colon", "---\n\"key\" val\n---\n"},
		{"sq-key-no-colon", "---\n'key' val\n---\n"},
		{"empty-key-colon", "---\n: val\n---\n"},
		{"key-with-comment", "---\na # c: val\n---\n"},
		{"dq-trailing-backslash", "---\na: \"abc\\\n---\n"},
		{"bad-hex-escape", "---\na: \"\\xZZ\"\n---\n"},
		{"bad-unicode-surrogate", "---\na: \"\\uD800\"\n---\n"},
		{"nested-tab-indent", "---\na:\n\tb: 1\n---\n"},
		{"nested-unsupported", "---\na:\n  &x b: 1\n---\n"},
		{"indented-plain-tab", "---\na:\n  line1\n\tline2\n---\n"},
		{"seq-item-bad-block", "---\na:\n  - |+-\n    x\n---\n"},
		{"seq-item-bad-flow", "---\na:\n  - [1\n---\n"},
		{"seq-item-bad-quoted", "---\na:\n  - \"bad\n---\n"},
		{"seq-item-bad-nested-seq", "---\na:\n  - - \"bad\n---\n"},
		{"seq-item-bad-compact", "---\na:\n  - k: \"bad\n---\n"},
		{"seq-item-bad-empty-child", "---\na:\n  -\n    &bad x: 1\n---\n"},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.src)); err == nil {
				t.Fatalf("expected parse error for %s", tc.name)
			}
		})
	}
}

func TestParseFoldedLeadingBlankAndSignedHexOctalStrings(t *testing.T) {
	src := []byte("---\n" +
		"lead_one: >\n" +
		"\n" +
		"  hello\n" +
		"lead_two: >\n" +
		"\n" +
		"\n" +
		"  hello\n" +
		"norm_to_indented: >\n" +
		"  para\n" +
		"\n" +
		"    indented\n" +
		"signed_hex: 0x-1\n" +
		"plus_hex: 0x+1\n" +
		"signed_oct: 0o-5\n" +
		"plus_oct: 0o+7\n" +
		"---\n")

	doc, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	r := doc.Root

	if got := r.Get("lead_one").Value; got != "\nhello\n" {
		t.Fatalf("lead_one = %q, want %q", got, "\nhello\n")
	}
	if got := r.Get("lead_two").Value; got != "\n\nhello\n" {
		t.Fatalf("lead_two = %q, want %q", got, "\n\nhello\n")
	}
	if got := r.Get("norm_to_indented").Value; got != "para\n\n  indented\n" {
		t.Fatalf("norm_to_indented = %q, want %q", got, "para\n\n  indented\n")
	}

	for _, key := range []string{"signed_hex", "plus_hex", "signed_oct", "plus_oct"} {
		n := r.Get(key)
		if n == nil || n.ScalarKind != ScalarString {
			t.Fatalf("%s must stay ScalarString, got %#v", key, n)
		}
	}
}
