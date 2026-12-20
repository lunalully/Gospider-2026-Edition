# Architecture

GoSpider 2026 is a single static binary organized as small, focused packages under `pkg/` with a thin
Cobra-based CLI in `cmd/gospider`. The design prioritizes reliability, strict scope enforcement, bounded
resource usage and clean extension points over framework abstractions.

## 1. Package layout

| Package | Responsibility |
|---|---|
| `cmd/gospider` | CLI: flag definitions & groups, grouped usage renderer, validation, target loading, signal-aware orchestration, worker pool over targets, output goroutine, stats printing |
| `pkg/crawler` | Engine: scheduler + worker pool, bounded queues, canonical dedupe, scope/role gating, limiter, retries, manual redirects, robots/sitemap/passive auxiliary jobs, body grep, stats |
| `pkg/httpx` | HTTP stack: reusable transport (pooling, TLS, proxy/SOCKS5, custom DNS), per-client cookie jar, manual redirects, header/Burp parsing, User-Agent presets |
| `pkg/filter` | Immutable scope & URL filter: label-boundary host scope, regex include/exclude, extension filters, content-type filters, depth, external discovery/crawl switches, custom matcher hook, `Role` type |
| `pkg/extract` | Static discovery extractors (HTML tokenizer, JS/JSON/XML string scanner, CSS, source maps, headers, body grep) plus an extensible `Registry` |
| `pkg/robots` | robots.txt parser, entries listing, matcher (product-token group selection, longest match, `*`/`$` wildcards) |
| `pkg/sitemap` | XML `urlset`/`sitemapindex` parser, gzip decompression with bomb limit |
| `pkg/passive` | Passive URL providers (Wayback, Common Crawl, OTX, VirusTotal v3) behind a `Provider` interface + concurrent `FetchAll` merger |
| `pkg/output` | Formatters (text, quiet, JSON array, JSONL, CSV), deterministic sorting, stream/manager with per-target folder files and single output file |
| `pkg/result` | Unified `Result` model and type/method constants shared by engine, extractors, passive layer and output |
| `pkg/urlutil` | Canonical URL normalization, RFC 3986 resolution, target normalization, registrable-domain & label-boundary helpers |
| `pkg/logging` | `log/slog` text logger to stderr with level mapping and no timestamps |
| `pkg/version` | Version/commit/date variables (ldflags targets) |
| `scripts/benchserver` | Deterministic local HTTP fixture used by the benchmark harness |

Dependency direction is strictly acyclic:

```
cmd/gospider ──► crawler ──► extract ──► filter ──► urlutil ──► result
      │             │  │        │          │
      │             │  │        └──► result
      │             │  ├──► robots / sitemap / passive
      │             │  ├──► httpx
      │             │  └──► logging
      │             ├──► output ──► result
      │             └──► result
      └──► passive / output / httpx / filter / logging / version
```

Direct external dependencies: `github.com/spf13/cobra` (+ `pflag`) and `golang.org/x/net`
(`html`, `publicsuffix`, `httpguts`, `proxy`).

---

## 2. Run flow

```
Execute(args, stdin, stdout, stderr)
  └─ cobra root command
       └─ prepareConfig
            ├─ validate numeric/format/quiet/raw combinations
            ├─ compile regex filters, parse headers/burp, build header precedence
            ├─ load targets (-s, -S, positional, stdin) → NormalizeTarget → dedupe
            ├─ build shared crawl Stack (with credentials) + clean passive Stack
            ├─ build passive providers (VT_ENV check)
            └─ create output.Manager (-o folder, --output-file)
       └─ executeCrawl
            ├─ signal.NotifyContext(SIGINT, SIGTERM) → runCtx (cancel on output error too)
            ├─ output goroutine: results channel → Manager.Handle → Manager.Close
            └─ target worker pool (--threads)
                 └─ per target: Filter → crawler.New → Crawler.Run(runCtx)
                      ├─ prelude: robots.txt (sync) → references/seeds + optional matcher
                      ├─ initial seeds: seed (always), well-known probes
                      ├─ aux goroutines: sitemap discovery, passive providers
                      └─ scheduler.run: workers + bounded queues
```

`Execute` maps outcomes to exit codes: `0` success/broken-pipe, `2` flag/validation errors (wrapped
`usageError`), `1` runtime errors, `130` interrupted (`interruptedError`).

---

## 3. Crawler engine & concurrency model

### Scheduler

`scheduler` is owned by a single goroutine (`scheduler.run`) and exclusively mutates:

- `ready []task` — FIFO of accepted crawl tasks;
- `pending` — count of ready + dispatched + in-flight + pending auxiliary jobs;
- `seen` — canonical URL set of accepted crawl tasks (dedupe);
- `emitted` — dedupe keys (`type|method|output`) for unverified references and findings.

Workers and auxiliary jobs never touch this state. They communicate exclusively through channels:

- `taskCh` (capacity `QueueSize`): task hand-off from scheduler to workers;
- `outcomeCh` (capacity `Workers*2`): worker → scheduler outcomes;
- `auxCh` (capacity 4): auxiliary job → scheduler results/seeds.

