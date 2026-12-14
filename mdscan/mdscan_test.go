package mdscan

import (
	"errors"
	"strings"
	"testing"
)

func TestScanHeadingsAndSubsectionSlicing(t *testing.T) {
	src := []byte(`---
type: Reference
---
# API

API intro.

## Error Handling

Handle errors cleanly.

## Examples

API example block.

CLI Overview
============

CLI intro.

Examples
--------

CLI example block.
`)
	// Frontmatter ends after second "---\n".
	bodyStart := strings.Index(string(src), "# API")
	res := Scan(src, bodyStart, 4)

	if len(res.Headings) != 5 {
		t.Fatalf("got %d headings, want 5: %#v", len(res.Headings), res.Headings)
	}

	// Verify levels, slugs, and disambiguated section paths.
	want := []struct {
		level       int
		text        string
		slug        string
		sectionPath string
	}{
		{1, "API", "api", "api"},
		{2, "Error Handling", "error-handling", "api/error-handling"},
		{2, "Examples", "examples", "api/examples"},
		{1, "CLI Overview", "cli-overview", "cli-overview"},
		{2, "Examples", "examples-1", "cli-overview/examples"},
	}
	for i, w := range want {
		h := res.Headings[i]
		if h.Level != w.level || h.Text != w.text || h.Slug != w.slug || h.SectionPath != w.sectionPath {
			t.Errorf("heading[%d] = {L%d %q slug=%q path=%q}, want {L%d %q slug=%q path=%q}",
				i, h.Level, h.Text, h.Slug, h.SectionPath, w.level, w.text, w.slug, w.sectionPath)
		}
	}

	// Verify nested subsection slicing for "# API": must include Error Handling and Examples, stop before CLI Overview.
	apiSlice := string(src[res.Headings[0].StartByte:res.Headings[0].EndByte])
	if !strings.Contains(apiSlice, "## Error Handling") || !strings.Contains(apiSlice, "API example block.") {
		t.Fatalf("API slice missing subsections: %q", apiSlice)
	}
	if strings.Contains(apiSlice, "CLI Overview") {
		t.Fatalf("API slice bled into CLI Overview: %q", apiSlice)
	}

	// Verify Setext heading slicing includes the Setext title and underline.
	cliSlice := string(src[res.Headings[3].StartByte:res.Headings[3].EndByte])
	if !strings.HasPrefix(cliSlice, "CLI Overview\n============") || !strings.Contains(cliSlice, "CLI example block.") {
		t.Fatalf("unexpected CLI Setext slice: %q", cliSlice)
	}

	// ResolveHeading: unique slug and text.
	h, _, err := ResolveHeading(res.Headings, "#error-handling")
	if err != nil || h.Text != "Error Handling" {
		t.Fatalf("ResolveHeading(#error-handling) = %v, %v", h, err)
	}
	h, _, err = ResolveHeading(res.Headings, "Error Handling")
	if err != nil || h.Slug != "error-handling" {
		t.Fatalf("ResolveHeading(Error Handling) = %v, %v", h, err)
	}

	// Ambiguous heading: #examples must return ErrAmbiguousHeading with both candidates.
	_, cands, err := ResolveHeading(res.Headings, "#examples")
	if !errors.Is(err, ErrAmbiguousHeading) || len(cands) != 2 {
		t.Fatalf("expected ErrAmbiguousHeading with 2 candidates, got err=%v cands=%v", err, cands)
	}
	if cands[0].SectionPath != "api/examples" || cands[1].SectionPath != "cli-overview/examples" {
		t.Fatalf("unexpected candidates: %q, %q", cands[0].SectionPath, cands[1].SectionPath)
	}

	// Disambiguated path resolves cleanly.
	h, _, err = ResolveHeading(res.Headings, "#cli-overview/examples")
	if err != nil || h.SectionPath != "cli-overview/examples" {
		t.Fatalf("ResolveHeading(#cli-overview/examples) = %v, %v", h, err)
	}
	// Explicit GitHub dedup slug also resolves cleanly.
	h, _, err = ResolveHeading(res.Headings, "#examples-1")
	if err != nil || h.SectionPath != "cli-overview/examples" {
		t.Fatalf("ResolveHeading(#examples-1) = %v, %v", h, err)
	}
}

