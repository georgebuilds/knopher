package search

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBM25FFieldWeightHierarchyAndLengthNormalization(t *testing.T) {
	longFiller := strings.Repeat("background operational context details ", 80)
	docs := []Document{
		{
			Path:        "runbooks/long.md",
			Title:       "General Runbook",
			Type:        "Playbook",
			Description: "Long operational notes.",
			Body:        longFiller + "revenue " + longFiller,
			Status:      "stable",
			StatusKnown: true,
			TrustTier:   "unverified",
		},
		{
			Path:        "notes/body-match.md",
			Title:       "Concise Note",
			Type:        "Reference",
			Description: "Short note.",
			Body:        "This note explains revenue calculation.",
			Status:      "stable",
			StatusKnown: true,
			TrustTier:   "unverified",
		},
		{
			Path:        "notes/desc-match.md",
			Title:       "Finance Note",
			Type:        "Reference",
			Description: "Recognized revenue definition.",
			Body:        "See accounting manual.",
			Status:      "stable",
			StatusKnown: true,
			TrustTier:   "unverified",
		},
		{
			Path:        "notes/tag-match.md",
			Title:       "Finance Summary",
			Type:        "Reference",
			Tags:        []string{"revenue"},
			Description: "Summary doc.",
			Body:        "See accounting manual.",
			Status:      "stable",
			StatusKnown: true,
			TrustTier:   "unverified",
		},
		{
			Path:        "notes/title-match.md",
			Title:       "Revenue",
			Type:        "Metric",
			Description: "Summary doc.",
			Body:        "See accounting manual.",
			Status:      "stable",
			StatusKnown: true,
			TrustTier:   "unverified",
		},
		{
			Path:        "metrics/revenue.md",
			Title:       "Top Metric",
			Type:        "Metric",
			Description: "Summary doc.",
			Body:        "See accounting manual.",
			Status:      "stable",
			StatusKnown: true,
			TrustTier:   "unverified",
		},
	}

	resp := Search(docs, "revenue", Options{Limit: 10})
	if len(resp.Hits) != 6 {
		t.Fatalf("got %d hits, want 6", len(resp.Hits))
	}

	// Verify concise body note beats bloated long runbook via per-field length normalization!
	pos := make(map[string]int)
	for i, h := range resp.Hits {
		pos[h.Path] = i
	}
	if pos["notes/body-match.md"] >= pos["runbooks/long.md"] {
		t.Errorf("concise body match should beat long runbook: %+v", resp.Hits)
	}
	// Verify field priority: path > title > tags > description > body.
	if !(pos["metrics/revenue.md"] < pos["notes/title-match.md"] &&
		pos["notes/title-match.md"] < pos["notes/tag-match.md"] &&
		pos["notes/tag-match.md"] < pos["notes/desc-match.md"] &&
		pos["notes/desc-match.md"] < pos["notes/body-match.md"]) {
		t.Errorf("unexpected field weight ordering: %+v", resp.Hits)
	}
}

