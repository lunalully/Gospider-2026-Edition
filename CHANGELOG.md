# Changelog

All notable changes to GoSpider are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [2.0.0] - 2026-12-20

Complete modernization of GoSpider v1.1.6 (upstream `f6cc9a7`). Every legacy CLI flag remains accepted;
see [docs/MIGRATION.md](docs/MIGRATION.md) for the full compatibility and behavior-change list and
[REPORT.md](REPORT.md) for the technical report.

### Added

- **Crawling engine (`pkg/crawler`)**: fixed worker pool (`--concurrent`), single-owner scheduler with
  bounded ready queue and task/outcome channels (`--queue-size`), canonical URL deduplication, context-aware
  cancellation, graceful shutdown with `SIGINT`/`SIGTERM` handling, request budget (`--max-requests`),
  response body cap (`--max-body-size`, default 10 MiB), per-attempt timeouts, retries with exponential
  backoff and `Retry-After` support (`--retries`), per-target pacing (`--delay`, `--random-delay`,
  `--rate-limit`), manual redirect tracking (`--max-redirects`, `--no-redirect`), per-target statistics
  (`--stats`) and panic-safe extraction/task processing.
- **Modern HTTP stack (`pkg/httpx`)**: reusable pooled transport, TLS verification enabled by default with
  `--insecure` and `--tls-min`, HTTP/HTTPS/SOCKS5 proxies, custom DNS resolver (`--dns-server`), per-target
  cookie jar, header validation, `Host` header override, Burp request import with header precedence,
  separate credential-free client for passive providers, UA presets with case-preserving custom values.
- **Scope & filtering (`pkg/filter`, `pkg/urlutil`)**: hostname label-boundary scope enforcement,
  `--subs` registrable-domain matching, `--whitelist-domain`, repeatable `--whitelist`/`--blacklist` regexes,
  `--exclude-ext`, `--include-ext`, `--exclude-content-type`, `--include-content-type`, `--filter-length`,
  depth limits, explicit `--discover-external` vs `--crawl-external`, custom matcher hook, canonical URL
  normalization (scheme/host casing, default ports, fragments, dot segments, escape normalization), target
  normalization with bare hosts and full IP/localhost support.
- **Reconnaissance (`pkg/extract`)**: single-pass HTML tokenizer extractor (links, areas, iframes, frames,
  stylesheets, modulepreload/preload, icons, manifests, canonical/alternate, preconnect, `srcset`, media and
  object resources, forms with real action URLs, upload forms, meta refresh, `<base href>`, inline
  scripts/styles); static JavaScript/JSON/XML string extractor (API endpoints, GraphQL, WebSocket,
  EventSource, source maps, template literal prefixes, escapes, dual relative resolution, false-positive
  filtering, no code execution); CSS `url()`/`@import` extractor; source map v3 `sources` extractor;
  `Link`/`Refresh` header extractor; boundary-safe subdomain and S3 grep; extensible extractor registry.
- **Robots & sitemaps (`pkg/robots`, `pkg/sitemap`)**: RFC-style robots.txt parser with groups, entries,
  `Sitemap` directives, matcher (product-token precedence, longest match, Allow wins, `*`/`$` wildcards) and
  `--respect-robots`; sitemap urlset/index parser with gzip decompression and bomb limit.
- **Passive recon (`pkg/passive`)**: Wayback CDX, Common Crawl latest index via `collinfo.json`, bounded
  paginated OTX, VirusTotal API v3 with `x-apikey` header and same-origin pagination pinning; configurable
  `--other-source-limit`; non-fatal provider errors; provider attribution.
- **Output (`pkg/output`)**: text (legacy prefixes), quiet verified URLs, JSON array, JSON Lines, CSV;
  unified schema adding `method`, `verified`, `content_type`, `redirect`, `depth`, `domain`, `timestamp`
  while keeping legacy keys; `--format`, `--deterministic` sorting, `--output-file`, legacy `-o` folder with
  properly closed/flushed files, `--raw` real bodies, `--length`, testable `Formatter` interface.
- **CLI (`cmd/gospider`)**: grouped help in nine sections with examples, flag validation with actionable
  errors and exit codes (0/1/2/130), new flags (`--css`, `--sourcemaps`, `--well-known`, `--respect-robots`,
  `--timeout` details, etc.), stdin/positional targets, `--version` build metadata, broken-pipe handling.
- **QA**: 146 tests across all packages using local `httptest` servers and mock providers (scope, redirects,
  JS/CSS/source maps, robots, sitemaps, passive providers, retries, concurrency bounds, cancellation, large
  and malformed inputs, deterministic output, CLI e2e), 8 Go benchmarks, race-clean suite, CI workflow
  (gofmt, vet, build, test matrix, race, coverage, benchmark smoke), GoReleaser v2 config, release and
  Docker workflows, Dependabot.
