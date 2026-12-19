// Package okf loads, traverses, and validates Open Knowledge Format (OKF) v0.3
// Markdown knowledge bundles from disk (os.OpenRoot), any io/fs.FS (LoadFS),
// or in-memory byte maps (LoadMemory).
//
// Bundle loading runs through a composable six-phase pipeline (source
// enumeration and bounded reads, root index.md and policy parsing, parallel
// document parsing, frontmatter-ref resolution, optional Markdown body
// scanning and body-link validation, and policy evaluation). Disk loads
// confine all reads inside the bundle root via os.OpenRoot, enforce a
// case-sensitive path inventory across case-insensitive filesystems, classify
// and deduplicate relative symlinks without walking directory symlinks, and
// never mutate files on disk.
//
// Loaded bundles expose non-mutating re-validation (Bundle.Revalidate),
// zero-disk-I/O candidate edit dry-runs (Bundle.WithFile), and read-only
// accessor methods (Document, Concept, DocumentList, ConceptList,
// AllDiagnostics, edge and inventory accessors) as the v1.0-ready API surface.
package okf