func TestLifecycleDemotionFiltersAndDeterministicTieBreak(t *testing.T) {
	docs := []Document{
		{
			Path:        "b/orders.md",
			Title:       "Orders",
			Type:        "BigQuery Table",
			Tags:        []string{"sales"},
			Body:        "Customer orders table.",
			Status:      "stable",
			StatusKnown: true,
			TrustTier:   "human-reviewed",
		},
		{
			Path:        "a/orders.md",
			Title:       "Orders",
			Type:        "BigQuery Table",
			Tags:        []string{"sales"},
			Body:        "Customer orders table.",
			Status:      "stable",
			StatusKnown: true,
			TrustTier:   "human-reviewed",
		},
		{
			Path:        "c/orders-stale.md",
			Title:       "Orders",
			Type:        "BigQuery Table",
			Tags:        []string{"sales"},
			Body:        "Customer orders table.",
			Status:      "stable",
			StatusKnown: true,
			Stale:       true,
			TrustTier:   "machine-confirmed",
		},
		{
			Path:         "d/orders-old.md",
			Title:        "Orders",
			Type:         "BigQuery Table",
			Tags:         []string{"sales", "legacy"},
			Body:         "Customer orders table.",
			Status:       "deprecated",
			StatusKnown:  true,
			SupersededBy: "a/orders.md",
			TrustTier:    "unverified",
		},
	}

	// Default search: a/orders.md ties with b/orders.md -> path tie-break puts a/orders.md first;
	// stale and deprecated are demoted below fresh stable docs.
	resp := Search(docs, "orders", Options{Limit: 8})
	if len(resp.Hits) != 4 {
		t.Fatalf("got %d hits, want 4", len(resp.Hits))
	}
	if resp.Hits[0].Path != "a/orders.md" || resp.Hits[1].Path != "b/orders.md" {
		t.Fatalf("expected deterministic path tie-break a/orders.md then b/orders.md, got %q, %q", resp.Hits[0].Path, resp.Hits[1].Path)
	}
	if resp.Hits[2].Path != "c/orders-stale.md" || resp.Hits[3].Path != "d/orders-old.md" {
		t.Fatalf("expected stale then deprecated demotion, got %q, %q", resp.Hits[2].Path, resp.Hits[3].Path)
	}

	// --current excludes stale and deprecated.
	cur := Search(docs, "orders", Options{Current: true})
	if len(cur.Hits) != 2 {
		t.Fatalf("--current got %d hits, want 2", len(cur.Hits))
	}

	// --tag and --status filter.
	filtered := Search(docs, "orders", Options{Tags: []string{"legacy"}, Status: "deprecated", Type: "bigquery table"})
	if len(filtered.Hits) != 1 || filtered.Hits[0].Path != "d/orders-old.md" {
		t.Fatalf("filtered got %+v", filtered.Hits)
	}
}

func TestSnippetBoundedAroundMatchedTerms(t *testing.T) {
	prefix := strings.Repeat("alpha beta gamma delta ", 30)
	body := prefix + "The freshness alert fires when orders lag by 30 minutes. " + strings.Repeat("omega ", 30)
	docs := []Document{
		{
			Path:        "playbooks/alert.md",
			Title:       "Alert",
			Type:        "Playbook",
			Body:        body,
			Status:      "stable",
			StatusKnown: true,
		},
	}
	resp := Search(docs, "freshness lag", Options{MaxSnippetLen: 120})
	if len(resp.Hits) != 1 {
		t.Fatalf("expected 1 hit")
	}
	snip := resp.Hits[0].Snippet
	if !strings.Contains(snip, "freshness") || !strings.Contains(snip, "lag") {
		t.Fatalf("snippet should center on matched terms, got %q", snip)
	}
	if len(snip) > 130 {
		t.Fatalf("snippet exceeds bound: len=%d %q", len(snip), snip)
	}
}

