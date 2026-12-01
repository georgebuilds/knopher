# Contributing to Knopher

Use Go 1.27.4 or newer. Run these checks from the repository root before submitting changes:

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
- When adding or changing flags, commands, or output shapes, update `internal/cli` help text, [README.md](README.md), and [AGENTS.md](AGENTS.md) in the same change.
- Keep local planning material in `.notes/` (untracked).
