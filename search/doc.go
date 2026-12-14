// Package search ranks in-memory OKF concept projections using field-weighted
// BM25F across path, title, tags, description, and body.
//
// It applies lifecycle and staleness demotions, supports metadata and custom
// predicate filtering without altering corpus IDF, extracts bounded
// match-centered snippets with 1-based file line coordinates, and preserves
// deterministic tie-breaking across single- and multi-root corpora. It has no
// filesystem, CLI, or third-party dependencies.
package search
