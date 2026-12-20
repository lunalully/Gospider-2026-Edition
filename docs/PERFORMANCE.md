# Performance

This document records the measurement methodology, the comparison between the original GoSpider v1.1.6 and
GoSpider 2026, Go micro-benchmarks, and tuning guidance. Every number below was produced by running the
commands in this repository on the stated machine; raw benchmark JSON is committed under
[`docs/benchmarks/bench_compare_2000pages.json`](benchmarks/bench_compare_2000pages.json).

## 1. Environment

| Item | Value |
|---|---|
| CPU | AMD Ryzen 5 5600GT (12 hardware threads visible to Linux), `nproc` = 12 |
| RAM | 15 GiB |
| OS | Linux (amd64) |
| Go | 1.27.5 linux/amd64 (module `go 1.26.0`) |
| Original binary | `github.com/jaeles-project/gospider` @ `f6cc9a7` built with the same Go 1.27.5 toolchain, 21.4 MB |
| Modern binary | `./cmd/gospider` built with Go 1.27.5, 12.2 MB |

## 2. End-to-end comparison vs original GoSpider v1.1.6

### Fixture and command

`scripts/benchserver` serves a deterministic static site:

- `/` — HTML index linking to 2,000 pages (no scripts);
- `/page/N` — 2,000 HTML pages (~400 bytes each) with five internal links;
- `/spa/` — HTML page loading `/static/app.js`; `app.js` calls `fetch("/api/item/N")` for 40 endpoints;
  40 JSON endpoints.

The server runs on `127.0.0.1:18091`; requests use `http://lvh.me:18091/` because `lvh.me` resolves to
loopback and has a registrable domain, which the original needs to pass `publicsuffix.EffectiveTLDPlusOne`.
Each implementation runs the **same flags and same request counts**:

- **Static scenarios** (`static_c1`, `static_c5`, `static_c20`): `-B -q -d 2 -c N -m 30` — HTML only, quiet
  (verified URLs), 2,001 requests (seed + 2,000 pages). `-d 2` means seed depth 1 + direct links depth 2 in
  both implementations.
- **JS scenario** (`js_discovery_c10`): original `--robots=false --js -q -d 1 -c 10 -m 30`; modern
  `--robots=false -q -d 1 -c 10 -m 30` (JS/CSS/source maps enabled by default). Expected: seed + `app.js` +
  40 endpoints = 42 requests.

Driver: `scripts/bench_compare.py` resets server counters before each run, spawns the binary via
`posix_spawn` with stdout/stderr to `/dev/null`, and measures wall time with `perf_counter` plus children
rusage via `wait4(2)` (`ru_utime + ru_stime`, `ru_maxrss` in KiB). Seven runs per cell; the table reports
**medians**. Benchmarks run on an idle desktop (load average ~0.6–1.0 during the run).

```bash
go build -o /tmp/gospider ./cmd/gospider
# build the original binary from github.com/jaeles-project/gospider @ f6cc9a7
python3 scripts/bench_compare.py --original /tmp/gospider-original --new /tmp/gospider \
    --repeats 7 --pages 2000 --endpoints 40 --port 18091 \
    --json-out docs/benchmarks/bench_compare_2000pages.json
# or: make bench-compare ORIGINAL=/tmp/gospider-original
```

### Results (2000 pages; medians of 7 runs)