func TestSearchPrefixEmptyQueryUnknownStatusAndFallbackSnippets(t *testing.T) {
	longDesc := strings.Repeat("detailed summary text ", 15)
	docs := []Document{
		{
			Path:        "cost/budgets.md",
			Title:       "Budgets",
			Type:        "Subsystem",
			Description: longDesc,
			Body:        "Unrelated body.",
			Status:      "experimental",
			StatusKnown: false,
		},
		{
			Path:        "ops/budgets.md",
			Title:       "Ops Budgets",
			Type:        "Subsystem",
			Body:        strings.Repeat("fallback prose content ", 15),
			Status:      "stable",
			StatusKnown: true,
		},
	}

	// Empty / punctuation-only query returns 0 hits cleanly.
	if resp := Search(docs, "   ---  ", Options{}); resp.Total != 0 || len(resp.Hits) != 0 {
		t.Fatalf("expected 0 hits on punctuation query, got %+v", resp)
	}

	// Prefix filter narrows to cost/ (including leading ./ forms) and falls back to truncated description snippet.
	for _, pfx := range []string{"cost", "cost/", "/cost", "./cost", "./cost/"} {
		resp := Search(docs, "budgets", Options{Prefix: pfx, MaxSnippetLen: 80})
		if resp.Total != 1 || resp.Hits[0].Path != "cost/budgets.md" {
			t.Fatalf("prefix %q filter got %+v", pfx, resp)
		}
		if !strings.HasSuffix(resp.Hits[0].Snippet, "...") || len(resp.Hits[0].Snippet) > 90 {
			t.Fatalf("expected truncated description fallback snippet for %q, got %q", pfx, resp.Hits[0].Snippet)
		}
	}
	if resp := Search(docs, "budgets", Options{Prefix: "./"}); resp.Total != 2 {
		t.Fatalf("prefix ./ should match all docs, got %+v", resp)
	}
	if resp := Search(docs, "budgets", Options{Prefix: "../cost"}); resp.Total != 0 {
		t.Fatalf("escaping prefix ../cost should match 0 docs, got %+v", resp)
	}

	// Unknown status is excluded by --current and demoted below stable otherwise.
	all := Search(docs, "budgets", Options{MaxSnippetLen: 80})
	if len(all.Hits) != 2 || all.Hits[0].Path != "ops/budgets.md" {
		t.Fatalf("expected stable ops/budgets.md to rank above unknown-status cost/budgets.md: %+v", all.Hits)
	}
	cur := Search(docs, "budgets", Options{Current: true})
	if len(cur.Hits) != 1 || cur.Hits[0].Path != "ops/budgets.md" {
		t.Fatalf("expected --current to exclude unknown status: %+v", cur.Hits)
	}

	// Verify UTF-8 rune-boundary safety, markdown flattening (fences + headings + blanks),
	// end-of-body match, empty body+desc fallback, limit slicing, and non-matching filters.
	utf8Docs := []Document{
		{
			Path:        "intl/cafe.md",
			Title:       "Café",
			Type:        "Guide",
			Tags:        []string{"i18n"},
			Description: strings.Repeat("résumé café naïve ", 8),
			Body:        "# Heading\n\n```sql\nSELECT 1\n```\n\n" + strings.Repeat("日本語テキスト ", 6) + "targetterm",
			Status:      "stable",
			StatusKnown: true,
		},
		{
			Path:        "intl/empty.md",
			Title:       "Targetterm Only",
			Type:        "Other",
			Tags:        []string{"other"},
			Status:      "draft",
			StatusKnown: true,
		},
	}

	r1 := Search(utf8Docs, "targetterm", Options{Limit: 1, MaxSnippetLen: 41})
	if r1.Total != 2 || len(r1.Hits) != 1 {
		t.Fatalf("limit truncation failed: %+v", r1)
	}
	r2 := Search(utf8Docs, "targetterm", Options{Limit: 10, MaxSnippetLen: 41})
	for _, h := range r2.Hits {
		if !utf8.ValidString(h.Snippet) {
			t.Fatalf("invalid UTF-8 snippet: %q", h.Snippet)
		}
	}
	// Match on title only -> falls back to truncated UTF-8 description.
	rDesc := Search(utf8Docs, "café", Options{MaxSnippetLen: 25})
	if len(rDesc.Hits) != 1 || !utf8.ValidString(rDesc.Hits[0].Snippet) {
		t.Fatalf("UTF-8 description truncation failed: %+v", rDesc.Hits)
	}
	// Empty body + empty description -> empty snippet.
	rEmpty := Search(utf8Docs, "only", Options{})
	if len(rEmpty.Hits) != 1 || rEmpty.Hits[0].Snippet != "" {
		t.Fatalf("expected empty snippet, got %+v", rEmpty.Hits)
	}
	// Filter mismatches return empty non-nil slice.
	rNone := Search(utf8Docs, "targetterm", Options{Type: "Guide", Status: "deprecated", Tags: []string{"", "missing"}})
	if rNone.Total != 0 || rNone.Hits == nil || len(rNone.Hits) != 0 {
		t.Fatalf("expected empty non-nil hits, got %+v", rNone)
	}
	rTagMiss := Search(utf8Docs, "targetterm", Options{Type: "Guide", Status: "stable", Tags: []string{"", "missing"}})
	if rTagMiss.Total != 0 {
		t.Fatalf("expected tag mismatch to return 0 hits, got %+v", rTagMiss)
	}
}

