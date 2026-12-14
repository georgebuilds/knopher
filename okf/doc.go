// Package okf loads, traverses, and validates Open Knowledge Format (OKF) v0.3
// Markdown knowledge bundles from disk or in-memory byte slices.
//
// Bundle loading confines all disk reads inside the bundle root via
// os.OpenRoot, enforces case-sensitive path inventory across case-insensitive
// filesystems, classifies and deduplicates relative symlinks without walking
// directory symlinks, evaluates OKF conformance and optional x-knopher
// editorial policies, and never mutates files on disk.
package okf