Each worker is a single goroutine in a fixed pool (`Workers` = `--concurrent`). A worker performs exactly
one request per task, parses/extracts, and sends one outcome. No goroutine is ever spawned per request or
per URL.

### Backpressure without deadlock

When `len(ready) >= QueueSize`, the scheduler prioritizes draining `ready` into `taskCh` using a
**non-blocking** send. If `taskCh` is full, workers are saturated (possibly blocked sending outcomes because
`outcomeCh` is full), so the scheduler performs a blocking receive from `outcomeCh`/`auxCh` (or context
cancel). This guarantees progress — earlier naive designs that disabled outcome reads while blocking on a
full task channel deadlock, which is covered by `TestMaxRequestsAndSmallQueueBackpressure` with
`QueueSize=1/2`.

Below the watermark, the scheduler uses one `select` over: context done, `taskCh` send, `outcomeCh`
receive, `auxCh` receive.

### Termination

`pending` starts at 1 for the seed plus the number of auxiliary jobs; accepted candidates increment it,
completed outcomes/jobs decrement it. The loop exits when `pending == 0` (or context cancellation). Then
`taskCh` is closed, workers are waited on, and auxiliary jobs are waited on (they select on `ctx.Done()`
when sending). `Run` returns `ctx.Err()` on cancellation, after all workers and aux goroutines have exited.

### Depth and roles

Depth rules and the role table are documented in [CONFIGURATION.md](CONFIGURATION.md) §3–§4. The engine
computes each child's depth in `childDepth(parent, reference)` from `Reference.InheritDepth` and roles;
redirect candidates carry explicit parent depth.

### Task processing (`processTask`)

1. Fetch via `fetch()` (pacing, timeout, retries, body limit, content-type normalization, redirect
   resolution).
2. On error: count error, log WARN for seed failures / DEBUG otherwise, return empty outcome.
3. Build verified `Result` (type `url`, verified true, status, length, content-type, redirect, depth,
   domain, timestamp, source, method).
4. Redirect response (3xx with valid http(s) `Location`): emit verified result; create redirect candidate
   with same depth/role, `redirects+1`, method `redirect`, source previous URL (if `MaxRedirects > 0` and
   budget not exhausted). Redirects bypass response content-type/length filters.
5. Response filters: `AllowContentType`, `FilterLengths`. Filtered → stop without verified result/extraction.
6. Determine content kind (`extract.DetectKind`: Content-Type → extension → sniff). Run registered
   extractors via panic-safe `extractRefs` (JS/JSON/XML gated by `--js`, source maps by `--js`+`--sourcemaps`,
   CSS by `--css`, HTML always, universal header extractor always). Build `refItem`s (absolute URL, role,
   source, depth, method/type) with local duplicate removal.
7. Body grep on text-like bodies: subdomain + AWS S3 findings.
8. Worker sends outcome; scheduler emits verified/findings (dedup), runs `considerRef` per reference, and
   schedules redirect candidates through `scheduleSeed`.

### Worker safety

- `safeProcess` recovers panics from any part of task processing and logs an error with URL/panic value.
- `extractRefs` separately recovers extractor panics so the verified page result is still emitted.
- `context` cancellation aborts HTTP requests and limiter sleeps immediately; late outcomes are dropped
  via `select` on `ctx.Done()`.

---

## 4. HTTP stack (`pkg/httpx`)

- **One `Stack`** owns `*http.Transport` and base headers. `Stack.Client()` returns a new `*http.Client`
  with its own `cookiejar` and `CheckRedirect` returning `http.ErrUseLastResponse` (manual redirects). All
  targets share connections; credentials are per-stack.
- **Transport defaults**: `ForceAttemptHTTP2`, `MaxIdleConns=256`, `MaxIdleConnsPerHost=64`,
  `IdleConnTimeout=90s`, `TLSHandshakeTimeout=10s`, dial timeout 10 s, keep-alive 30 s,
  `ExpectContinueTimeout=1s`, compression enabled.
- **TLS**: verification on by default; `InsecureSkipVerify` only via explicit option; `MinVersion` default
  TLS 1.2. `ParseTLSVersion` validates CLI values.
- **Proxy**: HTTP/HTTPS via `http.ProxyURL`; SOCKS5/SOCKS5H via `golang.org/x/net/proxy.SOCKS5` with
  optional user/password and remote DNS.
- **Custom DNS**: injects `net.Resolver{PreferGo: true, Dial: ...}` into the dialer; validates host/port.
- **Headers**: cloned per request; `Host` header mapped to `req.Host`; defaults `Accept: */*`, UA.
- **Burp import**: `http.ReadRequest` parser with skip-list of hop-by-hop/framing/compression/conditional
  headers; returns replayable headers + cookies.
- **No auto redirects**, no global mutable state, no `init()` side effects.

---

## 5. Scope defense layers

