# Original GoSpider: Audit & Modernization Roadmap

> Audit date: 2026-12-20
> Upstream: `github.com/jaeles-project/gospider` @ `f6cc9a7` (last commit 2024-03-22, `v1.1.6`)
> Scope: `main.go`, `core/` (11 files), `stringset/` (2 files), `go.mod`, tests, Dockerfile, `.goreleaser.yml`, README.

This document records the state of the original project before modernization and the
roadmap followed by the 2026 rewrite. The final technical report lives in
[`REPORT.md`](../REPORT.md).

---

## 1. Baseline inventory

| Item | Original state |
|------|----------------|
| Go directive | `go 1.16` (March 2021) |
| Direct dependencies | colly/v2 v2.1.0, json-iterator v1.1.11, go-homedir v1.1.0, gopher-parse-sitemap (2019), logrus v1.8.1, cobra v1.1.3, logrus-prefixed-formatter v0.5.2, x/net (June 2021) |
| Module graph | 191 modules (transitively via colly/goquery/antchfx/test deps) |
| Source size | ~1,700 LOC (`main.go` 244, `core/*.go` ~1,400, `stringset` 168) |
| Tests | 3 test files, 8 test functions, **no assertions**; network tests hit live Wayback/CommonCrawl/OTX/VirusTotal; runs in ~21 s online, fails offline |
| Formatting | 3 files fail `gofmt` (`main.go`, `core/crawler.go`, `core/utils.go`) |
| CI | None (only `.github/FUNDING.yml`) |
| Baseline build | `go build` succeeds with Go 1.27.5 (warnings none; `go vet` clean) |
| Baseline test | `go test ./...` passes only because it queries the public Internet |

---

## 2. Architectural problems

1. **Monolithic `core` package coupled to the CLI.** `NewCrawler(site, cmd *cobra.Command)`
   parses flags from a Cobra command, calls `os.Exit(1)` on invalid domains and writes to
   package globals (`DefaultHTTPTransport`, `Logger`). Nothing in `core` is reusable or
   testable without a fake `*cobra.Command`.
2. **Colly dependency tree.** The crawler relies on colly v2.1.0, which pulls goquery,
   cascadia, antchfx/htmlquery/xmlquery/xpath, chardet, etc. (191 modules). The task is
   simple enough (GET, parse HTML/JS/CSS, follow links) to be implemented on `net/http` +
   `golang.org/x/net/html` with full control over scope, depth, concurrency and retries.
3. **Two collectors with divergent behavior.** `LinkFinderCollector := c.Clone()` is
   mutated after cloning: `URLFilters = nil` (scope removed), while colly's `Clone` does
   **not** copy `OnRequest` callbacks (custom headers, cookies, Burp auth, random UA) nor
   rate-limit rules. Consequences:
   - JavaScript/XML/JSON assets referenced from a page are fetched **from arbitrary
     external hosts** (`URLFilters = nil`, `feedLinkfinder` never checks scope) —
     a real scope-expansion issue.
   - Those same requests **lose** authentication headers/cookies (authenticated SPAs
     silently fail to load their JS) and **bypass** `--concurrent`, `--delay`,
     `--random-delay` (unbounded concurrency in the linkfinder collector).
4. **Global mutable HTTP transport.** `DefaultHTTPTransport` is a package-level variable
   mutated by every `NewCrawler` call when `--proxy` is set. With `-t > 1` this is a data
   race and makes per-target proxy/protocol behavior unreliable.
5. **CLI/business logic interleaved in `main.go`.** Target parsing (file, stdin), output
   folder creation, the `--base` override logic and the third-party source loop are all
   inline in `run()`. `jsoniter` is imported directly in `main.go` to format results.
6. **No build hygiene.** `Dockerfile` runs `go install github.com/jaeles-project/gospider@latest`
   (builds upstream `main`, not the checked-out source), `.goreleaser.yml` uses GoReleaser
   v1 syntax (`replacements`, `format`, `checksum.name_template`) removed in v2, and
   README installation points at upstream.

---

## 3. Crawling engine and concurrency defects

1. **Colly depth semantics are off-by-one relative to documented expectations.**
   `Collector.Visit` starts at depth `1`, `Request.Visit` increments. With the default
   `-d 1`, links found on the seed page (`depth 2`) are rejected by `MaxDepth`, so
   `gospider -s URL` fetches **only the seed page** (plus JS assets and direct
   `c.Visit` calls from robots/sitemap/linkfinder, which reset depth to 1).
2. **Unbounded goroutines.** Colly `Async(true)` spawns a goroutine per queued request;
   only request execution is capped by the parallelism semaphore. Recursive
   `feedLinkfinder` calls fan out without a bound.
3. **Broken shutdown / premature exit.** `main` waits on `crawler.C.Wait()` then
   `crawler.LinkFinderCollector.Wait()`. Responses handled by the linkfinder collector can
   still call `crawler.C.Visit(...)` *after* `C.Wait()` returned; those requests are not
   awaited and the process prints `Done.` and exits while they are running/fetching. Output
   files are never closed (`Output.Close()` is dead code), opened with `os.ModePerm`
   (0777), and `os.Mkdir` is not recursive (`-o nested/dir` fails).
