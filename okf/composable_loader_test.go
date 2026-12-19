package okf

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/georgebuilds/knopher/frontmatter"
)

func TestLoadFSAndLoadMemoryParity(t *testing.T) {
	dir := t.TempDir()
	asOf := time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC)

	files := map[string]string{
		"index.md": `---
okf_version: "0.3"
title: Parity Wiki
description: Shared fixture across disk, fs.FS, and memory loaders.
x-knopher:
  require_fields: [title]
  check_orphans: true
  check_stale: true
---
# Parity Wiki

* [Orders](tables/orders.md)
* [Orders V1](tables/orders-v1.md)
* [Freshness](playbooks/freshness.md)
`,
		"log.md":          "# Log\n\n## 2026-06-20\n\n* Seeded fixture.\n",
		"README.md":       "# Readme\nNon-concept file.\n",
		"tables/index.md": "# Tables\n\n* [Orders](orders.md)\n* [Orders V1](orders-v1.md)\n",
		"tables/orders.md": `---
type: Table
title: Customer Orders
tags: [sales]
status: stable
stale_after: "2026-12-31"
---
# Error Handling

Retry 5xx errors.
`,
		"tables/orders-v1.md": `---
type: Table
title: Legacy Orders
status: deprecated
superseded_by: /tables/orders.md
---
# Legacy

Replaced by [Customer Orders](orders.md#error-handling).
`,
		"playbooks/freshness.md": `---
type: Playbook
title: Freshness Runbook
status: stable
stale_after: "2026-06-01"
sources:
  - id: ord
    resource: /tables/orders.md
---
# Runbook

Check orders.[^ord]
`,
		"scripts/check.py":  "# helper\n",
		".hidden/secret.md": "---\ntype: Secret\ntitle: Hidden\n---\n",
		"tables/.dot.md":    "---\ntype: Secret\ntitle: Hidden Dot\n---\n",
	}

	mapFS := fstest.MapFS{}
	memFiles := make(map[string][]byte, len(files))
	for rel, content := range files {
		writeFile(t, dir, rel, content)
		mapFS[rel] = &fstest.MapFile{Data: []byte(content)}
		memFiles[rel] = []byte(content)
	}

	opts := LoadOptions{
		AsOf:    asOf,
		Workers: 2,
		Policy: Policy{
			CheckIndexCoverage: true,
		},
	}

	bDisk, err := LoadContext(context.Background(), dir, opts)
	if err != nil {
		t.Fatalf("LoadContext failed: %v", err)
	}
	bDirFS, err := LoadFS(context.Background(), os.DirFS(dir), opts)
	if err != nil {
		t.Fatalf("LoadFS(os.DirFS) failed: %v", err)
	}
	bMapFS, err := LoadFS(context.Background(), mapFS, opts)
	if err != nil {
		t.Fatalf("LoadFS(fstest.MapFS) failed: %v", err)
	}
	bMem, err := LoadMemory(context.Background(), memFiles, opts)
	if err != nil {
		t.Fatalf("LoadMemory failed: %v", err)
	}

	bundles := map[string]*Bundle{
		"os.DirFS":     bDirFS,
		"fstest.MapFS": bMapFS,
		"LoadMemory":   bMem,
	}

	diskDocPaths := docPaths(bDisk.DocumentList())
	diskConceptPaths := conceptPaths(bDisk.ConceptList())

	for name, got := range bundles {
		if got.Meta != bDisk.Meta {
			t.Errorf("%s Meta = %+v, want %+v", name, got.Meta, bDisk.Meta)
		}
		if got.SpecVersion != bDisk.SpecVersion || got.VersionMode != bDisk.VersionMode {
			t.Errorf("%s version = (%+v, %v), want (%+v, %v)", name, got.SpecVersion, got.VersionMode, bDisk.SpecVersion, bDisk.VersionMode)
		}
		if !reflect.DeepEqual(docPaths(got.DocumentList()), diskDocPaths) {
			t.Errorf("%s docs = %v, want %v", name, docPaths(got.DocumentList()), diskDocPaths)
		}
		if !reflect.DeepEqual(conceptPaths(got.ConceptList()), diskConceptPaths) {
			t.Errorf("%s concepts = %v, want %v", name, conceptPaths(got.ConceptList()), diskConceptPaths)
		}
		if !reflect.DeepEqual(got.ConceptEdges(), bDisk.ConceptEdges()) {
			t.Errorf("%s concept edges = %+v, want %+v", name, got.ConceptEdges(), bDisk.ConceptEdges())
		}
		if !reflect.DeepEqual(got.AllDocEdges(), bDisk.AllDocEdges()) {
			t.Errorf("%s doc edges = %+v, want %+v", name, got.AllDocEdges(), bDisk.AllDocEdges())
		}
		if !reflect.DeepEqual(got.AllDiagnostics(), bDisk.AllDiagnostics()) {
			t.Errorf("%s diagnostics = %#v, want %#v", name, got.AllDiagnostics(), bDisk.AllDiagnostics())
		}
		if v1, ok := got.Concept("tables/orders-v1.md"); !ok || v1.SupersededBy != "tables/orders.md" {
			t.Errorf("%s orders-v1.SupersededBy = %q, want tables/orders.md", name, v1.SupersededBy)
		}
		if got.HasFile(".hidden/secret.md") || got.HasFile("tables/.dot.md") {
			t.Errorf("%s leaked dot-prefixed file into inventory", name)
		}
		if !got.HasDir("tables") || !got.HasDir("playbooks") || !got.HasFile("scripts/check.py") {
			t.Errorf("%s missing expected dir/file inventory", name)
		}
	}
}

