# Development Guide

## Prerequisites

- **Go 1.26+** (module declares `go 1.26.0`; CI tests `1.26.x` and stable).
- `git`, `make`, `python3` (only for the optional v1 comparison benchmark script).
- No network access is needed for tests: every HTTP behavior is exercised against local `httptest` servers
  and mock providers.

## Getting started

```bash
git clone https://github.com/lunalully/gospider-2026.git
cd gospider-2026
make build          # bin/gospider (CGO disabled, ldflags include version/commit/date)
./bin/gospider --version
make test
```

## Common tasks

| Command | What it does |
|---|---|
| `make build` | Static build to `bin/gospider` |
| `make install` | `go install` into `$GOBIN`/`$GOPATH/bin` |
| `make test` | `go test -timeout 5m ./...` (≈2 s) |
| `make race` | `go test -race -timeout 10m ./...` |
| `make cover` | Coverage profile + total summary |
| `make vet` | `go vet ./...` |
| `make fmt` / `make fmt-check` | Apply / verify `gofmt` |
| `make bench` | Go micro-benchmarks with allocations |
| `make bench-compare ORIGINAL=/path/to/gospider-v1` | End-to-end comparison vs original binary |
| `make clean` | Remove `bin/`, `dist/`, `coverage.out` |

CI (`.github/workflows/ci.yml`) runs gofmt check, `go vet`, build, tests on Go 1.26.x + stable, race
detector, coverage artifact, and a benchmark smoke run.

## Repository layout

```
cmd/gospider/        CLI entry point, flag binding (options.go), grouped usage (usage.go),
                     orchestration & validation (run.go), root command (root.go), e2e tests
pkg/crawler/         Engine: scheduler/workers (crawler.go), fetch/retries (fetch.go),
                     limiter (limiter.go), options/stats (options.go), robots/sitemap/passive jobs (aux.go)
pkg/extract/         Static extractors + Registry: html.go, js.go, css.go, sourcemap.go,
                     headers.go, grep.go, types.go (+ tests)
pkg/filter/          Scope + URL filtering + Role type
pkg/httpx/           Transport/stack, headers & Burp parser, UA presets
pkg/output/          Formatters + Manager (stdout, folder, single file, deterministic sort)
pkg/passive/         Providers (wayback, commoncrawl, otx, virustotal) + FetchAll
pkg/robots/          robots.txt parser + matcher
pkg/sitemap/         sitemap XML + gzip parser
pkg/result/          Result model + type/method constants + CSV columns
pkg/urlutil/         Normalize, Resolve, NormalizeTarget, RegistrableDomain, HostMatchesDomain
pkg/logging/         slog text logger (stderr, level mapping)
pkg/version/         Version variables
scripts/benchserver/ Local benchmark fixture HTTP server (part of the module)
scripts/bench_compare.py  Original-vs-2026 benchmark driver (stdlib Python)
docs/                Documentation (see README index), including docs/AUDIT.md and benchmarks/
```

## Coding guidelines

- Keep packages small and dependency direction acyclic (see ARCHITECTURE.md §1). `pkg/result`,
  `pkg/urlutil` are leaves; engine code does not import `output` or CLI packages.
- No global mutable state; pass `*slog.Logger`, `*httpx.Stack`, `*filter.Filter`, `*extract.Registry`
  explicitly. Defaults are created by constructors when nil.
- All network operations take `context.Context`; honour cancellation promptly. Bound every queue, buffer and
  response body; never spawn a goroutine per URL/request.