| Layer | Implementation |
|---|---|
| Parsing | `urlutil.Normalize` canonicalizes scheme/host/port/path/query; rejects control chars, invalid ports, unsupported schemes |
| Host scope | `filter.InCrawlScope` compares lower-case hostnames with `HostMatchesDomain` label-boundary suffix logic; no regex or substring matching |
| Seed vs candidates | Seed always fetched; every other candidate passes `filter.AllowCrawl` |
| References | `filter.AllowReference` controls emission (in-scope or `--discover-external`); crawling requires separate `AllowCrawl` |
| HTTP redirects | Manual handling; `Location` normalized; only followed if http(s) and `AllowCrawl` passes |
| JS/CSS/assets | Role gating + scope checks; external assets are never fetched without `--crawl-external` |
| Sitemaps | Every sitemap document fetch (probes, robots directives, nested indexes) requires `AllowCrawl`; entries/results filtered |
| Robots | Generic rules scheduled only when `AllowCrawl` passes; wildcard rules reference-only |
| Passive | URLs normalized, only http(s); scheduled only in scope; `-r` references honor `--discover-external` |
| Credentials | Crawl stack carries target headers/cookies; passive stack has clean UA/Accept only; VT key in header and next-link pinned to same scheme/host/effective port |
| Non-destructive | Only GET requests are issued; form actions are reference-only; no JS execution, no browser |

---

## 6. Extension points

### Custom extractor

```go
reg := extract.DefaultRegistry()
reg.Register(extract.KindHTML, myExtractor{})   // kind-specific
reg.RegisterUniversal(myExtractor{})            // every kind (e.g. header parsing)

type myExtractor struct{}
func (myExtractor) Name() string { return "my-extractor" }
func (myExtractor) Extract(ctx extract.Context, body []byte, header http.Header) []extract.Reference {
    u, err := urlutil.Resolve(ctx.SourceURL, "/from-my-extractor")
    if err != nil { return nil }
    return []extract.Reference{{
        URL: u.String(), Type: result.TypeLinkFinder, Method: "my-method",
        Role: filter.RolePage, InheritDepth: false,
    }}
}
```

Pass `Registry: reg` to `crawler.Options`; absolute URLs are normalized by extractors (`urlutil.Resolve`)
and validated by the engine. Panics in extractors are recovered and logged.

### Custom filter matcher

```go
f, _ := filter.New(filter.Config{RootHost: "example.com", RootDomain: "example.com", DiscoverExternal: true})
f.AddMatcher(func(u *url.URL) bool { return !strings.Contains(u.Path, "/logout") })
```

Matchers run for references and crawl candidates after scheme validation; every matcher must return true.

### Custom passive provider

```go
type MyProvider struct{}
func (MyProvider) Name() string { return "my-source" }
func (MyProvider) Fetch(ctx context.Context, client *http.Client, domain string, includeSubs bool, limit int) ([]string, error) {
    // use client (no target credentials, proxy/TLS applied by CLI), honor ctx and limit
    return []string{"https://example.com/from-my-source"}, nil
}
```

Pass `Providers: []passive.Provider{MyProvider{}}` with `OtherSource: true` and a `PassiveClient` (tests
inject local clients; the CLI builds a clean stack). Provider errors are non-fatal and logged at INFO;
`passive.ErrNoAPIKey` is silently skipped.

### Custom output sink

The CLI's `output.Manager` is intentionally small; library users can consume `crawler.Options.OnResult`
(sequence per crawler) and feed their own pipeline. `output.Formatter` is an interface
(`Format(*result.Result) ([]byte, error)`, `Close() ([]byte, error)`) making new formats trivial.

### Library embedding

```go
f, _ := filter.New(filter.Config{RootHost: "example.com", RootDomain: "example.com", DiscoverExternal: true, MaxDepth: 2})
c, _ := crawler.New(crawler.Options{
    Seed: "https://example.com/", Workers: 8, QueueSize: 256, MaxDepth: 2,
    EnableJS: true, EnableCSS: true, Filter: f,
    OnResult: func(r *result.Result) { /* ... */ },
})
err := c.Run(ctx)
stats := c.Stats()
```

`crawler.New` validates options, builds a default stack/registry/logger when nil, and closes its own stack
after `Run`. `Run` is not reusable on the same Crawler instance.

---

## 7. Testing architecture

- `pkg/crawler` tests use a mapped `httpx.Stack` dialer that resolves synthetic hostnames (`site.test`,
  `sub.site.test`, `external.test`, `*.invalid`) to local `httptest` servers, with a `hitRecorder` tracking
  per-path counts, timestamps and peak concurrency. Real TLS verification failures are tested against
  `httptest.NewTLSServer` (with server error logging silenced).
- No test performs outbound network I/O. Passive providers are tested against local mock HTTP servers with
  injectable `BaseURL`s; VirusTotal pagination leak prevention is asserted (foreign host/port/scheme rejected).
- Deterministic tests assert repeated runs produce identical ordered output; cancellation tests assert
  prompt return, server-side context cancellation and partial results; concurrency tests assert the worker
  pool bound; queue tests exercise the backpressure deadlock path.
- `go test -race ./...` is clean. CI runs formatting, vet, build, tests (Go 1.26.x + stable), race detector,
  coverage and benchmark smoke on every push/PR.
