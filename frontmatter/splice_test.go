package frontmatter

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestNodeToAnyAndToMap(t *testing.T) {
	src := []byte(`---
type: "Metric"
count: 42
ratio: 0.75
active: true
empty_val: null
tags:
  - billing
  - "0.3"
empty_list: []
empty_map: {}
generated:
  by: "agent:carlos"
  at: "2026-12-14T00:00:00Z"
---
Body.
`)
	doc, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	m := doc.Root.ToMap()
	if m == nil {
		t.Fatal("ToMap returned nil")
	}
	if m["type"] != "Metric" {
		t.Fatalf("type = %#v, want Metric", m["type"])
	}
	if m["count"] != int64(42) {
		t.Fatalf("count = %#v, want int64(42)", m["count"])
	}
	if m["ratio"] != float64(0.75) {
		t.Fatalf("ratio = %#v, want 0.75", m["ratio"])
	}
	if m["active"] != true {
		t.Fatalf("active = %#v, want true", m["active"])
	}
	if m["empty_val"] != nil {
		t.Fatalf("empty_val = %#v, want nil", m["empty_val"])
	}
	tags, ok := m["tags"].([]any)
	if !ok || len(tags) != 2 || tags[0] != "billing" || tags[1] != "0.3" {
		t.Fatalf("tags = %#v, want [billing 0.3]", m["tags"])
	}
	emptyList, ok := m["empty_list"].([]any)
	if !ok || emptyList == nil || len(emptyList) != 0 {
		t.Fatalf("empty_list = %#v, want non-nil empty []any", m["empty_list"])
	}
	emptyMap, ok := m["empty_map"].(map[string]any)
	if !ok || emptyMap == nil || len(emptyMap) != 0 {
		t.Fatalf("empty_map = %#v, want non-nil empty map", m["empty_map"])
	}
	gen, ok := m["generated"].(map[string]any)
	if !ok || gen["by"] != "agent:carlos" || gen["at"] != "2026-12-14T00:00:00Z" {
		t.Fatalf("generated = %#v", m["generated"])
	}

	// Verify JSON marshaling works cleanly (including empty_list as [] and empty_map as {}).
	jb, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal(ToMap) failed: %v", err)
	}
	if !strings.Contains(string(jb), `"empty_list":[]`) || !strings.Contains(string(jb), `"empty_map":{}`) {
		t.Fatalf("unexpected JSON output: %s", jb)
	}

	// Non-mapping nodes return nil from ToMap and typed values from ToAny.
	var nilNode *Node
	if nilNode.ToAny() != nil || nilNode.ToMap() != nil {
		t.Fatal("nil node ToAny/ToMap must be nil")
	}
	if doc.Root.Get("type").ToMap() != nil {
		t.Fatal("scalar ToMap must return nil")
	}
}