| Scenario | Impl | Requests | Wall (s) | Req/s | CPU (s) | CPU util | Peak RSS (MiB) |
|---|---|---:|---:|---:|---:|---:|---:|
| `static_c1` | original v1.1.6 | 2,001 | 0.465 | 4,303.4 | 0.870 | 187% | 35.3 |
| `static_c1` | **GoSpider 2026** | 2,001 | 0.457 | 4,378.6 | **0.470** | 103% | **24.4** |
| `static_c5` | original v1.1.6 | 2,001 | 0.403 | 4,969.4 | 1.220 | 303% | 45.0 |
| `static_c5` | **GoSpider 2026** | 2,001 | **0.297** | **6,732.9** | **0.617** | 208% | **36.3** |
| `static_c20` | original v1.1.6 | 2,001 | 0.321 | 6,229.3 | 1.228 | 382% | 52.0 |
| `static_c20` | **GoSpider 2026** | 2,001 | **0.291** | **6,887.4** | **0.659** | 227% | **36.2** |
| `js_discovery_c10` | original v1.1.6 | 3 ⚠ | 0.030 | 101.5 | 0.010 | 33% | 24.4 |
| `js_discovery_c10` | **GoSpider 2026** | 42 | 0.058 | 727.1 | 0.015 | 25% | 24.4 |

⚠ **JS scenario is a correctness difference, not an apples-to-apples speed comparison.** The original
binary exited after completing only **3 of the 42 expected requests** (seed, `app.js`, one endpoint). This
is the shutdown race documented in `docs/AUDIT.md`: `LinkFinderCollector` responses schedule more requests
on the main collector after `main` already passed `crawler.C.Wait()`, so the process exits while work is
still queued. GoSpider 2026 completed all 42 requests (seed + JS asset + 40 extracted endpoints) in 0.058 s
median.

### Analysis

- **CPU time**: GoSpider 2026 uses **46% less at c1** (0.470 s vs 0.870 s) and **46–49% less at c5/c20**
  (0.617 s vs 1.220 s; 0.659 s vs 1.228 s) while making the same 2,001 requests. This comes from removing
  colly's per-request goroutines/regex filters/reflection-heavy JSON stack, a single-writer scheduler,
  buffered I/O, and a lightweight tokenizer-based HTML extractor.
- **Peak RSS**: **31% lower at c1** (24.4 vs 35.3 MiB), **19% lower at c5** (36.3 vs 45.0 MiB) and **30%
  lower at c20** (36.2 vs 52.0 MiB). Memory stays flat from c5 to c20 because the worker pool and queue are
  bounded.
- **Throughput**: parity at c1 (both dominated by serial loopback latency), **+35.5% requests/second at c5**
  (6,733 vs 4,969) and **+10.6% at c20** (6,887 vs 6,229), with lower wall time in every concurrency setting.
  The original's extra CPU consumption under load (187%–382% utilization across threads) reflects its
  unbounded goroutine scheduling and garbage churn.
- **Binary size**: 12.2 MB vs 21.4 MB (-43%) thanks to the smaller dependency graph.

### Honest caveats

- This is a loopback benchmark without WAN latency or TLS handshakes; it isolates engine/CPU/memory
  overhead rather than real-world network throughput. On high-latency targets wall time is dominated by
  RTTs and the two implementations converge; the CPU/memory advantages remain.
- The benchmark environment is a shared desktop; medians of 7 runs with identical request counts are
  reported, and raw per-run values are in the JSON artifact (variance is a few percent). A 500-page pilot
  run showed expected higher relative noise at sub-150 ms durations, which is why the 2,000-page fixture is
  the reported one.
- Both binaries wrote quiet output to `/dev/null` (one line per verified URL), so output formatting cost is
  included but disk I/O is not.

## 3. Go micro-benchmarks

Run with `go test -run '^$' -bench . -benchmem ./pkg/...` on the same machine (Go 1.27.5, `-12`):

