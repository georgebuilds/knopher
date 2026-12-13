# Knopher (`knp`)

[![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![OKF](https://img.shields.io/badge/OKF-v0.3-0d9488)](https://github.com/open-knowledge-format/open-knowledge-format/blob/527e81aff55992be21507e97004286789126f88c/SPEC.md)
[![codecov](https://codecov.io/gh/georgebuilds/knopher/graph/badge.svg?token=2RWUSH5HBU)](https://codecov.io/gh/georgebuilds/knopher)
[![license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

Knopher is a zero-dependency, zero-CGO Go CLI for searching, reading, traversing, and validating [Open Knowledge Format (OKF) v0.3](https://github.com/open-knowledge-format/open-knowledge-format/blob/527e81aff55992be21507e97004286789126f88c/SPEC.md) Markdown knowledge bundles. It works directly over a personal wiki vault or a project Git repository without required config files, background daemons, or a required index.

## Install

The [v0.2.1 release](https://github.com/georgebuilds/knopher/releases/tag/v0.2.1) includes binaries for Linux, macOS, and Windows. [Try the three-file wiki](https://georgebuilds.github.io/knopher/#three-file-wiki) to install the Linux x86-64 archive, locate a broken Markdown link, and verify the repair.

### Homebrew

```sh
brew install georgebuilds/tap/knopher
```

This builds `knopher` from source with `CGO_ENABLED=0` and installs `knp` as a symlink to `knopher`.

### From source

Requires Go 1.27.4 or newer.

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

# Validate OKF v0.3 conformance plus optional editorial policies
knopher validate [--strict] [--no-policy] [--check-stale] [--fail-on-unresolved] [POLICY FLAGS] [--json]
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
---
```

Checking links in Markdown files outside the bundle (such as a repository's `AGENTS.md`) is strictly CLI-only via `--check-links-from FILE` so untrusted bundles can never read files outside `--root`.

### Output and exit codes

- Paths are slash-separated and relative to their bundle root. When more than one `--root` is passed to `search`, concepts are ranked in one unified BM25F corpus (filters do not alter corpus IDF, duplicated content across roots increases term frequency/df, and `--limit`/`total` apply globally), text output prefixes each hit with `[<root>]`, `--paths-only` prints root-joined filesystem paths (`./...` for the working directory), and `--json` emits deduplicated `roots` plus per-hit `root` so callers can follow up with `knopher --root <root> show <path>`.
- `stdout` is strictly parseable (`--json` always emits valid JSON on `stdout`). Lifecycle, truncation, and skipped-deprecated advisories in text mode and CLI errors are written to `stderr`.
- Exit codes:
  - `0`: Success (including 0 matches in `search` and `list`).
  - `1`: Validation failure (`validate`), or missing/ambiguous target or `superseded_by` cycle (`show`, `links`, `read`, `neighbors`).
  - `2`: Invalid CLI flags, malformed `--as-of`, unreadable/overlapping `--root`, or fatal bundle I/O error.

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md) for contributor checks and [AGENTS.md](AGENTS.md) for package architecture and OKF v0.3 invariants.