func TestScanSuppressionAndLinkTypes(t *testing.T) {
	src := []byte("# Real Heading\n\n" +
		"Inline link to [orders](tables/orders.md \"Orders\") and inline code `[fake](fake.md)` and ``[`fake2`](fake2.md)``.\n" +
		"Footnote claim.[^rev-policy] Wikilink [[not-a-link]] stays ignored.\n" +
		"Ref links: [full][ref-a], [ref-b][], and [ref-c].\n" +
		"<!-- [commented](comment.md) [^comment-fn] -->\n" +
		"<!--\n" +
		"# Commented Heading\n" +
		"[multiline-comment](ml.md)\n" +
		"-->\n\n" +
		"```sql\n" +
		"# Heading inside backtick fence\n" +
		"-- [fenced-link](fenced.md) [^fenced-fn]\n" +
		"```\n\n" +
		"~~~~markdown\n" +
		"```\n" +
		"[tilde-fenced](tilde.md)\n" +
		"~~~~\n\n" +
		"    [indented-code](indented.md)\n\n" +
		"| Column | Ref |\n" +
		"|--------|-----|\n" +
		"| `id`   | [customers](customers.md) |\n\n" +
		"[^rev-policy]: Policy doc with [extra](extra.md)\n" +
		"[REF-A]: /a.md\n" +
		"[ref-b]: <b path.md> \"B\"\n" +
		"[ref-c]: c.md\n")

	res := Scan(src, 0, 1)

	if len(res.Headings) != 1 || res.Headings[0].Text != "Real Heading" {
		t.Fatalf("expected only Real Heading, got %#v", res.Headings)
	}
	if len(res.CodeBlocks) != 2 {
		t.Fatalf("expected 2 fenced code blocks, got %d", len(res.CodeBlocks))
	}
	if res.CodeBlocks[0].Info != "sql" || res.CodeBlocks[1].Info != "markdown" {
		t.Fatalf("unexpected code block infos: %#v", res.CodeBlocks)
	}
	if len(res.Tables) != 1 || res.Tables[0].RowCount != 3 {
		t.Fatalf("expected 1 table with 3 rows, got %#v", res.Tables)
	}

	gotTargets := make(map[string]bool)
	for _, l := range res.Links {
		gotTargets[l.Target] = true
	}
	wantTargets := []string{"tables/orders.md", "customers.md", "extra.md", "/a.md", "b path.md", "c.md"}
	for _, w := range wantTargets {
		if !gotTargets[w] {
			t.Errorf("missing expected link target %q; got %#v", w, res.Links)
		}
	}
	forbidden := []string{"fake.md", "fake2.md", "comment.md", "ml.md", "fenced.md", "tilde.md", "indented.md", "not-a-link"}
	for _, f := range forbidden {
		if gotTargets[f] {
			t.Errorf("suppressed target %q leaked into links", f)
		}
	}

	if len(res.FootnoteRefs) != 1 || res.FootnoteRefs[0].Label != "rev-policy" {
		t.Fatalf("expected 1 footnote ref rev-policy, got %#v", res.FootnoteRefs)
	}
	if len(res.FootnoteDefs) != 1 || res.FootnoteDefs[0].Label != "rev-policy" {
		t.Fatalf("expected 1 footnote def rev-policy, got %#v", res.FootnoteDefs)
	}
}

