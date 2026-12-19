package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func makeFixtureBundle(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	writeFixture(t, dir, "index.md", `---
okf_version: "0.3"
title: Synthetic Knowledge Base
description: Fixture bundle for CLI tests.
---
`)
	writeFixture(t, dir, "README.md", "# Readme\nNon-concept file.\n")
	writeFixture(t, dir, "tables/orders.md", `---
type: BigQuery Table
title: Customer Orders
description: One row per completed customer order.
tags: [sales, orders]
status: stable
generated: { by: "reference_agent/gemini", at: "2026-06-01T00:00:00Z" }
verified: { by: "human:george", at: "2026-06-10T00:00:00Z" }
stale_after: "2026-12-31T00:00:00Z"
---

# API

API overview.

## Error Handling

Retry transient 5xx responses with backoff.

## Examples

API order query example.

# CLI

CLI overview.

## Examples

CLI order query example.
`)
	writeFixture(t, dir, "tables/orders-v1.md", `---
type: BigQuery Table
title: Legacy Orders
description: Old orders table before v2 migration.
tags: [sales, orders]
status: deprecated
superseded_by: /tables/orders.md
---

# Legacy

Superseded by [Customer Orders](orders.md).
`)
	writeFixture(t, dir, "playbooks/freshness.md", `---
type: Playbook
title: Freshness Alert Runbook
description: Steps when orders lag behind SLA.
tags: [oncall, orders]
status: stable
generated: { by: "reference_agent/gemini", at: "2026-06-01T00:00:00Z" }
verified: { by: "process:nightly", at: "2026-06-05T00:00:00Z" }
stale_after: "2026-06-15T00:00:00Z"
sources:
  - id: orders-src
    resource: /tables/orders.md
---

# Trigger

Orders lagged behind SLA.[^orders-src] Check [orders](../tables/orders.md#error-handling).

[^orders-src]: Customer Orders
`)
	return dir
}

func runCLI(args []string, envMap map[string]string) (int, string, string) {
	var out, errBuf bytes.Buffer
	fixedNow := func() time.Time {
		return time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC)
	}
	getenv := func(k string) string {
		return envMap[k]
	}
	code := Run(args, Env{
		Out:    &out,
		Err:    &errBuf,
		Now:    fixedNow,
		Getenv: getenv,
	})
	return code, out.String(), errBuf.String()
}

func TestProgNameDetectionKnpVsKnopher(t *testing.T) {
	code, out, errOut := runCLI([]string{"/usr/local/bin/knp", "--help"}, nil)
	if code != ExitOK {
		t.Fatalf("knp --help code=%d err=%s", code, errOut)
	}
	// flag.FlagSet writes usage to Err on --help.
	combined := out + errOut
	if !strings.Contains(combined, "Usage: knp ") || strings.Contains(combined, "Usage: knopher ") {
		t.Fatalf("expected knp usage branding, got: %s", combined)
	}

	code, _, errOut = runCLI([]string{"knp", "badcmd"}, nil)
	if code != ExitUsage || !strings.Contains(errOut, "knp: unknown command") {
		t.Fatalf("expected knp unknown command error with exit 2, got code=%d err=%s", code, errOut)
	}

	code, out, _ = runCLI([]string{"knopher", "help", "show"}, nil)
	if code != ExitOK || !strings.Contains(out, "Usage: knopher ") {
		t.Fatalf("expected knopher help show, got code=%d out=%s", code, out)
	}
}

func TestSearchTextAndJSON(t *testing.T) {
	dir := makeFixtureBundle(t)

	// JSON output contract.
	code, out, errOut := runCLI([]string{"knp", "--root", dir, "search", "orders", "--json"}, nil)
	if code != ExitOK {
		t.Fatalf("search --json failed code=%d err=%s", code, errOut)
	}
	if errOut != "" {
		t.Fatalf("expected empty stderr on --json success, got %q", errOut)
	}
	var env searchJSONEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if env.Total != 3 || len(env.Results) != 3 {
		t.Fatalf("expected 3 hits, got total=%d len=%d", env.Total, len(env.Results))
	}
	// Fresh stable Customer Orders should rank #1 above stale playbook and deprecated v1.
	if env.Results[0].Path != "tables/orders.md" {
		t.Fatalf("expected tables/orders.md first, got %q", env.Results[0].Path)
	}
	if env.Results[0].TrustTier != "human-reviewed" {
		t.Fatalf("expected human-reviewed trust tier, got %q", env.Results[0].TrustTier)
	}

	// --current excludes stale playbook and deprecated v1.
	code, out, _ = runCLI([]string{"knopher", "--root", dir, "search", "--current", "--json", "orders"}, nil)
	if code != ExitOK {
		t.Fatalf("search --current failed: %d", code)
	}
	var curEnv searchJSONEnvelope
	if err := json.Unmarshal([]byte(out), &curEnv); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(curEnv.Results) != 1 || curEnv.Results[0].Path != "tables/orders.md" {
		t.Fatalf("expected only tables/orders.md with --current, got %+v", curEnv.Results)
	}

	// Deterministic --as-of before stale_after makes playbooks/freshness.md fresh!
	code, out, _ = runCLI([]string{"knopher", "--root", dir, "--as-of", "2026-06-10T00:00:00Z", "search", "--current", "--json", "orders"}, nil)
	if code != ExitOK {
		t.Fatalf("search --as-of failed: %d", code)
	}
	if err := json.Unmarshal([]byte(out), &curEnv); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(curEnv.Results) != 2 {
		t.Fatalf("expected 2 current hits on 2026-06-10, got %+v", curEnv.Results)
	}

	// Env var KNOPHER_AS_OF works when --as-of is omitted.
	code, out, _ = runCLI([]string{"knopher", "--root", dir, "search", "--current", "--json", "orders"}, map[string]string{
		"KNOPHER_AS_OF": "2026-06-10T00:00:00Z",
	})
	if code != ExitOK {
		t.Fatalf("KNOPHER_AS_OF failed: %d", code)
	}
	if err := json.Unmarshal([]byte(out), &curEnv); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(curEnv.Results) != 2 {
		t.Fatalf("expected 2 current hits via KNOPHER_AS_OF, got %+v", curEnv.Results)
	}
}