func TestQuoteStringRoundTrip(t *testing.T) {
	cases := []string{
		"",
		"0.3",
		"true",
		"false",
		"null",
		"~",
		"yes",
		"no",
		"12345",
		"Customer Orders: Core #1",
		"line1\nline2\r\n\ttab",
		`quotes "and" \backslashes\`,
		"control\x00\x07\x08\x0b\x0c\x1b\x01\x7f",
		"unicode \u0085 \u2028 \u2029 cafe\u0301",
	}
	for _, want := range cases {
		src := []byte("---\nval: " + QuoteString(want) + "\n---\n")
		doc, err := Parse(src)
		if err != nil {
			t.Fatalf("Parse failed for %q (encoded %s): %v", want, QuoteString(want), err)
		}
		got, ok := doc.Root.Get("val").AsString()
		if !ok || got != want {
			t.Fatalf("round-trip mismatch for %q: got (%q, ok=%v) from %s", want, got, ok, src)
		}
	}
}

func TestFormatHeader(t *testing.T) {
	hdr, err := FormatHeader([]HeaderField{
		{Key: "okf_version", Value: "0.3"},
		{Key: "type", Value: "Note"},
		{Key: "title", Value: "Orders: SLA & Alerts"},
		{Key: "tags", Value: []string{"ops", "0.3"}},
		{Key: "empty_tags", Value: []string{}},
		{Key: "priority", Value: 2},
		{Key: "weight", Value: 1.5},
		{Key: "draft", Value: false},
		{Key: "empty_val", Value: nil},
		{Key: "generated", Value: []HeaderField{
			{Key: "by", Value: "agent:carlos"},
			{Key: "at", Value: "2026-12-14T12:00:00Z"},
		}},
		{Key: "x-meta", Value: map[string]any{
			"b": "two",
			"a": int64(1),
			"c": []any{"x", true, math.Inf(1)},
		}},
	})
	if err != nil {
		t.Fatalf("FormatHeader failed: %v", err)
	}

	doc, err := Parse(hdr)
	if err != nil {
		t.Fatalf("Parse(FormatHeader) failed: %v\n%s", err, hdr)
	}
	if v, ok := doc.Root.Get("okf_version").AsString(); !ok || v != "0.3" {
		t.Fatalf("okf_version = (%q, %v), want (0.3, true)", v, ok)
	}
	if v, ok := doc.Root.Get("title").AsString(); !ok || v != "Orders: SLA & Alerts" {
		t.Fatalf("title = (%q, %v)", v, ok)
	}
	if v, _, ok := doc.Root.LookupPath("generated.by"); !ok || v.Value != "agent:carlos" {
		t.Fatalf("generated.by = %#v", v)
	}
	// Verify deterministic ordering: okf_version before type before title.
	if len(doc.Root.Entries) < 3 || doc.Root.Entries[0].Key != "okf_version" || doc.Root.Entries[1].Key != "type" || doc.Root.Entries[2].Key != "title" {
		t.Fatalf("unexpected field order: %#v", doc.Root.Entries)
	}
	// Verify map keys sorted deterministically ("a" before "b" before "c").
	xMeta := doc.Root.Get("x-meta")
	if xMeta == nil || len(xMeta.Entries) != 3 || xMeta.Entries[0].Key != "a" || xMeta.Entries[1].Key != "b" || xMeta.Entries[2].Key != "c" {
		t.Fatalf("expected sorted map keys in x-meta, got %#v", xMeta)
	}

	// Reject duplicate keys, empty keys, and unsupported value types.
	if _, err := FormatHeader([]HeaderField{{Key: "type", Value: "A"}, {Key: "type", Value: "B"}}); err == nil {
		t.Fatal("expected error for duplicate keys")
	}
	if _, err := FormatHeader([]HeaderField{{Key: "", Value: "A"}}); err == nil {
		t.Fatal("expected error for empty key")
	}
	if _, err := FormatHeader([]HeaderField{{Key: "bad", Value: struct{}{}}}); err == nil {
		t.Fatal("expected error for unsupported value type")
	}
}

func TestSpliceScalarPreservesCommentsUnknownKeysAndBody(t *testing.T) {
	orig := []byte(`---
# Header comment
type: Note
title: Old Title # keep inline comment
status: stable
x-custom:
  keep_me: 42
generated:
  by: "agent:carlos"
  at: "2026-01-01T00:00:00Z" # old ts
---

# Body Heading

Body text stays untouched byte-for-byte.
`)
	origCopy := append([]byte(nil), orig...)

	out, err := SpliceScalar(orig, "title", "New: Title")
	if err != nil {
		t.Fatalf("SpliceScalar title failed: %v", err)
	}
	if !bytes.Equal(orig, origCopy) {
		t.Fatal("SpliceScalar mutated caller src slice")
	}
	out, err = SpliceScalar(out, "generated.at", "2026-12-14T15:00:00Z")
	if err != nil {
		t.Fatalf("SpliceScalar generated.at failed: %v", err)
	}

	got := string(out)
	for _, wantSub := range []string{
		"# Header comment",
		`title: "New: Title" # keep inline comment`,
		"x-custom:\n  keep_me: 42",
		`at: "2026-12-14T15:00:00Z" # old ts`,
		"# Body Heading\n\nBody text stays untouched byte-for-byte.\n",
	} {
		if !strings.Contains(got, wantSub) {
			t.Fatalf("spliced output missing %q:\n%s", wantSub, got)
		}
	}

	doc, err := Parse(out)
	if err != nil {
		t.Fatalf("Parse spliced output failed: %v", err)
	}
	if v, ok := doc.Root.Get("title").AsString(); !ok || v != "New: Title" {
		t.Fatalf("parsed title = (%q, %v)", v, ok)
	}
	if n, _, ok := doc.Root.LookupPath("generated.at"); !ok || n.Value != "2026-12-14T15:00:00Z" {
		t.Fatalf("parsed generated.at = (%#v, %v)", n, ok)
	}
}

