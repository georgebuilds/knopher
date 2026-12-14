package mdscan_test

import (
	"fmt"

	"github.com/georgebuilds/knopher/mdscan"
)

func ExampleScan() {
	src := []byte("# Orders\n\nSee [SLA](sla.md#latency).\n\n## Examples\n\nQuery orders by day.\n")
	res := mdscan.Scan(src, 0, 1)
	h, _, err := mdscan.ResolveHeading(res.Headings, "examples")
	if err != nil {
		panic(err)
	}
	fmt.Printf("links=%d line=%q section=%q\n",
		len(res.Links),
		mdscan.LineText(src, res.Links[0].Line),
		h.SectionPath,
	)
	// Output:
	// links=1 line="See [SLA](sla.md#latency)." section="orders/examples"
}
