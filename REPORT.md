# GoSpider 2026 — Technical Report

**Project:** Modernization of `github.com/jaeles-project/gospider` (v1.1.6, upstream commit `f6cc9a7`)
**Result:** `github.com/lunalully/gospider-2026`, version `v2.0.0`
**Date:** 2026-12-20
**Baseline audit:** [`docs/AUDIT.md`](docs/AUDIT.md)

---

## 1. Executive summary

The original GoSpider is a compact (~1,700 LOC) Go 1.16 tool built on colly v2.1.0, json-iterator,
logrus, gopher-parse-sitemap and a 2021 snapshot of `x/net`. Auditing it revealed not just technical debt
(191-module dependency graph, global mutable transport, broken shutdown ordering, no context/signal handling,
untested regex-driven parsers) but **serious security defects**: hard-coded disabled TLS verification,
regex-based scope checks trivially bypassed by lookalike hosts/query strings, a cloned "linkfinder"
collector that cleared URL filters (fetching JavaScript from arbitrary external hosts) while dropping
authentication headers and rate limits, redirects followed outside scope, and a `--no-redirect` check based
on substring matching. It also had functional bugs: IP/localhost targets were impossible, form results
reported the page URL instead of the action, JSON `length` counted newlines, and the process could exit
while requests were still pending.

GoSpider 2026 replaces the internals with a purpose-built engine on the standard library plus
`golang.org/x/net` and `cobra` (direct dependencies: 3; 6 build modules total). It keeps the original
purpose, single-binary lightweight design and every legacy CLI flag, while delivering:

- a bounded, context-aware, scope-safe worker-pool crawler with retries, pacing, manual redirects,
  graceful shutdown, request budgets, body limits and statistics;
- secure-by-default HTTP handling (TLS verification on, strict hostname scope, credential isolation,
  optional SOCKS5/custom DNS/cookie jar, Burp import);
- substantially expanded static reconnaissance (HTML tokenizer extraction, inline scripts/styles, JS/API/
  GraphQL/WebSocket/EventSource/source-map extraction, CSS, HTTP headers, robots matcher, sitemap indexes +
  gzip, `.well-known` probes, modern passive providers);
- text, quiet, JSON, JSON Lines and CSV outputs with legacy keys/prefixes preserved, new metadata fields,
  deterministic ordering and multiple sinks;
- 146 hermetic tests, 8 benchmarks, race-clean execution, 76–100 % per-package statement coverage, CI/CD
  workflows, multi-stage Docker image and a modernized documentation set;
- measurable gains over v1.1.6 on a 2,000-page local benchmark: **−46 % to −49 % CPU time**, **−19 % to
  −31 % peak RSS**, **+35.5 % requests/second at 5 workers**, and a **43 % smaller binary** (12.2 MB vs
  21.4 MB), while fixing the original's premature-exit race (which caused it to complete only 3 of 42
  expected requests in the JS-discovery scenario).

---

## 2. Original architectural problems (summary)

The full audit with code references is in [`docs/AUDIT.md`](docs/AUDIT.md). Key findings:

| Area | Problem |
|---|---|
| Architecture | Monolithic `core` package coupled to `*cobra.Command`; `NewCrawler` calls `os.Exit(1)`; global mutable `DefaultHTTPTransport` and `Logger`; colly `Clone()` produces two collectors with divergent scope, headers and rate limits |
| Dependencies | `go 1.16`; colly v2.1.0, json-iterator, logrus + prefixed formatter, gopher-parse-sitemap (2019), go-homedir, cobra v1.1.3, x/net 2021; 191 modules in `go list -m all` |
| Security | `InsecureSkipVerify: true` hard-coded; unescaped unanchored hostname regex scope (`--subs`, `--whitelist-domain`, default); linkfinder collector with `URLFilters = nil` fetched external JS; redirects escaped scope; `--no-redirect` substring check; custom headers/cookies dropped on JS requests; third-party queries over HTTP; VT key in query string; `-H` without colon panicked |
| Engine | Colly depth semantics: `-d 1` fetches only the seed page for HTML links; goroutine per queued request; no context/signals; `main` waited on `C.Wait()` before `LinkFinderCollector.Wait()`, so new requests scheduled from JS responses ran after "Done." and the process exited early; output files never closed; `os.Mkdir` non-recursive and 0777 modes; no retries, rate limit beyond fixed delay, request budget, or explicit body cap |
| Correctness | IP/localhost targets fail (`EffectiveTLDPlusOne` error → `os.Exit(1)`); form results use page URL not action; JSON href type `"form"`; JSON `length` = newline count; whole bodies `QueryUnescape`d (corrupting `+`/`%xx`); robots parser naive regex; Common Crawl index hard-coded to 2019; OTX pagination unbounded; VT v2 deprecated |
| CLI/QA | Flat unsorted help; no validation (`-t 0` deadlocks, invalid regex panics); 8 tests without assertions hitting live Internet; no CI, benchmarks, Docker-from-source, or GoReleaser v2 config |

The audit empirically confirmed the IP-target failure (`EffectiveTLDPlusOne("127.0.0.1")` errors) and the
shutdown race (original completed 3 of 22 expected JS-scenario requests in the benchmark).

---

## 3. Implemented improvements

### 3.1 Core engine (`pkg/crawler`)

- **Fixed worker pool**: `--concurrent` goroutines per target, one request per task, no goroutine per URL.
- **Single-owner scheduler**: exclusively owns ready queue, `pending` counter, crawl dedupe (`seen`) and
  reference dedupe (`emitted`); no lock contention.
- **Bounded queues & deadlock-free backpressure**: bounded task channel (`--queue-size`), outcome buffer
  (`2×workers`), auxiliary channel; at the ready-queue watermark the scheduler drains tasks non-blockingly and
  falls back to receiving outcomes when the task channel is full. Regression test covers `QueueSize=1/2`
  (the naive design deadlocked here and was fixed).
- **Context & cancellation**: every request, retry sleep, limiter wait and auxiliary job uses the run
  context; output failures cancel the crawl; workers/aux goroutines are waited on before `Run` returns.
- **Graceful shutdown**: SIGINT/SIGTERM cancel via `signal.NotifyContext`; partial results flushed, files
  closed, exit code 130; a second signal restores default termination.
- **Redirects**: manual handling; each 3xx hop is a verified result with `redirect`; targets follow the
  depth/role of the parent, are scope/filter/robots checked, tracked with `method: redirect` and bounded by
  `--max-redirects`; loops terminate through dedupe.
- **Retries**: `--retries` (default 1) for transport errors/timeouts and 429/500/502/503/504, exponential
  backoff (200 ms base, 2 s cap) or `Retry-After` (capped 30 s); each attempt re-applies pacing and timeout.
- **Timeouts & body limits**: per-attempt timeout covering connect/TLS/headers/read; `--max-body-size`
  (default 10 MiB) truncation without unbounded allocation.
- **Pacing**: per-target limiter atomically spaces request starts by `max(delay + random, 1/rate)`,
  cancellation-aware; applies to retries and auxiliary target fetches.
- **Budgets & stats**: `--max-requests` per-target cap including seed; counters for requests, tasks, results,
  errors, retries, bytes, status classes, duration and RPS (`--stats`).
- **Depth model preserved & documented**: seed = 1; page references +1; JS/CSS/source-map assets and
  JS/CSS/inline-derived URLs inherit page depth; redirects keep depth; robots/sitemap/passive/well-known are
  depth-1 auxiliary seeds.
- **Performance details**: canonical URL computed once; single shared reusable transport; tokenizer-based
  HTML extractor (no DOM); buffered output streams flushed per result; panic recovery at extractor and task
  boundaries.

