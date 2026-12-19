# Knopher (`knp`)

[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![Go Reference](https://pkg.go.dev/badge/github.com/georgebuilds/knopher.svg)](https://pkg.go.dev/github.com/georgebuilds/knopher)
[![OKF](https://img.shields.io/badge/OKF-v0.3-0d9488)](https://github.com/open-knowledge-format/open-knowledge-format/blob/527e81aff55992be21507e97004286789126f88c/SPEC.md)
[![codecov](https://codecov.io/gh/georgebuilds/knopher/graph/badge.svg?token=2RWUSH5HBU)](https://codecov.io/gh/georgebuilds/knopher)
[![license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

Knopher is a zero-dependency, zero-CGO Go CLI and Go library for searching, reading, traversing, and validating [Open Knowledge Format (OKF) v0.3](https://github.com/open-knowledge-format/open-knowledge-format/blob/527e81aff55992be21507e97004286789126f88c/SPEC.md) Markdown knowledge bundles directly from disk. It works over a personal wiki vault or a project Git repository without required config files, background daemons, or a prebuilt index.

> **CLI (`knopher` / `knp`):** [Install CLI](#install-cli) · [Usage & commands](#usage) · [Validation policies](#declarative-validation-policies-x-knopher-and-cli-flags)
>
> **Go Library (`go get`):** [Use as a Go Library](#use-as-a-go-library) · [Public packages](#public-packages) · [Go API quickstart](#go-api-quickstart) · [Stability & scope contract](#versioning-stability-and-scope-contract)

## Install (CLI)

The [v0.2.1 release](https://github.com/georgebuilds/knopher/releases/tag/v0.2.1) includes binaries for Linux, macOS, and Windows. [Try the three-file wiki](https://georgebuilds.github.io/knopher/#three-file-wiki) to install the Linux x86-64 archive, locate a broken Markdown link, and verify the repair.

### Homebrew

```sh
brew install georgebuilds/tap/knopher
```

This builds `knopher` from source with `CGO_ENABLED=0` and installs `knp` as a symlink to `knopher`.

### With Go

Requires Go 1.26.3 or newer. Install the CLI binaries from `./cmd/...`:

```sh
CGO_ENABLED=0 go install github.com/georgebuilds/knopher/cmd/knopher@latest
CGO_ENABLED=0 go install github.com/georgebuilds/knopher/cmd/knp@latest
```

### From a local clone

```sh
CGO_ENABLED=0 go build -o bin/knopher ./cmd/knopher
ln -sf knopher bin/knp
./bin/knopher --help
```

Or install both `knopher` and `knp` to `$GOBIN`:

```sh
CGO_ENABLED=0 go install ./cmd/...
```

## Usage

Global flags are accepted before the subcommand:

- `--root DIR`: Bundle root directory; repeatable for `search` (e.g. `knopher --root ./docs/wiki --root ~/shared-wiki search "orders"`). Resolution precedence: `--root` > `$KNOPHER_ROOT` > `$OKF_ROOT` > walk up from CWD (stopping at `.git`) for an `index.md` declaring `okf_version` > `.`. `$KNOPHER_ROOT` and `$OKF_ROOT` remain single literal directory paths; commands other than `search` require a single root.
- `--as-of RFC3339`: Reference UTC timestamp (`RFC3339` or `YYYY-MM-DD`) for deterministic `stale_after` checks. Defaults to `$KNOPHER_AS_OF`, then `$LEAFCUTTER_AS_OF`, otherwise the current UTC clock.

Invoking via `knp` behaves identically to `knopher`, and help text, usage strings, and error hints automatically reflect whichever binary or symlink name was invoked.

### Commands

```sh
# Ranked BM25F search across path, title, tags, description, and body
knopher search [--limit 8] [--prefix DIR/] [--type TYPE] [--tag TAG] [--status STATUS] [--current] [--paths-only] [--json] QUERY

# Multi-root unified-corpus BM25F search across disjoint bundles (repeatable global --root)
knopher --root ./docs/wiki --root ~/shared-wiki search [--current] [--paths-only] [--json] QUERY

# Frontmatter-only catalog and TOC (skips body scanning for speed)
knopher list [--prefix DIR/] [--type TYPE] [--tag TAG] [--status STATUS] [--active] [--deprecated] [--stale] [--fresh] [--unverified] [--group-by none|dir|type] [--paths-only] [--json]

# Inspect metadata, link counts, and heading tree before fetching a section
knopher show --outline [--json] REF

# Read a concept, index.md, or a specific heading section (by text, slug, or disambiguated path)
knopher show [--follow-superseded] [--json] REF[#HEADING]

# Build a bounded agent context pack (root concept + linked neighbor descriptions or full bodies)
knopher read [--depth 1] [--full] [--max-chars 60000] [--include-deprecated] [--edge-kind KIND] [--json] REF

# List 1-hop inbound and outbound edges with explicit provenance kinds
knopher links [--direction inbound|outbound|both] [--external] [--json] REF

# Walk multi-hop concept neighborhoods (alias: related)
knopher neighbors [--depth 1] [--direction inbound|outbound|both] [--edge-kind KIND] [--paths-only] [--json] REF

# Export the deduplicated concept link graph
knopher graph [--format mermaid|dot|json] [--prefix DIR/] [--current] [--edge-kind KIND] [--json]

# Bundle summary (counts, edges, words, status/trust, stale, orphans, hubs) or facet frequencies
knopher stats [--facet tags|types|status|trust] [--json]

# Validate OKF v0.3 conformance plus optional editorial policies and per-rule overrides
knopher validate [--strict] [--no-policy] [--check-stale] [--fail-on-unresolved] [--rule CODE=off|warning|error] [POLICY FLAGS] [--json]
```

### Forgiving references (`REF`)

`show`, `links`, `read`, and `neighbors` accept canonical bundle-relative paths (`tables/orders.md`) as well as CWD-relative/absolute paths inside `--root`, extensionless paths (`tables/orders`), directory paths (`tables` -> `tables/index.md` for `show`/`links`), and unique bare filename stems (`orders`). Ambiguous stems exit `1` and list all matching canonical paths.

### Declarative validation policies (`x-knopher` and CLI flags)

`validate` enforces portable OKF v0.3 conformance by default (`okf/*` rule codes). Repositories can layer house editorial checks (`policy/*` rule codes) via repeatable CLI flags or optionally declare in-bundle defaults under `x-knopher:` in bundle-root `index.md` (bypassable with `--no-policy`):

```yaml
---
okf_version: "0.3"
title: Project Wiki
description: Architecture and operational concepts.
x-knopher:
  require_version: "0.3"
  require_root_fields: [title, description]
  require_fields: [title, description, tags, generated.at]
  forbid_fields: [timestamp]
  require_headings: ["## Related"]
  require_extension_prefix: true
  check_orphans: true
  check_index_coverage: true
  fail_on_unresolved: true
  rules:
    policy/orphan: error
    okf/unresolved-fragment: warning
---
```

Misspelled keys, wrong-typed values, or forbidden host-only keys (`check_links_from`) inside `x-knopher:` emit `okf/unknown-policy-key` or `okf/invalid-policy` warnings so `validate --strict` catches policy configuration mistakes loudly. Use repeatable `--rule CODE=off|warning|error` flags (or `Policy.Rules` in Go) to disable, downgrade, or escalate individual rules without `--no-policy` clearing the rest of the bundle policy.

Checking links in Markdown files outside the bundle (such as a repository's `AGENTS.md`) is strictly host/CLI-only via `--check-links-from FILE` so untrusted bundles can never read files outside `--root`.

### Output and exit codes

- Paths are slash-separated and relative to their bundle root. When more than one `--root` is passed to `search`, concepts are ranked in one unified BM25F corpus (filters do not alter corpus IDF, duplicated content across roots increases term frequency/df, and `--limit`/`total` apply globally), text output prefixes each hit with `[<root>]`, `--paths-only` prints root-joined filesystem paths (`./...` for the working directory), and `--json` emits deduplicated `roots` plus per-hit `root` so callers can follow up with `knopher --root <root> show <path>`.
- `stdout` is strictly parseable (`--json` always emits valid JSON on `stdout`). Lifecycle, truncation, and skipped-deprecated advisories in text mode and CLI errors are written to `stderr`.
- Exit codes:
  - `0`: Success (including 0 matches in `search` and `list`).
  - `1`: Validation failure (`validate`), or missing/ambiguous target or `superseded_by` cycle (`show`, `links`, `read`, `neighbors`).
  - `2`: Invalid CLI flags, malformed `--as-of`, unreadable/overlapping `--root`, or fatal bundle I/O error.

## Use as a Go Library

Requires Go 1.26.3 or newer and adds zero transitive dependencies to `go.sum`:

```sh
go get github.com/georgebuilds/knopher
```

### Public packages

| Import path | Responsibility |
| --- | --- |
| `github.com/georgebuilds/knopher/okf` | Composable bundle loader (`LoadContext` via `os.OpenRoot`, `LoadFS` over `io/fs.FS`, `LoadMemory` over `map[string][]byte`, `SkipPath`, `MaxFileBytes`), in-memory `ParseDocumentBytes`, non-mutating `Revalidate`, candidate edit dry-runs (`WithFile`), read-only `Bundle` accessors, concept and document graphs, forgiving `ResolveRef`, multi-hop `Neighbors`, `SearchDocuments`, OKF v0.3 + `x-knopher` diagnostics, and host-only `CheckExternalLinks`. |
| `github.com/georgebuilds/knopher/search` | Pure in-memory field-weighted BM25F ranker, lifecycle demotion, metadata and custom `Options.Filter` predicates, and line-anchored match snippets (`Hit.Line`). |
| `github.com/georgebuilds/knopher/frontmatter` | Pure in-memory OKF v0.3 YAML 1.2 Core Schema parser, `Node.ToMap` / `Node.ToAny`, `QuoteString`, `FormatHeader`, and byte-preserving `SpliceScalar`. |
| `github.com/georgebuilds/knopher/mdscan` | Pure in-memory single-pass CommonMark + GFM structural scanner (`Scan`, `GitHubSlug`, `ResolveHeading`, `LineText`, `SectionBody`). |

Command-line flag parsing, terminal formatting, JSON envelopes, and exit codes remain private under `internal/cli`.

### Go API quickstart

The snippet below is compiled and verified on every test run in [`okf/example_test.go`](okf/example_test.go) (`ExampleLoadContext`). Additional runnable examples live in [`frontmatter/example_test.go`](frontmatter/example_test.go), [`mdscan/example_test.go`](mdscan/example_test.go), and [`search/example_test.go`](search/example_test.go).

```go
b, err := okf.LoadContext(ctx, "./docs/knowledge", okf.LoadOptions{
	Workers: 4,
})
if err != nil {
	return err // fatal root I/O (*okf.BundleIOError) or ctx.Err()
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
```

### Versioning, stability, and scope contract

- **Pre-1.0 SemVer discipline:** Starting in `v0.3.0`, patch releases (`v0.3.x`) do not break exported signatures or semantics in `okf`, `search`, `frontmatter`, or `mdscan`. Any breaking API refinement before `v1.0.0` increments the minor version (`v0.4.0`) with migration notes.
- **Zero transitive dependencies:** `go.mod` declares no `require` directives (enforced in CI via `go list -m all`). Importing Knopher never pulls third-party YAML or Markdown packages into your module graph, and all packages build with `CGO_ENABLED=0`.
- **Rooted read-only I/O:** `okf.LoadContext` confines bundle reads via `os.OpenRoot`, caps per-file size via `LoadOptions.MaxFileBytes` (default `okf.DefaultMaxFileBytes`, 16 MiB), and never mutates files on disk. Bundle-declared `x-knopher` metadata cannot trigger reads outside the bundle root; external link validation requires an explicit host call to `okf.CheckExternalLinks`.
- **In-memory authoring and dry-run helpers:** `frontmatter.FormatHeader`, `frontmatter.SpliceScalar`, `frontmatter.QuoteString`, `okf.ParseDocumentBytes`, `okf.LoadMemory`, `(*okf.Bundle).WithFile`, and `(*okf.Bundle).Revalidate` operate strictly in memory without mutating files on disk.
- **Out of scope for the library:** CLI flag parsing, human terminal tables, exit codes (`internal/cli`), background file watchers, and host-specific atomic file write policies stay outside the public Go packages.

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md) for contributor checks and [AGENTS.md](AGENTS.md) for package architecture and OKF v0.3 invariants.
