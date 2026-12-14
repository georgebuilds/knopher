# Contributing to Knopher

Use Go 1.26.3 or newer (CI tests both Go 1.26.3 and 1.27.4). Run these checks from the repository root before submitting changes:

```sh
go fmt ./...
go list -m all
go vet ./...
go test -race -count=1 ./...
CGO_ENABLED=0 go build ./cmd/knopher ./cmd/knp
```

## Dependencies and portability

- Keep `go.mod` strictly at zero third-party `require` directives (`go list -m all` must output only `github.com/georgebuilds/knopher`).
- Keep builds `CGO_ENABLED=0` and portable across macOS (case-insensitive APFS) and Linux (case-sensitive filesystems).
- All bundle reads must stay rooted inside `--root` via `os.OpenRoot` and resolve targets against the walked case-sensitive inventory.

## Testing and CLI contracts

- Write hermetic tests using small, synthetic OKF bundles in `t.TempDir()` and injected clocks (`--as-of` / `cli.Env.Now`) rather than live personal vaults or wall-clock time.
- Cover slash-separated bundle-relative paths, `knopher` vs `knp` invocation naming, JSON envelopes, stderr advisories, and exit codes (`0`, `1`, `2`) whenever CLI behavior changes.
- Keep `stdout` strictly parseable for pipelines (`--json` must always emit valid JSON on `stdout`) and write human advisories and usage errors to `stderr`.
- Keep `frontmatter`, `mdscan`, and `search` free of `os` imports, keep `okf` strictly read-only on disk, and never expose `internal/` types in exported signatures.
- When adding or changing public Go APIs, flags, commands, or output shapes, update package doc comments, runnable `Example*` tests, `internal/cli` help text, [README.md](README.md), and [AGENTS.md](AGENTS.md) in the same change.
- Keep local planning material in `.notes/` (untracked).

## Git worktrees

Use the worktree lifecycle scripts from the repository root when spinning up or tearing down a `git worktree`:

```sh
./scripts/tree-bootstrap.sh
./scripts/tree-teardown.sh
```

- `scripts/tree-bootstrap.sh` verifies the Go toolchain against `go.mod`, ensures the shared Go build cache (`GOCACHE`) is ready across sibling worktrees, and hydrates optional `landing/` Node dependencies if a lockfile is present.
- `scripts/tree-teardown.sh` removes worktree-local build and test artifacts (`knopher`, `knp`, `bin/`, `coverage.txt`, `*.test`, `*.out`, and any local `node_modules/`) while preserving `.notes/` and shared caches for sibling worktrees.

## Publishing Knopher

Get George's approval for the version before tagging. Push an approved semver tag
or have George merge a PR carrying `release:patch`, `release:minor`, or
`release:major`. The `release` label selects a patch. An ordinary merge only
updates main.

GoReleaser builds both commands for macOS, Linux and Windows on amd64 and
arm64. It publishes the archives, `checksums.txt`, and `knopher.rb` together
on GitHub Releases. The [tap sync workflow](https://github.com/georgebuilds/homebrew-tap/blob/main/.github/workflows/sync-knopher.yml)
picks up the latest stable release daily or on manual dispatch. It tests the
generated formula on Linux and macOS before updating the tap. Each repository
writes through its own GitHub Actions token.

Change the Homebrew install and test blocks in [the release configuration](.goreleaser.yaml).
Version 0.2.1 uses the source-build formula already published in the tap.