### 3.2 HTTP subsystem (`pkg/httpx`)

- Single reusable `*http.Transport` shared across targets with HTTP/2 attempt, connection pooling
  (`MaxIdleConns=256`, `MaxIdleConnsPerHost=64`, `IdleConnTimeout=90s`), keep-alive, transparent gzip.
- **TLS verification enabled by default**, `--insecure` explicit, `--tls-min` (1.0–1.3, default 1.2).
- Proxies: HTTP, HTTPS, SOCKS5/SOCKS5H with credentials.
- Custom DNS resolver (`--dns-server`) with validation.
- Per-target `http.Client` with own cookie jar and manual redirects (no auto-follow).
- Header validation via `httpguts`, repeatable `-H`, `Host` header → `req.Host`, Burp raw request parser
  stripping hop-by-hop/framing/compression/conditional headers, documented precedence, User-Agent presets
  (`web`/`mobi`) with case-preserving custom values.
- Separate clean passive stack (same proxy/TLS/DNS, no target headers/cookies, `max(timeout, 30s)` client
  timeout).

### 3.3 Scope, normalization and filtering (`pkg/filter`, `pkg/urlutil`)

- Canonical normalization: lower-case scheme/host, default port removal, trailing host dot removal,
  fragment removal, dot-segment/slash cleanup, escape normalization (unreserved decoded, upper-case hex),
  idempotent; RFC 3986 resolution stripping tabs/newlines.
- Target normalization: bare hosts, default scheme heuristics, IPv4/IPv6/localhost/private support.
- Scope: label-boundary host matching for target host / registrable domain (`--subs`) / `--whitelist-domain`;
  scheme gate; separate `AllowReference` vs `AllowCrawl`; `--discover-external` vs `--crawl-external`.
- Filters: repeatable whitelist/blacklist regex on canonical URL, include/exclude extensions (extensionless
  always allowed), content-type include/exclude prefixes, depth, user exclude applied to all roles, default
  static asset list applied only to page-role crawling, programmatic `AddMatcher` hook.
- **Every request path is scope-checked**: HTML/JS/CSS/header/source-map refs, redirects, JS/CSS assets,
  sitemap documents and entries, robots rules, well-known probes, passive URLs. Only the user-supplied seed
  bypasses filters.

### 3.4 Static reconnaissance (`pkg/extract`, `pkg/robots`, `pkg/sitemap`, `pkg/passive`)

See [docs/CONFIGURATION.md](docs/CONFIGURATION.md) §8–§9 for the full element/method/behaviour tables.
Highlights:

- HTML tokenizer extractor handling malformed markup, `<base href>`, `srcset`, forms with real action URLs,
  upload forms, meta refresh, inline scripts/styles, all standard link/resource attributes, with explicit
  roles (`page`, `js`, `css`, `sourcemap`, `ref`).
- JavaScript/JSON/XML string extractor: absolute/protocol-relative/root-relative/relative/bare-file URLs,
  dual resolution, template literal prefixes, escape decoding, API-path heuristics, GraphQL, WebSocket,
  EventSource, source maps, false-positive filtering — no code execution.
- CSS extractor (`@import`/`url()`/source maps), source map v3 `sources` extractor, `Link`/`Refresh` header
  extractor, boundary-safe subdomain and S3 grep, extensible `Registry` with universal extractors and panic
  recovery.
- robots.txt parser + product-token matcher (`*`/`$`, longest match, Allow wins) with opt-in
  `--respect-robots`; proper entries/Sitemap discovery.
- Sitemap parser for urlset/index, gzip with size limit, bounded recursive index handling (20 docs /
  10,000 entries), scope-checked.
- 10 `/.well-known/` probes behind `--well-known`.
- Passive providers modernized: Wayback CDX over HTTPS with limits, Common Crawl latest index resolution,
  bounded paginated OTX, VirusTotal API v3 with `x-apikey` header and same-origin pagination pinning;
  concurrent merging, per-URL provider attribution, non-fatal errors, default per-provider limit 5,000.