func TestLoadFSEdgeCases(t *testing.T) {
	// 1. Nil fs.FS returns *BundleIOError wrapping fs.ErrInvalid.
	_, err := LoadFS(context.Background(), nil, LoadOptions{})
	var bio *BundleIOError
	if !errors.As(err, &bio) || !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("LoadFS(nil) = %v, want *BundleIOError wrapping fs.ErrInvalid", err)
	}

	// 2. Pre-canceled context returns context.Canceled directly (not *BundleIOError).
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = LoadFS(canceledCtx, fstest.MapFS{}, LoadOptions{})
	if !errors.Is(err, context.Canceled) || errors.As(err, &bio) {
		t.Fatalf("LoadFS canceled = %v, want context.Canceled directly", err)
	}

	// 3. Mid-walk cancellation, SkipPath, dot-exclusion, and MaxFileBytes on fstest.MapFS.
	mfs := fstest.MapFS{
		"index.md":        {Data: []byte("---\nokf_version: \"0.3\"\n---\n")},
		"a.md":            {Data: []byte("---\ntype: Note\ntitle: A\n---\nShort\n")},
		"b.md":            {Data: []byte("---\ntype: Note\ntitle: B\n---\n" + strings.Repeat("z", 512))},
		"ignored/skip.md": {Data: []byte("---\ntype: Note\ntitle: Skip\n---\n")},
		".hidden/dot.md":  {Data: []byte("---\ntype: Note\ntitle: Dot\n---\n")},
	}

	midCtx, midCancel := context.WithCancel(context.Background())
	defer midCancel()
	_, err = LoadFS(midCtx, mfs, LoadOptions{
		SkipPath: func(relPath string, isDir bool) bool {
			if relPath == "a.md" {
				midCancel()
			}
			return false
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("LoadFS mid-walk canceled = %v, want context.Canceled", err)
	}

	var sawDot bool
	b, err := LoadFS(context.Background(), mfs, LoadOptions{
		MaxFileBytes: 128,
		SkipPath: func(relPath string, isDir bool) bool {
			if strings.HasPrefix(relPath, ".") {
				sawDot = true
			}
			return isDir && relPath == "ignored"
		},
	})
	if err != nil {
		t.Fatalf("LoadFS failed: %v", err)
	}
	if sawDot {
		t.Fatal("LoadFS must exclude dot-prefixed entries before calling SkipPath")
	}
	if b.HasDir("ignored") || b.HasFile("ignored/skip.md") {
		t.Fatalf("LoadFS SkipPath failed to prune ignored dir")
	}
	if !hasDiag(b.AllDiagnostics(), CodeFileTooLarge, SeverityError, "b.md") {
		t.Fatalf("expected okf/file-too-large on b.md, got %#v", b.AllDiagnostics())
	}

	// 4. Symlink safety over os.DirFS: escaping symlink never followed, dir symlink skipped, broken warned, relative deduplicated.
	parent := t.TempDir()
	outside := filepath.Join(parent, "outside.md")
	if err := os.WriteFile(outside, []byte("---\ntype: Secret\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "bundle")
	writeFile(t, root, "index.md", "---\nokf_version: \"0.3\"\n---\n")
	writeFile(t, root, "target.md", "---\ntype: Note\ntitle: Target\n---\n")
	writeFile(t, root, "sub/a.md", "---\ntype: Note\ntitle: A\n---\n")
	if err := os.Symlink("../outside.md", filepath.Join(root, "escape.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.md", filepath.Join(root, "alias.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing.md", filepath.Join(root, "broken.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sub", filepath.Join(root, "sub-link")); err != nil {
		t.Fatal(err)
	}

	bFS, err := LoadFS(context.Background(), os.DirFS(root), LoadOptions{})
	if err != nil {
		t.Fatalf("LoadFS(os.DirFS) with symlinks failed: %v", err)
	}
	if bFS.CanonicalPath("alias.md") != "target.md" {
		t.Errorf("expected alias.md -> target.md, got %q", bFS.CanonicalPath("alias.md"))
	}
	if !hasDiag(bFS.AllDiagnostics(), CodeSymlinkEscaping, SeverityWarning, "escape.md") {
		t.Errorf("expected okf/symlink-escaping on escape.md, got %#v", bFS.AllDiagnostics())
	}
	if !hasDiag(bFS.AllDiagnostics(), CodeSymlinkBroken, SeverityWarning, "broken.md") {
		t.Errorf("expected okf/symlink-broken on broken.md, got %#v", bFS.AllDiagnostics())
	}
	if !hasDiag(bFS.AllDiagnostics(), CodeSymlinkDirSkipped, SeverityWarning, "sub-link") {
		t.Errorf("expected okf/symlink-dir-skipped on sub-link, got %#v", bFS.AllDiagnostics())
	}
}

func TestLoadMemoryEdgeCases(t *testing.T) {
	// 1. Nil and empty maps load cleanly.
	bEmpty, err := LoadMemory(context.Background(), nil, LoadOptions{})
	if err != nil || len(bEmpty.DocumentList()) != 0 || len(bEmpty.ConceptList()) != 0 {
		t.Fatalf("LoadMemory(nil) = (%+v, %v)", bEmpty, err)
	}

	// 2. Defensive copy: mutating input map bytes after LoadMemory does not affect Bundle.
	orig := []byte("---\ntype: Note\ntitle: Immutable\n---\nOriginal body.\n")
	input := map[string][]byte{
		"index.md": []byte("---\nokf_version: \"0.3\"\n---\n"),
		"note.md":  orig,
	}
	bMem, err := LoadMemory(context.Background(), input, LoadOptions{})
	if err != nil {
		t.Fatalf("LoadMemory failed: %v", err)
	}
	copy(orig, []byte("MUTATED"))
	doc, ok := bMem.Document("note.md")
	if !ok || !strings.Contains(string(doc.RawBytes), "Original body.") {
		t.Fatalf("LoadMemory did not defensively copy input bytes: %q", string(doc.RawBytes))
	}

	// 3. Dot-prefix exclusion, SkipPath dir pruning, MaxFileBytes, case collisions, and NoPolicy.
	files := map[string][]byte{
		"index.md":         []byte("---\nokf_version: \"0.3\"\nx-knopher:\n  forbid_fields: [tags]\n---\n"),
		"notes/Alpha.md":   []byte("---\ntype: Note\ntitle: Alpha\ntags: [x]\n---\nBody.\n"),
		"notes/alpha.md":   []byte("---\ntype: Note\ntitle: alpha\n---\nBody.\n"),
		"notes/big.md":     []byte("---\ntype: Note\ntitle: Big\n---\n" + strings.Repeat("a", 512)),
		"skipdir/sub/x.md": []byte("---\ntype: Note\ntitle: X\n---\n"),
		".git/config":      []byte("[core]\n"),
		"notes/.hidden.md": []byte("---\ntype: Note\ntitle: Dot\n---\n"),
	}

	var sawDot, sawSkippedChild bool
	bPruned, err := LoadMemory(context.Background(), files, LoadOptions{
		MaxFileBytes: 128,
		SkipPath: func(relPath string, isDir bool) bool {
			if strings.Contains(relPath, ".git") || strings.Contains(relPath, ".hidden") {
				sawDot = true
			}
			if relPath == "skipdir/sub/x.md" || relPath == "skipdir/sub" {
				sawSkippedChild = true
			}
			return isDir && relPath == "skipdir"
		},
	})
	if err != nil {
		t.Fatalf("LoadMemory pruned failed: %v", err)
	}
	if sawDot {
		t.Fatal("LoadMemory must not invoke SkipPath on dot-prefixed entries")
	}
	if sawSkippedChild {
		t.Fatal("LoadMemory must prune entire subtree when SkipPath returns true on a directory")
	}
	if !hasDiag(bPruned.AllDiagnostics(), CodeCaseCollision, SeverityWarning, "notes/alpha.md") {
		t.Errorf("expected okf/case-collision in LoadMemory, got %#v", bPruned.AllDiagnostics())
	}
	if !hasDiag(bPruned.AllDiagnostics(), CodeFileTooLarge, SeverityError, "notes/big.md") {
		t.Errorf("expected okf/file-too-large in LoadMemory, got %#v", bPruned.AllDiagnostics())
	}
	if !hasDiag(bPruned.AllDiagnostics(), CodePolicyForbiddenField, SeverityError, "notes/Alpha.md") {
		t.Errorf("expected x-knopher policy/forbidden-field in LoadMemory, got %#v", bPruned.AllDiagnostics())
	}

	bNoPol, err := LoadMemory(context.Background(), files, LoadOptions{
		MaxFileBytes: -1,
		NoPolicy:     true,
	})
	if err != nil {
		t.Fatalf("LoadMemory NoPolicy failed: %v", err)
	}
	if hasDiag(bNoPol.AllDiagnostics(), CodePolicyForbiddenField, SeverityError, "notes/Alpha.md") {
		t.Errorf("NoPolicy should disable x-knopher policy in LoadMemory")
	}
	if _, ok := bNoPol.Concept("notes/big.md"); !ok {
		t.Errorf("MaxFileBytes=-1 should allow notes/big.md in LoadMemory")
	}

	// 4. Context cancellation (pre-canceled and mid-enumeration).
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := LoadMemory(canceledCtx, files, LoadOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("LoadMemory canceled = %v, want context.Canceled", err)
	}
	midCtx, midCancel := context.WithCancel(context.Background())
	defer midCancel()
	_, err = LoadMemory(midCtx, files, LoadOptions{
		SkipPath: func(relPath string, isDir bool) bool {
			if relPath == "notes" {
				midCancel()
			}
			return false
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("LoadMemory mid-walk canceled = %v, want context.Canceled", err)
	}

	// 5. Invalid path keys return *BundleIOError wrapping fs.ErrInvalid.
	badInputs := []map[string][]byte{
		{"": []byte("x")},
		{".": []byte("x")},
		{"../escape.md": []byte("x")},
		{"a/../b.md": []byte("x")},
		{"dir/": []byte("x")},
		{"a.md": []byte("1"), "./a.md": []byte("2")},
		{"a": []byte("file"), "a/b.md": []byte("nested")},
	}
	for i, bad := range badInputs {
		_, err := LoadMemory(context.Background(), bad, LoadOptions{})
		var bio *BundleIOError
		if !errors.As(err, &bio) || !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("badInputs[%d] = %v, want *BundleIOError wrapping fs.ErrInvalid", i, err)
		}
	}
}

func TestSkipBodyScanDecoupling(t *testing.T) {
	asOf := time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC)
	files := map[string][]byte{
		"index.md": []byte(`---
okf_version: "0.3"
title: Decouple Test
x-knopher:
  require_fields: [description]
  forbid_fields: [legacy_owner]
  require_extension_prefix: true
  require_headings: ["## Related"]
  check_orphans: true
  check_index_coverage: true
  check_stale: true
  unknown_typo_key: true
  rules:
    okf/dangling-superseded-by: error
---
# Index
`),
		"tables/orders.md": []byte(`---
type: Table
title: Orders
description: Current orders table.
status: stable
stale_after: "2026-06-01"
legacy_owner: old-team
custom_unprefixed: true
---
# Overview

Broken body link [missing](does-not-exist.md).
`),
		"tables/orders-v1.md": []byte(`---
type: Table
title: Legacy Orders
status: deprecated
superseded_by: /tables/orders.md
---
# Legacy
`),
		"tables/dangling.md": []byte(`---
type: Table
title: Dangling
description: Points to missing concept.
status: deprecated
superseded_by: /tables/missing.md
---
`),
		"tables/cyc-a.md": []byte(`---
type: Table
title: Cycle A
description: Cycle start.
status: deprecated
superseded_by: cyc-b.md
---
`),
		"tables/cyc-b.md": []byte(`---
type: Table
title: Cycle B
description: Cycle return.
status: deprecated
superseded_by: cyc-a.md
---
`),
	}

	b, err := LoadMemory(context.Background(), files, LoadOptions{
		AsOf:         asOf,
		SkipBodyScan: true,
	})
	if err != nil {
		t.Fatalf("LoadMemory(SkipBodyScan: true) failed: %v", err)
	}

	// Canonical SupersededBy MUST be resolved even under SkipBodyScan: true.
	v1, ok := b.Concept("tables/orders-v1.md")
	if !ok || v1.SupersededBy != "tables/orders.md" {
		t.Fatalf("expected canonical SupersededBy=tables/orders.md, got %+v", v1)
	}

	// Concept Markdown body scanning MUST be skipped.
	orders, ok := b.Concept("tables/orders.md")
	if !ok || len(orders.Scan.Headings) != 0 || len(orders.Scan.Links) != 0 {
		t.Fatalf("expected skipped body scan on tables/orders.md, got %+v", orders.Scan)
	}

	// Frontmatter edges exist; body edges do not.
	var sawSuperseded bool
	for _, e := range b.ConceptEdges() {
		if e.Kind == EdgeMarkdownLink || e.Kind == EdgeFootnoteRef {
			t.Fatalf("unexpected body edge under SkipBodyScan: %+v", e)
		}
		if e.Kind == EdgeSupersededBy && e.From == "tables/orders-v1.md" && e.To == "tables/orders.md" {
			sawSuperseded = true
		}
	}
	if !sawSuperseded {
		t.Fatalf("expected EdgeSupersededBy edge under SkipBodyScan, got %+v", b.ConceptEdges())
	}

	diags := b.AllDiagnostics()
	// Must STILL emit frontmatter-ref, cycle, x-knopher policy diagnostics, staleness,
	// frontmatter editorial checks, and per-rule overrides!
	wantPresent := []struct {
		code string
		sev  Severity
		path string
	}{
		{CodeUnknownPolicyKey, SeverityWarning, "index.md"},
		{CodeStaleConcept, SeverityWarning, "tables/orders.md"},
		{CodePolicyMissingField, SeverityWarning, "tables/orders-v1.md"},
		{CodePolicyForbiddenField, SeverityError, "tables/orders.md"},
		{CodePolicyUnprefixedExtensionKey, SeverityWarning, "tables/orders.md"},
		{CodeDanglingSupersededBy, SeverityError, "tables/dangling.md"}, // escalated by x-knopher.rules!
		{CodeSupersededCycle, SeverityWarning, "tables/cyc-a.md"},
	}
	for _, w := range wantPresent {
		if !hasDiag(diags, w.code, w.sev, w.path) {
			t.Errorf("expected diagnostic (%s, %s, %s) under SkipBodyScan; got %#v", w.code, w.sev, w.path, diags)
		}
	}

	// Body-scan-dependent diagnostics MUST be skipped (no false positives!).
	for _, forbiddenCode := range []string{
		CodeUnresolvedLink,
		CodeUnresolvedFragment,
		CodePolicyMissingHeading,
		CodePolicyOrphan,
		CodePolicyUnindexedConcept,
	} {
		for _, d := range diags {
			if d.Code == forbiddenCode {
				t.Errorf("body-dependent diagnostic %q should not emit under SkipBodyScan: %+v", forbiddenCode, d)
			}
		}
	}
}

func TestBundleRevalidate(t *testing.T) {
	early := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	late := time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC)

	files := map[string][]byte{
		"index.md": []byte("---\nokf_version: \"0.3\"\ntitle: Reval\n---\n"),
		"note.md": []byte(`---
type: Note
title: Expiring Note
status: stable
stale_after: "2026-06-15"
---
# Body

See [missing](nope.md).
`),
	}

	b, err := LoadMemory(context.Background(), files, LoadOptions{
		AsOf: early,
		Policy: Policy{
			FailOnUnresolved: true,
		},
	})
	if err != nil {
		t.Fatalf("LoadMemory failed: %v", err)
	}

	// Original bundle: unresolved-link escalated to error, not stale on 2026-06-10.
	origDiags := b.AllDiagnostics()
	if !hasDiag(origDiags, CodeUnresolvedLink, SeverityError, "note.md") {
		t.Fatalf("expected original unresolved-link error, got %#v", origDiags)
	}
	if hasDiag(origDiags, CodeStaleConcept, SeverityWarning, "note.md") {
		t.Fatalf("did not expect stale diagnostic on 2026-06-10")
	}

	// 1. Revalidate with CheckStale + later date + NO FailOnUnresolved:
	//    unresolved-link returns to its base warning severity, and stale-concept fires!
	revalLate := b.Revalidate(Policy{CheckStale: true}, late)
	if !hasDiag(revalLate, CodeUnresolvedLink, SeverityWarning, "note.md") {
		t.Errorf("expected base warning okf/unresolved-link under empty FailOnUnresolved, got %#v", revalLate)
	}
	if !hasDiag(revalLate, CodeStaleConcept, SeverityWarning, "note.md") {
		t.Errorf("expected okf/stale-concept on 2026-06-20, got %#v", revalLate)
	}

	// 2. Revalidate with zero asOf defaults to b.AsOf (2026-06-10 -> fresh) and suppresses unresolved-link via RuleOff.
	pSuppress := Policy{CheckStale: true}
	pSuppress.SetRule(CodeUnresolvedLink, RuleOff)
	revalEarly := b.Revalidate(pSuppress, time.Time{})
	if len(revalEarly) != 0 {
		t.Errorf("expected 0 diagnostics when unresolved-link is off and asOf defaults to 2026-06-10, got %#v", revalEarly)
	}

	// 3. Original Bundle MUST NOT be mutated!
	if !reflect.DeepEqual(b.AllDiagnostics(), origDiags) {
		t.Errorf("Revalidate mutated b.Diagnostics: got %#v, want %#v", b.AllDiagnostics(), origDiags)
	}
	if c, _ := b.Concept("note.md"); c.Stale {
		t.Errorf("Revalidate mutated Concept.Stale on original bundle")
	}
	if !b.AsOf.Equal(early) {
		t.Errorf("Revalidate mutated b.AsOf: got %v, want %v", b.AsOf, early)
	}

	// 4. Nil receiver safety.
	var nilBundle *Bundle
	if got := nilBundle.Revalidate(Policy{}, late); got != nil {
		t.Errorf("(*Bundle)(nil).Revalidate = %#v, want nil", got)
	}
}

func TestBundleWithFileDryRun(t *testing.T) {
	asOf := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	ordersRaw := []byte(`---
type: Table
title: Customer Orders
status: stable
---
# Overview

## Error Handling

Retry 5xx errors.
`)
	freshnessRaw := []byte(`---
type: Playbook
title: Freshness Runbook
status: stable
---
# Trigger

Check [orders](../tables/orders.md#error-handling).
`)

	b, err := LoadMemory(context.Background(), map[string][]byte{
		"index.md": []byte(`---
okf_version: "0.3"
title: Dry Run Wiki
x-knopher:
  check_orphans: true
  check_index_coverage: true
  fail_on_unresolved: true
---
# Index

* [Orders](tables/orders.md)
* [Freshness](playbooks/freshness.md)
`),
		"tables/index.md":        []byte("# Tables\n\n* [Orders](orders.md)\n"),
		"tables/orders.md":       ordersRaw,
		"playbooks/freshness.md": freshnessRaw,
		"README.md":              []byte("# Plain\n"),
	}, LoadOptions{AsOf: asOf})
	if err != nil {
		t.Fatalf("LoadMemory failed: %v", err)
	}
	if len(b.AllDiagnostics()) != 0 {
		t.Fatalf("expected clean baseline bundle, got %#v", b.AllDiagnostics())
	}

	// 1. Candidate frontmatter.SpliceScalar + broken body link edit caught BEFORE writing to disk.
	spliced, err := frontmatter.SpliceScalar(ordersRaw, "status", "deprecated")
	if err != nil {
		t.Fatalf("SpliceScalar failed: %v", err)
	}
	candidate := append(spliced, []byte("\nSee [broken](../tables/nope.md).\n")...)

	bBroken, err := b.WithFile(context.Background(), "tables/orders.md", candidate)
	if err != nil {
		t.Fatalf("WithFile broken edit failed: %v", err)
	}
	if !hasDiag(bBroken.AllDiagnostics(), CodeUnresolvedLink, SeverityError, "tables/orders.md") {
		t.Fatalf("expected escalated okf/unresolved-link error on candidate edit, got %#v", bBroken.AllDiagnostics())
	}
	if c, _ := bBroken.Concept("tables/orders.md"); c.Status != "deprecated" {
		t.Fatalf("expected spliced status=deprecated in dry-run bundle, got %q", c.Status)
	}
	// Mutating candidate bytes after WithFile must not affect bBroken.
	candidate[0] = 'X'
	if d, _ := bBroken.Document("tables/orders.md"); d.RawBytes[0] == 'X' {
		t.Fatalf("WithFile did not defensively copy content slice")
	}
	// Original bundle b MUST remain completely untouched.
	if len(b.AllDiagnostics()) != 0 {
		t.Fatalf("WithFile mutated original bundle diagnostics: %#v", b.AllDiagnostics())
	}
	if c, _ := b.Concept("tables/orders.md"); c.Status != "stable" {
		t.Fatalf("WithFile mutated original concept status: %q", c.Status)
	}

	// 2. Removing a heading in tables/orders.md catches broken inbound #fragment in unchanged playbooks/freshness.md!
	noHeading := []byte("---\ntype: Table\ntitle: Customer Orders\nstatus: stable\n---\n# Overview\n")
	bFrag, err := b.WithFile(context.Background(), "tables/orders.md", noHeading)
	if err != nil {
		t.Fatalf("WithFile remove heading failed: %v", err)
	}
	if !hasDiag(bFrag.AllDiagnostics(), CodeUnresolvedFragment, SeverityError, "playbooks/freshness.md") {
		t.Fatalf("expected okf/unresolved-fragment on playbooks/freshness.md, got %#v", bFrag.AllDiagnostics())
	}

	// 3. Adding a new concept in tables/ triggers policy/orphan and policy/unindexed-concept.
	newConcept := []byte("---\ntype: Table\ntitle: Refunds\nstatus: stable\n---\n# Refunds\n")
	bAdded, err := b.WithFile(context.Background(), "tables/refunds.md", newConcept)
	if err != nil {
		t.Fatalf("WithFile add concept failed: %v", err)
	}
	if !bAdded.HasFile("tables/refunds.md") {
		t.Fatalf("expected tables/refunds.md in bAdded inventory")
	}
	if !hasDiag(bAdded.AllDiagnostics(), CodePolicyOrphan, SeverityWarning, "tables/refunds.md") {
		t.Fatalf("expected policy/orphan on new concept, got %#v", bAdded.AllDiagnostics())
	}
	if !hasDiag(bAdded.AllDiagnostics(), CodePolicyUnindexedConcept, SeverityWarning, "tables/index.md") {
		t.Fatalf("expected policy/unindexed-concept on tables/index.md, got %#v", bAdded.AllDiagnostics())
	}

	// Chaining WithFile to update tables/index.md clears BOTH orphan and unindexed-concept!
	bChained, err := bAdded.WithFile(context.Background(), "tables/index.md", []byte("# Tables\n\n* [Orders](orders.md)\n* [Refunds](refunds.md)\n"))
	if err != nil {
		t.Fatalf("chained WithFile failed: %v", err)
	}
	if len(bChained.AllDiagnostics()) != 0 {
		t.Fatalf("expected chained index update to clear all diagnostics, got %#v", bChained.AllDiagnostics())
	}

	// 4. Adding a file in a brand new subdirectory updates Dirs.
	bNewDir, err := b.WithFile(context.Background(), "newdir/sub/asset.sql", []byte("SELECT 1;\n"))
	if err != nil {
		t.Fatalf("WithFile newdir asset failed: %v", err)
	}
	if !bNewDir.HasDir("newdir") || !bNewDir.HasDir("newdir/sub") || !bNewDir.HasFile("newdir/sub/asset.sql") {
		t.Fatalf("expected newdir/sub in Dirs and asset.sql in Files")
	}

	// 5. Editing root index.md to change okf_version to 0.2 re-parses plain README.md -> okf/missing-type.
	bLegacy, err := b.WithFile(context.Background(), "index.md", []byte("---\nokf_version: \"0.2\"\ntitle: Legacy\n---\n"))
	if err != nil {
		t.Fatalf("WithFile index.md 0.2 failed: %v", err)
	}
	if bLegacy.SpecVersion.Minor != 2 {
		t.Fatalf("expected SpecVersion 0.2, got %+v", bLegacy.SpecVersion)
	}
	if !hasDiag(bLegacy.AllDiagnostics(), CodeMissingType, SeverityError, "README.md") {
		t.Fatalf("expected okf/missing-type on README.md after switching to 0.2, got %#v", bLegacy.AllDiagnostics())
	}

	// 6. Removing type from a superseded target turns superseded_by into dangling.
	bWithSup, err := b.WithFile(context.Background(), "playbooks/freshness.md", []byte("---\ntype: Playbook\ntitle: Old\nstatus: deprecated\nsuperseded_by: /tables/orders.md\n---\n"))
	if err != nil {
		t.Fatalf("WithFile superseded_by failed: %v", err)
	}
	if c, _ := bWithSup.Concept("playbooks/freshness.md"); c.SupersededBy != "tables/orders.md" {
		t.Fatalf("expected canonical SupersededBy=tables/orders.md, got %q", c.SupersededBy)
	}
	bDemoted, err := bWithSup.WithFile(context.Background(), "tables/orders.md", []byte("# No longer a concept\n"))
	if err != nil {
		t.Fatalf("WithFile demote concept failed: %v", err)
	}
	if _, isConcept := bDemoted.Concept("tables/orders.md"); isConcept {
		t.Fatalf("expected tables/orders.md to no longer be a concept")
	}
	if !hasDiag(bDemoted.AllDiagnostics(), CodeDanglingSupersededBy, SeverityError, "playbooks/freshness.md") {
		t.Fatalf("expected okf/dangling-superseded-by after demoting target, got %#v", bDemoted.AllDiagnostics())
	}

	// 7. Error cases: nil bundle, canceled ctx, invalid/escaping/dot paths, file/dir collisions, oversized file.
	var nilB *Bundle
	if _, err := nilB.WithFile(context.Background(), "a.md", nil); !errors.Is(err, fs.ErrInvalid) {
		t.Errorf("nil.WithFile = %v, want fs.ErrInvalid", err)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.WithFile(canceledCtx, "a.md", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled WithFile = %v, want context.Canceled", err)
	}
	for _, badPath := range []string{"", ".", "../out.md", ".hidden.md", "sub/.dot.md", "tables", "tables/orders.md/child.md"} {
		if _, err := b.WithFile(context.Background(), badPath, []byte("x")); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("WithFile(%q) = %v, want fs.ErrInvalid", badPath, err)
		}
	}

	bTiny, err := LoadMemory(context.Background(), map[string][]byte{
		"index.md": []byte("---\nokf_version: \"0.3\"\n---\n"),
	}, LoadOptions{MaxFileBytes: 64})
	if err != nil {
		t.Fatalf("LoadMemory tiny failed: %v", err)
	}
	bOversized, err := bTiny.WithFile(context.Background(), "big.md", []byte(strings.Repeat("x", 128)))
	if err != nil {
		t.Fatalf("WithFile oversized should emit diagnostic, not error: %v", err)
	}
	if !hasDiag(bOversized.AllDiagnostics(), CodeFileTooLarge, SeverityError, "big.md") {
		t.Fatalf("expected okf/file-too-large from WithFile, got %#v", bOversized.AllDiagnostics())
	}
}

func TestBundleReadOnlyAccessorsAndConceptDocSharing(t *testing.T) {
	b, err := LoadMemory(context.Background(), map[string][]byte{
		"index.md": []byte("---\nokf_version: \"0.3\"\ntitle: Accessors\n---\n# Index\n\n* [A](a.md)\n"),
		"a.md":     []byte("---\ntype: Note\ntitle: A\n---\n# A\n\nSee [B](b.md) and [missing](missing.md).\n"),
		"b.md":     []byte("---\ntype: Note\ntitle: B\n---\n# B\n"),
	}, LoadOptions{})
	if err != nil {
		t.Fatalf("LoadMemory failed: %v", err)
	}

	// Concept.Doc points to owning Document and shares RawBytes/Frontmatter backing storage.
	docA, ok := b.Document("a.md")
	if !ok {
		t.Fatal("Document(a.md) not found")
	}
	cA, ok := b.Concept("a.md")
	if !ok {
		t.Fatal("Concept(a.md) not found")
	}
	if cA.Doc != docA {
		t.Fatalf("Concept.Doc != owning Document")
	}
	if &cA.RawBytes[0] != &docA.RawBytes[0] {
		t.Fatalf("Concept.RawBytes does not share backing array with Document.RawBytes")
	}
	if cA.Frontmatter != docA.Frontmatter {
		t.Fatalf("Concept.Frontmatter does not share Document.Frontmatter pointer")
	}

	// ParseDocumentBytes also links Concept.Doc to Document.
	parsedDoc, _ := ParseDocumentBytes("x.md", []byte("---\ntype: Note\ntitle: X\n---\n# X\n"), ParseOptions{})
	if parsedDoc.Concept == nil || parsedDoc.Concept.Doc != parsedDoc {
		t.Fatalf("ParseDocumentBytes did not set Concept.Doc")
	}

	// Mutating slices returned by read-only accessors must NOT mutate Bundle internals.
	docs := b.DocumentList()
	docs[0] = nil
	if b.Docs[0] == nil {
		t.Fatal("DocumentList did not return a defensive copy")
	}

	concepts := b.ConceptList()
	concepts[0] = nil
	if b.Concepts[0] == nil {
		t.Fatal("ConceptList did not return a defensive copy")
	}

	diags := b.AllDiagnostics()
	if len(diags) == 0 {
		t.Fatal("expected unresolved-link diagnostic")
	}
	diags[0].Code = "mutated"
	if b.Diagnostics[0].Code == "mutated" {
		t.Fatal("AllDiagnostics did not return a defensive copy")
	}

	cEdges := b.ConceptEdges()
	cEdges[0].Kind = "mutated"
	if b.Edges[0].Kind == "mutated" {
		t.Fatal("ConceptEdges did not return a defensive copy")
	}

	dEdges := b.AllDocEdges()
	dEdges[0].Kind = "mutated"
	if b.DocEdges[0].Kind == "mutated" {
		t.Fatal("AllDocEdges did not return a defensive copy")
	}

	outA := b.OutboundEdges("a.md")
	outA[0].Kind = "mutated"
	if b.Outbound["a.md"][0].Kind == "mutated" {
		t.Fatal("OutboundEdges did not return a defensive copy")
	}

	inB := b.InboundEdges("b.md")
	inB[0].Kind = "mutated"
	if b.Inbound["b.md"][0].Kind == "mutated" {
		t.Fatal("InboundEdges did not return a defensive copy")
	}

	docOutIdx := b.DocOutboundEdges("index.md")
	docOutIdx[0].Kind = "mutated"
	if b.DocOutbound["index.md"][0].Kind == "mutated" {
		t.Fatal("DocOutboundEdges did not return a defensive copy")
	}

	docInA := b.DocInboundEdges("a.md")
	docInA[0].Kind = "mutated"
	if b.DocInbound["a.md"][0].Kind == "mutated" {
		t.Fatal("DocInboundEdges did not return a defensive copy")
	}

	// Nil-receiver safety across all accessors.
	var nilB *Bundle
	if _, ok := nilB.Document("a.md"); ok {
		t.Fatal("nil.Document should return false")
	}
	if _, ok := nilB.Concept("a.md"); ok {
		t.Fatal("nil.Concept should return false")
	}
	if nilB.DocumentList() != nil || nilB.ConceptList() != nil || nilB.AllDiagnostics() != nil {
		t.Fatal("nil list accessors should return nil")
	}
	if nilB.ConceptEdges() != nil || nilB.AllDocEdges() != nil ||
		nilB.OutboundEdges("a.md") != nil || nilB.InboundEdges("a.md") != nil ||
		nilB.DocOutboundEdges("a.md") != nil || nilB.DocInboundEdges("a.md") != nil {
		t.Fatal("nil edge accessors should return nil")
	}
	if nilB.HasFile("a.md") || nilB.HasDir("a") || nilB.HasErrors() {
		t.Fatal("nil boolean accessors should return false")
	}
	if e, w := nilB.DiagnosticCounts(); e != 0 || w != 0 {
		t.Fatalf("nil.DiagnosticCounts = (%d, %d), want (0, 0)", e, w)
	}
	if got := nilB.CanonicalPath("a.md"); got != "a.md" {
		t.Fatalf("nil.CanonicalPath = %q, want a.md", got)
	}
}

// spyReadLinkFS wraps an fs.ReadLinkFS and fails the test if Stat is ever called
// on a symlink path, proving component-by-component Lstat+ReadLink confinement.
type spyReadLinkFS struct {
	t        *testing.T
	base     fs.ReadLinkFS
	symlinks map[string]bool
}

func (s spyReadLinkFS) Open(name string) (fs.File, error) {
	if s.symlinks[name] {
		s.t.Errorf("unexpected Open(%q) on symlink path", name)
	}
	return s.base.Open(name)
}

func (s spyReadLinkFS) Stat(name string) (fs.FileInfo, error) {
	if s.symlinks[name] {
		s.t.Errorf("unexpected Stat(%q) on symlink path; must resolve via Lstat+ReadLink", name)
	}
	return fs.Stat(s.base, name)
}

func (s spyReadLinkFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return fs.ReadDir(s.base, name)
}

func (s spyReadLinkFS) ReadLink(name string) (string, error) {
	return s.base.ReadLink(name)
}

func (s spyReadLinkFS) Lstat(name string) (fs.FileInfo, error) {
	return s.base.Lstat(name)
}

func TestLoadFSMultiHopAndIntermediateDirSymlinkConfinement(t *testing.T) {
	parent := t.TempDir()
	writeFile(t, parent, "outside.md", "---\ntype: Secret\ntitle: Outside\n---\n")
	writeFile(t, parent, "extdir/secret.md", "---\ntype: Secret\ntitle: External Dir Secret\n---\n")

	root := filepath.Join(parent, "bundle")
	writeFile(t, root, "index.md", "---\nokf_version: \"0.3\"\ntitle: Symlink Confinement\n---\n")
	writeFile(t, root, "sub/target.md", "---\ntype: Note\ntitle: Target\n---\nBody.\n")

	links := map[string]string{
		"escape.md":     "../outside.md",      // direct escape
		"chain.md":      "escape.md",          // multi-hop escape -> escape.md -> ../outside.md
		"extdir":        "../extdir",          // directory symlink escaping root
		"sneaky.md":     "extdir/secret.md",   // intermediate symlinked directory escaping root
		"loop-a.md":     "loop-b.md",          // symlink cycle
		"loop-b.md":     "loop-a.md",          // symlink cycle
		"sub-link":      "sub",                // in-bundle directory symlink
		"via-dir.md":    "sub-link/target.md", // file symlink traversing in-bundle dir symlink
		"sub/root-link": "..",                 // symlink resolving to bundle root dir
	}
	symSet := make(map[string]bool, len(links))
	for rel, target := range links {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, full); err != nil {
			t.Fatal(err)
		}
		symSet[rel] = true
	}

	dirFS, ok := os.DirFS(root).(fs.ReadLinkFS)
	if !ok {
		t.Fatalf("os.DirFS does not implement fs.ReadLinkFS")
	}

	bFS, err := LoadFS(context.Background(), spyReadLinkFS{
		t:        t,
		base:     dirFS,
		symlinks: symSet,
	}, LoadOptions{})
	if err != nil {
		t.Fatalf("LoadFS failed: %v", err)
	}

	bDisk, err := LoadContext(context.Background(), root, LoadOptions{})
	if err != nil {
		t.Fatalf("LoadContext failed: %v", err)
	}

	for name, b := range map[string]*Bundle{"LoadFS": bFS, "LoadContext": bDisk} {
		diags := b.AllDiagnostics()
		for _, escPath := range []string{"escape.md", "chain.md", "extdir", "sneaky.md"} {
			if !hasDiag(diags, CodeSymlinkEscaping, SeverityWarning, escPath) {
				t.Errorf("%s: expected okf/symlink-escaping on %q, got %#v", name, escPath, diags)
			}
		}
		for _, loopPath := range []string{"loop-a.md", "loop-b.md"} {
			if !hasDiag(diags, CodeSymlinkBroken, SeverityWarning, loopPath) {
				t.Errorf("%s: expected okf/symlink-broken on %q, got %#v", name, loopPath, diags)
			}
		}
		for _, dirLink := range []string{"sub-link", "sub/root-link"} {
			if !hasDiag(diags, CodeSymlinkDirSkipped, SeverityWarning, dirLink) {
				t.Errorf("%s: expected okf/symlink-dir-skipped on %q, got %#v", name, dirLink, diags)
			}
		}
		if got := b.CanonicalPath("via-dir.md"); got != "sub/target.md" {
			t.Errorf("%s: CanonicalPath(via-dir.md) = %q, want sub/target.md", name, got)
		}
		if _, leaked := b.Concept("sneaky.md"); leaked {
			t.Errorf("%s: sneaky.md must not load as concept", name)
		}
		if _, leaked := b.Concept("chain.md"); leaked {
			t.Errorf("%s: chain.md must not load as concept", name)
		}
	}
}

func TestPolicyDefensiveCloningAndWithFileSymlinkParentConflict(t *testing.T) {
	// 1. Mutating opts.Policy after LoadMemory must not corrupt b.callerPolicy or subsequent WithFile.
	callerPol := Policy{
		RequireFields: []string{"title"},
		Rules: map[string]RuleLevel{
			CodeUnresolvedLink: RuleError,
		},
	}
	b, err := LoadMemory(context.Background(), map[string][]byte{
		"index.md": []byte("---\nokf_version: \"0.3\"\ntitle: Policy Isolation\n---\n"),
		"a.md":     []byte("---\ntype: Note\ntitle: A\n---\nSee [missing](nope.md).\n"),
	}, LoadOptions{Policy: callerPol})
	if err != nil {
		t.Fatalf("LoadMemory failed: %v", err)
	}

	// Mutate caller's slices and map AFTER LoadMemory.
	callerPol.RequireFields[0] = "description"
	callerPol.Rules[CodeUnresolvedLink] = RuleOff

	// Rebuilding index.md via WithFile merges b.bundlePolicy with b.callerPolicy;
	// it must still see the original RequireFields=["title"] and unresolved-link=error!
	bAfterIdx, err := b.WithFile(context.Background(), "index.md", []byte("---\nokf_version: \"0.3\"\ntitle: Updated\n---\n"))
	if err != nil {
		t.Fatalf("WithFile(index.md) failed: %v", err)
	}
	if !hasDiag(bAfterIdx.AllDiagnostics(), CodeUnresolvedLink, SeverityError, "a.md") {
		t.Fatalf("post-Load opts.Policy mutation corrupted callerPolicy: %#v", bAfterIdx.AllDiagnostics())
	}
	if hasDiag(bAfterIdx.AllDiagnostics(), CodePolicyMissingField, SeverityWarning, "a.md") {
		t.Fatalf("post-Load opts.Policy slice mutation leaked into RequireFields: %#v", bAfterIdx.AllDiagnostics())
	}

	// 2. Mutating b2.EffectivePolicy after WithFile must not corrupt parent b.EffectivePolicy.
	b2, err := b.WithFile(context.Background(), "b.md", []byte("---\ntype: Note\ntitle: B\n---\n"))
	if err != nil {
		t.Fatalf("WithFile(b.md) failed: %v", err)
	}
	b2.EffectivePolicy.RequireFields[0] = "mutated"
	b2.EffectivePolicy.Rules[CodeUnresolvedLink] = RuleOff
	if b.EffectivePolicy.RequireFields[0] != "title" {
		t.Fatalf("mutating b2.EffectivePolicy.RequireFields corrupted parent b: %v", b.EffectivePolicy.RequireFields)
	}
	if b.EffectivePolicy.Rules[CodeUnresolvedLink] != RuleError {
		t.Fatalf("mutating b2.EffectivePolicy.Rules corrupted parent b: %v", b.EffectivePolicy.Rules)
	}

	// 3. Ancestor directory conflict with an existing file symlink in WithFile must fail with fs.ErrInvalid.
	dir := t.TempDir()
	writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\n---\n")
	writeFile(t, dir, "target.md", "---\ntype: Note\ntitle: Target\n---\n")
	if err := os.Symlink("target.md", filepath.Join(dir, "alias.md")); err != nil {
		t.Fatal(err)
	}
	bSym, err := LoadContext(context.Background(), dir, LoadOptions{})
	if err != nil {
		t.Fatalf("LoadContext failed: %v", err)
	}
	if _, err := bSym.WithFile(context.Background(), "alias.md/child.md", []byte("# Child\n")); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("WithFile under file symlink parent = %v, want fs.ErrInvalid", err)
	}

	// 4. Deterministic file/dir conflict error in LoadMemory across repeated runs.
	multiConflict := map[string][]byte{
		"z":      []byte("file"),
		"z/1.md": []byte("nested"),
		"a":      []byte("file"),
		"a/1.md": []byte("nested"),
		"m":      []byte("file"),
		"m/1.md": []byte("nested"),
	}
	for range 10 {
		_, err := LoadMemory(context.Background(), multiConflict, LoadOptions{})
		var bio *BundleIOError
		if !errors.As(err, &bio) || !errors.Is(err, fs.ErrInvalid) || bio.Path != "a" {
			t.Fatalf("expected deterministic conflict on path \"a\", got %v", err)
		}
	}
}

func docPaths(docs []*Document) []string {
	out := make([]string, len(docs))
	for i, d := range docs {
		out[i] = d.Path
	}
	return out
}

func conceptPaths(concepts []*Concept) []string {
	out := make([]string, len(concepts))
	for i, c := range concepts {
		out[i] = c.Path
	}
	return out
}
