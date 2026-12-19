package okf

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func TestLoadAppendixAWorkedExample(t *testing.T) {
	dir := t.TempDir()

	writeFile(t, dir, "index.md", `---
okf_version: "0.3"
title: Acme finance
description: Income-statement metrics and their sanctioned computations.
license: CC-BY-4.0
---

# Metrics
* [Income statement](metrics/income-statement.md)
`)
	writeFile(t, dir, "README.md", "# Bundle README\n\nNon-concept markdown skipped in 0.3.\n")
	writeFile(t, dir, "AGENTS.md", "---\nname: agent-instructions\n---\nNo type key, skipped in 0.3.\n")
	writeFile(t, dir, ".okf/internal.md", "---\ntype: Hidden\n---\nDot dir ignored.\n")
	writeFile(t, dir, "log.md", "# Directory Update Log\n\n## 2026-06-25\n* **Update**: Verified revenue.\n")

	writeFile(t, dir, "metrics/income-statement.md", `---
type: Metric
title: Income statement (fiscal year)
description: Headline income-statement figures for a fiscal year.
tags: [finance, income-statement]
status: stable
generated: { by: reference_agent/gemini-2.5-pro, at: "2026-06-20T22:53:05Z" }
verified: { by: "human:ahormati", at: "2026-06-25T09:00:00Z" }
stale_after: "2026-12-31T00:00:00Z"
sources:
  - id: fpa-handbook
    resource: https://wiki.acme/finance/fpa-handbook
    title: FP&A reporting handbook
---

# Definition
The income statement reports [revenue](../computations/revenue.md) and
[gross profit](../computations/profit.md) for a fiscal year.[^fpa-handbook]

[^fpa-handbook]: FP&A reporting handbook
`)

	writeFile(t, dir, "computations/revenue.md", `---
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
verified: { by: "human:ahormati", at: "2026-06-25T09:00:00Z" }
stale_after: "2026-12-31T00:00:00Z"
sources:
  - id: rev-policy
    resource: /policies/revenue-policy.md
    title: Revenue recognition policy
    author: "team:finance-fpa"
    last_modified: "2026-04-02T00:00:00Z"
  - id: scope-src
    resource: all queries in BigQuery project X
    usage_count: 5000
usage_window: { from: "2026-06-01T00:00:00Z", to: "2026-06-30T00:00:00Z" }
---

# Computation

`+"```sql\nSELECT SUM(amount) FROM finance.recognized_revenue WHERE fiscal_year = @year\n```"+`

Recognized revenue per policy.[^rev-policy]

[^rev-policy]: Revenue recognition policy
`)

	writeFile(t, dir, "computations/profit.md", `---
type: Attested Computation
title: Gross profit for fiscal year
tags: "finance, profit"
status: stable
runtime: dbt
executor:
  resource: /references/skills/run-dbt.md
attester:
  resource: /references/attesters/dbt-binding.py
generated: { by: reference_agent/gemini-2.5-pro, at: "2026-06-10T14:00:00Z" }
verified:
  - { by: "human:stale-reviewer", at: "2026-06-09T08:00:00Z" }
  - { by: "process:finance-nightly", at: "2026-06-12T08:00:00Z" }
stale_after: "2026-06-15"
---

# Computation

`+"```sql\nSELECT gross_profit FROM fct_income_statement\n```"+`
`)

	writeFile(t, dir, "policies/revenue-policy.md", `---
type: Policy
title: Revenue recognition policy
---
# Policy
Recognize when earned.
`)
	writeFile(t, dir, "references/skills/run-on-bq.md", "---\ntype: Skill\ntitle: Run on BQ\n---\n# Run\n")
	writeFile(t, dir, "references/skills/run-dbt.md", "---\ntype: Skill\ntitle: Run dbt\n---\n# Run\n")
	writeFile(t, dir, "references/attesters/sql-equality.py", "# attester asset\n")
	writeFile(t, dir, "references/attesters/dbt-binding.py", "# attester asset\n")

	asOf := time.Date(2026, 6, 26, 0, 0, 0, 0, time.UTC)
	b, err := Load(dir, LoadOptions{AsOf: asOf})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if b.VersionMode != Version03 || b.Meta.OKFVersion != "0.3" {
		t.Fatalf("version = %v / %q", b.VersionMode, b.Meta.OKFVersion)
	}
	if b.HasErrors() {
		t.Fatalf("unexpected errors: %#v", b.Diagnostics)
	}
	if len(b.Concepts) != 6 {
		t.Fatalf("got %d concepts, want 6", len(b.Concepts))
	}

	// Verify Appendix A table results.
	inc := b.ConceptByPath["metrics/income-statement.md"]
	rev := b.ConceptByPath["computations/revenue.md"]
	prof := b.ConceptByPath["computations/profit.md"]

	if inc.TrustTier != TrustHumanReviewed || inc.Stale || inc.Attestable {
		t.Errorf("income-statement = tier=%s stale=%v attestable=%v", inc.TrustTier, inc.Stale, inc.Attestable)
	}
	if rev.TrustTier != TrustHumanReviewed || rev.Stale || !rev.Attestable {
		t.Errorf("revenue = tier=%s stale=%v attestable=%v", rev.TrustTier, rev.Stale, rev.Attestable)
	}
	// Earlier human review before generated.at must be ignored; current process review yields machine-confirmed.
	if prof.TrustTier != TrustMachineConfirmed || !prof.Stale || !prof.Attestable {
		t.Errorf("profit = tier=%s stale=%v attestable=%v", prof.TrustTier, prof.Stale, prof.Attestable)
	}
	// OKF §11.2 rule 2: scalar tags string is 1 tag, never split at commas.
	if len(prof.Tags) != 1 || prof.Tags[0] != "finance, profit" {
		t.Errorf("profit tags = %#v, want [\"finance, profit\"]", prof.Tags)
	}

	// Verify edges including markdown_link, executor.resource, sources.resource, footnote_ref.
	hasEdge := func(from, to, kind string) bool {
		for _, e := range b.Outbound[from] {
			if e.To == to && e.Kind == kind {
				return true
			}
		}
		return false
	}
	if !hasEdge("metrics/income-statement.md", "computations/revenue.md", EdgeMarkdownLink) {
		t.Errorf("missing markdown_link edge income-statement -> revenue")
	}
	if !hasEdge("computations/revenue.md", "references/skills/run-on-bq.md", EdgeExecutorResource) {
		t.Errorf("missing executor.resource edge revenue -> run-on-bq")
	}
	if !hasEdge("computations/revenue.md", "policies/revenue-policy.md", EdgeSourcesResource) {
		t.Errorf("missing sources.resource edge revenue -> revenue-policy")
	}
	if !hasEdge("computations/revenue.md", "policies/revenue-policy.md", EdgeFootnoteRef) {
		t.Errorf("missing footnote_ref edge revenue -> revenue-policy")
	}
}

