// Package mdscan implements a single-pass structural CommonMark and GFM
// scanner over raw Markdown byte slices.
//
// It extracts headings with byte-exact section spans, GitHub-aligned anchor
// slugs, hierarchical disambiguated section paths, manual HTML anchors, inline
// and reference-style links, footnotes, fenced code blocks, and pipe tables
// without mutating or re-rendering Markdown or touching the filesystem.
package mdscan
