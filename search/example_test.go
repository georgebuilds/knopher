package search_test

import (
	"fmt"

	"github.com/georgebuilds/knopher/search"
)

func ExampleSearch() {
	docs := []search.Document{
		{
			Path:          "tables/orders.md",
			Title:         "Customer Orders",
			Type:          "Table",
			Tags:          []string{"sales"},
			Body:          "# Overview\n\nCompleted orders settle within the SLA window.\n",
			BodyStartLine: 5,
			Status:        "stable",
			StatusKnown:   true,
			TrustTier:     "human-reviewed",
		},
		{
			Path:          "tables/orders-v1.md",
			Title:         "Legacy Orders",
			Type:          "Table",
			Body:          "Deprecated legacy orders table.\n",
			BodyStartLine: 5,
			Status:        "deprecated",
			StatusKnown:   true,
			TrustTier:     "unverified",
		},
	}

	resp := search.Search(docs, "orders sla", search.Options{
		Current: true,
		Limit:   5,
	})
	for _, hit := range resp.Hits {
		fmt.Printf("%s:%d %s\n", hit.Path, hit.Line, hit.Title)
	}
	// Output:
	// tables/orders.md:7 Customer Orders
}