| Benchmark | Iterations | Time/op | Throughput / notes | Bytes/op | Allocs/op |
|---|---:|---:|---|---:|---:|
| `BenchmarkCrawlLocalSite` (crawler) | 174 | 6.89 ms | 103 requests/op → **~14,940 req/s** in-process (client+`httptest` server) | 3,575,702 | 15,003 |
| `BenchmarkNormalize` (urlutil) | 2,133,943 | 575.0 ns | canonical URL normalization | 208 | 5 |
| `BenchmarkAllowCrawl` (filter) | 10,436,235 | 118.6 ns | full scope/pattern/ext/content checks | 64 | 1 |
| `BenchmarkHTMLExtractor` (extract) | 2,745 | 440.1 µs | **19.13 MB/s** (~8.6 KB page, 100 links + inline JS) | 377,925 | 4,440 |
| `BenchmarkJSExtractor` (extract) | 225 | 5.33 ms | **6.03 MB/s** (~32 KB bundle) | 515,911 | 3,930 |
| `BenchmarkExtractSubdomains` (extract) | 84 | 14.30 ms | **10.34 MB/s** (~148 KB text) | 1,403,821 | 12,090 |
| `BenchmarkFormatJSONL` (output) | 1,318,892 | 924.3 ns | JSON Lines encoding | 480 | 3 |
| `BenchmarkDeterministicSort` (output) | 9,108 | 133.1 µs | sort 1,000 results | 8,248 | 3 |

`BenchmarkCrawlLocalSite` builds a 100-page site (plus JS asset + API endpoint): 103 tasks in 6.89 ms per
iteration with 8 workers and 128 queue capacity. Note the JS extractor is intentionally regex-based with
several passes per document; it is CPU-bound at ~6 MB/s, which is fine for typical bundles (a 1 MB minified
bundle adds ~0.17 s of single-core work) and is listed as a future optimization opportunity.

## 4. Why the modernized engine scales better

1. **Fixed worker pool, no goroutine per request** — memory and scheduler overhead are constant in queue
   size (`--queue-size`) and worker count (`--concurrent`).
2. **Bounded queues + backpressure** — `taskCh` capacity is `QueueSize`; scheduler ready queue is capped at
   the watermark; workers block on bounded outcome buffers when saturated. No unbounded in-memory fan-out.
3. **Single-owner state** — dedupe maps, pending counter and emission dedupe are touched by one goroutine,
   eliminating lock contention; canonical URL strings are computed once per candidate and stored.
4. **Single reusable transport per process** — keep-alive connection pooling shared across targets, no
   per-request transport allocation, HTTP/2 when negotiated.
5. **Token stream HTML parsing** — `x/net/html` tokenizer avoids constructing a DOM (colly built a cascadia
   DOM via goquery for every page).
6. **Panic-free fast paths & allocation-conscious code** — URL normalization uses a single builder pass,
   header maps are cloned once per request, formatter uses `encoding/json` directly into a buffer,
   deterministic output sorts pointers.
7. **Shutdown is deterministic** — no wait-order races, no leaked requests, files flushed and closed.

## 5. Tuning guidance

| Goal | Knobs |
|---|---|
| More throughput per target | Increase `-c` (worker pool) moderately; ensure `--queue-size` ≥ `2×` workers; run multiple targets with `-t` |
| Be polite / avoid WAF rate limits | `-k 1 --rate-limit 5` (or lower), reduce `-c`, use `-K` random delay; retries honor `Retry-After` |
| Memory-constrained environments | Keep `--max-body-size` at default or lower; avoid `--deterministic` on huge crawls; set `--max-requests`, `--other-source-limit`; low `--queue-size` (e.g. 64) |
| Faster JS-heavy crawls | Restrict with `--include-ext`/`--whitelist` or `--max-body-size`; disable `--css`/`--sourcemaps` if not needed |
| Skip probing noise | Disable `--robots`/`--sitemap`/`--well-known` or use `--base`; `--robots=false` removes the startup robots.txt RTT |
| Lower startup latency | `--robots=false` (default robots fetch is synchronous, one RTT); keep `--other-source` off |
| CI smoke tests | Run `go test ./...` (≈2 s) or `make bench` (~15 s) |

## 6. Reproducing

```bash
make bench                                   # Go micro-benchmarks
make build && make bench-compare ORIGINAL=/path/to/gospider-v1
go test -run '^$' -bench BenchmarkCrawlLocalSite -benchmem ./pkg/crawler
```

Raw comparison artifact: [`docs/benchmarks/bench_compare_2000pages.json`](benchmarks/bench_compare_2000pages.json).