func TestShowOutlineHeadingSlicingAmbiguityAndFollowSuperseded(t *testing.T) {
	dir := makeFixtureBundle(t)

	// 1. --outline JSON.
	code, out, errOut := runCLI([]string{"knopher", "--root", dir, "show", "--outline", "--json", "tables/orders.md"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("show --outline failed code=%d err=%s", code, errOut)
	}
	var outline showJSONEnvelope
	if err := json.Unmarshal([]byte(out), &outline); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if outline.Headings == nil || len(*outline.Headings) != 5 {
		t.Fatalf("expected 5 headings in outline, got %+v", outline.Headings)
	}

	// 2. Unique heading slice by slug.
	code, out, errOut = runCLI([]string{"knopher", "--root", dir, "show", "tables/orders.md#error-handling"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("show #error-handling failed code=%d err=%s", code, errOut)
	}
	if !strings.HasPrefix(out, "## Error Handling\n") || !strings.Contains(out, "Retry transient 5xx") || strings.Contains(out, "API order query") {
		t.Fatalf("unexpected slice: %q", out)
	}

	// 3. Ambiguous heading #examples -> exit 1 with candidate disambiguated paths.
	code, _, errOut = runCLI([]string{"knp", "--root", dir, "show", "tables/orders.md#examples"}, nil)
	if code != ExitFail {
		t.Fatalf("expected exit 1 on ambiguous heading, got %d", code)
	}
	if !strings.Contains(errOut, "#api/examples") || !strings.Contains(errOut, "#cli/examples") {
		t.Fatalf("expected disambiguated candidates in stderr, got: %s", errOut)
	}

	// 4. Disambiguated path #cli/examples succeeds.
	code, out, _ = runCLI([]string{"knp", "--root", dir, "show", "tables/orders.md#cli/examples"}, nil)
	if code != ExitOK || !strings.Contains(out, "CLI order query example.") {
		t.Fatalf("expected CLI example slice, got code=%d out=%q", code, out)
	}

	// 5. Missing heading -> exit 1 with knp hint.
	code, _, errOut = runCLI([]string{"knp", "--root", dir, "show", "tables/orders.md#nope"}, nil)
	if code != ExitFail || !strings.Contains(errOut, "knp show --outline tables/orders.md") {
		t.Fatalf("expected knp hint on missing heading, got code=%d err=%s", code, errOut)
	}

	// 6. Deprecated concept emits stderr advisory in text mode.
	code, out, errOut = runCLI([]string{"knopher", "--root", dir, "show", "tables/orders-v1.md"}, nil)
	if code != ExitOK {
		t.Fatalf("show deprecated failed: %d", code)
	}
	if !strings.Contains(errOut, "is deprecated") || !strings.Contains(errOut, "tables/orders.md") {
		t.Fatalf("expected deprecated advisory on stderr, got: %q", errOut)
	}
	if !strings.Contains(out, "Legacy Orders") {
		t.Fatalf("expected file content on stdout, got: %q", out)
	}

	// 7. --follow-superseded jumps to tables/orders.md.
	code, out, errOut = runCLI([]string{"knopher", "--root", dir, "show", "--follow-superseded", "--json", "tables/orders-v1.md"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("follow-superseded failed code=%d err=%s", code, errOut)
	}
	var followed showJSONEnvelope
	if err := json.Unmarshal([]byte(out), &followed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if followed.Path != "tables/orders.md" || len(followed.FollowedChain) != 2 {
		t.Fatalf("expected followed to tables/orders.md, got %+v", followed)
	}

	// 8. Stale concept emits stderr advisory in text mode.
	code, _, errOut = runCLI([]string{"knopher", "--root", dir, "show", "playbooks/freshness.md"}, nil)
	if code != ExitOK || !strings.Contains(errOut, "is stale") {
		t.Fatalf("expected stale advisory on stderr, got code=%d err=%q", code, errOut)
	}
}

func TestLinksAndValidateAndExitCodes(t *testing.T) {
	dir := makeFixtureBundle(t)

	// Links on tables/orders.md (inbound from orders-v1 and freshness).
	code, out, errOut := runCLI([]string{"knopher", "--root", dir, "links", "--json", "tables/orders.md"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("links failed code=%d err=%s", code, errOut)
	}
	var lnk linksJSONEnvelope
	if err := json.Unmarshal([]byte(out), &lnk); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if lnk.Outbound == nil || len(*lnk.Outbound) != 0 {
		t.Fatalf("expected empty outbound [], got %+v", lnk.Outbound)
	}
	if lnk.Inbound == nil || len(*lnk.Inbound) != 5 {
		// orders-v1 (markdown_link + superseded_by) + freshness (markdown_link + sources.resource + footnote_ref) = 5.
		t.Fatalf("expected 5 inbound edges, got %+v", lnk.Inbound)
	}

	// Validate: by default, valid stale concepts do NOT fail validate --strict (preventing CI time bombs).
	code, out, _ = runCLI([]string{"knopher", "--root", dir, "validate", "--strict", "--json"}, nil)
	if code != ExitOK {
		t.Fatalf("validate --strict without --check-stale should exit 0 on valid stale concept, got %d\n%s", code, out)
	}
	var val validateJSONEnvelope
	if err := json.Unmarshal([]byte(out), &val); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !val.OK || val.Errors != 0 || val.Warnings != 0 {
		t.Fatalf("unexpected default validate summary: %+v", val)
	}

	// With --check-stale, playbooks/freshness.md emits okf/stale-concept (exit 0 without --strict, exit 1 with --strict).
	code, out, _ = runCLI([]string{"knopher", "--root", dir, "validate", "--check-stale", "--json"}, nil)
	if code != ExitOK {
		t.Fatalf("validate --check-stale without --strict should exit 0, got %d\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &val); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !val.OK || val.Errors != 0 || val.Warnings != 1 {
		t.Fatalf("expected 1 stale warning with --check-stale, got %+v", val)
	}

	code, _, _ = runCLI([]string{"knopher", "--root", dir, "validate", "--check-stale", "--strict"}, nil)
	if code != ExitFail {
		t.Fatalf("validate --check-stale --strict should exit 1 on stale warning, got %d", code)
	}

	// Add a conformance error (log.md with frontmatter) -> exit 1 even without --strict.
	writeFixture(t, dir, "log.md", "---\ntype: Bad\n---\n")
	code, out, _ = runCLI([]string{"knopher", "--root", dir, "validate", "--json"}, nil)
	if code != ExitFail {
		t.Fatalf("validate should exit 1 on conformance error, got %d", code)
	}
	if err := json.Unmarshal([]byte(out), &val); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if val.OK || val.Errors != 1 {
		t.Fatalf("expected 1 error, got %+v", val)
	}

	// Exit code 2 checks: bad --as-of, unreadable --root, invalid --direction.
	if code, _, _ := runCLI([]string{"knopher", "--root", dir, "--as-of", "not-a-date", "validate"}, nil); code != ExitUsage {
		t.Fatalf("bad --as-of expected exit 2, got %d", code)
	}
	if code, _, _ := runCLI([]string{"knopher", "--root", filepath.Join(dir, "no-such-dir"), "validate"}, nil); code != ExitUsage {
		t.Fatalf("missing --root expected exit 2, got %d", code)
	}
	if code, _, _ := runCLI([]string{"knopher", "--root", dir, "links", "--direction", "sideways", "tables/orders.md"}, nil); code != ExitUsage {
		t.Fatalf("bad --direction expected exit 2, got %d", code)
	}
	// Target not found in show/links -> exit 1.
	if code, _, _ := runCLI([]string{"knopher", "--root", dir, "show", "missing.md"}, nil); code != ExitFail {
		t.Fatalf("missing concept in show expected exit 1, got %d", code)
	}
	if code, _, _ := runCLI([]string{"knopher", "--root", dir, "links", "missing.md"}, nil); code != ExitFail {
		t.Fatalf("missing concept in links expected exit 1, got %d", code)
	}
}

func TestRootDiscoveryAndForgivingRefs(t *testing.T) {
	parent := t.TempDir()
	wiki := filepath.Join(parent, "wiki")
	writeFixture(t, wiki, "index.md", "---\nokf_version: \"0.3\"\ntitle: Wiki\n---\n# Wiki\n")
	writeFixture(t, wiki, "cost/index.md", "# Cost\n\n* [Budgets](budgets.md)\n")
	writeFixture(t, wiki, "cost/budgets.md", "---\ntype: Concept\ntitle: Budgets\n---\n# Budgets\nBody.\n")
	writeFixture(t, wiki, "ops/dup.md", "---\ntype: Concept\ntitle: Ops Dup\n---\n# Ops\n")
	writeFixture(t, wiki, "sec/dup.md", "---\ntype: Concept\ntitle: Sec Dup\n---\n# Sec\n")

	runWithWd := func(wd string, args []string, envMap map[string]string) (int, string, string) {
		var out, errBuf bytes.Buffer
		code := Run(args, Env{
			Out:    &out,
			Err:    &errBuf,
			Now:    func() time.Time { return time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC) },
			Getenv: func(k string) string { return envMap[k] },
			Wd:     wd,
		})
		return code, out.String(), errBuf.String()
	}

	// 1. Ancestor walk-up from wiki/cost finds wiki/index.md automatically!
	code, out, errOut := runWithWd(filepath.Join(wiki, "cost"), []string{"knp", "show", "--json", "budgets"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("walk-up + bare stem failed code=%d err=%s", code, errOut)
	}
	var sh showJSONEnvelope
	if err := json.Unmarshal([]byte(out), &sh); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if sh.Path != "cost/budgets.md" || sh.Kind != "concept" {
		t.Fatalf("unexpected show result: %+v", sh)
	}

	// 2. $OKF_ROOT + CWD-relative tab-completed path `wiki/cost/budgets.md` works!
	code, out, errOut = runWithWd(parent, []string{"knp", "show", "--json", "wiki/cost/budgets.md"}, map[string]string{
		"OKF_ROOT": "wiki",
	})
	if code != ExitOK || errOut != "" {
		t.Fatalf("CWD-relative ref failed code=%d err=%s", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &sh); err != nil || sh.Path != "cost/budgets.md" {
		t.Fatalf("expected cost/budgets.md, got %+v", sh)
	}

	// 3. Directory ref `cost` resolves to `cost/index.md` with kind=index.
	code, out, _ = runWithWd(parent, []string{"knp", "--root", "wiki", "show", "--outline", "--json", "cost"}, nil)
	if code != ExitOK {
		t.Fatalf("show cost failed: %d", code)
	}
	if err := json.Unmarshal([]byte(out), &sh); err != nil || sh.Path != "cost/index.md" || sh.Kind != "index" {
		t.Fatalf("expected cost/index.md kind=index, got %+v", sh)
	}

	// 4. Directory without index.md emits targeted list hint.
	code, _, errOut = runWithWd(parent, []string{"knp", "--root", "wiki", "show", "ops"}, nil)
	if code != ExitFail || !strings.Contains(errOut, "knp list --prefix ops/") {
		t.Fatalf("expected dir hint, got code=%d err=%s", code, errOut)
	}

	// 5. Ambiguous bare stem `dup` exits 1 with both candidate paths.
	code, _, errOut = runWithWd(parent, []string{"knp", "--root", "wiki", "show", "dup"}, nil)
	if code != ExitFail || !strings.Contains(errOut, "ops/dup.md") || !strings.Contains(errOut, "sec/dup.md") {
		t.Fatalf("expected ambiguous stem error, got code=%d err=%s", code, errOut)
	}
}

func TestListReadNeighborsGraphAndStats(t *testing.T) {
	dir := makeFixtureBundle(t)
	writeFixture(t, dir, "tables/index.md", "# Tables\n\n* [Orders](orders.md)\n* [Legacy](orders-v1.md)\n")

	// 1. list: orthogonal --active --stale finds playbooks/freshness.md (active AND stale)!
	code, out, errOut := runCLI([]string{"knp", "--root", dir, "list", "--active", "--stale", "--json"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("list --active --stale failed code=%d err=%s", code, errOut)
	}
	var lst listJSONEnvelope
	if err := json.Unmarshal([]byte(out), &lst); err != nil {
		t.Fatalf("invalid list JSON: %v", err)
	}
	if lst.Total != 1 || lst.Concepts[0].Path != "playbooks/freshness.md" {
		t.Fatalf("expected playbooks/freshness.md, got %+v", lst)
	}

	// list --group-by dir includes tables/index.md heading title.
	code, out, _ = runCLI([]string{"knp", "--root", dir, "list", "--group-by", "dir"}, nil)
	if code != ExitOK || !strings.Contains(out, "tables/ - Tables") {
		t.Fatalf("expected grouped TOC with section title, got code=%d out=%s", code, out)
	}

	// list returns exit 0 on 0 matches.
	code, out, _ = runCLI([]string{"knp", "--root", dir, "list", "--type", "NoSuchType", "--json"}, nil)
	if code != ExitOK {
		t.Fatalf("list 0 matches must exit 0, got %d", code)
	}
	if err := json.Unmarshal([]byte(out), &lst); err != nil || lst.Total != 0 {
		t.Fatalf("expected empty list JSON, got %s", out)
	}

	// 2. read: context pack from playbooks/freshness.md includes tables/orders.md as description (deduplicated!).
	code, out, errOut = runCLI([]string{"knp", "--root", dir, "read", "--depth", "1", "--json", "freshness"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("read failed code=%d err=%s", code, errOut)
	}
	var rd readJSONEnvelope
	if err := json.Unmarshal([]byte(out), &rd); err != nil {
		t.Fatalf("invalid read JSON: %v", err)
	}
	if len(rd.Concepts) != 2 || rd.Concepts[0].Path != "playbooks/freshness.md" || rd.Concepts[1].Path != "tables/orders.md" {
		t.Fatalf("unexpected read concepts: %+v", rd.Concepts)
	}
	if rd.Concepts[0].Body == "" || rd.Concepts[1].Body != "" {
		t.Fatalf("expected root body present and neighbor description-only")
	}

	// 3. neighbors (and related alias) with --depth 2 reaches orders-v1 via orders (concept-only!).
	code, out, _ = runCLI([]string{"knp", "--root", dir, "related", "--depth", "2", "--json", "freshness"}, nil)
	if code != ExitOK {
		t.Fatalf("related failed: %d", code)
	}
	var nb neighborsJSONEnvelope
	if err := json.Unmarshal([]byte(out), &nb); err != nil {
		t.Fatalf("invalid neighbors JSON: %v", err)
	}
	if len(nb.Neighbors) != 3 {
		t.Fatalf("expected 3 concepts within 2 hops, got %+v", nb.Neighbors)
	}

	// 4. graph deduplicates multi-provenance edges between freshness -> orders into 1 arrow!
	code, out, _ = runCLI([]string{"knp", "--root", dir, "graph", "--format", "json"}, nil)
	if code != ExitOK {
		t.Fatalf("graph json failed: %d", code)
	}
	var gr graphJSONEnvelope
	if err := json.Unmarshal([]byte(out), &gr); err != nil {
		t.Fatalf("invalid graph JSON: %v", err)
	}
	if len(gr.Nodes) != 3 || len(gr.Edges) != 2 {
		t.Fatalf("expected 3 nodes and 2 deduplicated edges, got %+v", gr)
	}

	// 5. stats & --facet tags.
	code, out, _ = runCLI([]string{"knp", "--root", dir, "stats", "--json"}, nil)
	if code != ExitOK {
		t.Fatalf("stats json failed: %d", code)
	}
	var st statsJSONEnvelope
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("invalid stats JSON: %v", err)
	}
	if st.Concepts != 3 || st.UniqueConceptEdges != 2 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	// tables/orders-v1.md is linked from tables/index.md -> NOT an orphan! Only playbooks/freshness.md is orphan.
	if len(st.Orphans) != 1 || st.Orphans[0] != "playbooks/freshness.md" {
		t.Fatalf("expected only playbooks/freshness.md orphan, got %v", st.Orphans)
	}

	code, out, _ = runCLI([]string{"knp", "--root", dir, "stats", "--facet", "tags"}, nil)
	if code != ExitOK || !strings.Contains(out, "3  orders") {
		t.Fatalf("expected facet tags output with '3  orders', got code=%d out=%s", code, out)
	}
}

func TestCLITextModesHelpVersionAndFlagEdges(t *testing.T) {
	dir := makeFixtureBundle(t)
	writeFixture(t, dir, "tables/index.md", "# Tables\n\n* [Orders](orders.md)\n* [Legacy](orders-v1.md)\n")
	writeFixture(t, dir, "playbooks/ext.md", `---
type: Playbook
title: External Refs
description: Links to external URL and deprecated concept.
tags: [oncall, external]
status: stable
generated: { by: "reference_agent/gemini", at: "2026-06-15T00:00:00Z" }
verified: { by: "human:george", at: "2026-06-01T00:00:00Z" }
---

# Overview

Links to [legacy](../tables/orders-v1.md) and [orders](../tables/orders.md) and [docs](https://example.com/docs).
`)

	// 1. Help topics & version & empty args.
	for _, topic := range []string{"", "search", "list", "show", "read", "links", "neighbors", "graph", "stats", "validate"} {
		args := []string{"knp", "help"}
		if topic != "" {
			args = append(args, topic)
		}
		if code, out, _ := runCLI(args, nil); code != ExitOK || !strings.Contains(out, "Usage: knp") {
			t.Fatalf("help %q failed code=%d out=%q", topic, code, out)
		}
	}
	if code, _, _ := runCLI([]string{"knp", "help", "unknown"}, nil); code != ExitUsage {
		t.Fatalf("unknown help topic expected exit 2, got %d", code)
	}
	if code, out, _ := runCLI([]string{"knp", "--version"}, nil); code != ExitOK || !strings.Contains(out, "knp ") {
		t.Fatalf("--version failed code=%d out=%q", code, out)
	}
	if code, out, _ := runCLI([]string{"knopher", "version"}, nil); code != ExitOK || !strings.Contains(out, "knopher ") {
		t.Fatalf("version failed code=%d out=%q", code, out)
	}
	if code, _, _ := runCLI([]string{""}, nil); code != ExitUsage {
		t.Fatalf("empty argv expected exit 2, got %d", code)
	}

	// 2. search text mode: ranked output, --limit truncation notice, --prefix, --tag, --paths-only, 0 matches, usage errors.
	code, out, _ := runCLI([]string{"knp", "--root", dir, "search", "--limit", "1", "--tag", "orders", "orders"}, nil)
	if code != ExitOK || !strings.Contains(out, "Showing 1 of ") {
		t.Fatalf("search text failed code=%d out=%q", code, out)
	}
	code, out, _ = runCLI([]string{"knp", "--root", dir, "search", "--prefix", "tables", "--paths-only", "orders"}, nil)
	if code != ExitOK || !strings.Contains(out, "tables/orders.md") || strings.Contains(out, "playbooks/") {
		t.Fatalf("search --prefix --paths-only failed code=%d out=%q", code, out)
	}
	code, out, _ = runCLI([]string{"knp", "--root", dir, "search", "zzzznonexistent"}, nil)
	if code != ExitOK || !strings.Contains(out, "No results") {
		t.Fatalf("search 0 matches failed code=%d out=%q", code, out)
	}
	if code, _, errOut := runCLI([]string{"knp", "--root", dir, "search"}, nil); code != ExitUsage || !strings.Contains(errOut, "knp list") {
		t.Fatalf("search missing query expected exit 2 + list hint, got code=%d err=%q", code, errOut)
	}
	if code, _, _ := runCLI([]string{"knp", "--root", dir, "search", "--limit", "0", "orders"}, nil); code != ExitUsage {
		t.Fatalf("search --limit 0 expected exit 2, got %d", code)
	}

	// 3. list text modes: none, type, paths-only, orthogonal filters, bad --group-by.
	code, out, _ = runCLI([]string{"knp", "--root", dir, "list", "--prefix", "playbooks", "--tag", "oncall", "--unverified"}, nil)
	if code != ExitOK || !strings.Contains(out, "playbooks/ext.md") {
		t.Fatalf("list text mode failed code=%d out=%q", code, out)
	}
	code, out, _ = runCLI([]string{"knp", "--root", dir, "list", "--group-by", "type", "--fresh"}, nil)
	if code != ExitOK || !strings.Contains(out, "BigQuery Table") {
		t.Fatalf("list --group-by type failed code=%d out=%q", code, out)
	}
	code, out, _ = runCLI([]string{"knp", "--root", dir, "list", "--deprecated", "--paths-only"}, nil)
	if code != ExitOK || strings.TrimSpace(out) != "tables/orders-v1.md" {
		t.Fatalf("list --deprecated --paths-only got code=%d out=%q", code, out)
	}
	if code, _, _ := runCLI([]string{"knp", "--root", dir, "list", "--group-by", "invalid"}, nil); code != ExitUsage {
		t.Fatalf("list bad --group-by expected exit 2, got %d", code)
	}

	// 4. show --outline text mode (including Verified-Before-Change, stale, superseded, heading subtree).
	code, out, _ = runCLI([]string{"knp", "--root", dir, "show", "--outline", "playbooks/ext.md"}, nil)
	if code != ExitOK || !strings.Contains(out, "Verified-Before-Change: true") || !strings.Contains(out, "Links:") {
		t.Fatalf("show --outline text failed code=%d out=%q", code, out)
	}
	code, out, _ = runCLI([]string{"knp", "--root", dir, "show", "--outline", "tables/orders.md#api"}, nil)
	if code != ExitOK || !strings.Contains(out, "Error Handling") || strings.Contains(out, "# CLI") {
		t.Fatalf("show --outline subtree failed code=%d out=%q", code, out)
	}
	code, _, errOut := runCLI([]string{"knp", "--root", dir, "show", "--follow-superseded", "tables/orders-v1.md"}, nil)
	if code != ExitOK || !strings.Contains(errOut, "followed superseded_by") {
		t.Fatalf("show --follow-superseded text advisory failed code=%d err=%q", code, errOut)
	}

	// 5. read text mode: full, max-chars truncation, omitted deprecated neighbor advisory, --include-deprecated, --edge-kind, errors.
	code, out, errOut = runCLI([]string{"knp", "--root", dir, "read", "--depth", "1", "--max-chars", "10", "playbooks/ext.md"}, nil)
	if code != ExitOK || !strings.Contains(out, "External Refs") || !strings.Contains(errOut, "stopped at --max-chars") || !strings.Contains(errOut, "omitted deprecated neighbor") {
		t.Fatalf("read text advisories failed code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI([]string{"knp", "--root", dir, "read", "--depth", "1", "--full", "--max-chars", "0", "--include-deprecated", "--edge-kind", "markdown_link", "playbooks/ext.md"}, nil)
	if code != ExitOK || !strings.Contains(out, "Legacy Orders") || errOut != "" {
		t.Fatalf("read --full --include-deprecated failed code=%d err=%q", code, errOut)
	}
	if code, _, _ := runCLI([]string{"knp", "--root", dir, "read", "tables/orders.md#api"}, nil); code != ExitUsage {
		t.Fatalf("read with #heading expected exit 2, got %d", code)
	}

	// 6. links text mode: outbound, inbound, both + --external, and index.md links.
	code, out, _ = runCLI([]string{"knp", "--root", dir, "links", "--external", "playbooks/ext.md"}, nil)
	if code != ExitOK || !strings.Contains(out, "Outbound") || !strings.Contains(out, "https://example.com/docs") {
		t.Fatalf("links text --external failed code=%d out=%q", code, out)
	}
	code, out, _ = runCLI([]string{"knp", "--root", dir, "links", "--direction", "outbound", "tables/index.md"}, nil)
	if code != ExitOK || !strings.Contains(out, "tables/orders.md") {
		t.Fatalf("links on index.md failed code=%d out=%q", code, out)
	}

	// 7. neighbors text mode: outbound, inbound, --paths-only, --edge-kind, errors.
	code, out, _ = runCLI([]string{"knp", "--root", dir, "neighbors", "--direction", "inbound", "--edge-kind", "superseded_by", "orders"}, nil)
	if code != ExitOK || !strings.Contains(out, "tables/orders-v1.md") {
		t.Fatalf("neighbors text failed code=%d out=%q", code, out)
	}
	code, out, _ = runCLI([]string{"knp", "--root", dir, "neighbors", "--paths-only", "--depth", "1", "orders"}, nil)
	if code != ExitOK || !strings.Contains(out, "tables/orders.md") {
		t.Fatalf("neighbors --paths-only failed code=%d out=%q", code, out)
	}
	if code, _, _ := runCLI([]string{"knp", "--root", dir, "neighbors", "--depth", "-1", "orders"}, nil); code != ExitUsage {
		t.Fatalf("neighbors --depth -1 expected exit 2, got %d", code)
	}
	if code, _, _ := runCLI([]string{"knp", "--root", dir, "neighbors", "--direction", "bad", "orders"}, nil); code != ExitUsage {
		t.Fatalf("neighbors bad direction expected exit 2, got %d", code)
	}

	// 8. graph text modes: mermaid, dot, --current, --prefix, --edge-kind, bad format.
	code, out, _ = runCLI([]string{"knp", "--root", dir, "graph", "--format", "mermaid", "--current"}, nil)
	if code != ExitOK || !strings.Contains(out, "graph LR") || strings.Contains(out, "Legacy Orders") {
		t.Fatalf("graph mermaid --current failed code=%d out=%q", code, out)
	}
	code, out, _ = runCLI([]string{"knp", "--root", dir, "graph", "--format", "dot", "--edge-kind", "markdown_link"}, nil)
	if code != ExitOK || !strings.Contains(out, "digraph knopher") || !strings.Contains(out, "->") {
		t.Fatalf("graph dot failed code=%d out=%q", code, out)
	}
	if code, _, _ := runCLI([]string{"knp", "--root", dir, "graph", "--format", "svg"}, nil); code != ExitUsage {
		t.Fatalf("graph bad format expected exit 2, got %d", code)
	}

	// 9. stats text mode + all facets + bad facet.
	code, out, _ = runCLI([]string{"knp", "--root", dir, "stats"}, nil)
	if code != ExitOK || !strings.Contains(out, "most linked to:") || !strings.Contains(out, "status") {
		t.Fatalf("stats text failed code=%d out=%q", code, out)
	}
	for _, f := range []string{"types", "status", "trust"} {
		if code, out, _ := runCLI([]string{"knp", "--root", dir, "stats", "--facet", f, "--json"}, nil); code != ExitOK || !strings.HasPrefix(strings.TrimSpace(out), "{") {
			t.Fatalf("stats --facet %s --json failed code=%d out=%q", f, code, out)
		}
	}
	if code, _, _ := runCLI([]string{"knp", "--root", dir, "stats", "--facet", "nope"}, nil); code != ExitUsage {
		t.Fatalf("stats bad facet expected exit 2, got %d", code)
	}

	// 10. validate text mode with policy flags + --check-links-from + LEAFCUTTER_AS_OF fallback + KNOPHER_ROOT.
	code, out, _ = runCLI([]string{"knp", "validate", "--require-field", "title", "--require-heading", "## MissingHeading"}, map[string]string{
		"KNOPHER_ROOT":     dir,
		"LEAFCUTTER_AS_OF": "2026-06-20",
	})
	if code != ExitOK || !strings.Contains(out, "policy/missing-heading") {
		t.Fatalf("validate text policy flags failed code=%d out=%q", code, out)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestCLIComprehensiveCoverage(t *testing.T) {
	// 1. Env defaults (nil Out/Err/Now/Getenv), detectProgName("/"), global flag edge cases, writeJSON error.
	if code := Run([]string{"/", "--version"}, Env{}); code != ExitOK {
		t.Fatalf("Run with nil Env fields expected 0, got %d", code)
	}
	if code, _, _ := runCLI([]string{"knopher", "--bogus-global"}, nil); code != ExitUsage {
		t.Fatalf("unknown global flag expected exit 2, got %d", code)
	}
	if code, _, _ := runCLI([]string{"knopher", "--root", "."}, nil); code != ExitUsage {
		t.Fatalf("no subcommand expected exit 2, got %d", code)
	}
	if code := Run([]string{"knopher", "--root", t.TempDir(), "validate", "--json"}, Env{Out: failingWriter{}, Err: &bytes.Buffer{}}); code != ExitUsage {
		t.Fatalf("writeJSON failure expected exit 2, got %d", code)
	}

	// 2. Walk-up stops at .git boundary and falls back to Wd when no ancestor index.md exists.
	gitRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(gitRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	subWd := filepath.Join(gitRepo, "sub")
	if err := os.MkdirAll(subWd, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, subWd, "note.md", "---\ntype: Note\n---\nNo trailing newline")
	var outBuf, errBuf bytes.Buffer
	code := Run([]string{"knp", "show", "note"}, Env{Out: &outBuf, Err: &errBuf, Wd: subWd})
	if code != ExitOK || !strings.HasSuffix(outBuf.String(), "\n") {
		t.Fatalf("walk-up stopping at .git + newline append failed: code=%d out=%q err=%q", code, outBuf.String(), errBuf.String())
	}

	// 3. Subcommand --help, unknown flags, bad arg counts, and unreadable --root across all subcommands.
	dir := makeFixtureBundle(t)
	badRoot := filepath.Join(dir, "no-such-root")
	for _, sub := range []string{"search", "list", "show", "read", "links", "neighbors", "graph", "stats", "validate"} {
		if c, _, _ := runCLI([]string{"knp", "--root", dir, sub, "--help"}, nil); c != ExitOK {
			t.Fatalf("%s --help expected 0, got %d", sub, c)
		}
		if c, _, _ := runCLI([]string{"knp", "--root", dir, sub, "--no-such-flag"}, nil); c != ExitUsage {
			t.Fatalf("%s --no-such-flag expected 2, got %d", sub, c)
		}
	}
	// Wrong positional arg counts & unreadable roots.
	usageCalls := [][]string{
		{"knp", "--root", dir, "show"},
		{"knp", "--root", dir, "read"},
		{"knp", "--root", dir, "read", "--depth", "-1", "orders"},
		{"knp", "--root", dir, "read", "--max-chars", "-1", "orders"},
		{"knp", "--root", dir, "links"},
		{"knp", "--root", dir, "neighbors"},
		{"knp", "--root", dir, "list", "extra"},
		{"knp", "--root", dir, "graph", "extra"},
		{"knp", "--root", dir, "stats", "extra"},
		{"knp", "--root", dir, "validate", "extra"},
		{"knp", "--root", badRoot, "search", "q"},
		{"knp", "--root", badRoot, "list"},
		{"knp", "--root", badRoot, "show", "a.md"},
		{"knp", "--root", badRoot, "read", "a.md"},
		{"knp", "--root", badRoot, "links", "a.md"},
		{"knp", "--root", badRoot, "neighbors", "a.md"},
		{"knp", "--root", badRoot, "graph"},
		{"knp", "--root", badRoot, "stats"},
	}
	for _, call := range usageCalls {
		if c, _, _ := runCLI(call, nil); c != ExitUsage {
			t.Fatalf("call %v expected exit 2, got %d", call, c)
		}
	}

	// 4. Rich bundle covering: root-level concept, Attested Computation, deprecated without superseded_by,
	// superseded_by cycle, malformed stale_after, concept with 0 headings, >10 concepts for hubs truncation,
	// symlink ref, absolute path ref, `--` flag terminator, relative --check-links-from.
	parent := t.TempDir()
	rich := filepath.Join(parent, "rich")
	writeFixture(t, rich, "root-note.md", "---\ntype: Note\ntitle: Root Note\n---\nNo headings here.\n")
	writeFixture(t, rich, "dep-solo.md", "---\ntype: Note\ntitle: Solo Deprecated\nstatus: deprecated\n---\n# Old\n")
	writeFixture(t, rich, "bad-stale.md", "---\ntype: Note\ntitle: Bad Stale\nstale_after: \"not-a-date\"\n---\n# Bad Stale\n")
	writeFixture(t, rich, "cyc-a.md", "---\ntype: Note\nstatus: deprecated\nsuperseded_by: /cyc-b.md\n---\n# A\n")
	writeFixture(t, rich, "cyc-b.md", "---\ntype: Note\nstatus: deprecated\nsuperseded_by: /cyc-a.md\n---\n# B\n")
	writeFixture(t, rich, "comp.md", "---\ntype: Attested Computation\ntitle: Comp\nruntime: sql\nattester:\n  resource: /att.py\n---\n# Computation\n\n```sql\nSELECT 1\n```\n")
	writeFixture(t, rich, "att.py", "# attester\n")
	writeFixture(t, rich, "sub/hub.md", "---\ntype: Hub\ntitle: Hub\ntags: [t1, t2]\nstale_after: \"2026-06-01T00:00:00Z\"\n---\n# Hub\n\nLinks to [dep](../dep-solo.md) and [root](../root-note.md).\n")
	for i := 0; i < 11; i++ {
		writeFixture(t, rich, fmt.Sprintf("many/n%02d.md", i), fmt.Sprintf("---\ntype: Leaf\ntitle: Leaf %d\n---\n# Leaf\n\nSee [hub](../sub/hub.md).\n", i))
	}
	if err := os.Symlink("root-note.md", filepath.Join(rich, "root-sym.md")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, parent, "LINKS.md", "See [hub](rich/sub/hub.md#hub).\n")

	runRich := func(args []string) (int, string, string) {
		var out, errB bytes.Buffer
		c := Run(args, Env{
			Out: &out,
			Err: &errB,
			Now: func() time.Time { return time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC) },
			Wd:  parent,
		})
		return c, out.String(), errB.String()
	}

	// Forgiving ref edges: empty, escaping `..`, symlink, absolute path, root `.` without index.md, conceptsOnly on non-concept.
	if c, _, _ := runRich([]string{"knp", "--root", "rich", "show", ""}); c != ExitFail {
		t.Fatalf("empty ref expected exit 1, got %d", c)
	}
	if c, _, _ := runRich([]string{"knp", "--root", "rich", "show", "../outside.md"}); c != ExitFail {
		t.Fatalf("escaping ref expected exit 1, got %d", c)
	}
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "show", "--outline", "root-sym.md"}); c != ExitOK || !strings.Contains(out, "(no headings)") {
		t.Fatalf("symlink ref + no-headings outline failed: c=%d out=%q", c, out)
	}
	if c, _, _ := runRich([]string{"knp", "--root", "rich", "show", filepath.Join(rich, "root-note.md")}); c != ExitOK {
		t.Fatalf("absolute path ref failed: %d", c)
	}
	if c, _, _ := runRich([]string{"knp", "--root", "rich", "read", "missing-concept"}); c != ExitFail {
		t.Fatalf("read missing concept expected exit 1, got %d", c)
	}
	if c, _, _ := runRich([]string{"knp", "--root", "rich", "neighbors", "missing-concept"}); c != ExitFail {
		t.Fatalf("neighbors missing concept expected exit 1, got %d", c)
	}

	// Show: Attested Computation + heading JSON, cycle error, solo deprecated advisory, malformed stale advisory, stale outline.
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "show", "--json", "comp.md#computation"}); c != ExitOK || !strings.Contains(out, `"attestable": true`) {
		t.Fatalf("show attested computation JSON failed: c=%d out=%q", c, out)
	}
	if c, _, errOut := runRich([]string{"knp", "--root", "rich", "show", "--follow-superseded", "cyc-a.md"}); c != ExitFail || !strings.Contains(errOut, "cycle") {
		t.Fatalf("follow-superseded cycle expected exit 1, got c=%d err=%q", c, errOut)
	}
	if c, _, errOut := runRich([]string{"knp", "--root", "rich", "show", "dep-solo.md"}); c != ExitOK || !strings.Contains(errOut, "is deprecated") {
		t.Fatalf("solo deprecated advisory failed: c=%d err=%q", c, errOut)
	}
	if c, _, errOut := runRich([]string{"knp", "--root", "rich", "show", "bad-stale.md"}); c != ExitOK || !strings.Contains(errOut, "malformed stale_after") {
		t.Fatalf("malformed stale advisory failed: c=%d err=%q", c, errOut)
	}
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "show", "--outline", "sub/hub.md"}); c != ExitOK || !strings.Contains(out, "Stale: true") {
		t.Fatalf("stale outline failed: c=%d out=%q", c, out)
	}

	// Read: text mode neighbor description list + solo deprecated omission advisory.
	if c, out, errOut := runRich([]string{"knp", "--root", "rich", "read", "--depth", "1", "sub/hub.md"}); c != ExitOK || !strings.Contains(out, "Linked concepts") || !strings.Contains(errOut, "dep-solo.md") {
		t.Fatalf("read text neighbor descriptions failed: c=%d out=%q err=%q", c, out, errOut)
	}

	// List: --group-by dir with root-level concept, --type/--status/--tag mismatch -> text "No concepts match.", --prefix "."
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "list", "--group-by", "dir", "--prefix", "."}); c != ExitOK || !strings.Contains(out, "root-note.md") {
		t.Fatalf("list --group-by dir root-level failed: c=%d out=%q", c, out)
	}
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "list", "--type", "Hub", "--status", "draft"}); c != ExitOK || !strings.Contains(out, "No concepts match.") {
		t.Fatalf("list 0 matches text failed: c=%d out=%q", c, out)
	}
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "list", "--tag", "missing", "--tag", ""}); c != ExitOK || !strings.Contains(out, "No concepts match.") {
		t.Fatalf("list tag mismatch failed: c=%d out=%q", c, out)
	}
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "list", "--prefix", "sub"}); c != ExitOK || !strings.Contains(out, "stale") {
		t.Fatalf("list text stale badge failed: c=%d out=%q", c, out)
	}

	// Search with `--` terminator and stale/superseded badges in text mode.
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "search", "--prefix", "sub", "--", "hub"}); c != ExitOK || !strings.Contains(out, "stale") {
		t.Fatalf("search -- terminator failed: c=%d out=%q", c, out)
	}
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "search", "cyc"}); c != ExitOK || !strings.Contains(out, "superseded_by=") {
		t.Fatalf("search superseded badge failed: c=%d out=%q", c, out)
	}

	// Graph with --json flag and --prefix filtering.
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "graph", "--json", "--prefix", "sub"}); c != ExitOK || !strings.Contains(out, "sub/hub.md") {
		t.Fatalf("graph --json --prefix failed: c=%d out=%q", c, out)
	}

	// Stats on unversioned/untitled bundle with >10 hubs, stale, orphans + facet text.
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "stats"}); c != ExitOK || !strings.Contains(out, "OKF undeclared") || !strings.Contains(out, "most linked to:") {
		t.Fatalf("stats unversioned text failed: c=%d out=%q", c, out)
	}
	if c, out, _ := runRich([]string{"knp", "--root", "rich", "stats", "--facet", "tags"}); c != ExitOK || !strings.Contains(out, "t1") {
		t.Fatalf("stats --facet tags text failed: c=%d out=%q", c, out)
	}

	// Validate with relative --check-links-from resolved against Wd.
	if c, _, _ := runRich([]string{"knp", "--root", "rich", "validate", "--check-links-from", "LINKS.md"}); c != ExitOK {
		t.Fatalf("validate relative --check-links-from expected 0, got %d", c)
	}

	// Show root index via `.` when root index.md exists.
	if c, out, _ := runCLI([]string{"knp", "--root", dir, "show", "--outline", "."}, nil); c != ExitOK || !strings.Contains(out, "Path: index.md") {
		t.Fatalf("show '.' root index failed: c=%d out=%q", c, out)
	}

	// Leading `./` prefix works identically in search, list, and graph, and headings containing `/` resolve cleanly.
	writeFixture(t, dir, "tables/slash.md", "---\ntype: Guide\ntitle: Slash Headings\n---\n\n## CI/CD\n\nPipeline details.\n")
	if c, out, _ := runCLI([]string{"knp", "--root", dir, "search", "--prefix", "./tables", "--paths-only", "orders"}, nil); c != ExitOK || !strings.Contains(out, "tables/orders.md") || strings.Contains(out, "playbooks/") {
		t.Fatalf("search --prefix ./tables failed: c=%d out=%q", c, out)
	}
	if c, out, _ := runCLI([]string{"knp", "--root", dir, "list", "--prefix", "./tables/", "--paths-only"}, nil); c != ExitOK || !strings.Contains(out, "tables/orders.md") || strings.Contains(out, "playbooks/") {
		t.Fatalf("list --prefix ./tables/ failed: c=%d out=%q", c, out)
	}
	if c, out, _ := runCLI([]string{"knp", "--root", dir, "graph", "--json", "--prefix", "./tables"}, nil); c != ExitOK || !strings.Contains(out, "tables/orders.md") || strings.Contains(out, "playbooks/") {
		t.Fatalf("graph --prefix ./tables failed: c=%d out=%q", c, out)
	}
	if c, out, errOut := runCLI([]string{"knp", "--root", dir, "show", "tables/slash.md#CI/CD"}, nil); c != ExitOK || !strings.Contains(out, "Pipeline details.") {
		t.Fatalf("show heading with '/' failed: c=%d out=%q err=%q", c, out, errOut)
	}
}