func TestScanContainerFencesGitHubSlugsAndSeparateHTMLAnchors(t *testing.T) {
	src := []byte("# Fish &amp; Chips\n\n" +
		"## <kbd>Ctrl</kbd> menu\n\n" +
		"## _Note_ on `foo_bar`\n\n" +
		"<a id=\"notes\"></a>\n\n" +
		"# Notes\n\n" +
		"## Notes\n\n" +
		"- list item with fenced code:\n" +
		"    ```markdown\n" +
		"    [fake-in-list](nope1.md)\n" +
		"    ```\n\n" +
		"> blockquote with fenced code:\n" +
		"> ```markdown\n" +
		"> [fake-in-quote](nope2.md)\n" +
		"> ```\n\n" +
		"Multi-line [wrapped\n" +
		"link](real&#46;md) and `[wrapped\n" +
		"code](fake-wrap.md)` and [two-line][twoline].\n\n" +
		"[twoline]:\n" +
		"  two-line.md\n" +
		"[unused-ref]: never-used.md\n")

	res := Scan(src, 0, 1)

	// Verify GitHub slug parity (preserving --, stripping HTML tags & word-boundary _emphasis_, keeping `foo_bar`).
	wantSlugs := []string{"fish--chips", "ctrl-menu", "note-on-foo_bar", "notes", "notes-1"}
	if len(res.Headings) != len(wantSlugs) {
		t.Fatalf("got %d headings, want %d: %#v", len(res.Headings), len(wantSlugs), res.Headings)
	}
	for i, w := range wantSlugs {
		if res.Headings[i].Slug != w {
			t.Errorf("heading[%d] slug = %q, want %q (raw=%q)", i, res.Headings[i].Slug, w, res.Headings[i].RawText)
		}
	}

	// Verify manual HTML anchor is kept separate and did NOT bump # Notes to notes-1.
	if len(res.Anchors) != 1 || res.Anchors[0].Name != "notes" {
		t.Fatalf("expected 1 manual anchor 'notes', got %#v", res.Anchors)
	}
	if !res.HasFragment("notes") || !res.HasFragment("fish--chips") {
		t.Fatalf("HasFragment check failed")
	}

	// Verify list/blockquote code fences suppressed fake links and multi-line + 2-line ref links resolved.
	got := make(map[string]bool)
	for _, l := range res.Links {
		got[l.Target] = true
	}
	for _, want := range []string{"real.md", "two-line.md"} {
		if !got[want] {
			t.Errorf("missing expected link %q; got %#v", want, res.Links)
		}
	}
	for _, bad := range []string{"nope1.md", "nope2.md", "fake-wrap.md", "never-used.md"} {
		if got[bad] {
			t.Errorf("suppressed/unused target %q leaked into links", bad)
		}
	}
}

func TestScanEscapesEntitiesLinksHeadingsAndResolveEdgeCases(t *testing.T) {
	src := []byte("# See [Foo](foo.md) &amp; [Bar][bar-ref] &#x26; ` spaced ` ##\n\n" +
		"- ## List Heading\n" +
		"- ```go\n" +
		"  // [ignored](ignored.md)\n" +
		"  ```\n" +
		"1. Ordered item with [paren](wiki/Foo_(bar).md 'title') and [escaped](a\\)b.md (paren title))\n" +
		"2) Second item with [angle](<a b.md> \"dq title\") and [empty]()\n\n" +
		"> ## Quote Heading\n\n" +
		"***\n\n" +
		"<div>\n" +
		"<span name=\"legacy-id\"></span>\n" +
		"</div>\n\n" +
		"Entity &unknownentity; and hex [hex](a&#x2E;md).\n\n" +
		"[bar-ref]: bar.md 'bar title'\n")

	res := Scan(src, 0, 1)

	if len(res.Headings) != 3 {
		t.Fatalf("got %d headings, want 3: %#v", len(res.Headings), res.Headings)
	}
	if res.Headings[0].Slug != "see-foo--bar--spaced" {
		t.Errorf("heading[0] slug = %q", res.Headings[0].Slug)
	}
	if res.Headings[1].Text != "List Heading" || res.Headings[2].Text != "Quote Heading" {
		t.Errorf("container headings = %q, %q", res.Headings[1].Text, res.Headings[2].Text)
	}
	if !res.HasFragment("legacy-id") || res.HasFragment("") {
		t.Errorf("manual span name anchor failed: %#v", res.Anchors)
	}

	got := make(map[string]bool)
	for _, l := range res.Links {
		got[l.Target] = true
	}
	for _, want := range []string{"foo.md", "bar.md", "wiki/Foo_(bar).md", "a)b.md", "a b.md", "a.md"} {
		if !got[want] {
			t.Errorf("missing link %q; got %#v", want, res.Links)
		}
	}
	if got["ignored.md"] {
		t.Errorf("code block immediately after list marker leaked link")
	}

	// ResolveHeading edge cases: empty query, un-slugged hierarchical path, missing path.
	if _, _, err := ResolveHeading(res.Headings, " "); !errors.Is(err, ErrHeadingNotFound) {
		t.Fatalf("empty query should return ErrHeadingNotFound, got %v", err)
	}
	if h, _, err := ResolveHeading(res.Headings, "See Foo & Bar & spaced/List Heading"); err != nil || h.Text != "List Heading" {
		t.Fatalf("un-slugged path resolution failed: h=%+v err=%v", h, err)
	}
	if _, _, err := ResolveHeading(res.Headings, "no/such/path"); !errors.Is(err, ErrHeadingNotFound) {
		t.Fatalf("missing path should return ErrHeadingNotFound, got %v", err)
	}
}