### 3.5 Output (`pkg/output`)

- Formats: legacy text, quiet verified URLs, JSON array, JSON Lines, CSV; `--json` retained as JSONL alias.
- Schema keeps legacy keys (`input`, `source`, `type`, `output`, `status`, `length`) and adds `method`,
  `verified`, `content_type`, `redirect`, `depth`, `domain`, `timestamp`, `error`.
- `--deterministic` stable sort; `--output-file` shared truncating file; legacy `-o` per-host append files
  with independent formatter state, proper modes/permissions and closing; `--raw` real bodies; `--length`.
- Streaming JSON array and CSV (valid empty outputs, header on empty CSV); HTML escaping disabled in JSON;
  single output goroutine feeding all sinks.

### 3.6 CLI (`cmd/gospider`)

- Legacy flags preserved; new flags for all modern capabilities; nine grouped help sections with defaults
  and examples; build metadata in `--version`.
- Validation with actionable errors (targets, regexes, headers, Burp file, formats, quiet/raw/json
  combinations, numeric ranges, proxy/TLS/DNS, filter length, whitelist domains, missing files) and exit
  codes 0/1/2/130.
- Targets from `-s`, `-S`, positional args and piped stdin; comments/BOM; deduplication; target worker pool
  (`--threads`); signal-aware orchestration; stdout reserved for results, logs/stats on stderr.

---

## 4. New features (not present in v1)

- CSV and JSON-array outputs, `--format`, `--output-file`, `--deterministic`, `--stats`.
- Retries with `Retry-After`, per-target rate limiter, bounded worker pool & queue, `--max-requests`,
  `--max-body-size`, `--max-redirects`, per-hop redirect reporting.
- TLS verification default-on, `--insecure`, `--tls-min`, custom DNS resolver, SOCKS5/SOCKS5H proxy, HTTP/2.
- Cookie jar persistence, `Host` header override, header validation, explicit Burp import precedence.
- Meta refresh, `<base href>`, `srcset`, frames, media/resource references, `Link`/`Refresh` headers,
  inline script/style analysis, CSS extraction, `.well-known` probes, sitemap indexes/gzip, robots matcher
  and `--respect-robots`.
- JavaScript endpoint/API/GraphQL/WebSocket/EventSource extraction, source map fetching & `sources`
  extraction, inline JSON/importmap scanning.
- Explicit external discovery vs crawling controls, extension/content-type include/exclude filters,
  custom matcher hook, repeatable regexes.
- Extensible extractor registry, passive provider interface, formatter interface, programmatic library API.

---

## 5. Removed / replaced dependencies

| Removed | Replacement |
|---|---|
| `github.com/gocolly/colly/v2` (+ ~180 transitive modules: goquery, cascadia, antchfx, chardet, …) | `pkg/crawler` over `net/http` + `golang.org/x/net/html` tokenizer |
| `github.com/json-iterator/go` | `encoding/json` |
| `github.com/sirupsen/logrus`, `github.com/x-cray/logrus-prefixed-formatter` | `log/slog` |
| `github.com/oxffaa/gopher-parse-sitemap` | `pkg/sitemap` (`encoding/xml`, `compress/gzip`) |
| `github.com/mitchellh/go-homedir` | `os.UserHomeDir` |
| `github.com/spf13/cobra v1.1.3`, `golang.org/x/net` 2021 | `cobra v1.10.2` (+`pflag v1.1.0`), `x/net v0.65.0` |

Module graph: 191 modules → 16 (`go list -m all`, including test-only dependencies); build dependencies are
only cobra, pflag, mousetrap, x/net, x/text (plus stdlib). Binary size 21.4 MB → 12.2 MB (−43 %).

---

## 6. Compatibility and breaking changes

