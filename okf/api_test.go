package okf

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/georgebuilds/knopher/search"
)

func TestLoadContextCancellation(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\ntitle: Cancel Test\n---\n")
	writeFile(t, dir, "a.md", "---\ntype: Note\ntitle: A\n---\nBody A\n")
	writeFile(t, dir, "b.md", "---\ntype: Note\ntitle: B\n---\nBody B\n")

	// 1. Pre-canceled context returns context.Canceled directly (not *BundleIOError).
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := LoadContext(canceledCtx, dir, LoadOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	var bio *BundleIOError
	if errors.As(err, &bio) {
		t.Fatalf("cancellation must not wrap in *BundleIOError: %v", err)
	}

	// 2. Context canceled mid-walk inside SkipPath returns context.Canceled cleanly.
	midCtx, midCancel := context.WithCancel(context.Background())
	defer midCancel()
	_, err = LoadContext(midCtx, dir, LoadOptions{
		SkipPath: func(relPath string, isDir bool) bool {
			if relPath == "a.md" {
				midCancel()
			}
			return false
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected mid-walk context.Canceled, got %v", err)
	}

	// 3. CheckExternalLinks respects canceled context.
	b, err := LoadContext(context.Background(), dir, LoadOptions{})
	if err != nil {
		t.Fatalf("LoadContext failed: %v", err)
	}
	if _, err := CheckExternalLinks(canceledCtx, b, []string{filepath.Join(dir, "a.md")}); !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckExternalLinks canceled expected context.Canceled, got %v", err)
	}
}

func TestLoadOptionsSkipPathAndMaxFileBytes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\ntitle: Bounds Test\n---\n")
	writeFile(t, dir, "keep/good.md", "---\ntype: Note\ntitle: Good\n---\nShort body.\n")
	writeFile(t, dir, "ignored_dir/secret.md", "---\ntype: Note\ntitle: Secret\n---\nShould be skipped.\n")
	writeFile(t, dir, "keep/skip-me.md", "---\ntype: Note\ntitle: Skip\n---\nShould be skipped.\n")
	writeFile(t, dir, "keep/large.md", "---\ntype: Note\ntitle: Large\n---\n"+strings.Repeat("x", 1024)+"\n")
	writeFile(t, dir, ".hidden/dot.md", "---\ntype: Note\ntitle: Dot\n---\n")

	var seenDot bool
	b, err := LoadContext(context.Background(), dir, LoadOptions{
		MaxFileBytes: 256,
		SkipPath: func(relPath string, isDir bool) bool {
			if strings.HasPrefix(relPath, ".") {
				seenDot = true
			}
			if isDir && relPath == "ignored_dir" {
				return true
			}
			return relPath == "keep/skip-me.md"
		},
	})
	if err != nil {
		t.Fatalf("LoadContext failed: %v", err)
	}
	if seenDot {
		t.Fatal("SkipPath must not be called for dot-prefixed entries")
	}
	if b.Dirs["ignored_dir"] || b.Files["ignored_dir/secret.md"] || b.Files["keep/skip-me.md"] {
		t.Fatalf("excluded entries leaked into bundle inventory: dirs=%v files=%v", b.Dirs, b.Files)
	}
	if _, ok := b.ConceptByPath["keep/good.md"]; !ok {
		t.Fatal("expected keep/good.md to load")
	}
	if _, ok := b.ConceptByPath["keep/large.md"]; ok {
		t.Fatal("expected oversized keep/large.md not to load as concept")
	}
	if !hasDiag(b.Diagnostics, CodeFileTooLarge, SeverityError, "keep/large.md") {
		t.Fatalf("expected okf/file-too-large on keep/large.md, got %#v", b.Diagnostics)
	}

	// Negative MaxFileBytes disables the size limit.
	bUnlimited, err := LoadContext(context.Background(), dir, LoadOptions{
		MaxFileBytes: -1,
		SkipPath: func(relPath string, isDir bool) bool {
			return (isDir && relPath == "ignored_dir") || relPath == "keep/skip-me.md"
		},
	})
	if err != nil {
		t.Fatalf("LoadContext unlimited failed: %v", err)
	}
	if _, ok := bUnlimited.ConceptByPath["keep/large.md"]; !ok {
		t.Fatal("expected keep/large.md to load when MaxFileBytes < 0")
	}

	// Oversized root index.md also produces okf/file-too-large cleanly.
	bTinyLimit, err := LoadContext(context.Background(), dir, LoadOptions{
		MaxFileBytes: 16,
	})
	if err != nil {
		t.Fatalf("LoadContext tiny limit failed: %v", err)
	}
	if !hasDiag(bTinyLimit.Diagnostics, CodeFileTooLarge, SeverityError, "index.md") {
		t.Fatalf("expected okf/file-too-large on index.md, got %#v", bTinyLimit.Diagnostics)
	}
}

func TestParseDocumentBytes(t *testing.T) {
	asOf := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)

	// 1. Valid concept with staleness and trust tier evaluation.
	rawConcept := []byte("---\ntype: \"Metric\"\ntitle: \"Orders\"\nstale_after: \"2026-06-01\"\ngenerated:\n  by: \"agent:carlos\"\n  at: \"2026-05-01T00:00:00Z\"\nverified:\n  - by: \"human:alice\"\n    at: \"2026-05-02T00:00:00Z\"\n---\n\n# Overview\n\nOrder metric body.\n")
	doc, diags := ParseDocumentBytes("metrics/orders.md", rawConcept, ParseOptions{
		VersionMode: Version03,
		AsOf:        asOf,
	})
	if len(diags) != 0 {
		t.Fatalf("unexpected diagnostics: %#v", diags)
	}
	if doc.Kind != DocConcept || doc.Concept == nil {
		t.Fatalf("expected DocConcept, got %+v", doc)
	}
	if !doc.Concept.Stale || doc.Concept.TrustTier != TrustHumanReviewed || len(doc.Scan.Headings) != 1 {
		t.Fatalf("unexpected concept state: %+v", doc.Concept)
	}

	// 2. Root index.md warns on unquoted okf_version float.
	_, idxDiags := ParseDocumentBytes("index.md", []byte("---\nokf_version: 0.3\n---\n# Wiki\n"), ParseOptions{})
	if !hasDiag(idxDiags, CodeNonStringField, SeverityWarning, "index.md") {
		t.Fatalf("expected okf/non-string-field on unquoted okf_version, got %#v", idxDiags)
	}

	// 3. Subdirectory index.md rejects frontmatter.
	_, subIdxDiags := ParseDocumentBytes("metrics/index.md", []byte("---\ntitle: Bad\n---\n"), ParseOptions{})
	if !hasDiag(subIdxDiags, CodeSubdirIndexFrontmatter, SeverityError, "metrics/index.md") {
		t.Fatalf("expected okf/subdir-index-frontmatter, got %#v", subIdxDiags)
	}

	// 4. log.md rejects frontmatter and checks date headings.
	_, logFMDiags := ParseDocumentBytes("log.md", []byte("---\ntype: Log\n---\n"), ParseOptions{})
	if !hasDiag(logFMDiags, CodeLogFrontmatter, SeverityError, "log.md") {
		t.Fatalf("expected okf/log-frontmatter, got %#v", logFMDiags)
	}
	_, logDateDiags := ParseDocumentBytes("log.md", []byte("# Log\n\n## not-a-date\n"), ParseOptions{})
	if !hasDiag(logDateDiags, CodeLogDateHeading, SeverityError, "log.md") {
		t.Fatalf("expected okf/log-date-heading, got %#v", logDateDiags)
	}

	// 5. Legacy 0.2 requires type on non-reserved .md files; 0.3 skips non-concepts cleanly.
	plain := []byte("# Plain Note\n")
	doc03, diags03 := ParseDocumentBytes("notes/plain.md", plain, ParseOptions{VersionMode: Version03})
	if doc03.Kind != DocOther || len(diags03) != 0 {
		t.Fatalf("Version03 plain note = (%v, %#v)", doc03.Kind, diags03)
	}
	_, diagsLegacy := ParseDocumentBytes("notes/plain.md", plain, ParseOptions{VersionMode: VersionLegacy})
	if !hasDiag(diagsLegacy, CodeMissingType, SeverityError, "notes/plain.md") {
		t.Fatalf("expected okf/missing-type in VersionLegacy, got %#v", diagsLegacy)
	}
}