func TestScanComprehensiveEdgeCases(t *testing.T) {
	// 1. Clamping bodyStart / bodyStartLine, CRLF, no trailing newline, empty headings.
	if r := Scan([]byte("no headings"), -5, 0); len(r.Headings) != 0 {
		t.Fatalf("expected 0 headings")
	}
	if r := Scan([]byte("hi"), 999, 1); len(r.Headings) != 0 {
		t.Fatalf("expected 0 headings on bodyStart > len")
	}
	if r := Scan([]byte("hello\r\n"), 0, 1); r.HasFragment("nope") {
		t.Fatalf("expected HasFragment false")
	}

	// 2. Container-ended code fence, multi-line HTML comment with trailing link,
	// inline comment opening across blank line, duplicate sibling headings under same parent,
	// all table-closing transitions, list-tab/empty/5-space gaps, escaped & malformed links/entities/refdefs.
	src := []byte("# Parent\r\n" +
		"## Same\r\n" +
		"## Same\r\n" +
		"# ###\r\n" +
		"# A \\* B `unclosed _open ![img](img.png) __emp\\_esc__ _mid_x\r\n\r\n" +
		"> ```go\r\n" +
		"> // [inside-quote-fence](q.md)\r\n" +
		"Outside quote [after-q](after-q.md) and \\[escaped\\] and `unclosed\r\n\r\n" +
		"<!-- multi\r\n" +
		"--> [after-comment](after-c.md)\r\n\r\n" +
		"Inline <!-- opens\r\n" +
		"\r\n" +
		"closes --> [after-inline-c](after-ic.md)\r\n\r\n" +
		"<!-- single line --> [after-single-c](after-sc.md)\r\n\r\n" +
		"Paragraph with inline <!-- same line --> [same-c](same-c.md)\r\n\r\n" +
		"| a | b |\r\n" +
		"> quote closes table\r\n\r\n" +
		"| a | b |\r\n" +
		"    indented code closes table\r\n\r\n" +
		"| a | b |\r\n" +
		"```\r\n" +
		"fence closes table\r\n" +
		"```\r\n\r\n" +
		"| a | b |\r\n" +
		"- list closes table\r\n\r\n" +
		"| a | b |\r\n" +
		"### Heading closes table\r\n\r\n" +
		"| a | b |\r\n" +
		"---\r\n\r\n" +
		"| a | b |\r\n" +
		"[^fn1]: footnote closes table\r\n\r\n" +
		"-\ttabbed list\r\n" +
		"- \r\n" +
		"-     five space gap\r\n" +
		"```bad`info\r\n" +
		"not a fence\r\n\r\n" +
		"<div><div disabled id=\"ok-id\" class=plain></div></div>\r\n" +
		"Bad entities: &; &123; &a!b; &#xGG; &#12a; &#; &#x;\r\n" +
		"Links: [esc\\]label](esc.md ) [`]` code](code-br.md \"t\\\"q\") [angle-esc](<a\\>b.md> (p\\)t)) [unclosed\r\n" +
		"[`unclosed-bt](x.md) [bad-angle](<unclosed) [deep](" + strings.Repeat("(", 35) + "x" + strings.Repeat(")", 35) + ") [unbal](a(b) [bad-title](a.md \"unterm) [bad-title2](a.md \"ok\" junk) [eof-open](\r\n\r\n" +
		"[esc\\]ref]: esc-ref.md (paren \\) title)\r\n" +
		"[bad[ref]: nope.md\r\n" +
		"[   ]: blank.md\r\n" +
		"[bad-angle-ref]: <unclosed\r\n" +
		"[bad-title-ref]: x.md badtitle\r\n" +
		"[bad-title-ref2]: x.md \"unclosed\r\n" +
		"[bad-2line]:\r\n" +
		"  <unclosed-2line\r\n" +
		"[esc\\]ref] [bad-fn][]\r\n" +
		"[^bad fn]: nope\r\n" +
		"[^no-colon]\r\n" +
		"| tail table | at eof |\r\n" +
		"~~~unterminated")

	res := Scan(src, 0, 1)

	// Verify duplicate sibling SectionPaths got disambiguated (`parent/same`, `parent/same-1`).
	if len(res.Headings) < 3 || res.Headings[1].SectionPath != "parent/same" || res.Headings[2].SectionPath != "parent/same-1" {
		t.Fatalf("unexpected sibling heading section paths: %#v", res.Headings)
	}
	if !res.HasFragment("ok-id") {
		t.Fatalf("expected manual ok-id anchor, got %#v", res.Anchors)
	}

	got := make(map[string]bool)
	for _, l := range res.Links {
		got[l.Target] = true
	}
	for _, want := range []string{"after-q.md", "after-c.md", "after-ic.md", "after-sc.md", "same-c.md", "esc.md", "code-br.md", "a>b.md", "esc-ref.md"} {
		if !got[want] {
			t.Errorf("missing expected link %q; got %#v", want, res.Links)
		}
	}
	if got["q.md"] {
		t.Errorf("quote-fenced link q.md should be suppressed")
	}

	// Table at EOF (separate short scan) + table closed by paragraph + tab indent + heading entities/emphasis + 2-line escaped ref.
	extra := []byte("# *Bold* &123; &#xGG; &#12a; &a!b; &; &amp; &#65;\n\n" +
		"\tindented tab code\n\n" +
		"| a | b |\n" +
		"paragraph closes table\n\n" +
		"<!-- comment -->\n" +
		"<div data=\"x\" id=\"after-attr\"></div>\n\n" +
		"[esc\\]2line]:\n" +
		"  two-esc.md\n\n" +
		"Use [esc\\]2line].\n" +
		"| tail | eof |")
	rTail := Scan(extra, 0, 1)
	if len(rTail.Tables) != 2 || !rTail.HasFragment("after-attr") {
		t.Fatalf("unexpected extra scan: tables=%d anchors=%#v", len(rTail.Tables), rTail.Anchors)
	}
	foundTwoEsc := false
	for _, l := range rTail.Links {
		if l.Target == "two-esc.md" {
			foundTwoEsc = true
		}
	}
	if !foundTwoEsc {
		t.Fatalf("missing two-esc.md in %#v", rTail.Links)
	}
	// Duplicate headings with identical SectionPath (synthetic) -> ResolveHeading ambiguity on `/` and slug.
	dupHeadings := []Heading{
		{Text: "Same", BaseSlug: "same", Slug: "same", SectionPath: "p/same"},
		{Text: "Same", BaseSlug: "same", Slug: "same", SectionPath: "p/same"},
	}
	if _, _, err := ResolveHeading(dupHeadings, "p/same"); !errors.Is(err, ErrAmbiguousHeading) {
		t.Fatalf("expected ErrAmbiguousHeading on duplicate section path, got %v", err)
	}
	dupNorm := []Heading{
		{Text: "A B", BaseSlug: "a-b", Slug: "a-b", SectionPath: "p/a-b"},
		{Text: "A B", BaseSlug: "a-b", Slug: "a-b", SectionPath: "p/a-b"},
	}
	if _, _, err := ResolveHeading(dupNorm, "P/A B"); !errors.Is(err, ErrAmbiguousHeading) {
		t.Fatalf("expected ErrAmbiguousHeading on duplicate normalized path, got %v", err)
	}
	dupSlug := []Heading{
		{Text: "X", BaseSlug: "other", Slug: "dup-1", SectionPath: "p/x"},
		{Text: "Y", BaseSlug: "other2", Slug: "dup-1", SectionPath: "p/y"},
	}
	if _, _, err := ResolveHeading(dupSlug, "dup-1"); !errors.Is(err, ErrAmbiguousHeading) {
		t.Fatalf("expected ErrAmbiguousHeading on duplicate slug, got %v", err)
	}
}