func TestSpliceScalarFlowMappings(t *testing.T) {
	src := []byte("---\ntype: \"Note\"\ngenerated: { by: \"agent:carlos\", at: \"2026-01-01T00:00:00Z\" }\n---\nBody\n")

	// Replace existing key inside flow mapping.
	out, err := SpliceScalar(src, "generated.at", "2026-12-14T16:00:00Z")
	if err != nil {
		t.Fatalf("SpliceScalar flow replace failed: %v", err)
	}
	want := "---\ntype: \"Note\"\ngenerated: { by: \"agent:carlos\", at: \"2026-12-14T16:00:00Z\" }\n---\nBody\n"
	if string(out) != want {
		t.Fatalf("flow replace mismatch:\ngot:  %q\nwant: %q", string(out), want)
	}

	// Insert missing key into existing flow mapping.
	srcNoAt := []byte("---\ntype: \"Note\"\ngenerated: { by: \"agent:carlos\" }\n---\nBody\n")
	out2, err := SpliceScalar(srcNoAt, "generated.at", "2026-12-14T16:00:00Z")
	if err != nil {
		t.Fatalf("SpliceScalar flow insert failed: %v", err)
	}
	if string(out2) != want {
		t.Fatalf("flow insert mismatch:\ngot:  %q\nwant: %q", string(out2), want)
	}

	// Insert into empty flow mapping {}.
	srcEmptyFlow := []byte("---\ntype: \"Note\"\ngenerated: {}\n---\n")
	out3, err := SpliceScalar(srcEmptyFlow, "generated.by", "agent:carlos")
	if err != nil {
		t.Fatalf("SpliceScalar empty flow insert failed: %v", err)
	}
	doc, err := Parse(out3)
	if err != nil {
		t.Fatalf("Parse empty flow result failed: %v\n%s", err, out3)
	}
	if n, _, ok := doc.Root.LookupPath("generated.by"); !ok || n.Value != "agent:carlos" {
		t.Fatalf("generated.by = %#v", n)
	}
}