func TestVersionGatedRules02Vs03(t *testing.T) {
	// 0.2 bundle: missing type is flagged as error, bare path field falls back to bundle root.
	dir02 := t.TempDir()
	writeFile(t, dir02, "index.md", "---\nokf_version: \"0.2\"\n---\n")
	writeFile(t, dir02, "README.md", "# Plain readme\n")
	writeFile(t, dir02, "targets/new.md", "---\ntype: Metric\n---\n# New\n")
	writeFile(t, dir02, "sub/old.md", "---\ntype: Metric\nstatus: deprecated\nsuperseded_by: targets/new.md\n---\n")

	b02, err := Load(dir02, LoadOptions{AsOf: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("Load 0.2 failed: %v", err)
	}
	if !hasDiag(b02.Diagnostics, CodeMissingType, SeverityError, "README.md") {
		t.Errorf("expected okf/missing-type error on README.md in 0.2 bundle; got %#v", b02.Diagnostics)
	}
	if b02.ConceptByPath["sub/old.md"].SupersededBy != "targets/new.md" {
		t.Errorf("expected 0.2 root fallback to resolve targets/new.md, got %q", b02.ConceptByPath["sub/old.md"].SupersededBy)
	}

	// 0.3 bundle: README.md skipped without error, bare path field does NOT fall back to bundle root.
	dir03 := t.TempDir()
	writeFile(t, dir03, "index.md", "---\nokf_version: \"0.3\"\n---\n")
	writeFile(t, dir03, "README.md", "# Plain readme\n")
	writeFile(t, dir03, "targets/new.md", "---\ntype: Metric\n---\n# New\n")
	writeFile(t, dir03, "sub/old.md", "---\ntype: Metric\nstatus: deprecated\nsuperseded_by: targets/new.md\n---\n")

	b03, err := Load(dir03, LoadOptions{AsOf: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("Load 0.3 failed: %v", err)
	}
	if hasDiag(b03.Diagnostics, CodeMissingType, SeverityError, "README.md") {
		t.Errorf("0.3 bundle must not flag README.md")
	}
	if !hasDiag(b03.Diagnostics, CodeDanglingSupersededBy, SeverityWarning, "sub/old.md") {
		t.Errorf("expected dangling superseded_by warning in 0.3 for bare root-relative path; got %#v", b03.Diagnostics)
	}
}

func TestReservedFilesAndSymlinksAndCaseSensitivity(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	writeFile(t, outside, "secret.md", "---\ntype: Secret\n---\n")

	writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\n---\n")
	writeFile(t, dir, "log.md", "---\ntype: Bad\n---\n## not-a-date\n")
	writeFile(t, dir, "sub/index.md", "---\ntitle: Bad subdir index\n---\n")
	writeFile(t, dir, "sub/real.md", "---\ntype: Reference\n---\n# Real\nSee [wrong case](REAL.md) and [encoded](my%20note.md#details) and [via sym](../alias.md).\n")
	writeFile(t, dir, "sub/my note.md", "---\ntype: Reference\n---\n# Details\nBody.\n")

	// Relative in-root file symlink -> must deduplicate without double-indexing.
	if err := os.Symlink("sub/real.md", filepath.Join(dir, "alias.md")); err != nil {
		t.Fatalf("symlink alias.md: %v", err)
	}
	// Directory symlink inside root -> warning okf/symlink-dir-skipped.
	if err := os.Symlink("sub", filepath.Join(dir, "sub-link")); err != nil {
		t.Fatalf("symlink sub-link: %v", err)
	}
	// Escaping symlink -> warning okf/symlink-escaping.
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(dir, "escape.md")); err != nil {
		t.Fatalf("symlink escape.md: %v", err)
	}
	// Broken relative symlink -> warning okf/symlink-broken.
	if err := os.Symlink("does-not-exist.md", filepath.Join(dir, "broken.md")); err != nil {
		t.Fatalf("symlink broken.md: %v", err)
	}

	b, err := Load(dir, LoadOptions{AsOf: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Only sub/real.md and sub/my note.md should be concepts (alias.md deduplicated!).
	if len(b.Concepts) != 2 {
		t.Fatalf("got %d concepts, want 2 (alias.md must not double-index): %#v", len(b.Concepts), b.Concepts)
	}
	if b.SymlinkToCanonical["alias.md"] != "sub/real.md" {
		t.Errorf("expected alias.md -> sub/real.md, got %q", b.SymlinkToCanonical["alias.md"])
	}

	// Verify reserved file errors.
	if !hasDiag(b.Diagnostics, CodeLogFrontmatter, SeverityError, "log.md") {
		t.Errorf("missing okf/log-frontmatter error")
	}
	if !hasDiag(b.Diagnostics, CodeSubdirIndexFrontmatter, SeverityError, "sub/index.md") {
		t.Errorf("missing okf/subdir-index-frontmatter error")
	}
	// Verify symlink warnings.
	if !hasDiag(b.Diagnostics, CodeSymlinkDirSkipped, SeverityWarning, "sub-link") {
		t.Errorf("missing okf/symlink-dir-skipped warning")
	}
	if !hasDiag(b.Diagnostics, CodeSymlinkEscaping, SeverityWarning, "escape.md") {
		t.Errorf("missing okf/symlink-escaping warning")
	}
	if !hasDiag(b.Diagnostics, CodeSymlinkBroken, SeverityWarning, "broken.md") {
		t.Errorf("missing okf/symlink-broken warning")
	}
	// Verify case-sensitive link check catches REAL.md even on macOS APFS!
	if !hasDiag(b.Diagnostics, CodeUnresolvedLink, SeverityWarning, "sub/real.md") {
		t.Errorf("expected unresolved link warning for wrong-case REAL.md; got %#v", b.Diagnostics)
	}
	// Verify percent-encoded my%20note.md#details resolved to concept edge without warning!
	foundEncodedEdge := false
	for _, e := range b.Outbound["sub/real.md"] {
		if e.To == "sub/my note.md" && e.Kind == EdgeMarkdownLink {
			foundEncodedEdge = true
		}
	}
	if !foundEncodedEdge {
		t.Errorf("expected edge sub/real.md -> sub/my note.md")
	}
}

func TestFollowSupersededAndCycleDetection(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "v1.md", "---\ntype: Metric\nstatus: deprecated\nsuperseded_by: /v2.md\n---\n")
	writeFile(t, dir, "v2.md", "---\ntype: Metric\nstatus: deprecated\nsuperseded_by: /v3.md\n---\n")
	writeFile(t, dir, "v3.md", "---\ntype: Metric\nstatus: stable\n---\n")
	writeFile(t, dir, "loop-a.md", "---\ntype: Metric\nstatus: deprecated\nsuperseded_by: /loop-b.md\n---\n")
	writeFile(t, dir, "loop-b.md", "---\ntype: Metric\nstatus: deprecated\nsuperseded_by: /loop-a.md\n---\n")

	b, err := Load(dir, LoadOptions{AsOf: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	target, chain, err := b.FollowSuperseded("v1.md")
	if err != nil {
		t.Fatalf("FollowSuperseded(v1.md) failed: %v", err)
	}
	if target.Path != "v3.md" || len(chain) != 3 {
		t.Fatalf("got target=%q chain=%v", target.Path, chain)
	}

	_, loopChain, err := b.FollowSuperseded("loop-a.md")
	if !errors.Is(err, ErrSupersededCycle) {
		t.Fatalf("expected ErrSupersededCycle, got %v", err)
	}
	if len(loopChain) != 3 || loopChain[2] != "loop-a.md" {
		t.Fatalf("unexpected cycle chain: %v", loopChain)
	}
	if !hasDiag(b.Diagnostics, CodeSupersededCycle, SeverityWarning, "loop-a.md") {
		t.Errorf("expected okf/superseded-by-cycle diagnostic")
	}
}

func TestMalformedStaleAfterAndTimestampValidation(t *testing.T) {
	dir := t.TempDir()
	// Date-time WITHOUT offset is invalid per OKF §5 / §13.2.
	writeFile(t, dir, "bad.md", "---\ntype: Reference\nstale_after: \"2026-06-30T14:00:00\"\n---\n")
	// Empty mapping {} is NOT empty per OKF §11.2, so stale_after: {} must be treated as malformed & stale!
	writeFile(t, dir, "empty-map.md", "---\ntype: Reference\nstale_after: {}\n---\n")
	writeFile(t, dir, "exact.md", "---\ntype: Reference\nstale_after: \"2026-06-30\"\n---\n")
	// Non-string type: 123 must NOT be a concept.
	writeFile(t, dir, "bad-type.md", "---\ntype: 123\n---\n")

	b, err := Load(dir, LoadOptions{AsOf: time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	bad := b.ConceptByPath["bad.md"]
	if !bad.Stale || !bad.StaleMalformed {
		t.Errorf("malformed stale_after must never be treated as fresh")
	}
	em := b.ConceptByPath["empty-map.md"]
	if !em.Stale || !em.StaleMalformed {
		t.Errorf("stale_after: {} must be treated as malformed & stale")
	}
	exact := b.ConceptByPath["exact.md"]
	if !exact.Stale {
		t.Errorf("now == stale_after (date-only UTC start) must be stale")
	}
	// By default (without CheckStale), valid stale concept does NOT emit okf/stale-concept.
	if hasDiag(b.Diagnostics, CodeStaleConcept, SeverityWarning, "exact.md") {
		t.Errorf("okf/stale-concept must be gated behind Policy.CheckStale")
	}
	// Non-string type: 123 must not become a concept, and must emit okf/non-string-field.
	if _, isConcept := b.ConceptByPath["bad-type.md"]; isConcept {
		t.Errorf("type: 123 must not be indexed as a concept")
	}
	if !hasDiag(b.Diagnostics, CodeNonStringField, SeverityWarning, "bad-type.md") {
		t.Errorf("expected okf/non-string-field warning on bad-type.md; got %#v", b.Diagnostics)
	}

	// With CheckStale enabled, exact.md emits okf/stale-concept.
	bStale, err := Load(dir, LoadOptions{
		AsOf:   time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC),
		Policy: Policy{CheckStale: true},
	})
	if err != nil {
		t.Fatalf("Load with CheckStale failed: %v", err)
	}
	if !hasDiag(bStale.Diagnostics, CodeStaleConcept, SeverityWarning, "exact.md") {
		t.Errorf("expected okf/stale-concept with CheckStale=true; got %#v", bStale.Diagnostics)
	}
}

func TestFirstClassIndexLinksXKnopherPolicyAndExternalMap(t *testing.T) {
	parent := t.TempDir()
	wiki := filepath.Join(parent, "wiki")

	writeFile(t, wiki, "index.md", `---
okf_version: "0.3"
title: Test Wiki
description: Synthetic repo wiki.
x-knopher:
  require_version: "0.3"
  require_fields: [title, generated.at]
  forbid_fields: [timestamp]
  require_headings: ["## Related"]
  require_extension_prefix: true
  check_orphans: true
  check_index_coverage: true
  fail_on_unresolved: true
  check_links_from: ["../AGENTS.md"]
---

# Index

* [Ops](ops/index.md#concepts)
`)
	writeFile(t, wiki, "ops/index.md", "# Operations\n\n## Concepts\n\n* [Setup](setup.md)\n* [Broken](missing.md)\n")
	writeFile(t, wiki, "ops/setup.md", `---
type: Runbook
title: Setup
generated: { by: "team:ops", at: "2026-06-01T00:00:00Z" }
---

# Setup

See [ops index](index.md#missing-anchor).

## Related
`)
	writeFile(t, wiki, "ops/unindexed.md", `---
type: Runbook
title: Unindexed
timestamp: "2026-01-01"
custom_bad_key: foo
generated: { by: "bad actor", at: "2026-06-01" }
---

# Body
`)
	writeFile(t, wiki, "log.md", "# Log\n\n## 2026-05-01\n* Old\n\n## 2026-06-01\n* Newer after older\n")
	writeFile(t, parent, "AGENTS.md", "# Repo\n\nSee [setup](wiki/ops/setup.md#setup) and [wrong case](wiki/ops/SETUP.md) and [bad anchor](wiki/ops/setup.md#nope).\n")

	// 1. Load with x-knopher active (note: check_links_from inside x-knopher must be IGNORED for security).
	b, err := Load(wiki, LoadOptions{AsOf: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// ops/setup.md is linked ONLY from ops/index.md -> MUST NOT be flagged as orphan!
	if hasDiag(b.Diagnostics, CodePolicyOrphan, SeverityWarning, "ops/setup.md") {
		t.Errorf("ops/setup.md is linked from ops/index.md and must not be flagged as orphan")
	}
	// ops/index.md broken link -> MUST be caught and promoted to error by fail_on_unresolved!
	if !hasDiag(b.Diagnostics, CodeUnresolvedLink, SeverityError, "ops/index.md") {
		t.Errorf("expected broken link in ops/index.md promoted to error; got %#v", b.Diagnostics)
	}
	// Broken anchor into ops/index.md -> MUST be caught!
	if !hasDiag(b.Diagnostics, CodeUnresolvedFragment, SeverityError, "ops/setup.md") {
		t.Errorf("expected broken anchor into ops/index.md; got %#v", b.Diagnostics)
	}
	// Policy findings on ops/unindexed.md.
	if !hasDiag(b.Diagnostics, CodePolicyForbiddenField, SeverityError, "ops/unindexed.md") {
		t.Errorf("expected policy/forbidden-field for timestamp")
	}
	if !hasDiag(b.Diagnostics, CodePolicyUnprefixedExtensionKey, SeverityWarning, "ops/unindexed.md") {
		t.Errorf("expected policy/unprefixed-extension-key for custom_bad_key")
	}
	if !hasDiag(b.Diagnostics, CodePolicyMissingHeading, SeverityWarning, "ops/unindexed.md") {
		t.Errorf("expected policy/missing-heading for ## Related")
	}
	if !hasDiag(b.Diagnostics, CodePolicyOrphan, SeverityWarning, "ops/unindexed.md") {
		t.Errorf("expected policy/orphan on ops/unindexed.md")
	}
	if !hasDiag(b.Diagnostics, CodePolicyUnindexedConcept, SeverityWarning, "ops/index.md") {
		t.Errorf("expected policy/unindexed-concept on ops/index.md")
	}
	// Spec checks: invalid actor, date-only generated.at, descending log.md dates.
	if !hasDiag(b.Diagnostics, CodeInvalidActor, SeverityWarning, "ops/unindexed.md") {
		t.Errorf("expected okf/invalid-actor on ops/unindexed.md")
	}
	if !hasDiag(b.Diagnostics, CodeGeneratedDateOnly, SeverityWarning, "ops/unindexed.md") {
		t.Errorf("expected okf/generated-date-only on ops/unindexed.md")
	}
	if !hasDiag(b.Diagnostics, CodeLogDateOrder, SeverityWarning, "log.md") {
		t.Errorf("expected okf/log-date-order on log.md")
	}
	// Security boundary: check_links_from in x-knopher must be rejected with okf/invalid-policy and MUST NOT run!
	if !hasDiag(b.Diagnostics, CodeInvalidPolicy, SeverityWarning, "index.md") {
		t.Errorf("expected okf/invalid-policy for forbidden x-knopher.check_links_from; got %#v", b.Diagnostics)
	}
	if hasDiag(b.Diagnostics, CodePolicyExternalBrokenLink, SeverityError, "../AGENTS.md") {
		t.Errorf("x-knopher check_links_from must be ignored for security")
	}

	// 2. Host-supplied CheckExternalLinks validates AGENTS.md case-sensitively!
	agentsPath := filepath.Join(parent, "AGENTS.md")
	extDiags, err := CheckExternalLinks(context.Background(), b, []string{agentsPath})
	if err != nil {
		t.Fatalf("CheckExternalLinks failed: %v", err)
	}
	agentsSlash := filepath.ToSlash(agentsPath)
	if !hasDiag(extDiags, CodePolicyExternalBrokenLink, SeverityError, agentsSlash) {
		t.Errorf("expected case-sensitive broken link on AGENTS.md -> SETUP.md; got %#v", extDiags)
	}
	if !hasDiag(extDiags, CodePolicyExternalBrokenFragment, SeverityError, agentsSlash) {
		t.Errorf("expected broken anchor on AGENTS.md -> setup.md#nope; got %#v", extDiags)
	}

	// 3. NoPolicy disables x-knopher completely.
	bNoPol, err := Load(wiki, LoadOptions{
		AsOf:     time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC),
		NoPolicy: true,
	})
	if err != nil {
		t.Fatalf("Load with NoPolicy failed: %v", err)
	}
	if hasDiag(bNoPol.Diagnostics, CodePolicyForbiddenField, SeverityError, "ops/unindexed.md") {
		t.Errorf("NoPolicy must disable x-knopher checks")
	}
}

func TestSpecValidationEdgeCasesAndExternalTargets(t *testing.T) {
	parent := t.TempDir()
	bundleDir := filepath.Join(parent, "bundle")

	// Unquoted okf_version float, broken frontmatter in concept, non-string fields,
	// Attested Computation missing runtime / external computation file, chained symlinks,
	// bad timestamps, bad usage_window, escaping links, invalid URI encoding.
	writeFile(t, bundleDir, "index.md", "---\nokf_version: 0.3\ntitle: Root\nextra_unprefixed: 1\n---\n# Root\n")
	writeFile(t, bundleDir, "broken-fm.md", "---\ntype: A\ntype: B\n---\n")
	writeFile(t, bundleDir, "log.md", "---\n: bad\n---\n")
	writeFile(t, bundleDir, "badlog/log.md", "# Log\n\n## not-a-date\n* item\n")
	writeFile(t, bundleDir, "sub/index.md", "---\nokf_version: \"0.3\"\n---\n")
	writeFile(t, bundleDir, "README.md", "# Plain\n")
	writeFile(t, bundleDir, "noisy.md", `---
type: Attested Computation
title: 42
description: true
resource: 123
tags: [ok, 99]
status: weird-state
superseded_by: /target.md
generated: { by: "team:ok", at: "not-a-ts" }
verified:
  - { by: "bad actor", at: "2026-06-01T00:00:00Z" }
  - { by: "human:a" }
  - "not-a-map"
sources:
  - { resource: 123 }
  - { resource: /target.md, author: 99, last_modified: bad-ts }
  - "not-a-map"
usage_window: { from: bad-from, to: bad-to }
parameters:
  - { name: only_name }
  - "not-a-map"
computation: /scripts/query.sql
executor: 123
attester:
  resource: /scripts/check.py
---

# Body

See [escape](../../outside.md), [baduri](bad%ZZ.md), [ext](https://example.com/doc).
`)
	writeFile(t, bundleDir, "bad-types.md", `---
type: Concept
tags: { a: 1 }
status: 123
superseded_by: 123
computation: 123
attester: 123
generated: "not-a-map"
executor:
  resource: 123
---
# Bad Types
`)
	writeFile(t, bundleDir, "target.md", `---
type: Concept
generated: { by: "agent/v1", at: "2026-06-10 12:00:00z" }
verified: { by: "human:alice", at: "2026-06-05t12:00:00Z" }
---
# Target
`)
	writeFile(t, bundleDir, "scripts/query.sql", "SELECT 1;\n")
	writeFile(t, bundleDir, "scripts/check.py", "# check\n")

	// Chained symlink: sym2.md -> sym1.md -> target.md.
	if err := os.Symlink("target.md", filepath.Join(bundleDir, "sym1.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sym1.md", filepath.Join(bundleDir, "sym2.md")); err != nil {
		t.Fatal(err)
	}

	// External markdown outside bundle referencing another external markdown file + self anchor + missing file.
	writeFile(t, parent, "OTHER.md", "# Real Section\n")
	extMap := filepath.Join(parent, "MAP.md")
	writeFile(t, parent, "MAP.md", "# Map\n\n[self-bad](#missing-self) [other](OTHER.md#real-section) [other-bad](OTHER.md#nope) [root-link](/target.md#target)\n")

	// 1. Test BundleIOError & Unwrap on missing root.
	_, ioErr := Load(filepath.Join(parent, "does-not-exist"), LoadOptions{})
	var bio *BundleIOError
	if !errors.As(ioErr, &bio) || bio.Error() == "" || bio.Unwrap() == nil {
		t.Fatalf("expected *BundleIOError with Unwrap, got %v", ioErr)
	}

	// 2. Full load with all policy checks enabled.
	b, err := Load(bundleDir, LoadOptions{
		AsOf: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC),
		Policy: Policy{
			RequireVersion:         "0.3",
			RequireRootFields:      []string{"title", "description"},
			RequireExtensionPrefix: true,
			WarnNonConcepts:        true,
		},
	})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	extDiags, err := CheckExternalLinks(context.Background(), b, []string{extMap, filepath.Join(parent, "missing-map.md")})
	if err != nil {
		t.Fatalf("CheckExternalLinks failed: %v", err)
	}
	b.Diagnostics = append(b.Diagnostics, extDiags...)
	SortDiagnostics(b.Diagnostics)

	if b.SymlinkToCanonical["sym2.md"] != "target.md" {
		t.Errorf("chained symlink sym2.md -> %q, want target.md", b.SymlinkToCanonical["sym2.md"])
	}
	if !b.HasErrors() {
		t.Errorf("expected errors in noisy bundle")
	}
	// target.md has verified before generated.at -> VerifiedBeforeChange must be true!
	tgt := b.ConceptByPath["target.md"]
	if tgt == nil || !tgt.VerifiedBeforeChange || !tgt.IsCurrent() {
		t.Errorf("target.md state = %+v", tgt)
	}
	if tgt.DisplayTitle() != "target" {
		t.Errorf("target DisplayTitle = %q", tgt.DisplayTitle())
	}
	if b.DocByPath["README.md"].DisplayTitle() != "Plain" {
		t.Errorf("README DisplayTitle = %q", b.DocByPath["README.md"].DisplayTitle())
	}

	wantCodes := []string{
		CodeNonStringField,
		CodeMissingRuntime,
		CodeUnknownStatus,
		CodeSupersededNotDeprecated,
		CodeInvalidActor,
		CodeInvalidTimestamp,
		CodeMissingRequiredField,
		CodeInvalidURI,
		CodeUnresolvedLink,
		CodeLogDateHeading,
		CodeSubdirIndexFrontmatter,
		CodePolicyVersionMismatch,
		CodePolicyMissingRootField,
		CodePolicyUnprefixedExtensionKey,
		CodePolicyNonConcept,
		CodePolicyExternalBrokenFragment,
		CodePolicyExternalBrokenLink,
	}
	for _, code := range wantCodes {
		found := false
		for _, d := range b.Diagnostics {
			if d.Code == code {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected diagnostic code %q in %#v", code, b.Diagnostics)
		}
	}

	// 3. Test SkipBodyScan fast path: skips Markdown body scanning and body links,
	// while still resolving frontmatter references (such as canonical SupersededBy).
	bFast, err := Load(bundleDir, LoadOptions{SkipBodyScan: true})
	if err != nil {
		t.Fatalf("SkipBodyScan load failed: %v", err)
	}
	if len(bFast.Concepts) == 0 {
		t.Fatalf("SkipBodyScan should load concepts")
	}
	noisyFast, ok := bFast.Concept("noisy.md")
	if !ok || noisyFast.SupersededBy != "target.md" {
		t.Fatalf("SkipBodyScan should still resolve canonical SupersededBy; got %+v", noisyFast)
	}
	if len(noisyFast.Scan.Headings) != 0 || len(noisyFast.Scan.Links) != 0 {
		t.Fatalf("SkipBodyScan must skip Markdown body scanning on concepts; got scan=%+v", noisyFast.Scan)
	}
	for _, e := range bFast.Edges {
		if e.Kind == EdgeMarkdownLink || e.Kind == EdgeFootnoteRef {
			t.Fatalf("SkipBodyScan must not emit body-link edge %+v", e)
		}
	}
	if hasDiag(bFast.Diagnostics, CodeUnresolvedLink, SeverityWarning, "noisy.md") {
		t.Fatalf("SkipBodyScan must not emit body-link unresolved diagnostics; got %#v", bFast.Diagnostics)
	}
}

func TestOKFDeepCoverageEdges(t *testing.T) {
	// 1. Direct unit checks for Timestamp, Actor, UsageWindow, TrustTier, ParseErr, Policy helpers.
	if _, _, err := ParseTimestamp(""); err == nil {
		t.Error("expected empty timestamp error")
	}
	if _, _, err := ParseTimestamp("2026-02-30"); err == nil {
		t.Error("expected invalid calendar date error")
	}
	if _, _, err := ParseTimestamp("2026-06-01T25:00:00Z"); err == nil {
		t.Error("expected invalid hour error")
	}
	if _, ok := ParseDateOnly("2026-02-30"); ok {
		t.Error("expected ParseDateOnly false on 2026-02-30")
	}
	for _, bad := range []string{"", "a b", "!bad/v1", "a!b/v1", "1bad:id", "a!b:id", "plain"} {
		if isValidActor(bad) {
			t.Errorf("isValidActor(%q) should be false", bad)
		}
	}
	if !isValidActor("agent-1.0/v2") || !isValidActor("human:alice") {
		t.Error("expected valid actors to pass")
	}
	var diags []Diagnostic
	validateUsageWindow("a.md", nil, &diags) // guard check below with scalar node
	if computeTrustTier(nil, []ActorEvent{{By: "human:a", HasAt: false}}) != TrustUnverified {
		t.Error("verified event without HasAt must be ignored")
	}
	if d := diagnosticFromParseErr("a.md", errors.New("generic io err")); d.Code != "okf/invalid-frontmatter" {
		t.Errorf("unexpected generic diagnostic: %+v", d)
	}
	if unescapeFragment("%ZZ") != "%ZZ" {
		t.Error("invalid percent escape should fall back to raw fragment")
	}
	if got := commonAncestorDir("/a/b", "/c/d"); got != "/" {
		t.Errorf("commonAncestorDir(/a/b, /c/d) = %q", got)
	}
	if existsCaseSensitive("/nonexistent/knopher/path", "/") {
		t.Error("nonexistent path must return false")
	}

	// MergePolicy covering every field.
	merged := MergePolicy(Policy{}, Policy{
		RequireVersion:         "0.3",
		RequireRootFields:      []string{"title"},
		RequireFields:          []string{"title"},
		ForbidFields:           []string{"timestamp"},
		RequireHeadings:        []string{"## Related"},
		RequireExtensionPrefix: true,
		CheckOrphans:           true,
		CheckIndexCoverage:     true,
		WarnNonConcepts:        true,
		FailOnUnresolved:       true,
		CheckStale:             true,
	})
	if !merged.CheckOrphans || !merged.CheckIndexCoverage || !merged.FailOnUnresolved || !merged.CheckStale || !merged.WarnNonConcepts {
		t.Fatalf("MergePolicy missed fields: %+v", merged)
	}
	if p := ParsePolicyFromRootIndex(nil); p.RequireVersion != "" {
		t.Fatalf("ParsePolicyFromRootIndex(nil) should be empty")
	}

	// 2. Bundle with: no root index.md + RequireVersion/RequireRootFields, legacy 0.2 empty type,
	// path field errors (invalid URI, escaping, external superseded_by, non-concept superseded_by, missing computation),
	// Attested Computation with external file & without code block, symlinks via dir-sym & hidden file,
	// UniqueOutboundConcepts/UniqueInboundConcepts, DiagnosticCounts, FollowSuperseded errors.
	parent := t.TempDir()
	dir := filepath.Join(parent, "bundle")
	writeFile(t, dir, ".hidden/secret.md", "---\ntype: Secret\n---\n")
	writeFile(t, dir, ".hidden-file.md", "---\ntype: Secret\n---\n")
	writeFile(t, dir, "sub/a.md", `---
type: Concept
title: Concept A
resource: /sub/b.md
tags: [123, ok]
generated: { by: "team:core", at: 12345 }
verified:
  - { by: "human:a", at: 12345 }
  - { by: "human:a", at: "bad-ts" }
sources:
  - { id: s1, resource: /sub/b.md }
  - { id: s2 }
usage_window: "not-a-map"
---

# Concept A

See [root](/), [dir](./), [subq](b.md?q=1#b-head), [self](#concept-a), [badself](#nope), [empty]().
Cites.[^s1]
`)
	writeFile(t, dir, "sub/b.md", `---
type: Concept
title: Concept B
status: deprecated
superseded_by: /asset.txt
---

# B Head
`)
	writeFile(t, dir, "sub/c.md", `---
type: Attested Computation
runtime: sql
computation: /scripts/run.sql
attester:
  resource: /scripts/att.py
---
`)
	writeFile(t, dir, "sub/d.md", `---
type: Attested Computation
runtime: sql
attester:
  resource: /scripts/att.py
---

# Computation

No code block here.
`)
	writeFile(t, dir, "sub/e.md", `---
type: Attested Computation
runtime: sql
computation: ../../escape.sql
attester:
  resource: /missing-att.py
---
`)
	writeFile(t, dir, "sub/f.md", `---
type: Concept
status: deprecated
superseded_by: ../../escape.md
---
`)
	writeFile(t, dir, "sub/g.md", `---
type: Concept
status: deprecated
superseded_by: https://example.com/new
---
`)
	writeFile(t, dir, "sub/h.md", `---
type: Concept
status: deprecated
superseded_by: bad%ZZ.md
---
`)
	writeFile(t, dir, "sub/i.md", `---
type: Concept
computation: /missing.sql
---
`)
	writeFile(t, dir, "sub/whitespace-type.md", "---\ntype: \"   \"\n---\n")
	writeFile(t, dir, "sub/plain-no-heading.md", "plain text only without heading\n")
	writeFile(t, dir, "sub/bad-type-int.md", "---\ntype: 42\n---\n")
	writeFile(t, dir, "asset.txt", "asset\n")
	writeFile(t, dir, "scripts/run.sql", "SELECT 1;\n")
	writeFile(t, dir, "scripts/att.py", "# att\n")
	writeFile(t, dir, "sub/index.md", "---\n: bad-yaml\n---\n")

	// Symlink through a dir symlink (hits os.SameFile fallback) and symlink to hidden file.
	if err := os.Symlink("sub", filepath.Join(dir, "dirsym")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("dirsym/a.md", filepath.Join(dir, "via-dirsym.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".hidden/secret.md", filepath.Join(dir, "to-hidden.md")); err != nil {
		t.Fatal(err)
	}

	extMap := filepath.Join(parent, "EXT.md")
	writeFile(t, parent, "EXT.md", "---\ntitle: Ext\n---\n[empty]() [ext](https://example.com) [baduri](%ZZ.md) [sym](bundle/via-dirsym.md#concept-a) [query](bundle/sub/b.md?x=1#b-head) [missing](bundle/nope.md)\n")

	b, err := Load(dir, LoadOptions{
		Workers: 2,
		Policy: Policy{
			RequireVersion:    "0.3",
			RequireRootFields: []string{"title"},
			RequireFields:     []string{"description"},
			WarnNonConcepts:   true,
		},
	})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	extDiags, err := CheckExternalLinks(context.Background(), b, []string{extMap})
	if err != nil {
		t.Fatalf("CheckExternalLinks failed: %v", err)
	}
	b.Diagnostics = append(b.Diagnostics, extDiags...)
	SortDiagnostics(b.Diagnostics)

	errs, warns := b.DiagnosticCounts()
	if errs == 0 || warns == 0 {
		t.Fatalf("expected both errors and warnings, got errs=%d warns=%d", errs, warns)
	}
	if b.SymlinkToCanonical["via-dirsym.md"] != "sub/a.md" {
		t.Errorf("via-dirsym.md -> %q, want sub/a.md", b.SymlinkToCanonical["via-dirsym.md"])
	}
	if !b.ConceptByPath["sub/c.md"].Attestable {
		t.Errorf("sub/c.md with external computation + attester should be attestable")
	}
	if b.ConceptByPath["sub/d.md"].Attestable || b.ConceptByPath["sub/e.md"].Attestable {
		t.Errorf("sub/d.md and sub/e.md must not be attestable")
	}
	if b.DocByPath["sub/a.md"].DisplayTitle() != "Concept A" {
		t.Errorf("doc DisplayTitle = %q", b.DocByPath["sub/a.md"].DisplayTitle())
	}
	if b.DocByPath["sub/plain-no-heading.md"].DisplayTitle() != "sub/plain-no-heading.md" {
		t.Errorf("plain doc DisplayTitle = %q", b.DocByPath["sub/plain-no-heading.md"].DisplayTitle())
	}
	if outs := b.UniqueOutboundConcepts("sub/a.md", map[string]bool{EdgeMarkdownLink: true}); len(outs) != 1 || outs[0] != "sub/b.md" {
		t.Errorf("UniqueOutboundConcepts = %v", outs)
	}
	if ins := b.UniqueInboundConcepts("sub/b.md", map[string]bool{EdgeResource: true}); len(ins) != 1 || ins[0] != "sub/a.md" {
		t.Errorf("UniqueInboundConcepts = %v", ins)
	}
	if _, _, err := b.FollowSuperseded("does-not-exist.md"); err == nil {
		t.Error("FollowSuperseded on missing concept should error")
	}

	// 3. Test root index.md with broken frontmatter, root index without frontmatter + RequireVersion,
	// and legacy 0.2 bundle with missing/whitespace type & v0.1 timestamp fallback.
	dirBadRoot := t.TempDir()
	writeFile(t, dirBadRoot, "index.md", "---\n: bad\n---\n# Title\n")
	if bBR, err := Load(dirBadRoot, LoadOptions{}); err != nil || !bBR.HasErrors() {
		t.Fatalf("broken root index expected error: %v", err)
	}

	dirPlainRoot := t.TempDir()
	writeFile(t, dirPlainRoot, "index.md", "# Plain Root\n")
	if bPR, err := Load(dirPlainRoot, LoadOptions{Policy: Policy{RequireVersion: "0.3"}}); err != nil || !hasDiag(bPR.Diagnostics, CodePolicyVersionMismatch, SeverityError, "index.md") {
		t.Fatalf("plain root index with RequireVersion expected policy/version-mismatch")
	}

	dirLegacy := t.TempDir()
	writeFile(t, dirLegacy, "index.md", "---\nokf_version: \"0.2\"\ntitle: Legacy\nx-knopher:\n  warn_non_concepts: true\n  check_stale: true\n---\n")
	writeFile(t, dirLegacy, "no-type-key.md", "---\ntitle: No Type\n---\n")
	writeFile(t, dirLegacy, "blank-type.md", "---\ntype: \"   \"\n---\n")
	writeFile(t, dirLegacy, "v01-ts.md", "---\ntype: Note\ntimestamp: \"2026-05-01T00:00:00Z\"\n---\n")
	bLeg, err := Load(dirLegacy, LoadOptions{})
	if err != nil {
		t.Fatalf("legacy load failed: %v", err)
	}
	if bLeg.DocByPath["index.md"].DisplayTitle() != "Legacy" {
		t.Errorf("root index DisplayTitle = %q", bLeg.DocByPath["index.md"].DisplayTitle())
	}
	if bLeg.ConceptByPath["v01-ts.md"].Generated == nil || !bLeg.ConceptByPath["v01-ts.md"].Generated.HasAt {
		t.Errorf("expected v0.1 timestamp fallback on v01-ts.md")
	}
	if !hasDiag(bLeg.Diagnostics, CodeMissingType, SeverityError, "no-type-key.md") ||
		!hasDiag(bLeg.Diagnostics, CodeMissingType, SeverityError, "blank-type.md") {
		t.Errorf("expected okf/missing-type on legacy files without type; got %#v", bLeg.Diagnostics)
	}
}

func hasDiag(diags []Diagnostic, code string, sev Severity, p string) bool {
	for _, d := range diags {
		if d.Code == code && d.Severity == sev && d.Path == p {
			return true
		}
	}
	return false
}

func TestNonStringTimestampsSubdirIndexScanAndExternalRootEscape(t *testing.T) {
	parent := t.TempDir()
	wiki := filepath.Join(parent, "wiki")

	writeFile(t, parent, "outside.md", "# Outside\n")
	if err := os.MkdirAll(filepath.Join(parent, "dir-as.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, wiki, "index.md", "---\nokf_version: \"0.3\"\n---\n")
	// Non-string sources[].last_modified and usage_window.{from,to} must emit okf/invalid-timestamp.
	writeFile(t, wiki, "sub/concept.md", `---
type: Metric
title: Concept
sources:
  - resource: https://example.com/src
    last_modified: 2026
usage_window:
  from: {}
  to: 2026
---
# Concept
`)
	// Subdirectory index.md and log.md with leading '---' (unterminated frontmatter) must still scan body links.
	writeFile(t, wiki, "sub/index.md", "---\n# Sub Index\n\n* [Concept](concept.md)\n* [Broken](nope.md)\n")
	writeFile(t, wiki, "log.md", "---\n# Log\n\nSee [broken log link](missing-from-log.md).\n")

	extFile := filepath.Join(parent, "EXT.md")
	writeFile(t, parent, "EXT.md", "# Ext\n\n[escape](/../outside.md)\n[unreadable](dir-as.md#frag)\n")

	b, err := Load(wiki, LoadOptions{
		AsOf: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC),
		Policy: Policy{
			CheckIndexCoverage: true,
		},
	})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	extDiags, err := CheckExternalLinks(context.Background(), b, []string{extFile})
	if err != nil {
		t.Fatalf("CheckExternalLinks failed: %v", err)
	}
	b.Diagnostics = append(b.Diagnostics, extDiags...)
	SortDiagnostics(b.Diagnostics)

	// 1. Expect 3 okf/invalid-timestamp warnings on sub/concept.md (last_modified, from, to).
	tsCount := 0
	for _, d := range b.Diagnostics {
		if d.Code == CodeInvalidTimestamp && d.Path == "sub/concept.md" {
			tsCount++
		}
	}
	if tsCount != 3 {
		t.Errorf("expected 3 okf/invalid-timestamp diagnostics on sub/concept.md, got %d: %#v", tsCount, b.Diagnostics)
	}

	// 2. sub/index.md and log.md scanned despite fmErr: broken links caught, and sub/concept.md is NOT falsely unindexed.
	if !hasDiag(b.Diagnostics, CodeUnresolvedLink, SeverityWarning, "sub/index.md") {
		t.Errorf("expected unresolved link warning from sub/index.md despite fmErr; got %#v", b.Diagnostics)
	}
	if !hasDiag(b.Diagnostics, CodeUnresolvedLink, SeverityWarning, "log.md") {
		t.Errorf("expected unresolved link warning from log.md despite fmErr; got %#v", b.Diagnostics)
	}
	if hasDiag(b.Diagnostics, CodePolicyUnindexedConcept, SeverityWarning, "sub/index.md") {
		t.Errorf("sub/index.md links concept.md and must not emit policy/unindexed-concept; got %#v", b.Diagnostics)
	}

	// 3. External root-relative escape and unreadable .md dir target both emit policy/external-broken-link (no broken-fragment).
	extSlash := filepath.ToSlash(extFile)
	extBrokenLinks := 0
	for _, d := range b.Diagnostics {
		if d.Path == extSlash && d.Code == CodePolicyExternalBrokenLink {
			extBrokenLinks++
		}
		if d.Path == extSlash && d.Code == CodePolicyExternalBrokenFragment {
			t.Errorf("unexpected policy/external-broken-fragment for unreadable target: %+v", d)
		}
	}
	if extBrokenLinks != 2 {
		t.Errorf("expected 2 policy/external-broken-link diagnostics on EXT.md, got %d: %#v", extBrokenLinks, b.Diagnostics)
	}
}

func TestEmptyMarkdownDestinationResolvesToCurrentDocument(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\n---\n[Here]() and [also here](<>).\n")
	writeFile(t, dir, "note.md", "---\ntype: Reference\n---\n[Same note]() and [this note][here].\n\n[here]: <>\n\n[here]: missing.md\n")
	bundle, err := Load(dir, LoadOptions{Policy: Policy{FailOnUnresolved: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Diagnostics) != 0 || len(bundle.DocEdges) != 0 {
		t.Fatalf("empty destinations should resolve without diagnostics or edges, got %+v and %+v", bundle.Diagnostics, bundle.DocEdges)
	}
}