Every original flag name and shorthand is preserved, as are legacy text prefixes and legacy JSON keys. The
full list with rationale is in [`docs/MIGRATION.md`](docs/MIGRATION.md). Intentional breaking/behavioral
changes:

1. **TLS verification on by default** (use `--insecure` for self-signed labs).
2. **Strict scope**: label-boundary host matching; external JavaScript/CSS no longer fetched; redirects
   scope-checked; `--subs`/`--whitelist-domain` semantics fixed. Out-of-scope references remain emitted by
   default (`--discover-external=true`) but are never requested.
3. **Seed always fetched**, even if the whitelist/filters would reject it; filters apply to discovered URLs.
4. **All HTTP statuses emitted**, including 404/429/5xx (v1 suppressed them); verified vs unverified clearly
   distinguished.
5. **JSON semantics**: `source` of verified results is the referring URL (was `"body"`); `length` is bytes
   (was newline count); href type is `"href"` (was `"form"`); robots/sitemap/other-sources have their own
   types; new fields added.
6. **Quiet** = verified fetched URLs only, deduplicated; rejected with `--json`/non-text `--format`/`--raw`.
   **Raw** is text-only and prints real bytes.
7. **Forms** report resolved action URLs and are never submitted; external resources reference-only.
8. **Flag validation** returns exit code 2 instead of hanging/panicking/silently ignoring (`-t 0`, bad regex,
   `-H` without colon, missing `-S`/`--burp` files, etc.).
9. **CLI help/version**: examples moved to `--help`; `--version` prints the version line.
10. **Library API** replaced (`core`/`stringset` → `pkg/*`); module path changed.

Depth semantics for HTML links (`-d 1` seed only, assets/JS-extracted endpoints inherited at depth 1) were
deliberately preserved.

---

## 7. Test results (executed)

All commands below were actually executed in this environment (Go 1.27.5 linux/amd64, AMD Ryzen 5 5600GT).
No test performs outbound network access.

| Check | Command | Result |
|---|---|---|
| Formatting | `gofmt -l .` / `make fmt-check` | ✅ no files listed |
| Static analysis | `go vet ./...` | ✅ clean |
| Build | `go build ./...`, `go build -o bin/gospider ./cmd/gospider` | ✅ success |
| Tests | `go test ./...` | ✅ all packages pass (≈2 s; `cmd/gospider` 0.14 s, `pkg/crawler` 1.9 s, others <0.1 s) |
| Race detector | `go test -race -timeout 180s ./...` | ✅ all packages pass (crawler 3.2 s) |
| Coverage | `go test -cover ./...` | ✅ see table below; 76.2–100 % per package |
| Benchmarks | `go test -run '^$' -bench . -benchmem ./pkg/...` | ✅ 8 benchmarks; results in §8 |
| End-to-end vs v1 | `python3 scripts/bench_compare.py ...` | ✅ executed; results in §8; raw JSON committed |
| Manual smoke | local fixture server + binary invocations (text/quiet/json/jsonl/csv, depth, robots, sitemap, JS/CSS/map, stdin, validation errors) | ✅ verified during development |

### Test suite composition

- **146 test functions**, **8 benchmarks**, ~6,600 lines of tests (≈14,150 lines of Go including tests and
  the benchmark fixture server). Original v1: 8 test functions, no assertions, live-internet dependent.
- Coverage of required scenarios: unit tests (URL normalization, filters, HTTP builders, extractors, robots,
  sitemap, passive providers, output formatters), integration/mock-server tests (crawling, redirects, JS/CSS,
  sitemaps, robots, passive providers, proxying, TLS), concurrency bound, backpressure deadlock regression,
  cancellation/graceful shutdown, rate limiting/delay, retry/backoff helpers, large responses & truncation,
  malformed HTML/URL/JS/CSS, scope enforcement (external links/JS/redirects/subdomains/lookalikes),
  deterministic output, CLI validation & end-to-end flows, credential isolation to passive providers.