func TestScanSlashHeadingsWikilinksNestedBracketsAutolinksAndSlugCollisions(t *testing.T) {
	src := []byte("# Intro\n\n" +
		"## Examples\n\n" +
		"## Examples-1\n\n" +
		"## Examples\n\n" +
		"## CI/CD\n\n" +
		"## GET /orders\n\n" +
		"# See <https://example.com/head>\n\n" +
		"Wikilink [[ignored-wiki]] stays ignored, while [[badge]](https://example.com/badge) and [[ref-badge]][bref] resolve.\n" +
		"Bracketed prose [see [orders](orders.md)] and [note: [ref-inner]] and [[1](a.md)] with arr[x[0]] and [2](b.md).\n" +
		"Autolink <https://example.com/auto> and prose x <a and [not-html](z.md) > 0.\n" +
		"<a title=\"1 > 2\" id=\"quoted-gt\"></a>\n\n" +
		"| a | b |\n" +
		"<!-- closes table -->\n" +
		"| c | d |\n\n" +
		"[bref]: badge-ref.md\n" +
		"[ref-inner]: inner-ref.md\n")

	res := Scan(src, 0, 1)

	// 1. Unique slugs and section paths even when explicit Examples-1 precedes duplicate Examples.
	wantHeadings := []struct {
		text        string
		slug        string
		sectionPath string
	}{
		{"Intro", "intro", "intro"},
		{"Examples", "examples", "intro/examples"},
		{"Examples-1", "examples-1", "intro/examples-1"},
		{"Examples", "examples-2", "intro/examples-2"},
		{"CI/CD", "cicd", "intro/cicd"},
		{"GET /orders", "get-orders", "intro/get-orders"},
		{"See https://example.com/head", "see-httpsexamplecomhead", "see-httpsexamplecomhead"},
	}
	if len(res.Headings) != len(wantHeadings) {
		t.Fatalf("got %d headings, want %d: %#v", len(res.Headings), len(wantHeadings), res.Headings)
	}
	for i, w := range wantHeadings {
		h := res.Headings[i]
		if h.Text != w.text || h.Slug != w.slug || h.SectionPath != w.sectionPath {
			t.Errorf("heading[%d] = {%q slug=%q path=%q}, want {%q slug=%q path=%q}",
				i, h.Text, h.Slug, h.SectionPath, w.text, w.slug, w.sectionPath)
		}
	}

	// 2. Headings containing '/' resolve by exact heading text or slug.
	if h, _, err := ResolveHeading(res.Headings, "CI/CD"); err != nil || h.Text != "CI/CD" {
		t.Fatalf("ResolveHeading(CI/CD) = %+v, %v", h, err)
	}
	if h, _, err := ResolveHeading(res.Headings, "#GET /orders"); err != nil || h.Text != "GET /orders" {
		t.Fatalf("ResolveHeading(#GET /orders) = %+v, %v", h, err)
	}

	// 3. Links extracted despite wikilinks, nested brackets, autolinks, and angle-bracket prose.
	got := make(map[string]bool)
	for _, l := range res.Links {
		got[l.Target] = true
	}
	for _, want := range []string{
		"https://example.com/badge",
		"badge-ref.md",
		"orders.md",
		"inner-ref.md",
		"a.md",
		"b.md",
		"https://example.com/auto",
		"https://example.com/head",
		"z.md",
	} {
		if !got[want] {
			t.Errorf("missing expected link %q; got %#v", want, res.Links)
		}
	}
	if got["ignored-wiki"] {
		t.Errorf("wikilink [[ignored-wiki]] must stay ignored")
	}

	// 4. HTML anchor with '>' inside quoted attribute extracted cleanly.
	if !res.HasFragment("quoted-gt") {
		t.Errorf("missing manual anchor quoted-gt; got %#v", res.Anchors)
	}

	// 5. Block HTML comment splits adjacent tables into 2 separate tables.
	if len(res.Tables) != 2 {
		t.Errorf("expected 2 tables split by HTML comment, got %#v", res.Tables)
	}
}