- Never expand crawl scope implicitly. Any new request path must go through `filter.AllowCrawl` (or the
  scheduler's scope-checked helpers). New extractors only produce references; scheduling is decided centrally.
- Never execute untrusted content (JavaScript, templates, shell). Parsing is static.
- Validate user input and return errors, do not panic; wrap validation failures in `usageError` at the CLI.
- Tests must be hermetic (local servers/mocks) and race-clean; add cases to the package's `_test.go` files.
  Use `env.server("host.test", handler)` in crawler tests to route synthetic hostnames to local servers.

## Adding a discovery extractor

1. Create `pkg/extract/myextractor.go` implementing:

```go
type Extractor interface {
    Name() string
    Extract(ctx Context, body []byte, header http.Header) []Reference
}
```

2. Produce absolute, normalized reference URLs with `urlutil.Resolve` / `urlutil.Resolve`-based helpers,
   setting `Type`/`Method` constants from `pkg/result` and a `filter.Role`. If findings are derived from
   script/style content rather than a sub-resource link, set `InheritDepth: true`.
3. Return deterministic, deduplicated output (`dedupeRefs`).
4. Register it in `DefaultRegistry()` for a specific `Kind`, or with `RegisterUniversal` for every response.
5. Add unit tests in `pkg/extract/` plus, if it triggers network scheduling, an integration test in
   `pkg/crawler/discovery_test.go`.

`Context` carries `SourceURL`, effective `BaseURL` (respects `<base href>`), `SiteRoot`, and `EnableJS` /
`EnableCSS` / `EnableSourceMaps`. `DetectKind` decides which extractors run; extend it (with tests) if you add
a new content class.

## Adding a passive provider

Implement `passive.Provider`:

```go
type Provider interface {
    Name() string
    Fetch(ctx context.Context, client *http.Client, domain string, includeSubs bool, limit int) ([]string, error)
}
```

- Expose a `BaseURL` field for tests; default to the real endpoint when empty.
- Use `httpGet`/`doGet` helpers for context, size limits, and `ErrNoAPIKey` semantics; URL-escape paths and
  queries; honour `limit`; bound pagination loops; never send credentials in URLs.
- Return `ErrNoAPIKey` when a key is missing (the merger omits it from errors).
- Add to `DefaultProviders` and write mock-server tests in `pkg/passive/passive_test.go` (pagination,
  limits, non-200, invalid JSON, context cancellation).

## Adding URL filter logic

`pkg/filter` compiles an immutable `Filter` from `Config`. Prefer adding configurable fields with precedence
documented in `docs/CONFIGURATION.md` §5. Programmatic callers can use `Filter.AddMatcher(func(*url.URL) bool)`
for custom rules without modifying the package. Keep host checks label-boundary based (`urlutil.HostMatchesDomain`).

## Adding an output format

Implement `output.Formatter`:

```go
type Formatter interface {
    Format(res *result.Result) ([]byte, error)
    Close() ([]byte, error)
}
```

Wire it into `NewFormatter` and validate the `--format` value in `cmd/gospider/run.go`. Each stream (stdout,
single file, every folder file) owns its own formatter instance; emit final framing bytes (e.g. JSON array
closing bracket, CSV header) from `Close`. Update `docs/OUTPUT.md` and tests in `pkg/output/output_test.go`.

## Performance work

- Run `make bench` before/after and include allocation numbers.
- Every significant optimization should be backed by a benchmark and not regress the race-clean test suite.
- For comparisons against v1, build the original binary and run `scripts/bench_compare.py`; see
  `docs/PERFORMANCE.md` for exact commands and artifact locations.

## Release process

1. Update `CHANGELOG.md` and version references (`pkg/version/version.go` default `Version`).
2. `make fmt-check vet test race` and `make bench` locally.
3. Commit, tag `vX.Y.Z`, push tag. GitHub Actions:
   - `release.yml` runs GoReleaser v2 (`.goreleaser.yml`) producing archives and checksums attached to the
     GitHub release,
   - `docker.yml` builds and pushes `ghcr.io/lunalully/gospider-2026` tags.
4. Verify the release page, checksums and container image.

## Testing philosophy

- Crawler tests route synthetic hostnames (`site.test`, `sub.site.test`, `external.test`) to local servers
  via a custom dialer and assert both results and actual server hit counts (proving, for example, that
  external hosts are never requested and bounded concurrency is respected).
- Cancellation tests assert timely return, server-side context cancellation, and partial results.
- Queue/backpressure tests cover the `QueueSize=1/2` deadlock-prone path.
- Timing tests use generous margins to remain reliable on loaded CI runners.
- No test performs real DNS/HTTP to the Internet.