func BenchmarkColdScan1000Notes(b *testing.B) {
	dir := b.TempDir()
	rootIndex := "---\nokf_version: \"0.3\"\ntitle: Large Synthetic Vault\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(rootIndex), 0o644); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		sub := fmt.Sprintf("domain-%02d", i%20)
		fullDir := filepath.Join(dir, sub)
		if err := os.MkdirAll(fullDir, 0o755); err != nil {
			b.Fatal(err)
		}
		target := fmt.Sprintf("../domain-%02d/note-%04d.md", (i+1)%20, (i+1)%1000)
		content := fmt.Sprintf(`---
type: Concept
title: Synthetic Concept %04d
description: Synthetic benchmark note number %d covering revenue and orders.
tags: [bench, domain-%02d]
status: stable
generated: { by: "bench/gen", at: "2026-06-01T00:00:00Z" }
verified: { by: "human:bench", at: "2026-06-10T00:00:00Z" }
stale_after: "2026-12-31T00:00:00Z"
---

# Overview

This is synthetic note %04d. It links to [next note](%s).

## Details

Some detailed operational text about billing, orders, latency, and freshness metrics.
`, i, i, i%20, i, target)
		if err := os.WriteFile(filepath.Join(fullDir, fmt.Sprintf("note-%04d.md", i)), []byte(content), 0o644); err != nil {
			b.Fatal(err)
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		code, _, errOut := runCLI([]string{"knopher", "--root", dir, "search", "revenue latency", "--json"}, nil)
		if code != ExitOK {
			b.Fatalf("benchmark search failed code=%d err=%s", code, errOut)
		}
	}
}