func TestReferenceDefinitionWithEmptyDestination(t *testing.T) {
	for _, definition := range []string{"[here]: <>", "[here]:\n  <> \"title\""} {
		source := "[Here][here]\n\n" + definition + "\n\n[here]: missing.md\n"
		links := Scan([]byte(source), 0, 1).Links
		if len(links) != 1 || links[0].Target != "" || links[0].Text != "Here" || links[0].Line != 1 {
			t.Errorf("definition %q should resolve to the empty destination, got %+v", definition, links)
		}
	}
}

func TestLineTextAndSectionBody(t *testing.T) {
	src := []byte("---\r\ntype: Note\r\n---\r\n# Intro\r\nSee [orders](orders.md).\r\n## Details\nFinal line")

	if got := LineText(src, 0); got != "" {
		t.Fatalf("LineText(0) = %q, want empty", got)
	}
	if got := LineText(src, 1); got != "---" {
		t.Fatalf("LineText(1) = %q, want ---", got)
	}
	if got := LineText(src, 5); got != "See [orders](orders.md)." {
		t.Fatalf("LineText(5) = %q", got)
	}
	if got := LineText(src, 7); got != "Final line" {
		t.Fatalf("LineText(7) = %q, want Final line", got)
	}
	if got := LineText(src, 8); got != "" {
		t.Fatalf("LineText(8) = %q, want empty", got)
	}
	if got := LineText(nil, 1); got != "" {
		t.Fatalf("LineText(nil, 1) = %q, want empty", got)
	}

	// Trailing newline should not create an extra non-empty line beyond EOF.
	trailing := []byte("alpha\nbeta\n")
	if got := LineText(trailing, 2); got != "beta" {
		t.Fatalf("LineText(trailing, 2) = %q, want beta", got)
	}
	if got := LineText(trailing, 3); got != "" {
		t.Fatalf("LineText(trailing, 3) = %q, want empty", got)
	}

	res := Scan(src, 20, 4)
	h, _, err := ResolveHeading(res.Headings, "details")
	if err != nil {
		t.Fatalf("ResolveHeading failed: %v", err)
	}
	if got := SectionBody(src, h); got != "## Details\nFinal line" {
		t.Fatalf("SectionBody = %q", got)
	}
	if got := SectionBody(src, Heading{StartByte: -1, EndByte: 2}); got != "" {
		t.Fatalf("out-of-bounds SectionBody = %q, want empty", got)
	}
	if got := SectionBody(src, Heading{StartByte: 10, EndByte: len(src) + 5}); got != "" {
		t.Fatalf("past-end SectionBody = %q, want empty", got)
	}
}
