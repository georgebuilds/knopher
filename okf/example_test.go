package okf_test

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/georgebuilds/knopher/okf"
	"github.com/georgebuilds/knopher/search"
)

func ExampleLoadContext() {
	dir, err := os.MkdirTemp("", "knopher-example-*")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)

	if err := os.MkdirAll(filepath.Join(dir, "tables"), 0o755); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.md"), []byte("---\nokf_version: \"0.3\"\ntitle: Example Wiki\n---\n"), 0o644); err != nil {
		log.Fatal(err)
	}
	orders := "---\ntype: Table\ntitle: Customer Orders\ntags: [sales]\nstatus: stable\n---\n\n# Overview\n\nCompleted orders settle within the SLA window.\n"
	if err := os.WriteFile(filepath.Join(dir, "tables", "orders.md"), []byte(orders), 0o644); err != nil {
		log.Fatal(err)
	}

	ctx := context.Background()
	b, err := okf.LoadContext(ctx, dir, okf.LoadOptions{
		Workers: 4,
	})
	if err != nil {
		log.Fatal(err) // fatal root I/O (*okf.BundleIOError) or ctx.Err()
	}
	if b.HasErrors() {
		for _, d := range b.Diagnostics {
			log.Printf("%s:%d [%s] %s", d.Path, d.Line, d.Code, d.Message)
		}
	}
	resp := search.Search(b.SearchDocuments(0), "orders sla", search.Options{
		Current: true,
		Limit:   5,
	})
	for _, hit := range resp.Hits {
		fmt.Printf("%s:%d (%.4f) %s\n", hit.Path, hit.Line, hit.Score, hit.Title)
	}
	// Output:
	// tables/orders.md:10 (0.8608) Customer Orders
}

func ExampleParseDocumentBytes() {
	raw := []byte("---\ntype: \"Metric\"\ntitle: \"Daily Active Users\"\nstatus: \"stable\"\n---\n\n# Definition\n\nDistinct accounts active in a UTC day.\n")
	doc, diags := okf.ParseDocumentBytes("metrics/dau.md", raw, okf.ParseOptions{
		VersionMode: okf.Version03,
	})
	fmt.Printf("kind=%s title=%s diagnostics=%d\n", doc.Kind, doc.DisplayTitle(), len(diags))
	// Output:
	// kind=concept title=Daily Active Users diagnostics=0
}

func ExampleParseSpecVersion() {
	v03 := okf.ParseSpecVersion("0.3")
	v04 := okf.ParseSpecVersion("0.4")
	fmt.Printf("0.3 supported=%v requiresType=%v\n", v03.Supported, v03.RequiresConceptType())
	fmt.Printf("0.4 supported=%v parsed=%v major=%d minor=%d\n", v04.Supported, v04.Parsed, v04.Major, v04.Minor)
	// Output:
	// 0.3 supported=true requiresType=false
	// 0.4 supported=false parsed=true major=0 minor=4
}

func ExampleParsePolicy() {
	raw := []byte("---\nokf_version: \"0.3\"\nx-knopher:\n  check_orphans: true\n  rules:\n    policy/orphan: error\n---\n")
	doc, _ := okf.ParseDocumentBytes("index.md", raw, okf.ParseOptions{})
	pol, diags := okf.ParsePolicy(doc)
	fmt.Printf("orphan=%s diagnostics=%d\n", pol.RuleLevel(okf.CodePolicyOrphan), len(diags))
	// Output:
	// orphan=error diagnostics=0
}

func ExampleBundle_WithFile() {
	ctx := context.Background()
	asOf := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	b, err := okf.LoadMemory(ctx, map[string][]byte{
		"index.md":  []byte("---\nokf_version: \"0.3\"\ntitle: Demo\n---\n"),
		"orders.md": []byte("---\ntype: Table\ntitle: Orders\nstale_after: \"2026-06-15\"\n---\n# Orders\n"),
	}, okf.LoadOptions{AsOf: asOf})
	if err != nil {
		log.Fatal(err)
	}

	// Dry-run a candidate edit in memory before writing to disk.
	candidate := []byte("---\ntype: Table\ntitle: Orders\nstale_after: \"2026-06-15\"\n---\n# Orders\n\nSee [missing](nope.md).\n")
	dryRun, err := b.WithFile(ctx, "orders.md", candidate)
	if err != nil {
		log.Fatal(err)
	}

	// Re-evaluate staleness at a later timestamp without mutating the original bundle.
	future := b.Revalidate(okf.Policy{CheckStale: true}, time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC))
	fmt.Printf("orig=%d dryRun=%s future=%s\n", len(b.AllDiagnostics()), dryRun.AllDiagnostics()[0].Code, future[0].Code)
	// Output:
	// orig=0 dryRun=okf/unresolved-link future=okf/stale-concept
}