### Statement coverage (`go test -cover ./...`)

| Package | Coverage |
|---|---:|
| `cmd/gospider` | 87.7 % |
| `pkg/crawler` | 85.6 % |
| `pkg/extract` | 86.1 % |
| `pkg/filter` | 94.1 % |
| `pkg/httpx` | 88.8 % |
| `pkg/logging` | 100.0 % |
| `pkg/output` | 81.4 % |
| `pkg/passive` | 90.3 % |
| `pkg/result` | 76.2 % |
| `pkg/robots` | 92.4 % |
| `pkg/sitemap` | 94.6 % |
| `pkg/urlutil` | 94.5 % |
| `pkg/version` | 100.0 % |

`scripts/benchserver` is a benchmark fixture (no tests of its own; exercised end-to-end by the benchmark
and unaffected coverage exclusion).

---

## 8. Benchmark comparisons (executed)

Full methodology, caveats and tuning guidance: [`docs/PERFORMANCE.md`](docs/PERFORMANCE.md). Raw artifact:
[`docs/benchmarks/bench_compare_2000pages.json`](docs/benchmarks/bench_compare_2000pages.json).

### 8.1 End-to-end vs original GoSpider v1.1.6

Fixture: 2,000 HTML pages (`scripts/benchserver`), loopback via `lvh.me`, same flags and 2,001 requests per
run (`-B -q -d 2 -c N -m 30`), 7 runs, medians. JS scenario: 42 expected requests (seed + 40 endpoints + JS),
identical functional flags minus robots (original `--robots=false --js`, 2026 defaults with `--robots=false`).

| Scenario | Impl | Requests | Wall (s) | Req/s | CPU (s) | Peak RSS (MiB) |
|---|---|---:|---:|---:|---:|---:|
| `static_c1` | original v1.1.6 | 2,001 | 0.465 | 4,303.4 | 0.870 | 35.3 |
| `static_c1` | **2026** | 2,001 | 0.457 | 4,378.6 | **0.470** | **24.4** |
| `static_c5` | original v1.1.6 | 2,001 | 0.403 | 4,969.4 | 1.220 | 45.0 |
| `static_c5` | **2026** | 2,001 | **0.297** | **6,732.9** | **0.617** | **36.3** |
| `static_c20` | original v1.1.6 | 2,001 | 0.321 | 6,229.3 | 1.228 | 52.0 |
| `static_c20` | **2026** | 2,001 | **0.291** | **6,887.4** | **0.659** | **36.2** |
| `js_discovery_c10` | original v1.1.6 | **3 of 42** ⚠ | 0.030 | 101.5 | 0.010 | 24.4 |
| `js_discovery_c10` | **2026** | **42** | 0.058 | 727.1 | 0.015 | 24.4 |

⚠ Original v1's premature-exit race truncated the JS scenario after 3 requests; numbers are not directly
comparable for throughput, but they demonstrate a correctness fix (2026 completed all 42 requests).

**Takeaways:** wall-time parity at `-c 1` (serial loopback latency bound), **+35.5 % RPS at `-c 5`**,
**+10.6 % at `-c 20`**; **46–49 % less CPU time** at every concurrency level; **19–31 % lower peak RSS**,
flat between `-c 5` and `-c 20` thanks to bounded pools/queues.

### 8.2 Go micro-benchmarks (`go test -bench . -benchmem ./pkg/...`)