func TestResolveRefNeighborsAndSearchDocuments(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\ntitle: Demo\n---\n")
	writeFile(t, dir, "a/alpha.md", "---\ntype: Concept\ntitle: Alpha\n---\n# Alpha\n\nLinks [Beta](../b/beta.md).\n")
	writeFile(t, dir, "b/beta.md", "---\ntype: Concept\ntitle: Beta\n---\n# Beta\n\nLinks [Gamma](gamma.md).\n")
	writeFile(t, dir, "b/gamma.md", "---\ntype: Concept\ntitle: Gamma\n---\n# Gamma\n\nTarget latency SLA.\n")
	writeFile(t, dir, "a/dup.md", "---\ntype: Concept\ntitle: Dup A\n---\n")
	writeFile(t, dir, "b/dup.md", "---\ntype: Concept\ntitle: Dup B\n---\n")
	writeFile(t, dir, "a/index.md", "# Section A\n")
	writeFile(t, dir, "empty_dir/note.txt", "plain")

	b, err := LoadContext(context.Background(), dir, LoadOptions{})
	if err != nil {
		t.Fatalf("LoadContext failed: %v", err)
	}

	// ResolveRef: exact, extensionless, unique bare stem, directory index, FS path.
	if d, err := b.ResolveRef("a/alpha.md", ResolveOptions{}); err != nil || d.Path != "a/alpha.md" {
		t.Fatalf("exact ResolveRef = (%v, %v)", d, err)
	}
	if d, err := b.ResolveRef("a/alpha", ResolveOptions{}); err != nil || d.Path != "a/alpha.md" {
		t.Fatalf("extensionless ResolveRef = (%v, %v)", d, err)
	}
	if d, err := b.ResolveRef("gamma", ResolveOptions{}); err != nil || d.Path != "b/gamma.md" {
		t.Fatalf("stem ResolveRef = (%v, %v)", d, err)
	}
	if d, err := b.ResolveRef("a", ResolveOptions{AllowReserved: true}); err != nil || d.Path != "a/index.md" {
		t.Fatalf("dir ResolveRef with AllowReserved = (%v, %v)", d, err)
	}
	if _, err := b.ResolveRef("a/index.md", ResolveOptions{AllowReserved: false}); !errors.Is(err, ErrRefNotFound) {
		t.Fatalf("expected ErrRefNotFound when AllowReserved=false, got %v", err)
	}
	if d, err := b.ResolveRef(filepath.Join(dir, "b", "beta.md"), ResolveOptions{WorkDir: dir}); err != nil || d.Path != "b/beta.md" {
		t.Fatalf("abs FS ResolveRef = (%v, %v)", d, err)
	}

	// Ambiguous bare stem returns ErrRefAmbiguous with sorted Candidates.
	_, err = b.ResolveRef("dup", ResolveOptions{})
	var re *RefError
	if !errors.Is(err, ErrRefAmbiguous) || !errors.As(err, &re) {
		t.Fatalf("expected ErrRefAmbiguous *RefError, got %v", err)
	}
	if len(re.Candidates) != 2 || re.Candidates[0] != "a/dup.md" || re.Candidates[1] != "b/dup.md" {
		t.Fatalf("unexpected ambiguous candidates: %v", re.Candidates)
	}

	// Directory without index.md returns ErrDirNoIndex.
	_, err = b.ResolveRef("empty_dir", ResolveOptions{AllowReserved: true})
	if !errors.Is(err, ErrDirNoIndex) || !errors.As(err, &re) || re.Dir != "empty_dir" {
		t.Fatalf("expected ErrDirNoIndex for empty_dir, got %v", err)
	}

	// Neighbors: outbound depth 2 reaches alpha (0) -> beta (1) -> gamma (2).
	nbOut := b.Neighbors("a/alpha.md", NeighborOptions{Depth: 2, Direction: DirectionOutbound})
	if len(nbOut) != 3 || nbOut[0].Concept.Path != "a/alpha.md" || nbOut[0].Distance != 0 ||
		nbOut[1].Concept.Path != "b/beta.md" || nbOut[1].Distance != 1 ||
		nbOut[2].Concept.Path != "b/gamma.md" || nbOut[2].Distance != 2 {
		t.Fatalf("unexpected outbound neighbors: %+v", nbOut)
	}
	// Inbound from gamma depth 1 reaches beta only.
	nbIn := b.Neighbors("b/gamma.md", NeighborOptions{Depth: 1, Direction: DirectionInbound})
	if len(nbIn) != 2 || nbIn[1].Concept.Path != "b/beta.md" {
		t.Fatalf("unexpected inbound neighbors: %+v", nbIn)
	}
	// EdgeKinds filter excluding markdown_link yields only start concept.
	nbNone := b.Neighbors("a/alpha.md", NeighborOptions{Depth: 2, EdgeKinds: []string{EdgeSupersededBy}})
	if len(nbNone) != 1 || nbNone[0].Concept.Path != "a/alpha.md" {
		t.Fatalf("unexpected filtered neighbors: %+v", nbNone)
	}
	// Missing concept returns nil.
	if nbMissing := b.Neighbors("missing.md", NeighborOptions{Depth: 1}); nbMissing != nil {
		t.Fatalf("expected nil for missing concept, got %+v", nbMissing)
	}

	// SearchDocuments sets BodyStartLine so search.Search returns accurate Hit.Line.
	docs := b.SearchDocuments(7)
	resp := search.Search(docs, "latency sla", search.Options{Limit: 5})
	if len(resp.Hits) != 1 || resp.Hits[0].Path != "b/gamma.md" || resp.Hits[0].Source != 7 || resp.Hits[0].Line != 7 {
		t.Fatalf("unexpected SearchDocuments + Search hit: %+v", resp.Hits)
	}
}

