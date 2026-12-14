package frontmatter_test

import (
	"fmt"

	"github.com/georgebuilds/knopher/frontmatter"
)

func ExampleParse() {
	src := []byte("---\ntype: Metric\ntitle: \"Customer Orders\"\ntags: [billing, core]\n---\n\nBody text.\n")
	doc, err := frontmatter.Parse(src)
	if err != nil {
		panic(err)
	}
	title, _ := doc.Root.Get("title").AsString()
	fmt.Printf("has_frontmatter=%v title=%s body_line=%d\n", doc.HasFrontmatter, title, doc.BodyStartLine)
	// Output:
	// has_frontmatter=true title=Customer Orders body_line=6
}

func ExampleSpliceScalar() {
	src := []byte("---\ntype: \"Note\"\n# Keep comments and unknown keys\nx-owner: data-eng\ngenerated: { by: \"agent:carlos\", at: \"2026-01-01T00:00:00Z\" }\n---\nBody.\n")
	updated, err := frontmatter.SpliceScalar(src, "generated.at", "2026-12-14T12:00:00Z")
	if err != nil {
		panic(err)
	}
	fmt.Print(string(updated))
	// Output:
	// ---
	// type: "Note"
	// # Keep comments and unknown keys
	// x-owner: data-eng
	// generated: { by: "agent:carlos", at: "2026-12-14T12:00:00Z" }
	// ---
	// Body.
}

func ExampleFormatHeader() {
	hdr, err := frontmatter.FormatHeader([]frontmatter.HeaderField{
		{Key: "okf_version", Value: "0.3"},
		{Key: "title", Value: "Project Wiki"},
	})
	if err != nil {
		panic(err)
	}
	fmt.Print(string(hdr))
	// Output:
	// ---
	// okf_version: "0.3"
	// title: "Project Wiki"
	// ---
}