func TestMultiRootUnifiedCorpusStableTieBreakAndFilters(t *testing.T) {
	// 1. Unified-corpus IDF calibration across shards:
	// Domain root (Source 0): 10 docs mentioning "payment", including canonical tables/payments.md.
	// General root (Source 1): 50 unrelated docs, 1 of which mentions "payment" once in body prose.
	// Under a unified corpus, canonical path+title match in Source 0 must rank #1.
	var unified []Document
	unified = append(unified, Document{
		Source:      0,
		Path:        "tables/payments.md",
		Title:       "Payment Ledger",
		Type:        "Table",
		Description: "Canonical payment events table.",
		Tags:        []string{"payments"},
		Body:        "Stores all settled payment records.",
		Status:      "stable",
		StatusKnown: true,
		TrustTier:   "human-reviewed",
	})
	for i := 0; i < 9; i++ {
		unified = append(unified, Document{
			Source:      0,
			Path:        fmt.Sprintf("guides/pay-%02d.md", i),
			Title:       fmt.Sprintf("Guide %d", i),
			Type:        "Guide",
			Body:        "Operational payment processing workflow.",
			Status:      "stable",
			StatusKnown: true,
		})
	}
	unified = append(unified, Document{
		Source:      1,
		Path:        "hr/handbook.md",
		Title:       "Employee Handbook",
		Type:        "Policy",
		Body:        "Submit expense receipts before Friday to receive reimbursement payment.",
		Status:      "stable",
		StatusKnown: true,
	})
	for i := 0; i < 49; i++ {
		unified = append(unified, Document{
			Source:      1,
			Path:        fmt.Sprintf("general/note-%02d.md", i),
			Title:       fmt.Sprintf("General Note %d", i),
			Type:        "Note",
			Body:        "Unrelated organizational documentation and policies.",
			Status:      "stable",
			StatusKnown: true,
		})
	}

	resp := Search(unified, "payment", Options{Limit: 10})
	if len(resp.Hits) == 0 || resp.Hits[0].Path != "tables/payments.md" || resp.Hits[0].Source != 0 {
		t.Fatalf("expected tables/payments.md from source 0 to rank #1, got %+v", resp.Hits)
	}

	// 2. Identical documents across two sources score identically and preserve both hits;
	// sort.SliceStable breaks exact (Score, Path) ties in input order (root order).
	dupA := Document{
		Source:      0,
		Path:        "tables/orders.md",
		Title:       "Orders",
		Type:        "Table",
		Tags:        []string{"sales"},
		Body:        "Customer orders table.",
		Status:      "stable",
		StatusKnown: true,
	}
	dupB := dupA
	dupB.Source = 1

	ab := Search([]Document{dupA, dupB}, "orders", Options{Limit: 10})
	if ab.Total != 2 || len(ab.Hits) != 2 {
		t.Fatalf("expected both colliding-path hits preserved, got %+v", ab)
	}
	if ab.Hits[0].Score != ab.Hits[1].Score {
		t.Fatalf("expected identical docs in different sources to have identical scores: %v vs %v", ab.Hits[0].Score, ab.Hits[1].Score)
	}
	if ab.Hits[0].Source != 0 || ab.Hits[1].Source != 1 {
		t.Fatalf("expected stable tie-break source 0 before source 1, got %d then %d", ab.Hits[0].Source, ab.Hits[1].Source)
	}

	ba := Search([]Document{dupB, dupA}, "orders", Options{Limit: 10})
	if ba.Hits[0].Source != 1 || ba.Hits[1].Source != 0 {
		t.Fatalf("expected reversed input order to break tie source 1 before source 0, got %d then %d", ba.Hits[0].Source, ba.Hits[1].Source)
	}

	// 3. Adding a non-empty second root shifts scores (proves corpus statistics are unified).
	solo := Search([]Document{dupA}, "orders", Options{Limit: 10})
	extra := Document{
		Source:      1,
		Path:        "ops/deploy.md",
		Title:       "Deploy Guide",
		Type:        "Playbook",
		Body:        "Blue-green deployment procedure.",
		Status:      "stable",
		StatusKnown: true,
	}
	withExtra := Search([]Document{dupA, extra}, "orders", Options{Limit: 10})
	if len(solo.Hits) != 1 || len(withExtra.Hits) != 1 {
		t.Fatalf("expected 1 hit in both solo and withExtra")
	}
	if solo.Hits[0].Score == withExtra.Hits[0].Score {
		t.Fatalf("expected adding a non-empty root to shift unified-corpus IDF/score, both got %.4f", solo.Hits[0].Score)
	}

	// 4. Filters (Prefix, Type, Tags, Status, Current) do NOT alter IDF/scores.
	filtered := Search([]Document{dupA, extra}, "orders", Options{
		Prefix:  "tables/",
		Type:    "Table",
		Tags:    []string{"sales"},
		Status:  "stable",
		Current: true,
		Limit:   10,
	})
	if len(filtered.Hits) != 1 || filtered.Hits[0].Score != withExtra.Hits[0].Score {
		t.Fatalf("expected filters not to change unified corpus score: unfiltered=%.4f filtered=%+v", withExtra.Hits[0].Score, filtered.Hits)
	}

	// 5. Hit.Source is excluded from JSON marshaling (json:"-").
	raw, err := json.Marshal(ab.Hits[1])
	if err != nil {
		t.Fatalf("marshal Hit: %v", err)
	}
	if strings.Contains(strings.ToLower(string(raw)), `"source"`) {
		t.Fatalf("expected Hit.Source omitted from JSON, got %s", raw)
	}
}

