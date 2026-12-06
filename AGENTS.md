# Knopher: Agent & Contributor Notes

This file describes the codebase architecture, invariants, and sharp edges for anyone (human or agent) working on `knopher` / `knp`. For user-facing usage and install instructions, see [README.md](README.md). For contributor checks, see [CONTRIBUTING.md](CONTRIBUTING.md).

## Project overview

Knopher is a zero-dependency, zero-CGO Go CLI for searching, reading, traversing, and validating [Open Knowledge Format (OKF) v0.3](https://github.com/open-knowledge-format/open-knowledge-format/blob/527e81aff55992be21507e97004286789126f88c/SPEC.md) Markdown knowledge bundles. It operates directly on a directory of Markdown files with YAML frontmatter (mounted personal vaults or Git repositories) with no required config file, daemon, or required index.

- **Go toolchain:** Go `1.27.4` (`go.mod` must stay at zero `require` directives; verify with `go list -m all`).
- **Build constraint:** `CGO_ENABLED=0` everywhere.
- **Binaries:** `cmd/knopher` is the canonical binary; `cmd/knp` is a thin wrapper calling the exact same `internal/cli.Run`. Homebrew and local installs may also symlink `knp -> knopher`. Program name detection uses `filepath.Base(args[0])` so usage, help, and error hints automatically reflect whichever name invoked the process.

## Package architecture

| Package | Responsibility |
| --- | --- |
| `cmd/knopher`, `cmd/knp` | Minimal process entrypoints wiring `os.Args`, standard streams, `time.Now`, `os.Getenv`, and `os.Getwd` into `internal/cli.Run`. |
| `internal/cli` | Global flag parsing (repeatable `--root` for `search`, `--as-of`), root discovery (`--root` > `$KNOPHER_ROOT` > `$OKF_ROOT` > ancestor `index.md` stopping at `.git` > `.`), multi-root validation/deduplication/disjointness checks, forgiving target reference resolution, subcommand routing (`search`, `list`, `show`, `read`, `links`, `neighbors`/`related`, `graph`, `stats`, `validate`, `help`, `version`), strict flag reordering, text/JSON envelopes, and exit-code mapping. Split across `cli.go`, `commands_core.go`, `commands_explore.go`, and `roots.go`. |
| `internal/frontmatter` | Bounded recursive-descent parser for the OKF v0.3 YAML 1.2 Core Schema subset. Splits `---` blocks, preserves 1-based line numbers and exact `BodyStart` byte offsets, rejects duplicate keys at every nesting level, enforces strict `AsString()` vs `ScalarText()` typing and OKF §11.2 `IsEmpty()` (empty mappings `{}` are not absent), supports dot-path `LookupPath()`, and returns typed line-anchored errors on unsupported YAML (`&`, `*`, `!`, `<<`, `?`, `%`). |
| `internal/mdscan` | Single-pass structural CommonMark + GFM scanner over raw `[]byte`. Tracks container blocks (blockquotes and list-item content columns) for fenced/indented code suppression, HTML comments, multi-line inline code spans and links, ATX/Setext headings with byte-exact section spans, GitHub-aligned anchor slugs (preserving `--` when punctuation between spaces is stripped, stripping HTML tags and word-boundary `_emphasis_`, decoding HTML entities) + hierarchical disambiguated section paths, separate manual HTML anchors (`Result.Anchors`), GFM tables, 1- and 2-line reference link definitions, and footnotes (`[^id]`). Never mutates or re-renders Markdown. |
| `internal/okf` | Bundle loading via `os.OpenRoot`, case-sensitive path inventory, symlink classification and deduplication, parallel `.md` parsing across `runtime.GOMAXPROCS(0)` workers (`SkipBodyScan` fast path for `list`), first-class scanned bundle documents (`DocConcept`, `DocIndex`, `DocLog`, `DocOther`), split document-level (`DocEdges`/`DocInbound`/`DocOutbound`) vs concept-to-concept (`Edges`/`Inbound`/`Outbound`) graphs, OKF v0.3 vs legacy `0.1`/`0.2` rules, RFC 3339 timestamp/actor/trust-tier evaluation, `x-knopher:` + CLI editorial policy engine (`policy.go`), case-sensitive external Markdown link checking (`--check-links-from`), `superseded_by` traversal with cycle detection, and sorted diagnostics. |
| `internal/search` | Pure in-memory tokenizer, field-weighted BM25F (`path` > `title` > `tags` > `description` > `body`), lifecycle demotion, metadata & prefix filtering, opaque `Source` provenance with `sort.SliceStable` deterministic tie-breaking, and bounded match-centered snippet extraction. Zero knowledge of CLI flags, filesystems, or caches. |

## Key invariants & sharp edges

- **Case-sensitive inventory on macOS APFS:** Never use `os.Stat` alone to verify whether a link or path target exists. Inside the bundle, always look up against the walked case-sensitive `Bundle.Files` / `Bundle.Dirs` / `Bundle.SymlinkToCanonical` maps; for CLI-only `--check-links-from` outside the bundle, verify every path segment via `os.ReadDir` (`existsCaseSensitive`).
- **Rooted I/O, symlinks, and security boundaries:** All bundle reads go through `os.OpenRoot`. Dot-prefixed files and directories (`.git`, `.okf`, `.hidden.md`) are excluded per OKF §3.2. Directory symlinks emit `okf/symlink-dir-skipped` warnings and are never walked. Absolute or root-escaping symlinks emit `okf/symlink-escaping`; broken relative symlinks emit `okf/symlink-broken`. Valid relative file symlinks inside the root are deduplicated via `SymlinkToCanonical` (`os.SameFile`). Bundle-declared `x-knopher:` policy in `index.md` MUST NEVER configure external file paths (`CheckLinksFrom` is strictly CLI-only).
- **Document links vs concept graph:** `Bundle.DocEdges` / `DocInbound` / `DocOutbound` cover all bundle `.md` files (including `index.md` and `log.md`) so link/fragment validation, `--check-orphans`, `--check-index-coverage`, and `show <dir>` work accurately. Concept-only traversal (`read`, `neighbors`, `graph`, `search`, `UniqueOutboundConcepts`) stays restricted to `DocConcept` and deduplicates `(from, to)` pairs so multi-provenance edges never draw duplicate arrows or inflate hub counts.
- **Version-gated OKF rules & strict YAML typing:** Declared `okf_version` in bundle-root `index.md` gates behavior (`0.3` skips frontmatter-less / `type`-less `.md` files silently unless `--warn-non-concepts` is set; `0.1`/`0.2` emits `okf/missing-type` errors; bare frontmatter path fields fall back to bundle root only in `0.2`/unversioned). `frontmatter.Node.AsString()` requires `ScalarKind == ScalarString` (so unquoted `okf_version: 0.3` warns and `type: 123` is skipped as a non-concept with `okf/non-string-field`). `Node.IsEmpty()` treats only `null`, `""`, and `[]` as absent, never `{}` (so `stale_after: {}` is malformed and stale per OKF §5.5 & §11.2).
- **Staleness vs CI validation:** `Concept.Stale` is always evaluated against `--as-of` for `search`, `show`, `list`, and `stats`, and malformed `stale_after` always emits `okf/invalid-timestamp`. Valid expired `stale_after` emits `okf/stale-concept` only when `--check-stale` (or `x-knopher.check_stale: true`) is enabled so `validate --strict` in CI does not break unrelated PRs at midnight UTC.
- **Heading disambiguation & HTML anchors:** `mdscan.ResolveHeading` treats duplicate headings (same `BaseSlug` or normalized text) as ambiguous on bare `#examples` and returns candidate disambiguated paths (`#api/examples`, `#cli/examples`). Manual HTML anchors (`<a id="...">`) live in `mdscan.Result.Anchors`, never in `Headings`, so they never shift heading duplicate suffixes or corrupt byte-offset section slicing.
- **BM25F sparse-field normalization & multi-root search:** `internal/search` computes per-field `avgLen` over non-empty documents only, so optional fields (`tags`, `description`) are not penalized when most notes omit them. Multi-root search is invoked via repeatable global `--root DIR` flags (`$KNOPHER_ROOT` and `$OKF_ROOT` stay single literal paths; blank `--root` values are ignored). Zero or one non-blank `--root` runs `resolveBundleRoot` → `okf.Load` unchanged; non-`search` commands reject `>1` non-blank `--root` by count after subcommand flag parsing (so `--help` works) with exit `2` and no filesystem access. Multi-root `search` deduplicates roots via `os.SameFile` (preserving first-seen order), rejects nested non-dot roots in both orders via `EvalSymlinks(child)` + parent-directory `os.SameFile` walk with dot-directory tracking (allowing dot-dir children like `.notes/wiki` and external directory symlinks; bind mounts aliasing a subtree of another root cannot be detected without walking the tree), loads deduplicated roots sequentially releasing each `okf.Bundle` before the next, and ranks all concepts in one unified BM25F corpus (corpus stats cover all roots regardless of filters, duplicated content across roots increases term df and lowers IDF, `fPath` and `--prefix` stay strictly bundle-relative, and `--limit` / `total` are global). Display labels are computed from cleaned typed paths without `EvalSymlinks` rewriting.
- **Output and exit-code contract:**
  - Paths are slash-separated and relative to their bundle root. JSON hits carry `root` (and the envelope carries deduplicated `roots`) whenever more than one non-blank `--root` is given (chosen by CLI flag count, not post-dedup count), and multi-root `search --paths-only` prints root-joined filesystem paths (`./...` when the root is the working directory).
  - `stdout` is strictly parseable (`--json` always emits valid JSON on `stdout`); human advisories (deprecated/stale/superseded, `read` truncation/omitted-deprecated notices) and usage errors go to `stderr`.
  - Exit codes: `0` success (including 0 matches in `search`/`list`), `1` validation failure or not-found/ambiguous/cycle (`show`, `links`, `read`, `neighbors`), `2` invalid flags, bad `--as-of`, unreadable/overlapping `--root`, or fatal bundle I/O error.

## Verification workflow

Run from the repository root before committing:

```sh
go list -m all
go vet ./...
go test -race -count=1 ./...
CGO_ENABLED=0 go build ./cmd/knopher ./cmd/knp
```

Benchmarks live in `internal/cli/cli_test.go` (`BenchmarkColdScan1000Notes`, `BenchmarkColdScanMultiRoot1000Notes`):

```sh
go test -bench=BenchmarkColdScan -benchmem ./internal/cli/...
```