- **Docs & tooling**: README, CLI/configuration/output/architecture/performance/migration/troubleshooting/
  development/security docs, audit and technical report, changelog, Makefile, multi-stage non-root
  Dockerfile, local benchmark server and comparison driver, raw benchmark artifact.

### Changed

- Module path is now `github.com/lunalully/gospider-2026`; Go directive `1.26.0`.
- Direct dependencies reduced to `cobra`, `pflag` and `golang.org/x/net` (6 build modules vs 191).
- **Security**: TLS verification on by default; strict hostname scope; external JS/CSS no longer fetched
  without `--crawl-external`; redirects scope-checked and reported hop-by-hop; credentials only sent to crawl
  targets; VirusTotal key moved to header; HTTPS and latest Common Crawl index for passive sources; bounded
  responses, pagination and gzip decompression.
- **Crawling**: v1's depth model retained (seed = 1; assets and JS/CSS-extracted URLs inherit depth;
  robots/sitemap/passive seeds depth 1) with documented meta-refresh/redirect rules; all verified HTTP
  statuses (including 404/429/5xx) are emitted; the seed is always fetched; disabled features still emit
  their unverified references without fetching.
- **Output**: JSON `source` for verified results is the referring URL instead of `"body"`; JSON `length` is
  bytes; `href` references use type `href`; robots/sitemap/other-sources use dedicated types; `--json` is an
  alias for `--format jsonl`; `--quiet` is strict verified-URL output and rejects incompatible formats;
  `--raw` is text-only without quiet.
- CLI validation now rejects invalid/contradictory flags with exit code 2 instead of deadlocking, panicking
  or silently ignoring input.

### Fixed

- Original cannot crawl IP/localhost targets (`EffectiveTLDPlusOne` failure → `os.Exit(1)`).
- Scope regex bypasses (`exampleXcom`, query-string hostnames, `example.com.attacker.net`).
- External JavaScript fetched by a filter-less cloned linkfinder collector.
- Headers/cookies/rate-limits dropped on JS requests (colly `Clone()` behavior).
- Premature exit while linkfinder requests were still pending; leaked output file handles; 0777 file modes;
  non-recursive `-o` folder creation.
- Form/upload-form results reported the page URL instead of the resolved action URL.
- `-H` without colon panicked; invalid regex panicked; `-t 0` deadlocked; missing `-S` file was silent.
- Custom `-u` value was lower-cased.
- Legacy quiet/linkfinder/aws output inconsistencies and JSON `length` newline count.
- URL-unescaping of whole response bodies corrupted raw/grep output.
- Robots.txt naive regex parsing; Common Crawl 2019 hard-coded index; OTX unbounded loop; VirusTotal v2 API
  and key in query string.
- Dockerfile installed upstream `@latest` instead of repository source; GoReleaser v1 config.

### Removed

- Dependencies: `gocolly/colly/v2` (and its 180+ transitive modules), `json-iterator/go`, `sirupsen/logrus`,
  `x-cray/logrus-prefixed-formatter`, `oxffaa/gopher-parse-sitemap`, `mitchellh/go-homedir`.
- Monolithic `core` and `stringset` packages (replaced by `pkg/*`).
- Global mutable HTTP transport and logger.

### Performance

- 2,000-page local benchmark vs v1.1.6 (same 2,001 requests and flags, 7-run medians): CPU time −46% at
  `-c 1`, −49% at `-c 5`, −46% at `-c 20`; peak RSS −31% / −19% / −30%; throughput +35.5% at `-c 5`
  (6,733 vs 4,969 req/s) and +10.6% at `-c 20`; binary 12.2 MB vs 21.4 MB.
- JS-discovery scenario: v1 exited after 3 of 22 expected requests (shutdown race); 2026 completed all 22
  (42 in the 2,000-page fixture) in 0.058 s.
- Go micro-benchmarks: crawl 103 requests in 6.89 ms/op (~14.9k req/s in-process); URL normalization 575 ns;
  crawl filter 118.6 ns; HTML extraction 19.1 MB/s; JSONL formatting 924 ns. See `docs/PERFORMANCE.md`.

### Tests

- `go test ./...`: all packages pass (≈2 s). `go test -race ./...`: clean. Coverage 76.2%–100% per package
  (statement coverage; `cmd/gospider` 87.7%, `pkg/crawler` 85.6%, `pkg/extract` 86.1%, `pkg/filter` 94.1%,
  `pkg/httpx` 88.8%, `pkg/output` 81.4%, `pkg/passive` 90.3%, `pkg/robots` 92.4%, `pkg/sitemap` 94.6%,
  `pkg/urlutil` 94.5%).