func TestResolveRefAllowReservedFalseAndRefErrorNilSafety(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\ntitle: Demo\n---\n")
	writeFile(t, dir, "orders/index.md", "# Orders Section\n")
	writeFile(t, dir, "concepts/orders.md", "---\ntype: Concept\ntitle: Orders Concept\n---\n")
	writeFile(t, dir, "empty_dir/readme.txt", "plain")
	writeFile(t, dir, "only_dir/index.md", "# Only Dir Index\n")

	b, err := LoadContext(context.Background(), dir, LoadOptions{})
	if err != nil {
		t.Fatalf("LoadContext failed: %v", err)
	}

	// AllowReserved=false must NOT emit ErrDirNoIndex for a directory that has index.md
	// and must fall through to bare-stem concept resolution when a concept shares the directory name.
	doc, err := b.ResolveRef("orders", ResolveOptions{AllowReserved: false})
	if err != nil || doc.Path != "concepts/orders.md" {
		t.Fatalf("ResolveRef(orders, AllowReserved=false) = (%v, %v), want concepts/orders.md", doc, err)
	}

	// AllowReserved=false on a directory with no matching concept returns ErrRefNotFound (not ErrDirNoIndex).
	if _, err := b.ResolveRef("only_dir", ResolveOptions{AllowReserved: false}); !errors.Is(err, ErrRefNotFound) {
		t.Fatalf("ResolveRef(only_dir, AllowReserved=false) = %v, want ErrRefNotFound", err)
	}
	if _, err := b.ResolveRef("empty_dir", ResolveOptions{AllowReserved: false}); !errors.Is(err, ErrRefNotFound) {
		t.Fatalf("ResolveRef(empty_dir, AllowReserved=false) = %v, want ErrRefNotFound", err)
	}

	// AllowReserved=true still resolves directory index and returns ErrDirNoIndex for empty_dir.
	if d, err := b.ResolveRef("orders", ResolveOptions{AllowReserved: true}); err != nil || d.Path != "orders/index.md" {
		t.Fatalf("ResolveRef(orders, AllowReserved=true) = (%v, %v), want orders/index.md", d, err)
	}
	if _, err := b.ResolveRef("empty_dir", ResolveOptions{AllowReserved: true}); !errors.Is(err, ErrDirNoIndex) {
		t.Fatalf("ResolveRef(empty_dir, AllowReserved=true) = %v, want ErrDirNoIndex", err)
	}

	// RefError.Error must never panic when Err or receiver is nil.
	if msg := (&RefError{Ref: "x"}).Error(); msg == "" {
		t.Fatal("expected non-empty error string for RefError{Ref: \"x\"}")
	}
	if msg := (&RefError{}).Error(); msg == "" {
		t.Fatal("expected non-empty error string for empty RefError")
	}
	var nilRefErr *RefError
	if msg := nilRefErr.Error(); msg == "" {
		t.Fatal("expected non-empty error string for nil *RefError")
	}
}

func TestLoadOptionsMaxFileBytesMaxInt64(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\ntitle: MaxInt64 Test\n---\n")
	writeFile(t, dir, "note.md", "---\ntype: Note\ntitle: Note\n---\nBody.\n")

	b, err := LoadContext(context.Background(), dir, LoadOptions{
		MaxFileBytes: math.MaxInt64,
	})
	if err != nil {
		t.Fatalf("LoadContext(MaxFileBytes: math.MaxInt64) failed: %v", err)
	}
	if _, ok := b.ConceptByPath["note.md"]; !ok {
		t.Fatalf("expected note.md to load with MaxFileBytes=math.MaxInt64")
	}
}