func TestSpliceScalarInsertAndMultilineReplacement(t *testing.T) {
	// 1. Replace block scalar & insert new top-level and nested paths.
	src := []byte("---\ntype: Note\ndescription: |\n  Old line 1\n  Old line 2\n# after desc\nempty_map:\nstatus:\n---\nBody\n")
	out, err := SpliceScalar(src, "description", "Single line summary")
	if err != nil {
		t.Fatalf("replace block scalar failed: %v", err)
	}
	out, err = SpliceScalar(out, "status", "stable")
	if err != nil {
		t.Fatalf("replace empty block value failed: %v", err)
	}
	out, err = SpliceScalar(out, "empty_map.child", "ok")
	if err != nil {
		t.Fatalf("insert under empty block key failed: %v", err)
	}
	out, err = SpliceScalar(out, "generated.at", "2026-12-14T18:00:00Z")
	if err != nil {
		t.Fatalf("insert new nested path failed: %v", err)
	}
	if !strings.Contains(string(out), "# after desc") {
		t.Fatalf("lost comment after block scalar:\n%s", out)
	}
	doc, err := Parse(out)
	if err != nil {
		t.Fatalf("Parse failed: %v\n%s", err, out)
	}
	if v, _ := doc.Root.Get("description").AsString(); v != "Single line summary" {
		t.Fatalf("description = %q", v)
	}
	if v, _ := doc.Root.Get("status").AsString(); v != "stable" {
		t.Fatalf("status = %q", v)
	}
	if n, _, ok := doc.Root.LookupPath("empty_map.child"); !ok || n.Value != "ok" {
		t.Fatalf("empty_map.child = %#v", n)
	}
	if n, _, ok := doc.Root.LookupPath("generated.at"); !ok || n.Value != "2026-12-14T18:00:00Z" {
		t.Fatalf("generated.at = %#v", n)
	}

	// 2. Empty frontmatter block & CRLF preservation.
	crlf := []byte("---\r\n---\r\nBody\r\n")
	outCRLF, err := SpliceScalar(crlf, "type", "Note")
	if err != nil {
		t.Fatalf("SpliceScalar CRLF failed: %v", err)
	}
	if string(outCRLF) != "---\r\ntype: \"Note\"\r\n---\r\nBody\r\n" {
		t.Fatalf("CRLF output mismatch: %q", string(outCRLF))
	}

	// 3. Insert into existing nested block mapping.
	nestedBlock := []byte("---\ntype: Note\ngenerated:\n  by: \"agent:carlos\"\nstatus: stable\n---\n")
	outNested, err := SpliceScalar(nestedBlock, "generated.at", "2026-12-14T19:00:00Z")
	if err != nil {
		t.Fatalf("insert into nested block mapping failed: %v", err)
	}
	doc2, err := Parse(outNested)
	if err != nil {
		t.Fatalf("Parse nested block result failed: %v\n%s", err, outNested)
	}
	if n, _, ok := doc2.Root.LookupPath("generated.at"); !ok || n.Value != "2026-12-14T19:00:00Z" {
		t.Fatalf("generated.at = %#v", n)
	}
	if v, _ := doc2.Root.Get("status").AsString(); v != "stable" {
		t.Fatalf("status lost: %q", v)
	}
}

func TestSpliceScalarErrors(t *testing.T) {
	// Missing frontmatter.
	_, err := SpliceScalar([]byte("# No frontmatter\n"), "title", "X")
	if !errors.Is(err, ErrNoFrontmatter) {
		t.Fatalf("expected ErrNoFrontmatter, got %v", err)
	}

	// Invalid frontmatter returns *ParseError.
	_, err = SpliceScalar([]byte("---\ntype: A\ntype: B\n---\n"), "title", "X")
	var pe *ParseError
	if !errors.As(err, &pe) || pe.Code != CodeDuplicateKey {
		t.Fatalf("expected duplicate-key ParseError, got %v", err)
	}

	// Empty or malformed dotPath.
	valid := []byte("---\ntype: Note\n---\n")
	for _, badPath := range []string{"", ".a", "a.", "a..b"} {
		if _, err := SpliceScalar(valid, badPath, "X"); err == nil {
			t.Fatalf("expected error for bad dotPath %q", badPath)
		}
	}

	// Traversing through a non-mapping fails cleanly.
	if _, err := SpliceScalar(valid, "type.sub", "X"); err == nil {
		t.Fatal("expected error splicing through scalar parent")
	}
}