4. **No context, no signals, no timeouts for auxiliary requests.** Ctrl-C kills the
   process mid-write. `robots.go`, `sitemap.go`, `othersource.go` use bare `http.Get`
   (no timeout, no proxy, no TLS settings, no headers, no size limit).
5. **No retries, no rate limiter besides fixed `delay`, no request budget, no response
   size limit of its own** (relies on colly's default 10 MiB `MaxBodySize`).
6. **`OtherSources` synchronization.** One `sync.WaitGroup` is reused across loop
   iterations while a closer goroutine calls `wg.Wait()`; errors are silently swallowed,
   the response body of Wayback is never size-limited, OTX pagination loops forever if
   `has_next` stays true, and the Common Crawl index is hard-coded to `CC-MAIN-2019-51`.

---

## 4. Security findings (original)

| # | Severity | Finding |
|---|----------|---------|
| 1 | High | **TLS verification is hard-coded off** (`InsecureSkipVerify: true` in `DefaultHTTPTransport`) with no way to enable verification. |
| 2 | High | **Scope regex bypass.** Default scope is `(?:https\|http)://` + `site.Hostname()` without escaping dots or anchoring: `--site https://example.com` matches `http://exampleXcom`, `https://evil.com/?next=example.com`, etc. `--subs` uses the raw hostname as a regex (`site.Hostname()`), so `example.com.attacker.net` matches. `--whitelist-domain` builds `http(s)?://`+value unanchored — same bypass. |
| 3 | High | **External JavaScript fetched regardless of scope.** `linkFinderCollector.URLFilters = nil`; `feedLinkfinder` visits every `<script src>`/`.json`/`.xml` absolute URL without a scope check. |
| 4 | High | **Redirects escape scope.** Colly's default redirect handler only checks `AllowedDomains` (never set); `URLFilters` are not applied to redirects, and Go's client follows up to 10 hops. A target can redirect the crawler to arbitrary external hosts. |
| 5 | Medium | **Custom headers/cookies silently dropped on JS requests.** Colly `Clone()` does not copy request callbacks, so authenticated JS assets are requested unauthenticated (and with colly's default UA). |
| 6 | Medium | **`--no-redirect` logic is inconsistent.** It only follows a redirect when `strings.Contains(Location, site.Hostname())` — a substring check, bypassable by `https://evil.com/?example.com` — and rejects same-host relative `Location` values (they don't contain the hostname). |
| 7 | Medium | **Third-party APIs queried over plain HTTP** (Wayback, Common Crawl), VirusTotal API key placed in the query string (leaks in logs/proxies), third-party requests not isolated from target credentials (they use bare `http.Get`, so no creds leak today, but the design does not separate the clients). |
| 8 | Medium | **Panic on malformed `-H`.** `strings.SplitN(h, ":", 2)` then `headerArgs[1]` panics when a header has no colon. |
| 9 | Low | Robots URL built with string concatenation (`site.String() + "/robots.txt"` → `//robots.txt` and wrong path for targets with paths). Third-party URLs are not query-escaped. |
| 10 | Low | `ioutil` usage, random UA is lower-cased (`strings.ToLower` applied to custom UAs), `--whitelist-domain`/`--blacklist` panics on invalid regexp (`regexp.MustCompile`). |

---

## 5. Functional and correctness bugs

- **IP / localhost targets are impossible.** `GetDomain` uses `publicsuffix.EffectiveTLDPlusOne`;
  for `127.0.0.1`, `[::1]` or `localhost` it returns an error → `NewCrawler` calls
  `os.Exit(1)`. Verified: `EffectiveTLDPlusOne("127.0.0.1")` fails.
- **Form handler outputs the page URL, not the form action** (`formUrl := e.Request.URL.String()`);
  same for upload forms. JSON output for `[href]` uses `"type":"form"` (copy/paste bug).
- **`--json` length is wrong**: JSON `length` is `strings.Count(body, "\n")` (line count)
  while text `-l` prints byte length.
- **`-q` quiet mode is inconsistent**: linkfinder printing can emit blank lines;
  `[aws-s3]` prints with prefix in quiet mode; `[javascript]`/`[href]`/`[form]` suppressed.
- **`--robots` parser is a regex** (`.*llow: `) that matches both `Allow` and `Disallow`
  lines, ignores comments/user-agent groups, and never reads `Sitemap:` directives.
- **`DecodeChars` is applied to entire response bodies** with `url.QueryUnescape`
  (turning `+` into spaces and decoding `%XX`) before grep/raw output; `LinkFinder` also
  `QueryUnescape`s the whole JS source, mangling code and missing endpoints.
- **`processTask`-style regex compilation per call**: `FilterNewLines` and `DecodeChars`'
  replacer compile/allocate on every invocation.
- **Redirects are silent**: intermediate 3xx URLs and `Location` values are never emitted.
- **`--js` flag is misleading** (it only toggles the linkfinder callbacks; JS is still
  fetched by the `[src]` handler).
- **No CSS, meta-refresh, `Link` header, source map, GraphQL, WebSocket, inline-script
  or inline-style discovery.** `[src]` only considers `.js`, `.xml`, `.json`; assets are
  ignored. Only `href` and `form` attributes are inspected.

---

## 6. CLI, output, documentation, QA

- Flat, unsorted flag list with no examples in `--help`; `--version` prints examples.
- No validation: `-t 0` deadlocks forever (no workers, unbuffered target feed); invalid
  regex panics; `-S missing.txt` silently proceeds to "No site in list"; `-L` garbage is
  ignored; `-u custom` is lower-cased.
- Output limited to text / quiet URLs / JSON-lines. No CSV, no JSON array, no
  content-type, redirect, depth, discovery method, timestamp, deterministic ordering,
  or single-file output. `-o` writes per-host files with no extension and never closes
  them.
- README documents flags but not scope rules, output schema or security defaults.
- Tests assert nothing; no CI, no benchmarks, no mocks.

---

## 7. Modernization roadmap (executed)

| Phase | Deliverable | Key decisions |
|-------|-------------|---------------|
| 0 | Audit & roadmap | This document. |
| 1 | Module & foundation | Go 1.24+ module `github.com/lunalully/gospider-2026`; only `cobra` + `golang.org/x/net` as direct deps; stdlib `log/slog`, `encoding/json`, `encoding/xml`, `net/http/cookiejar`, `html`, `mime`. |
| 2 | Core packages | `pkg/urlutil` (canonical normalization, safe resolution, registrable domain, target normalization), `pkg/filter` (strict label-boundary scope, regex/ext/content-type/depth filters, external discovery vs crawl separation, custom matchers), `pkg/result` (unified schema keeping legacy keys). |
| 3 | HTTP subsystem | `pkg/httpx`: single reusable transport, TLS verification **on** by default (`--insecure`, `--tls-min`), HTTP proxy + SOCKS5, custom DNS resolver, per-target clients with cookie jar, manual redirect handling, Burp/header/cookie parsing, UA presets. |
| 4 | Engine | `pkg/crawler`: fixed worker pool + scheduler with bounded ready queue (backpressure), single-owner dedupe, context-aware scheduling, per-target limiter (delay/random-delay/rate-limit), per-attempt timeouts, retries with backoff/`Retry-After`, response size limits, manual redirect tracking, max requests, graceful shutdown, stats. Depth semantics preserved (seed = 1; page links +1; assets/JS-extracted URLs inherit depth; robots/sitemap/other-source seeds = 1). |
| 5 | Recon | `pkg/extract`: tokenizer-based HTML extractor (links, forms/forms actions, upload forms, frames, meta refresh, base href, srcset, resources, inline scripts/styles), JS string/endpoint/API/GraphQL/WebSocket/EventSource/source-map extractor with dual relative resolution, CSS & source-map extractors, header extractor, subdomain/S3 grep, registry for custom extractors. `pkg/robots` parser + wildcard matcher, `pkg/sitemap` XML index/urlset/gzip parser, `pkg/passive` modern providers (Wayback CDX, Common Crawl latest index, OTX paginated, VirusTotal API v3). |
| 6 | Output | `pkg/output`: text (legacy prefixes), quiet URLs, JSON array, JSON Lines, CSV; legacy JSON keys preserved + modern fields; deterministic mode; stdout + `-o` folder + `--output-file`; single-goroutine writers, files closed. |
| 7 | CLI | `cmd/gospider`: legacy flags preserved, new flags grouped in 9 sections with generated grouped help, validation with actionable errors, `--version`, `--stats`, stdin/stdout pipeline support, signal-aware graceful shutdown. |
| 8 | QA | Unit/integration tests with `httptest` mock servers (scope, redirects, JS/CSS/sitemap/robots, concurrency, cancellation, large/malformed payloads, retries, limits), `go test -race`, benchmarks, CI workflows. |
| 9 | Benchmarks | Local fixture server; original vs modernized wall time, RSS, CPU, requests/sec; Go micro-benchmarks. |
| 10 | Docs & release | README, docs/, CHANGELOG, REPORT, SECURITY, Dockerfile, GoReleaser v2, CI/release workflows. |

### Compatibility principles

- Keep every original flag name and shorthand (including legacy no-op/buggy ones such as
  `--json` → JSON Lines, `--length`, `--raw`, `--filter-length`, `--no-redirect`).
- Keep legacy text prefixes (`[url] - [code-N] - URL`, `[href]`, `[form]`,
  `[upload-form]`, `[javascript]`, `[linkfinder]`, `[subdomains]`, `[aws-s3]`,
  `[robots]`, `[sitemap]`, `[other-sources]`) and legacy JSON keys
  (`input`, `source`, `type`, `output`, `status`, `length`).
- Document every intentional behavior change in `docs/MIGRATION.md` (TLS verification
  default, scope-safe redirect/JS handling, form action fix, all HTTP statuses emitted,
  new reference types, JSON `source`/`type` semantics).
- Never crawl outside the target scope unless the user explicitly passes `--subs`,
  `--whitelist-domain`, or `--crawl-external`.
