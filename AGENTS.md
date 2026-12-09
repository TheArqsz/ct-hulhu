# AGENTS.md

ct-hulhu is a Go 1.27 CLI that reads Certificate Transparency logs directly instead of querying third-party CT APIs. It speaks both RFC 6962 and static-ct-api (tiled) logs, filters certificates by domain, IP, and email, and writes deduplicated plain text or JSONL to stdout. It runs as a one-shot scrape or a continuous monitor, both resumable. There is no public Go API: every package lives under `internal/`.

`README.md` is the user manual and `CONTRIBUTING.md` is the human contributor guide. This file is the agent-facing entry point; keep it under roughly 200 lines.

## Build and test

```bash
make build   # ./ct-hulhu, version injected from git describe
make test    # go test -race ./...
make vet     # go vet ./...

# one live log, 100 entries
go run ./cmd/ct-hulhu/ -lu https://ct.cloudflare.com/logs/nimbus2027/ -from-end -n 100 -v
```

Before committing, run the same gate CI runs:

```bash
go vet ./...
go fix -diff ./...
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...
go mod tidy -diff
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
GOOS=windows go build ./... && GOOS=darwin go build ./...
goreleaser check   # if goreleaser is installed
```

Done means the gate exits cleanly, `go fix -diff ./...` and `go mod tidy -diff` print no diff, and `git status --short` shows no stray state or output files.

If `go` fails with `redeclared in this block` errors from `/usr/local/go`, that install is broken. Use the cached Go 1.27.4 toolchain instead of downloading one:

```bash
export GOROOT="$HOME/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.27.4.linux-amd64"
export PATH="$GOROOT/bin:$PATH"
```

## Layout

| Path                   | Responsibility                                                                              |
| ---------------------- | ------------------------------------------------------------------------------------------- |
| `cmd/ct-hulhu/`        | `main`: parse flags, run, exit 1 on error                                                   |
| `internal/runner/`     | flags (`options.go`), orchestration (`runner.go`), logger, banner, scrape and monitor state |
| `internal/ctlog/`      | `Source` interface, RFC 6962 client, tiled/static-ct-api source, adaptive worker pool       |
| `internal/loglist/`    | Google CT log list v3 fetch and filtering                                                   |
| `internal/certparser/` | MerkleTreeLeaf and X.509 parsing, fast-path DER filter, domain/IP/email matching            |
| `internal/output/`     | deduplication, text/JSONL writing, sanitisation                                             |
| `internal/updater/`    | self-update from GitHub releases                                                            |

`main` calls `runner.ParseOptions`, then `runner.New(opts).Run()`. The runner picks update, list, monitor, or scrape; loads targets from `-lu` or the Google log list; probes each URL for tiled versus RFC 6962; fetches batches through the worker pool; parses; and writes. `ctlog.Source` (`TreeSize`, `Entries`) is the seam between the two APIs: both implementations return `[]RawEntry`, so parsing is shared. Monitor polls each log on its own schedule, fetches deltas in steps of at most 100 000 entries, flushes output, then saves per-log state atomically; `-resume` decides whether startup reads it.

## Rules

- Prefer the simplest change that works; add abstraction, configuration, or dependencies only when asked. `golang.org/x/net` (IDNA) is the only direct dependency.
- Comment only what the code cannot say: wire formats, invariants, and why something is done. Do not narrate changes or restate a function name.
- Use current Go 1.27 idioms and the standard library first.
- Wrap errors with context (`fmt.Errorf("...: %w", err)`) and return them to `main`. `internal` code does not panic or call `log.Fatal`.
- stdout carries results only. Logging and progress go to stderr through the runner logger.
- Treat output write failures as fatal. Keep the errcheck exclusions narrow; an ignored `Flush` once hid a real bug.
- Treat CT and network data as untrusted: validate lengths and offsets, and keep parsers fuzzable.
- Signature and Merkle-proof verification is out of scope today; do not imply it exists, and discuss the design before adding it.
- Design from this codebase and the primary CT specs (RFC 6962, c2sp.org/static-ct-api); do not copy code or design from other CT log tools.

## Testing

- Every behavior change needs a test. Benchmark every performance idea before and after, and keep only measurable wins. Fuzz parser or input-handling changes where it fits; fuzzing is optional otherwise.
- `go test -race ./...` is the baseline. CI is Linux-only and cross-compiles windows and darwin.
- Keep tests hermetic: `httptest` fake logs, `t.TempDir()` for state and output, no live CT traffic, no mocks or testify, no `testdata/` or golden files.
- Prefer table-driven tests with named subtests. Keep test files in the same package so they can reach unexported code.
- Fuzz targets: `FuzzParseEntry` (`certparser`), `FuzzParseDataTile` and `FuzzParseCheckpointSize` (`ctlog`), `FuzzSanitize` (`output`). Run one with `go test -fuzz=FuzzParseEntry ./internal/certparser`.
- Tests that write state must set `StateDir` to a temp dir; tests that log must call `configureLogger(true, false, true)`.
- `//go:build unix` marks platform-specific tests. Windows matters for the updater's self-replacement, so test there when changing it.

## Extension points

- New output field: parse it in `internal/certparser/parser.go` (`buildResult`), add it to `ctlog.CertResult` in `internal/ctlog/types.go`, format it in `internal/output/output.go`, and validate it in the `-f` flag in `internal/runner/options.go`. Update `JSONResult` for JSON output.
- New flag: register it in `ParseOptions`, add it to the hand-written `printFlags()` block in `options.go`, and update the Flags section in `README.md`. Help text is duplicated, not generated.
- Monitor state format: bump `monitorStateVersion` in `internal/runner/monitor_state.go` and update validation and tests. The JSON tags on `ctlog.Range` are part of the on-disk contract.

## Commits and releases

- Use Angular-style Conventional Commits: `type(scope): summary`, one logical change per commit. Types in use: `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `ci`, `build`, `chore`; the scope is usually the package.
- Keep internal planning labels (review tiers, finding IDs) out of commit messages and branch names.
- Work on a feature branch. Do not push or tag unless asked: a push to `main` containing a `feat:`, `fix:` or `perf:` commit triggers a release (vet and race tests, version bump, `CHANGELOG.md`, tag, GoReleaser for linux/darwin/windows on amd64/arm64, cosign signature, build attestation).
- `CHANGELOG.md` and `chore(release): ...` commits come from the release bot; `package.json` holds the version the release action reads. Do not hand-edit them or add a version constant; the version is injected with `-X .../internal/runner.version`.

## Local material

`dist/`, the built `./ct-hulhu`, `.ct-hulhu/`, `.env`, `resume.cfg`, and root-level `*.txt` files are gitignored. Check for them before committing.

## Where to look

- `README.md`: user-facing behavior, every flag, CT protocol notes, monitor and resume semantics, output formats.
- `CONTRIBUTING.md`: build, project structure, release process, adding output fields.
- `SECURITY.md`: private vulnerability reporting.