| Benchmark | Time/op | Notes | Bytes/op | Allocs/op |
|---|---:|---|---:|---:|
| `BenchmarkCrawlLocalSite` (103 requests/op, 8 workers) | 6.89 ms | ≈14,940 req/s in-process (client + httptest server) | 3,575,702 | 15,003 |
| `BenchmarkNormalize` | 575.0 ns | canonical URL normalization | 208 | 5 |
| `BenchmarkAllowCrawl` | 118.6 ns | full scope/pattern/ext/content filter | 64 | 1 |
| `BenchmarkHTMLExtractor` | 440.1 µs | 19.13 MB/s | 377,925 | 4,440 |
| `BenchmarkJSExtractor` | 5.33 ms | 6.03 MB/s | 515,911 | 3,930 |
| `BenchmarkExtractSubdomains` | 14.30 ms | 10.34 MB/s | 1,403,821 | 12,090 |
| `BenchmarkFormatJSONL` | 924.3 ns | JSON Lines encode | 480 | 3 |
| `BenchmarkDeterministicSort` | 133.1 µs | sort 1,000 results | 8,248 | 3 |

---

## 9. Known limitations

1. **Static analysis only**: JavaScript is never executed and no browser/DOM rendering is performed. URLs
   built dynamically at runtime or stored in client-side route tables that are not statically present in
   JS/HTML will not be discovered. Hash-fragment routes (`/#/x`) are stripped by canonical normalization.
2. **Heuristic JS extraction**: string-based scanning is fast to maintain but can miss exotic encodings and
   may emit occasional noise; throughput is ~6 MB/s (CPU-bound regex passes). A streaming scanner/AST
   tokenizer is a future optimization.
3. **GET only / no form submission**: by design GoSpider never submits forms or sends POST/PUT/DELETE
   requests; form/upload actions are reported as references only.
4. **Proxy testing coverage**: HTTP proxy routing is tested end-to-end; SOCKS5/HTTPS proxy and custom DNS
   resolver are covered by option/config tests but not by live end-to-end tests against real proxy/DNS
   servers in the hermetic suite.
5. **Live passive APIs**: Wayback/Common Crawl/OTX/VirusTotal behavior is tested against mock servers with
   injectable base URLs; upstream API changes or live network behavior are outside CI coverage.
6. **Sitemap discovery is an auxiliary goroutine**: probes are sequential within the job and paced by the
   limiter, so one sitemap probe fetch can overlap the crawl worker pool (briefly exceeding `--concurrent` by
   one). Sitemap jobs are bounded to 20 parsed documents / 10,000 entries.
7. **Ready queue bound is soft at outcome granularity**: the ready slice cannot grow unboundedly while
   workers are saturated, but accepting one page outcome can temporarily add that page's references above the
   queue watermark (bounded per outcome).
8. **Deterministic mode & raw**: deterministic output buffers all results in memory (and still records real
   discovery timestamps); `--raw` is text-only and carries bodies only in memory, not in structured output.
9. **Robots `Crawl-delay`** is intentionally not auto-applied; use `-k`/`--rate-limit`.
10. **`--filter-length`** applies to the processed body length after `--max-body-size` truncation and, like
    v1, suppresses extraction for matching responses.
11. **Rate/pacing are per target**, not global across concurrently running targets (`--threads`); targets
    share the transport pool only.
12. **No config file** (CLI flags only) and only one environment variable (`VT_API_KEY`).
13. **No HTTP/3 support, no client-certificate authentication, no SOCKS4**; TLS 1.0/1.1 require explicit
    `--tls-min` and depend on the Go toolchain's crypto support.
14. **Windows behavior** (file naming uses replaced `.`/`:`; path handling uses `filepath`) was not tested on
    Windows in this environment; Linux/Docker are the validated platforms.