func BenchmarkLimitedSnippetGeneration(b *testing.B) {
	docs := make([]Document, 300)
	for i := range docs {
		docs[i] = Document{
			Path:        fmt.Sprintf("note-%03d.md", i),
			Body:        strings.Repeat("background detail ", 100) + "needle",
			StatusKnown: true,
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		r := Search(docs, "needle", Options{Limit: 1})
		if r.Total != len(docs) || len(r.Hits) != 1 || !strings.Contains(r.Hits[0].Snippet, "needle") {
			b.Fatal(r.Total, r.Hits)
		}
	}
}

func TestHitLineAndCustomFilter(t *testing.T) {
	docs := []Document{
		{
			Path:          "tables/orders.md",
			Title:         "Customer Orders",
			Type:          "Table",
			Description:   "Canonical order rows.",
			Tags:          []string{"billing"},
			Body:          "\n# Overview\n\nIntro paragraph.\n\n```sql\nSELECT 1\n```\n\nLatency SLA breaches alert oncall.\n",
			BodyStartLine: 7,
			Status:        "stable",
			StatusKnown:   true,
			TrustTier:     "human-reviewed",
		},
		{
			Path:          "playbooks/oncall.md",
			Title:         "Oncall Playbook",
			Type:          "Playbook",
			Description:   "Escalation workflow for latency incidents.",
			Tags:          []string{"ops"},
			Body:          "# Steps\n\nCheck dashboards first.\n",
			BodyStartLine: 5,
			Status:        "stable",
			StatusKnown:   true,
			TrustTier:     "unverified",
		},
	}

	// BodyStartLine=7:
	// line 7: ""
	// line 8: "# Overview"
	// line 9: ""
	// line 10: "Intro paragraph."
	// line 11: ""
	// line 12: "```sql"
	// line 13: "SELECT 1"
	// line 14: "```"
	// line 15: ""
	// line 16: "Latency SLA breaches alert oncall."
	resp := Search(docs, "breaches", Options{})
	if len(resp.Hits) != 1 {
		t.Fatalf("expected 1 hit, got %+v", resp.Hits)
	}
	if resp.Hits[0].Line != 16 {
		t.Fatalf("Hit.Line = %d, want 16 (snippet=%q)", resp.Hits[0].Line, resp.Hits[0].Snippet)
	}

	// Match only in description/title (not in body) yields line 1.
	metaResp := Search(docs, "escalation", Options{})
	if len(metaResp.Hits) != 1 || metaResp.Hits[0].Path != "playbooks/oncall.md" {
		t.Fatalf("expected playbooks/oncall.md hit, got %+v", metaResp.Hits)
	}
	if metaResp.Hits[0].Line != 1 {
		t.Fatalf("metadata-only Hit.Line = %d, want 1", metaResp.Hits[0].Line)
	}

	// Custom Options.Filter filters results without changing corpus IDF.
	unfiltered := Search(docs, "latency", Options{})
	filtered := Search(docs, "latency", Options{
		Filter: func(d Document) bool {
			return d.TrustTier == "human-reviewed"
		},
	})
	if unfiltered.Total != 2 || filtered.Total != 1 || len(filtered.Hits) != 1 {
		t.Fatalf("unexpected filter counts: unfiltered=%d filtered=%+v", unfiltered.Total, filtered)
	}
	if filtered.Hits[0].Path != "tables/orders.md" {
		t.Fatalf("unexpected filtered hit: %+v", filtered.Hits[0])
	}
	// Score for tables/orders.md must match unfiltered score (proving corpus IDF was unchanged).
	var unfilteredOrdersScore float64
	for _, h := range unfiltered.Hits {
		if h.Path == "tables/orders.md" {
			unfilteredOrdersScore = h.Score
		}
	}
	if filtered.Hits[0].Score != unfilteredOrdersScore {
		t.Fatalf("Filter altered corpus IDF score: got %v, want %v", filtered.Hits[0].Score, unfilteredOrdersScore)
	}
}