func TestSingleRootGoldenCompatibility(t *testing.T) {
	dir := makeFixtureBundle(t)

	// 1. Single-root search text golden (exact byte equality).
	wantText := "1. tables/orders.md  (0.2714)\n" +
		"   Customer Orders  [BigQuery Table | stable | human-reviewed]\n" +
		"   One row per completed customer order.\n" +
		"2. playbooks/freshness.md  (0.1594)\n" +
		"   Freshness Alert Runbook  [Playbook | stable | machine-confirmed | stale]\n" +
		"   Trigger Orders lagged behind SLA.[^orders-src] Check [orders](../tables/orders.md#error-handling). [^orders-src]: Customer Orders\n" +
		"3. tables/orders-v1.md  (0.0968)\n" +
		"   Legacy Orders  [BigQuery Table | deprecated | unverified | superseded_by=tables/orders.md]\n" +
		"   Legacy Superseded by [Customer Orders](orders.md).\n"
	code, out, errOut := runCLI([]string{"knopher", "--root", dir, "search", "orders"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("single-root search text failed code=%d err=%q", code, errOut)
	}
	if out != wantText {
		t.Fatalf("single-root search text golden mismatch:\ngot:\n%s\nwant:\n%s", out, wantText)
	}

	// 2. Single-root search --paths-only golden (exact byte equality).
	wantPaths := "tables/orders.md\nplaybooks/freshness.md\ntables/orders-v1.md\n"
	code, out, errOut = runCLI([]string{"knopher", "--root", dir, "search", "--paths-only", "orders"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("single-root search --paths-only failed code=%d err=%q", code, errOut)
	}
	if out != wantPaths {
		t.Fatalf("single-root search --paths-only golden mismatch:\ngot:\n%q\nwant:\n%q", out, wantPaths)
	}

	// 3. Single-root search --json golden (exact byte equality; no "roots" or "root" keys).
	wantJSON := "{\n" +
		"  \"query\": \"orders\",\n" +
		"  \"total\": 3,\n" +
		"  \"results\": [\n" +
		"    {\n" +
		"      \"path\": \"tables/orders.md\",\n" +
		"      \"title\": \"Customer Orders\",\n" +
		"      \"type\": \"BigQuery Table\",\n" +
		"      \"status\": \"stable\",\n" +
		"      \"stale\": false,\n" +
		"      \"trust_tier\": \"human-reviewed\",\n" +
		"      \"superseded_by\": \"\",\n" +
		"      \"score\": 0.2714,\n" +
		"      \"snippet\": \"One row per completed customer order.\"\n" +
		"    },\n" +
		"    {\n" +
		"      \"path\": \"playbooks/freshness.md\",\n" +
		"      \"title\": \"Freshness Alert Runbook\",\n" +
		"      \"type\": \"Playbook\",\n" +
		"      \"status\": \"stable\",\n" +
		"      \"stale\": true,\n" +
		"      \"trust_tier\": \"machine-confirmed\",\n" +
		"      \"superseded_by\": \"\",\n" +
		"      \"score\": 0.1594,\n" +
		"      \"snippet\": \"Trigger Orders lagged behind SLA.[^orders-src] Check [orders](../tables/orders.md#error-handling). [^orders-src]: Customer Orders\"\n" +
		"    },\n" +
		"    {\n" +
		"      \"path\": \"tables/orders-v1.md\",\n" +
		"      \"title\": \"Legacy Orders\",\n" +
		"      \"type\": \"BigQuery Table\",\n" +
		"      \"status\": \"deprecated\",\n" +
		"      \"stale\": false,\n" +
		"      \"trust_tier\": \"unverified\",\n" +
		"      \"superseded_by\": \"tables/orders.md\",\n" +
		"      \"score\": 0.0968,\n" +
		"      \"snippet\": \"Legacy Superseded by [Customer Orders](orders.md).\"\n" +
		"    }\n" +
		"  ]\n" +
		"}\n"
	code, out, errOut = runCLI([]string{"knopher", "--root", dir, "search", "--json", "orders"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("single-root search --json failed code=%d err=%q", code, errOut)
	}
	if out != wantJSON {
		t.Fatalf("single-root search --json golden mismatch:\ngot:\n%s\nwant:\n%s", out, wantJSON)
	}

	// 4. Single-root stats --json preserves absolute trailing-slash --root untouched (no filepath.Clean).
	trailingRoot := dir + string(filepath.Separator)
	code, out, errOut = runCLI([]string{"knopher", "--root", trailingRoot, "stats", "--json"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("single-root stats --json failed code=%d err=%q", code, errOut)
	}
	var st statsJSONEnvelope
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatalf("invalid stats JSON: %v", err)
	}
	if st.Root != trailingRoot {
		t.Fatalf("single-root stats --json modified root: got %q, want %q", st.Root, trailingRoot)
	}

	// 5. Blank --root is ignored and falls back to $KNOPHER_ROOT as before.
	code, out, errOut = runCLI([]string{"knp", "--root", "", "--root", "   ", "search", "--paths-only", "orders"}, map[string]string{
		"KNOPHER_ROOT": dir,
	})
	if code != ExitOK || errOut != "" || out != wantPaths {
		t.Fatalf("blank --root fallback failed: code=%d err=%q out=%q", code, errOut, out)
	}

	// 6. $KNOPHER_ROOT is NOT split on ':' (single literal path containing ':' works).
	if runtime.GOOS != "windows" {
		colonDir := filepath.Join(t.TempDir(), "Notes 2024:25", "wiki")
		writeFixture(t, colonDir, "index.md", "---\nokf_version: \"0.3\"\n---\n")
		writeFixture(t, colonDir, "notes/item.md", "---\ntype: Note\ntitle: Colon Path Item\n---\nLiteral colon root test.\n")
		code, out, errOut = runCLI([]string{"knp", "search", "--paths-only", "colon"}, map[string]string{
			"KNOPHER_ROOT": colonDir,
		})
		if code != ExitOK || errOut != "" || strings.TrimSpace(out) != "notes/item.md" {
			t.Fatalf("$KNOPHER_ROOT with literal ':' failed: code=%d err=%q out=%q", code, errOut, out)
		}
	}
}

func TestMultiRootSearchCoreAndOutputFormats(t *testing.T) {
	parent := t.TempDir()
	dirA := filepath.Join(parent, "commerce-wiki")
	dirB := filepath.Join(parent, "analytics-wiki")

	writeFixture(t, dirA, "index.md", "---\nokf_version: \"0.3\"\ntitle: Commerce\n---\n")
	writeFixture(t, dirA, "tables/orders.md", `---
type: BigQuery Table
title: Customer Orders
description: One row per completed customer order.
tags: [sales, orders]
status: stable
---

# Orders

Canonical customer orders table with refund reconciliation.
`)
	writeFixture(t, dirA, "guides/billing.md", `---
type: Guide
title: Billing Guide
description: Monthly invoice pipeline.
tags: [billing]
status: stable
---

Billing settlement guide.
`)

	writeFixture(t, dirB, "index.md", "---\nokf_version: \"0.3\"\ntitle: Analytics\n---\n")
	writeFixture(t, dirB, "tables/orders.md", `---
type: BigQuery Table
title: Customer Orders
description: One row per completed customer order.
tags: [sales, orders]
status: stable
---

# Orders

Canonical customer orders table with refund reconciliation.
`)
	writeFixture(t, dirB, "models/churn.md", `---
type: Model
title: Churn Forecast
description: Weekly customer churn metrics.
tags: [analytics]
status: stable
---

Predicts customer churn from retention cohorts.
`)

	runAt := func(wd string, args []string) (int, string, string) {
		var out, errB bytes.Buffer
		c := Run(args, Env{
			Out: &out,
			Err: &errB,
			Now: func() time.Time { return time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC) },
			Wd:  wd,
		})
		return c, out.String(), errB.String()
	}

	// Row #2 + #5: Repeatable --root dirA --root dirB search --json with colliding path.
	code, out, errOut := runAt(parent, []string{"knp", "--root", "commerce-wiki", "--root", "analytics-wiki", "search", "--json", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("multi-root search --json failed: code=%d err=%q", code, errOut)
	}
	var mr multiRootSearchJSON
	if err := json.Unmarshal([]byte(out), &mr); err != nil {
		t.Fatalf("invalid multi-root JSON: %v\n%s", err, out)
	}
	wantRoots := []string{filepath.ToSlash(dirA), filepath.ToSlash(dirB)}
	if len(mr.Roots) != 2 || mr.Roots[0] != wantRoots[0] || mr.Roots[1] != wantRoots[1] {
		t.Fatalf("unexpected roots: got %v, want %v", mr.Roots, wantRoots)
	}
	if mr.Total != 2 || len(mr.Results) != 2 {
		t.Fatalf("expected 2 colliding-path hits, got %+v", mr)
	}
	if mr.Results[0].Score != mr.Results[1].Score {
		t.Fatalf("expected identical docs across roots to score equally: %.4f vs %.4f", mr.Results[0].Score, mr.Results[1].Score)
	}
	if mr.Results[0].Root != wantRoots[0] || mr.Results[1].Root != wantRoots[1] {
		t.Fatalf("expected tie-break by --root order [A, B], got [%q, %q]", mr.Results[0].Root, mr.Results[1].Root)
	}
	if mr.Results[0].Path != "tables/orders.md" || mr.Results[1].Path != "tables/orders.md" {
		t.Fatalf("expected bundle-relative paths in JSON, got %q and %q", mr.Results[0].Path, mr.Results[1].Path)
	}

	// Reversed --root order reverses tie-break deterministically.
	code, out, errOut = runAt(parent, []string{"knp", "--root", "analytics-wiki", "--root", "commerce-wiki", "search", "--json", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("reversed multi-root search --json failed: code=%d err=%q", code, errOut)
	}
	var mrRev multiRootSearchJSON
	if err := json.Unmarshal([]byte(out), &mrRev); err != nil {
		t.Fatalf("invalid reversed JSON: %v", err)
	}
	if mrRev.Results[0].Root != wantRoots[1] || mrRev.Results[1].Root != wantRoots[0] {
		t.Fatalf("expected reversed tie-break [B, A], got [%q, %q]", mrRev.Results[0].Root, mrRev.Results[1].Root)
	}

	// Row #5 text and --paths-only with colliding paths.
	code, out, errOut = runAt(parent, []string{"knopher", "--root", "commerce-wiki", "--root", "analytics-wiki", "search", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("multi-root search text failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, "1. [commerce-wiki] tables/orders.md") || !strings.Contains(out, "2. [analytics-wiki] tables/orders.md") {
		t.Fatalf("expected [label] path text prefix, got:\n%s", out)
	}
	code, out, errOut = runAt(parent, []string{"knopher", "--root", "commerce-wiki", "--root", "analytics-wiki", "search", "--paths-only", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("multi-root search --paths-only failed: code=%d err=%q", code, errOut)
	}
	if out != "commerce-wiki/tables/orders.md\nanalytics-wiki/tables/orders.md\n" {
		t.Fatalf("unexpected --paths-only output:\n%q", out)
	}

	// Global --limit truncation across roots.
	code, out, errOut = runAt(parent, []string{"knopher", "--root", "commerce-wiki", "--root", "analytics-wiki", "search", "--limit", "1", "orders"})
	if code != ExitOK || errOut != "" || !strings.Contains(out, "Showing 1 of 2 matches.") {
		t.Fatalf("expected global --limit truncation notice, got code=%d err=%q out=%q", code, errOut, out)
	}

	// Row #3: All hits from only 1 of 2 roots -> multi-root output STILL active.
	code, out, errOut = runAt(parent, []string{"knp", "--root", "commerce-wiki", "--root", "analytics-wiki", "search", "--json", "churn"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("single-matching-root search failed: code=%d err=%q", code, errOut)
	}
	var mrOne multiRootSearchJSON
	if err := json.Unmarshal([]byte(out), &mrOne); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(mrOne.Roots) != 2 || mrOne.Total != 1 || mrOne.Results[0].Root != wantRoots[1] || mrOne.Results[0].Path != "models/churn.md" {
		t.Fatalf("expected multi-root attribution when only root B matches: %+v", mrOne)
	}

	// Row #4: Zero matches in multi-root search (json, text, --paths-only).
	code, out, errOut = runAt(parent, []string{"knp", "--root", "commerce-wiki", "--root", "analytics-wiki", "search", "--json", "zzzznomatch"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("multi-root 0 matches JSON failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, `"roots": [`) || !strings.Contains(out, `"results": []`) || !strings.Contains(out, `"total": 0`) {
		t.Fatalf("expected roots and empty results array in 0-match JSON, got:\n%s", out)
	}
	code, out, errOut = runAt(parent, []string{"knp", "--root", "commerce-wiki", "--root", "analytics-wiki", "search", "zzzznomatch"})
	if code != ExitOK || errOut != "" || out != "No results for \"zzzznomatch\".\n" {
		t.Fatalf("multi-root 0 matches text got code=%d err=%q out=%q", code, errOut, out)
	}
	code, out, errOut = runAt(parent, []string{"knp", "--root", "commerce-wiki", "--root", "analytics-wiki", "search", "--paths-only", "zzzznomatch"})
	if code != ExitOK || errOut != "" || out != "" {
		t.Fatalf("multi-root 0 matches --paths-only got code=%d err=%q out=%q", code, errOut, out)
	}

	// Row #6: Root equal to Wd + dot-dir root (--root . --root .notes/wiki).
	repoWithNotes := t.TempDir()
	writeFixture(t, repoWithNotes, "index.md", "---\nokf_version: \"0.3\"\n---\n")
	writeFixture(t, repoWithNotes, "docs/main.md", "---\ntype: Guide\ntitle: Main Widget\n---\nWidget overview.\n")
	writeFixture(t, repoWithNotes, ".notes/wiki/index.md", "---\nokf_version: \"0.3\"\n---\n")
	writeFixture(t, repoWithNotes, ".notes/wiki/scratch/note.md", "---\ntype: Note\ntitle: Scratch Widget\n---\nWidget scratchpad.\n")

	code, out, errOut = runAt(repoWithNotes, []string{"knp", "--root", ".", "--root", ".notes/wiki", "search", "--paths-only", "widget"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("dot-dir multi-root --paths-only failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, "./docs/main.md\n") || !strings.Contains(out, ".notes/wiki/scratch/note.md\n") {
		t.Fatalf("expected ./ prefix for '.' root and .notes/wiki/ prefix for dot root, got:\n%s", out)
	}
	code, out, errOut = runAt(repoWithNotes, []string{"knp", "--root", ".", "--root", ".notes/wiki", "search", "widget"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("dot-dir multi-root text failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, "[.] docs/main.md") || !strings.Contains(out, "[.notes/wiki] scratch/note.md") {
		t.Fatalf("expected [.] and [.notes/wiki] labels in text output, got:\n%s", out)
	}

	// Row #7: External roots outside Wd sharing basename (/tmp/.../x/wiki, /tmp/.../y/wiki).
	extParent := t.TempDir()
	extX := filepath.Join(extParent, "x", "wiki")
	extY := filepath.Join(extParent, "y", "wiki")
	otherWd := filepath.Join(extParent, "work")
	if err := os.MkdirAll(otherWd, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, extX, "a.md", "---\ntype: Note\ntitle: External Alpha\n---\nExternal beacon.\n")
	writeFixture(t, extY, "b.md", "---\ntype: Note\ntitle: External Beta\n---\nExternal beacon.\n")
	code, out, errOut = runAt(otherWd, []string{"knp", "--root", extX, "--root", extY, "search", "beacon"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("external shared-basename search failed: code=%d err=%q", code, errOut)
	}
	if !strings.Contains(out, "["+filepath.ToSlash(extX)+"] a.md") || !strings.Contains(out, "["+filepath.ToSlash(extY)+"] b.md") {
		t.Fatalf("expected injective full-path labels for external roots, got:\n%s", out)
	}

	// Row #8 (adjusted per Opus #6): Duplicate roots deduplicate corpus, keep multi-root output mode.
	code, out, errOut = runAt(parent, []string{"knp", "--root", "commerce-wiki", "--root", dirA, "search", "--json", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("duplicate-root search failed: code=%d err=%q", code, errOut)
	}
	var mrDup multiRootSearchJSON
	if err := json.Unmarshal([]byte(out), &mrDup); err != nil {
		t.Fatalf("invalid duplicate-root JSON: %v\n%s", err, out)
	}
	if len(mrDup.Roots) != 1 || mrDup.Roots[0] != wantRoots[0] || mrDup.Total != 1 || len(mrDup.Results) != 1 || mrDup.Results[0].Root != wantRoots[0] {
		t.Fatalf("expected deduplicated corpus with multi-root schema active, got: %+v", mrDup)
	}

	// Blank --root ignored: "--root '' --root commerce-wiki" stays single-root; "--root '' --root A --root B" is multi-root.
	code, out, errOut = runAt(parent, []string{"knp", "--root", "", "--root", "commerce-wiki", "search", "--json", "orders"})
	if code != ExitOK || errOut != "" || strings.Contains(out, `"roots"`) {
		t.Fatalf("blank + single --root should stay single-root mode, got code=%d err=%q out=%s", code, errOut, out)
	}

	// fPath & --prefix isolation from root directory name: root named "orders-team/wiki" must NOT match query "orders" or --prefix orders-team.
	isoParent := t.TempDir()
	ordersNamedRoot := filepath.Join(isoParent, "orders-team", "wiki")
	otherRoot := filepath.Join(isoParent, "other-team", "wiki")
	writeFixture(t, ordersNamedRoot, "hr/holidays.md", "---\ntype: Policy\ntitle: Company Holidays\n---\nAnnual paid holidays.\n")
	writeFixture(t, otherRoot, "tables/invoices.md", "---\ntype: Table\ntitle: Invoices\n---\nMonthly customer invoices.\n")
	code, out, errOut = runAt(isoParent, []string{"knp", "--root", ordersNamedRoot, "--root", otherRoot, "search", "--json", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("fPath isolation search failed: code=%d err=%q", code, errOut)
	}
	var mrIso multiRootSearchJSON
	if err := json.Unmarshal([]byte(out), &mrIso); err != nil {
		t.Fatalf("invalid isolation JSON: %v", err)
	}
	if mrIso.Total != 0 {
		t.Fatalf("root directory name 'orders-team' must not match query 'orders', got %+v", mrIso)
	}
	code, out, errOut = runAt(isoParent, []string{"knp", "--root", ordersNamedRoot, "--root", otherRoot, "search", "--prefix", "orders-team", "--json", "holidays"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("prefix isolation search failed: code=%d err=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &mrIso); err != nil || mrIso.Total != 0 {
		t.Fatalf("--prefix must only match bundle-relative paths, got %+v", mrIso)
	}
}

func TestMultiRootSearchRankingErrorsIsolationAndRoundTrip(t *testing.T) {
	parent := t.TempDir()
	dirA := filepath.Join(parent, "root-a")
	dirB := filepath.Join(parent, "root-b")
	emptyDir := filepath.Join(parent, "empty")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFixture(t, dirA, "index.md", "---\nokf_version: \"0.3\"\n---\n")
	writeFixture(t, dirA, "README.md", "# Readme\nNon-concept in v0.3 bundle mentioning aurora.\n")
	writeFixture(t, dirA, "tables/orders.md", `---
type: BigQuery Table
title: Customer Orders
description: Orders fact table.
tags: [sales]
status: stable
---

Orders processing pipeline.
`)

	// Root B uses legacy OKF 0.2 with bare superseded_by path resolution.
	writeFixture(t, dirB, "index.md", "---\nokf_version: \"0.2\"\n---\n")
	writeFixture(t, dirB, "tables/orders.md", `---
type: Table
title: Orders v2
status: stable
---

Current orders schema.
`)
	writeFixture(t, dirB, "tables/legacy.md", `---
type: Table
title: Legacy Orders
status: deprecated
superseded_by: tables/orders.md
---

Deprecated aurora orders schema.
`)
	writeFixture(t, dirB, "ops/deploy.md", `---
type: Playbook
title: Deploy Runbook
status: stable
---

Standard deployment checklist.
`)

	runAt := func(wd string, args []string) (int, string, string) {
		var out, errB bytes.Buffer
		c := Run(args, Env{
			Out: &out,
			Err: &errB,
			Now: func() time.Time { return time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC) },
			Wd:  wd,
		})
		return c, out.String(), errB.String()
	}

	// Row #15 + Opus #12: Adding an empty root does NOT change any BM25F score.
	code, outSolo, errOut := runAt(parent, []string{"knp", "--root", dirA, "search", "--json", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("solo search failed: code=%d err=%q", code, errOut)
	}
	var soloEnv searchJSONEnvelope
	if err := json.Unmarshal([]byte(outSolo), &soloEnv); err != nil {
		t.Fatalf("unmarshal solo: %v", err)
	}

	code, outWithEmpty, errOut := runAt(parent, []string{"knp", "--root", dirA, "--root", emptyDir, "search", "--json", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("with-empty search failed: code=%d err=%q", code, errOut)
	}
	var emptyEnv multiRootSearchJSON
	if err := json.Unmarshal([]byte(outWithEmpty), &emptyEnv); err != nil {
		t.Fatalf("unmarshal with-empty: %v", err)
	}
	if len(emptyEnv.Roots) != 2 || len(emptyEnv.Results) != 1 || emptyEnv.Results[0].Score != soloEnv.Results[0].Score {
		t.Fatalf("adding empty root changed score: solo=%.4f withEmpty=%+v", soloEnv.Results[0].Score, emptyEnv)
	}

	// Opus #12: Adding a non-empty root shifts scores (proving unified corpus).
	code, outBoth, errOut := runAt(parent, []string{"knp", "--root", dirA, "--root", dirB, "search", "--json", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("both-roots search failed: code=%d err=%q", code, errOut)
	}
	var bothEnv multiRootSearchJSON
	if err := json.Unmarshal([]byte(outBoth), &bothEnv); err != nil {
		t.Fatalf("unmarshal both: %v", err)
	}
	var rootAScore float64
	for _, h := range bothEnv.Results {
		if h.Root == filepath.ToSlash(dirA) && h.Path == "tables/orders.md" {
			rootAScore = h.Score
		}
	}
	if rootAScore == 0 || rootAScore == soloEnv.Results[0].Score {
		t.Fatalf("expected non-empty second root to shift root A score (solo=%.4f, unified=%.4f)", soloEnv.Results[0].Score, rootAScore)
	}

	// Opus #12: Filters (--tag) do NOT alter unified corpus IDF/scores.
	code, outFiltered, errOut := runAt(parent, []string{"knp", "--root", dirA, "--root", dirB, "search", "--tag", "sales", "--json", "orders"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("filtered multi-root search failed: code=%d err=%q", code, errOut)
	}
	var filtEnv multiRootSearchJSON
	if err := json.Unmarshal([]byte(outFiltered), &filtEnv); err != nil {
		t.Fatalf("unmarshal filtered: %v", err)
	}
	if len(filtEnv.Results) != 1 || filtEnv.Results[0].Score != rootAScore {
		t.Fatalf("expected filter not to change score: unfiltered=%.4f filtered=%+v", rootAScore, filtEnv.Results)
	}

	// Row #16: Mixed OKF versions across roots (v0.3 skips README.md; v0.2 resolves bare superseded_by).
	code, outMixed, errOut := runAt(parent, []string{"knp", "--root", dirA, "--root", dirB, "search", "--json", "aurora"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("mixed-version search failed: code=%d err=%q", code, errOut)
	}
	var mixedEnv multiRootSearchJSON
	if err := json.Unmarshal([]byte(outMixed), &mixedEnv); err != nil {
		t.Fatalf("unmarshal mixed: %v", err)
	}
	if mixedEnv.Total != 1 || mixedEnv.Results[0].Root != filepath.ToSlash(dirB) || mixedEnv.Results[0].Path != "tables/legacy.md" || mixedEnv.Results[0].SupersededBy != "tables/orders.md" {
		t.Fatalf("mixed-version isolation failed: %+v", mixedEnv)
	}

	// Row #19: Follow-up workflow round-trip: search --json -> show, and search --paths-only -> show.
	hit := mixedEnv.Results[0]
	code, showOut, errOut := runAt(parent, []string{"knp", "--root", hit.Root, "show", "--json", hit.Path})
	if code != ExitOK || errOut != "" || !strings.Contains(showOut, `"Legacy Orders"`) {
		t.Fatalf("JSON round-trip show failed: code=%d err=%q out=%s", code, errOut, showOut)
	}
	code, pathsOut, errOut := runAt(parent, []string{"knp", "--root", "root-a", "--root", "root-b", "search", "--paths-only", "aurora"})
	if code != ExitOK || errOut != "" {
		t.Fatalf("paths-only round-trip search failed: code=%d err=%q", code, errOut)
	}
	line := strings.TrimSpace(pathsOut)
	code, showOut, errOut = runAt(parent, []string{"knp", "--root", "root-b", "show", "--json", line})
	if code != ExitOK || errOut != "" || !strings.Contains(showOut, `"Legacy Orders"`) {
		t.Fatalf("paths-only round-trip show failed for line %q: code=%d err=%q out=%s", line, code, errOut, showOut)
	}

	// Row #9: Nested non-dot roots rejected in both orders with exit 2 and empty stdout.
	nestedChild := filepath.Join(dirA, "nested-wiki")
	writeFixture(t, nestedChild, "n.md", "---\ntype: Note\n---\nNested.\n")
	for _, pair := range [][]string{{dirA, nestedChild}, {nestedChild, dirA}} {
		c, o, e := runAt(parent, []string{"knp", "--root", pair[0], "--root", pair[1], "search", "orders"})
		if c != ExitUsage || o != "" || !strings.Contains(e, "overlapping bundle roots") {
			t.Fatalf("nested roots %v expected exit 2 + overlapping error, got code=%d out=%q err=%q", pair, c, o, e)
		}
	}

	// Row #10: External dir symlink inside dirA pointing to dirB is allowed and indexed once.
	if runtime.GOOS != "windows" {
		symB := filepath.Join(dirA, "sym-b")
		if err := os.Symlink(dirB, symB); err != nil {
			t.Fatal(err)
		}
		c, o, e := runAt(parent, []string{"knp", "--root", dirA, "--root", symB, "search", "--json", "deploy"})
		if c != ExitOK || e != "" {
			t.Fatalf("external dir symlink search failed: code=%d err=%q", c, e)
		}
		var symEnv multiRootSearchJSON
		if err := json.Unmarshal([]byte(o), &symEnv); err != nil || symEnv.Total != 1 {
			t.Fatalf("expected deploy indexed exactly once, got %+v", symEnv)
		}
	}

	// Row #14: Missing second root and regular-file root -> exit 2, BundleIOError format, empty stdout.
	missingDir := filepath.Join(parent, "does-not-exist")
	regFile := filepath.Join(dirA, "README.md")
	for _, bad := range []string{missingDir, regFile} {
		c, o, e := runAt(parent, []string{"knp", "--root", dirA, "--root", bad, "search", "orders"})
		if c != ExitUsage || o != "" || !strings.Contains(e, "cannot open bundle root") {
			t.Fatalf("bad root %q expected exit 2 + BundleIOError, got code=%d out=%q err=%q", bad, c, o, e)
		}
	}

	// Row #17: --help succeeds even with missing or multiple --root values.
	for _, args := range [][]string{
		{"knp", "--root", missingDir, "search", "--help"},
		{"knp", "--root", missingDir, "--root", dirB, "search", "--help"},
		{"knp", "--root", missingDir, "--root", dirB, "list", "--help"},
		{"knp", "--root", missingDir, "--root", dirB, "show", "--help"},
		{"knp", "--root", missingDir, "--root", dirB, "validate", "--help"},
	} {
		if c, _, _ := runAt(parent, args); c != ExitOK {
			t.Fatalf("%v expected exit 0, got %d", args, c)
		}
	}

	// Row #18 (Opus #7): Non-search commands reject >1 --root by count (no filesystem access, even on duplicate or missing roots).
	for _, prog := range []string{"knp", "knopher"} {
		for _, sub := range []string{"list", "show", "read", "links", "neighbors", "related", "graph", "stats", "validate"} {
			// Test with missing roots to prove no filesystem access occurs.
			args := []string{prog, "--root", missingDir, "--root", missingDir + "2", sub}
			c, o, e := runAt(parent, args)
			if c != ExitUsage || o != "" || !strings.HasPrefix(e, prog+" ") || !strings.Contains(e, "multiple --root values are only supported by 'search'") {
				t.Fatalf("%v expected exit 2 + branded single-root error, got code=%d out=%q err=%q", args, c, o, e)
			}
			// Also verify duplicate valid roots are rejected by count on non-search commands.
			dupArgs := []string{prog, "--root", dirA, "--root", dirA, sub}
			c, o, e = runAt(parent, dupArgs)
			if c != ExitUsage || o != "" || !strings.Contains(e, "multiple --root values are only supported by 'search'") {
				t.Fatalf("%v expected exit 2 by flag count, got code=%d out=%q err=%q", dupArgs, c, o, e)
			}
		}
	}

	// Opus #13: Misplaced --root after 'search' gives targeted hint; '-- --root' searches literally.
	for _, args := range [][]string{
		{"knp", "search", "--root", dirA, "orders"},
		{"knp", "search", "orders", "--root=" + dirA},
		{"knp", "search", "-root", dirA, "orders"},
		{"knopher", "search", "-root=" + dirA, "orders"},
	} {
		c, o, e := runAt(parent, args)
		wantHint := fmt.Sprintf("--root is a global flag; place it before the command: %s --root A --root B search QUERY", args[0])
		if c != ExitUsage || o != "" || !strings.Contains(e, wantHint) {
			t.Fatalf("misplaced --root %v expected exit 2 + hint, got code=%d out=%q err=%q", args, c, o, e)
		}
	}
	if c, _, e := runAt(parent, []string{"knp", "--root", dirA, "search", "--", "--root"}); c != ExitOK || e != "" {
		t.Fatalf("literal '-- --root' query expected exit 0, got code=%d err=%q", c, e)
	}

	// Multi-root empty query hint.
	c, o, e := runAt(parent, []string{"knp", "--root", dirA, "--root", dirB, "search"})
	if c != ExitUsage || o != "" || !strings.Contains(e, "knp --root DIR list") {
		t.Fatalf("multi-root empty query expected exit 2 + '--root DIR list' hint, got code=%d out=%q err=%q", c, o, e)
	}
}

func BenchmarkColdScanMultiRoot1000Notes(b *testing.B) {
	const numRoots = 4
	const notesPerRoot = 250
	roots := make([]string, numRoots)
	for r := 0; r < numRoots; r++ {
		dir := b.TempDir()
		roots[r] = dir
		rootIndex := fmt.Sprintf("---\nokf_version: \"0.3\"\ntitle: Synthetic Vault %d\n---\n", r)
		if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte(rootIndex), 0o644); err != nil {
			b.Fatal(err)
		}
		for i := 0; i < notesPerRoot; i++ {
			sub := fmt.Sprintf("domain-%02d", i%10)
			fullDir := filepath.Join(dir, sub)
			if err := os.MkdirAll(fullDir, 0o755); err != nil {
				b.Fatal(err)
			}
			target := fmt.Sprintf("../domain-%02d/note-%04d.md", (i+1)%10, (i+1)%notesPerRoot)
			content := fmt.Sprintf(`---
type: Concept
title: Synthetic Concept %d-%04d
description: Synthetic benchmark note %d in root %d covering revenue and orders.
tags: [bench, domain-%02d]
status: stable
generated: { by: "bench/gen", at: "2026-06-01T00:00:00Z" }
verified: { by: "human:bench", at: "2026-06-10T00:00:00Z" }
stale_after: "2026-12-31T00:00:00Z"
---

# Overview

This is synthetic note %04d in vault %d. It links to [next note](%s).

## Details

Some detailed operational text about billing, orders, latency, and freshness metrics.
`, r, i, i, r, i%10, i, r, target)
			if err := os.WriteFile(filepath.Join(fullDir, fmt.Sprintf("note-%04d.md", i)), []byte(content), 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}

	args := []string{"knopher"}
	for _, r := range roots {
		args = append(args, "--root", r)
	}
	args = append(args, "search", "revenue latency", "--json")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		code, _, errOut := runCLI(args, nil)
		if code != ExitOK {
			b.Fatalf("multi-root benchmark search failed code=%d err=%s", code, errOut)
		}
	}
}

func TestSearchExactFitSnippetJSON(t *testing.T) {
	root := t.TempDir()
	body := "needle " + strings.Repeat("x", 193)
	writeFixture(t, root, "note.md", "---\ntype: Reference\n---\n"+body+"\n")

	code, out, errOut := runCLI([]string{"knopher", "--root", root, "search", "needle", "--json"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("search: exit %d, stderr %q", code, errOut)
	}
	var result searchJSONEnvelope
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != 1 || len(result.Results) != 1 || result.Results[0].Snippet != body {
		t.Fatalf("expected the full exact-fit snippet, got %+v", result)
	}
}

func TestReadEmptyBodyTextFormatting(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "index.md", "---\nokf_version: \"0.3\"\ntitle: Empty Body Bundle\n---\n")
	writeFixture(t, root, "empty-root.md", `---
type: Concept
title: Empty Root
description: Frontmatter-only root concept.
status: deprecated
superseded_by: neighbor.md
---
`)
	writeFixture(t, root, "whitespace-root.md", `---
type: Concept
title: Whitespace Root
---
   
	
`)
	writeFixture(t, root, "hub.md", `---
type: Concept
title: Hub
---

Hub links to [Empty Neighbor](empty-neighbor.md) and [Neighbor](neighbor.md).
`)
	writeFixture(t, root, "empty-neighbor.md", `---
type: Concept
title: Empty Neighbor
description: Stub neighbor without a body.
---
`)
	writeFixture(t, root, "neighbor.md", `---
type: Concept
title: Neighbor
description: Active replacement concept.
---

Neighbor body text.
`)

	// 1. Empty-body root with a linked neighbor (default summary mode for neighbors).
	code, out, errOut := runCLI([]string{"knp", "--root", root, "read", "--depth", "1", "empty-root.md"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("read empty-root.md failed code=%d err=%q", code, errOut)
	}
	wantRoot := "=== empty-root.md  [Concept]  Empty Root (deprecated; superseded by neighbor.md) ===\n" +
		"\n" +
		"Linked concepts (run 'knp show <path>' for full text or 'knp read --full empty-root.md'):\n" +
		"\n" +
		"- neighbor.md  [Concept]  Neighbor\n" +
		"  Active replacement concept.\n"
	if out != wantRoot {
		t.Fatalf("read empty-root.md mismatch:\ngot:\n%q\nwant:\n%q", out, wantRoot)
	}

	// 2. Whitespace-only root with no neighbors.
	code, out, errOut = runCLI([]string{"knopher", "--root", root, "read", "--depth", "0", "whitespace-root.md"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("read whitespace-root.md failed code=%d err=%q", code, errOut)
	}
	wantWS := "=== whitespace-root.md  [Concept]  Whitespace Root ===\n"
	if out != wantWS {
		t.Fatalf("read whitespace-root.md mismatch:\ngot:\n%q\nwant:\n%q", out, wantWS)
	}

	// 3. --full mode with an empty-body neighbor between non-empty concepts.
	code, out, errOut = runCLI([]string{"knp", "--root", root, "read", "--depth", "1", "--full", "hub.md"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("read --full hub.md failed code=%d err=%q", code, errOut)
	}
	wantFull := "=== hub.md  [Concept]  Hub ===\n" +
		"\n" +
		"Hub links to [Empty Neighbor](empty-neighbor.md) and [Neighbor](neighbor.md).\n" +
		"\n" +
		"=== empty-neighbor.md  [Concept]  Empty Neighbor ===\n" +
		"\n" +
		"=== neighbor.md  [Concept]  Neighbor ===\n" +
		"\n" +
		"Neighbor body text.\n"
	if out != wantFull {
		t.Fatalf("read --full hub.md mismatch:\ngot:\n%q\nwant:\n%q", out, wantFull)
	}

	// 4. --json mode stays valid and omits empty body fields.
	code, out, errOut = runCLI([]string{"knp", "--root", root, "read", "--depth", "1", "--full", "--json", "hub.md"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("read --full --json hub.md failed code=%d err=%q", code, errOut)
	}
	var env readJSONEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("unmarshal read --json: %v", err)
	}
	if len(env.Concepts) != 3 || env.Concepts[1].Path != "empty-neighbor.md" || env.Concepts[1].Body != "" {
		t.Fatalf("unexpected JSON concepts: %+v", env.Concepts)
	}
}

func TestCLIValidateDebt2DiagnosticsAndRuleOverrides(t *testing.T) {
	// 1. Unknown okf_version emits okf/unsupported-version and fails validate --strict,
	// while preserving the existing validateJSONEnvelope schema.
	futureDir := t.TempDir()
	writeFixture(t, futureDir, "index.md", "---\nokf_version: \"0.4\"\ntitle: Future\n---\n")
	writeFixture(t, futureDir, "a.md", "---\ntype: Note\ntitle: A\n---\n# A\n")

	code, out, errOut := runCLI([]string{"knp", "--root", futureDir, "validate", "--json"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("validate non-strict on 0.4 expected exit 0, got code=%d err=%q out=%s", code, errOut, out)
	}
	var env validateJSONEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if !env.OK || env.OKFVersion != "0.4" || env.Errors != 0 || env.Warnings != 1 ||
		len(env.Diagnostics) != 1 || env.Diagnostics[0].Code != "okf/unsupported-version" {
		t.Fatalf("unexpected 0.4 validate JSON: %+v", env)
	}

	code, out, _ = runCLI([]string{"knp", "--root", futureDir, "validate", "--strict", "--json"}, nil)
	if code != ExitFail {
		t.Fatalf("validate --strict on 0.4 expected exit 1, got %d\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || env.OK {
		t.Fatalf("expected ok=false in --strict JSON: %s", out)
	}

	// 2. Misconfigured x-knopher fails validate --strict loudly; --no-policy bypasses it.
	badPolDir := t.TempDir()
	writeFixture(t, badPolDir, "index.md", `---
okf_version: "0.3"
title: Bad Policy
x-knopher:
  check_orphan: true
  check_orphans: "true"
  check_links_from: ["../AGENTS.md"]
---
`)
	writeFixture(t, badPolDir, "a.md", "---\ntype: Note\ntitle: A\n---\n# A\n")

	code, out, _ = runCLI([]string{"knp", "--root", badPolDir, "validate", "--strict", "--json"}, nil)
	if code != ExitFail {
		t.Fatalf("validate --strict on misconfigured x-knopher expected exit 1, got %d\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	hasUnknownKey := false
	hasInvalidPol := false
	for _, d := range env.Diagnostics {
		if d.Code == "okf/unknown-policy-key" {
			hasUnknownKey = true
		}
		if d.Code == "okf/invalid-policy" {
			hasInvalidPol = true
		}
	}
	if !hasUnknownKey || !hasInvalidPol {
		t.Fatalf("expected both okf/unknown-policy-key and okf/invalid-policy, got %+v", env.Diagnostics)
	}

	code, _, _ = runCLI([]string{"knp", "--root", badPolDir, "validate", "--no-policy", "--strict"}, nil)
	if code != ExitOK {
		t.Fatalf("validate --no-policy --strict expected exit 0, got %d", code)
	}

	// 3. Tri-state --rule overrides selectively disable, downgrade, or escalate without --no-policy.
	parent := t.TempDir()
	triDir := filepath.Join(parent, "wiki")
	writeFixture(t, triDir, "index.md", `---
okf_version: "0.3"
title: Tri-State CLI
x-knopher:
  check_orphans: true
  forbid_fields: [timestamp]
  fail_on_unresolved: true
---
# Index
* [Main](main.md)
`)
	writeFixture(t, triDir, "main.md", `---
type: Note
title: Main
timestamp: "2026-01-01"
---
# Main

See [missing](missing.md).
`)
	writeFixture(t, triDir, "orphan.md", "---\ntype: Note\ntitle: Orphan\n---\n# Orphan\n")
	extFile := filepath.Join(parent, "EXT.md")
	writeFixture(t, parent, "EXT.md", "See [broken](wiki/nope.md).\n")

	// Downgrade forbidden-field and unresolved-link to warning, turn off orphan -> exit 0 non-strict, exit 1 strict.
	code, out, errOut = runCLI([]string{
		"knp", "--root", triDir, "validate", "--json",
		"--rule", "policy/orphan=off",
		"--rule", "policy/forbidden-field=warning",
		"--rule", "okf/unresolved-link=warning",
	}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("validate with downgraded rules expected exit 0, got code=%d err=%q out=%s", code, errOut, out)
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if env.Errors != 0 || env.Warnings != 2 {
		t.Fatalf("expected 0 errors and 2 warnings (forbidden-field + unresolved-link, orphan off), got %+v", env)
	}

	// Escalate policy/orphan to error -> exit 1 even without --strict.
	code, out, _ = runCLI([]string{
		"knp", "--root", triDir, "validate", "--json",
		"--rule", "policy/orphan=error",
		"--rule", "policy/forbidden-field=off",
		"--rule", "okf/unresolved-link=off",
	}, nil)
	if code != ExitFail {
		t.Fatalf("validate with escalated policy/orphan=error expected exit 1, got %d\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || env.Errors != 1 || env.Warnings != 0 {
		t.Fatalf("expected 1 error and 0 warnings, got %+v", env)
	}

	// External link rule override via --check-links-from + --rule policy/external-broken-link=warning.
	code, out, _ = runCLI([]string{
		"knp", "--root", triDir, "validate", "--no-policy", "--json",
		"--check-links-from", extFile,
		"--rule", "okf/unresolved-link=off",
		"--rule", "policy/external-broken-link=warning",
	}, nil)
	if code != ExitOK {
		t.Fatalf("expected downgraded external broken link to exit 0 without --strict, got %d\n%s", code, out)
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || env.Errors != 0 || env.Warnings != 1 {
		t.Fatalf("expected 0 errors and 1 warning on downgraded external link, got %+v", env)
	}

	// Invalid --rule flag inputs return ExitUsage (2).
	for _, badRule := range []string{"missing-equals", "=error", "no/such-rule=off", "policy/orphan=fatal"} {
		if c, _, _ := runCLI([]string{"knp", "--root", triDir, "validate", "--rule", badRule}, nil); c != ExitUsage {
			t.Fatalf("--rule %q expected exit 2, got %d", badRule, c)
		}
	}
}

func TestListCanonicalSupersededByAndSearchSkipBodyScanParity(t *testing.T) {
	dir := makeFixtureBundle(t)
	writeFixture(t, dir, "tables/dangling.md", `---
type: BigQuery Table
title: Dangling Legacy Orders
status: deprecated
superseded_by: /tables/does-not-exist.md
---
# Dangling

Old orders note with dangling superseded_by.
`)

	// 1. list --deprecated --json uses canonical c.SupersededBy ("tables/orders.md", not raw "/tables/orders.md")
	//    and omits dangling superseded_by targets consistently with search/show/read.
	code, out, errOut := runCLI([]string{"knp", "--root", dir, "list", "--deprecated", "--json"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("list --deprecated --json failed code=%d err=%q", code, errOut)
	}
	var lst listJSONEnvelope
	if err := json.Unmarshal([]byte(out), &lst); err != nil {
		t.Fatalf("invalid list JSON: %v", err)
	}
	if lst.Total != 2 {
		t.Fatalf("expected 2 deprecated concepts, got %+v", lst)
	}
	byPath := make(map[string]listEntryJSON, len(lst.Concepts))
	for _, c := range lst.Concepts {
		byPath[c.Path] = c
	}
	if got := byPath["tables/orders-v1.md"].SupersededBy; got != "tables/orders.md" {
		t.Errorf("list JSON tables/orders-v1.md superseded_by = %q, want canonical tables/orders.md", got)
	}
	if got := byPath["tables/dangling.md"].SupersededBy; got != "" {
		t.Errorf("list JSON dangling superseded_by = %q, want empty", got)
	}

	// 2. list text mode prints canonical superseded_by=tables/orders.md (no leading slash).
	code, textOut, errOut := runCLI([]string{"knp", "--root", dir, "list", "--deprecated"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("list --deprecated text failed code=%d err=%q", code, errOut)
	}
	if !strings.Contains(textOut, "superseded_by=tables/orders.md") || strings.Contains(textOut, "superseded_by=/tables/") {
		t.Errorf("unexpected list text superseded_by formatting:\n%s", textOut)
	}

	// 3. search (with SkipBodyScan: true) matches canonical superseded_by, snippets, and scores.
	code, sOut, errOut := runCLI([]string{"knp", "--root", dir, "search", "orders", "--json"}, nil)
	if code != ExitOK || errOut != "" {
		t.Fatalf("search --json failed code=%d err=%q", code, errOut)
	}
	var sEnv searchJSONEnvelope
	if err := json.Unmarshal([]byte(sOut), &sEnv); err != nil {
		t.Fatalf("invalid search JSON: %v", err)
	}
	foundV1 := false
	for _, h := range sEnv.Results {
		if h.Path == "tables/orders-v1.md" {
			foundV1 = true
			if h.SupersededBy != "tables/orders.md" {
				t.Errorf("search hit superseded_by = %q, want tables/orders.md", h.SupersededBy)
			}
		}
		if h.Path == "tables/dangling.md" && h.SupersededBy != "" {
			t.Errorf("search dangling hit superseded_by = %q, want empty", h.SupersededBy)
		}
	}
	if !foundV1 {
		t.Fatalf("expected tables/orders-v1.md in search results: %+v", sEnv.Results)
	}
}