15. **Original benchmark hostname**: the comparison uses `lvh.me` resolving to loopback (present in this
    environment's `/etc/hosts`; otherwise requires public DNS resolution) because original v1 cannot crawl
    IP literals.

---

## 10. Recommended future improvements

1. **Streaming JavaScript lexer** (or optional tree-sitter/esbuild-free tokenizer) to replace regex string
   extraction for higher throughput and fewer heuristic false positives, plus URL template reconstruction
   from simple concatenations/`URLSearchParams` patterns.
2. **AST-lite contextual JS analysis** for frameworks (route tables, `fetch`/axios/GraphQL clients,
   `import()` chunk maps) without executing code.
3. **Per-host global rate limiter** option shared across targets and per-domain scope groups for large
   multi-target engagements.
4. **Optional robots `Crawl-delay` honoring** and per-host adaptive backoff on 429/503.
5. **Output plugins**: template output (`--format template`), compression (`.gz`), and optional status/type
   output filters to complement jq.
6. **SOCKS5/HTTPS proxy and custom DNS end-to-end test fixtures** (local mock SOCKS5 and DNS servers).
7. **HTTP/3 (QUIC) opt-in** via `quic-go` if demand justifies the dependency, and client-certificate/TLS
   profile options for mTLS targets.
8. **OpenAPI/Swagger JSON/YAML spec parsing** for API endpoint discovery.
9. **Optional deterministic replay clock** so `--deterministic` output can be byte-identical including
   timestamps (e.g. `--timestamp zero`).
10. **Fuzz tests** (`go test -fuzz`) for HTML/JS/CSS/sitemap/robots/Burp parsers and URL normalizer.
11. **GitHub release/docker publishing verification** in CI (goreleaser `check`, Docker build on PRs) and
    signed binaries/SBOM (Syft/attestations).
12. **Sitemap discovery through the scheduler** so auxiliary probes share the exact worker bound and
    `--max-requests` accounting.

---

## 11. Deliverables map

| Deliverable | Location |
|---|---|
| Modernized source code | `cmd/gospider/`, `pkg/*` (≈7,500 non-test LOC) |
| Updated Go module & dependencies | `go.mod`, `go.sum` (`go 1.26.0`; cobra, pflag, x/net) |
| Improved crawling engine | `pkg/crawler/` |
| New reconnaissance capabilities | `pkg/extract/`, `pkg/robots/`, `pkg/sitemap/`, `pkg/passive/` |
| Modernized CLI | `cmd/gospider/` (grouped help, validation, legacy flags) |
| Output engine | `pkg/output/`, `pkg/result/` |
| Test suite | `*_test.go` across all packages (146 tests) + `pkg/crawler/testutil_test.go` harness |
| Benchmarks | `pkg/**/bench_test.go` / benchmark functions, `scripts/benchserver/`, `scripts/bench_compare.py`, `docs/benchmarks/` |
| CI/CD workflows | `.github/workflows/ci.yml`, `release.yml`, `docker.yml`; `.github/dependabot.yml`; `.goreleaser.yml` |
| Packaging | `Makefile`, `Dockerfile`, `.dockerignore` |
| Documentation | `README.md`, `docs/*.md`, `CHANGELOG.md`, `SECURITY.md`, `LICENSE` |
| Audit & roadmap | `docs/AUDIT.md` |
| Technical report | `REPORT.md` (this document) |

---

## 12. Conclusion

GoSpider 2026 retains everything that made the original useful — a fast, dependency-light Go spider with a
memorable CLI and pipeline-friendly output — while removing its structural and security weaknesses. The
rewrite replaces an aging crawler framework and 191-module dependency tree with a transparent, bounded,
context-aware engine built on the standard library; fixes high-impact scope and TLS defects; preserves the
legacy flags, text prefixes and JSON keys; and adds the reconnaissance features modern web applications
require (JavaScript/API/GraphQL/WebSocket/source-map discovery, CSS, inline script analysis, robots matcher,
sitemap indexes/gzip, well-known probes, modern passive providers, structured outputs and determinism).

The result is validated by 146 hermetic tests, race-detector-clean execution, 76–100 % package coverage,
end-to-end CLI tests, and reproducible benchmarks showing lower CPU and memory use with higher throughput
than GoSpider v1.1.6. Known limitations and a concrete future roadmap are documented above so the project can
continue to evolve without sacrificing its lightweight, reliable character.
