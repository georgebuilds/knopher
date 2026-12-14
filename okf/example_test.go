package okf_test

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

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