func TestSpliceScalarFlowTrailingCommaAndCompactValues(t *testing.T) {
	// 1. Trailing-comma flow mappings must not produce double commas.
	trailingCases := []struct {
		name string
		src  string
	}{
		{
			name: "trailing comma with space",
			src:  "---\ntype: \"Note\"\ngenerated: { by: \"agent:carlos\", }\n---\nBody\n",
		},
		{
			name: "trailing comma without space",
			src:  "---\ntype: \"Note\"\ngenerated: { by: \"agent:carlos\",}\n---\nBody\n",
		},
		{
			name: "multiline trailing comma with comment",
			src:  "---\ntype: \"Note\"\ngenerated: {\n  by: \"agent:carlos\", # trailing comma\n}\n---\nBody\n",
		},
		{
			name: "multiline comment containing comma without real trailing comma",
			src:  "---\ntype: \"Note\"\ngenerated: {\n  by: \"agent:carlos\" # note, not a separator\n}\n---\nBody\n",
		},
	}
	for _, tc := range trailingCases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := SpliceScalar([]byte(tc.src), "generated.at", "2026-12-14T16:00:00Z")
			if err != nil {
				t.Fatalf("SpliceScalar failed: %v", err)
			}
			if strings.Contains(string(out), ",,") {
				t.Fatalf("double comma in output:\n%s", out)
			}
			doc, err := Parse(out)
			if err != nil {
				t.Fatalf("Parse spliced output failed: %v\n%s", err, out)
			}
			if n, _, ok := doc.Root.LookupPath("generated.by"); !ok || n.Value != "agent:carlos" {
				t.Fatalf("generated.by = %#v", n)
			}
			if n, _, ok := doc.Root.LookupPath("generated.at"); !ok || n.Value != "2026-12-14T16:00:00Z" {
				t.Fatalf("generated.at = %#v", n)
			}
		})
	}

	// 2. Compact flow values with zero space after ':' (val.startByte == colonEndByte).
	compactCases := []string{
		"---\ngenerated: {by:[1]}\n---\n",
		"---\ngenerated: {by:{a: 1}}\n---\n",
		"---\ngenerated: {\"by\":\"old\"}\n---\n",
	}
	for _, src := range compactCases {
		out, err := SpliceScalar([]byte(src), "generated.by", "agent:carlos")
		if err != nil {
			t.Fatalf("SpliceScalar compact flow %q failed: %v", src, err)
		}
		doc, err := Parse(out)
		if err != nil {
			t.Fatalf("Parse compact flow output failed: %v\n%s", err, out)
		}
		if n, _, ok := doc.Root.LookupPath("generated.by"); !ok || n.Value != "agent:carlos" {
			t.Fatalf("generated.by = %#v from %s", n, out)
		}
	}
}

func TestSpliceScalarKeepChompBlockScalarPreservesTrailingBlanks(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantNote string
	}{
		{
			name:     "literal keep chomp",
			src:      "---\nmeta:\n  note: |+\n    hello\n\n\nother: 1\n---\nBody\n",
			wantNote: "hello\n\n\n",
		},
		{
			name:     "folded keep chomp",
			src:      "---\nmeta:\n  note: >+\n    hello\n    world\n\n\nother: 1\n---\nBody\n",
			wantNote: "hello world\n\n\n",
		},
		{
			name:     "empty literal keep chomp",
			src:      "---\nmeta:\n  note: |+\n\n\nother: 1\n---\nBody\n",
			wantNote: "\n\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := SpliceScalar([]byte(tc.src), "meta.extra", "ok")
			if err != nil {
				t.Fatalf("SpliceScalar failed: %v", err)
			}
			doc, err := Parse(out)
			if err != nil {
				t.Fatalf("Parse failed: %v\n%s", err, out)
			}
			noteNode, _, ok := doc.Root.LookupPath("meta.note")
			if !ok || noteNode.Value != tc.wantNote {
				t.Fatalf("meta.note truncated or altered: got %q, want %q\nfull output:\n%s", noteNode.Value, tc.wantNote, out)
			}
			extraNode, _, ok := doc.Root.LookupPath("meta.extra")
			if !ok || extraNode.Value != "ok" {
				t.Fatalf("meta.extra = %#v, want ok", extraNode)
			}
			otherNode := doc.Root.Get("other")
			if otherNode == nil || otherNode.IntVal != 1 {
				t.Fatalf("other = %#v, want 1", otherNode)
			}
		})
	}
}
