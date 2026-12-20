# GoSpider 2026

**Fast, lightweight web crawler and reconnaissance tool written in Go — modernized for 2026.**

[![CI](https://github.com/lunalully/gospider-2026/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/lunalully/gospider-2026/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

GoSpider 2026 is a ground-up modernization of [GoSpider](https://github.com/jaeles-project/gospider) v1.1.6
(`@thebl4ckturtle` & `@j3ssiejjj`). It keeps the original purpose, CLI ergonomics and lightweight
single-binary design, while replacing the aging crawling internals with a scope-safe, context-aware,
bounded worker-pool engine and adding modern web reconnaissance capabilities.

> **Authorized testing only.** Use GoSpider only against systems you own or have explicit written
> permission to test. See [SECURITY.md](SECURITY.md).

---

## Highlights

- **New crawling engine** — no colly; built directly on `net/http` + `golang.org/x/net/html` with a fixed
  worker pool, single-owner scheduler, bounded queues, context cancellation, graceful shutdown, retries,
  pacing/rate limiting, manual redirect tracking and strict scope enforcement.
- **Safe by default** — TLS certificate verification is **on** by default (`--insecure` is explicit), external
  hosts are **never requested** unless you opt in, out-of-scope links are reported as unverified references
  only, target credentials never reach passive providers, and forms are never auto-submitted.
- **Real reconnaissance** — HTML links, forms/actions, upload forms, frames, meta refresh, `srcset`, static
  resources, inline scripts/styles, JavaScript string/API/GraphQL/WebSocket/EventSource/source-map
  extraction, CSS `url()`/`@import`, `Link`/`Refresh` headers, `robots.txt` (with optional politeness mode),
  sitemap indexes + gzip, `/.well-known/` probes, and modern passive providers (Wayback CDX, Common Crawl
  latest index, AlienVault OTX, VirusTotal API v3).
- **Modern CLI** — every legacy GoSpider v1 flag is still accepted; flags are grouped into nine logical
  sections with examples, validation and actionable errors.
- **Pipeline-ready output** — text (legacy format), quiet URLs, JSON array, JSON Lines and CSV, with
  source URL, status, content type, size, redirect, discovery method, verification flag, depth, domain and
  timestamp. `--deterministic` sorts output for reproducible diffs.
- **Tiny dependency surface** — direct dependencies are only `spf13/cobra` (+ `pflag`) and `golang.org/x/net`.
- **Tested** — 146 tests, mock HTTP servers for every network feature, race-detector clean, 76–100 %
  statement coverage per package.

---

## Installation

### Build from source

Requires **Go 1.26+**.

```bash
git clone https://github.com/lunalully/gospider-2026.git
cd gospider-2026
make build                 # produces bin/gospider (static, CGO disabled)
# or
go build -o gospider ./cmd/gospider
```

### `go install`

```bash
go install github.com/lunalully/gospider-2026/cmd/gospider@latest
```

### Docker

```bash
docker build -t gospider:latest .
docker run --rm gospider:latest --help
# Results to stdout; mount a host directory for -o/--output-file:
docker run --rm -v "$PWD/out:/out" gospider:latest -s https://target.example/ -B -q -o /out
```

Images are published to `ghcr.io/lunalully/gospider-2026` on tags and `main`.

---

## Quick start

```bash
# Verified URLs only, HTML crawl, no extra discovery
gospider -s https://target.example/ -B -q

# Two navigation hops, 10 concurrent requests, per-host output file in out/
gospider -s https://target.example/ -d 2 -c 10 -o out/

# Pipe targets from stdin; keep verified URLs for downstream tooling
subfinder -d target.example -silent | gospider -q --base | sort -u | nuclei -l -

# Authenticated crawl using a raw Burp Suite request with subdomain scope
gospider -s https://target.example/ --burp req.txt --subs -d 3 -c 8

# Structured output for pipelines (one JSON object per line) + statistics
gospider -s https://target.example/ --format jsonl --deterministic --stats > results.jsonl

# JavaScript / CSS / source map reconnaissance (inline scripts included)
gospider -s https://app.target.example/ --js --css --sourcemaps -d 2 -v

# Historical URLs from passive providers (VT_API_KEY enables VirusTotal)
VT_API_KEY=... gospider -s target.example/ -a -w -d 2 --include-other-source
```

Run `gospider --help` for grouped flag help and examples, or see [docs/CLI.md](docs/CLI.md).

---

## How it works (in 30 seconds)

```
targets ──► per-target Filter ──► Crawler
                                   ├─ robots.txt prelude (rules, Sitemap directives, optional matcher)
                                   ├─ scheduler (single owner: dedupe, scope, depth, budget, backpressure)
                                   │    └─ bounded task queue ──► fixed worker pool ──► HTTP fetch
                                   │                                   │
                                   │                      extractors (HTML/JS/CSS/map/headers/grep)
                                   │                                   ▼
                                   └─ results (verified URLs + unverified references + findings)
                                                                       │
                                                     output Manager ──► text / JSON / JSONL / CSV
                                                                       └─► stdout, -o folder, --output-file
```

- **Depth**: seed is depth `1`; links discovered on a page add `+1`; JS/CSS/source-map sub-resources and
  anything extracted from JS/CSS/inline script/style content **inherit** the page depth (so JS-discovered
  endpoints are fetched at depth 1 just like GoSpider v1). HTTP redirects keep the depth. `-d 0` = unlimited.
- **Verified vs discovered**: a `url` result with `"verified": true` is an actual fetched HTTP response and
  carries status, content type, size and redirect. Everything else (`href`, `form`, `javascript`, `css`,
  `linkfinder`, `graphql`, `websocket`, `sourcemap`, `robots`, `sitemap`, `other-sources`, `subdomain`,
  `aws`) is an unverified reference/finding discovered statically.
- **Scope**: by default only the target host is crawled. Out-of-scope references are reported but never
  requested (`--discover-external=false` hides them). Crawling other domains requires an explicit flag:
  `--subs` (registrable domain + subdomains), `--whitelist-domain`, or `--crawl-external`.

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the full design.

---

## Benchmarks (summary)

Local fixture: 2,000 HTML pages served by `scripts/benchserver`, loopback via `lvh.me`, 7 runs, median,
identical request counts (2,001) and flags (`-B -q -d 2 -c N`). CPU: AMD Ryzen 5 5600GT, Go 1.27.5, linux/amd64.

| Scenario | Impl | Requests | Wall | Req/s | CPU time | Peak RSS |
|---|---|---:|---:|---:|---:|---:|
| `-c 1` | GoSpider v1.1.6 | 2,001 | 0.465 s | 4,303 | 0.870 s | 35.3 MiB |
| `-c 1` | **GoSpider 2026** | 2,001 | 0.457 s | 4,379 | **0.470 s** | **24.4 MiB** |
| `-c 5` | GoSpider v1.1.6 | 2,001 | 0.403 s | 4,969 | 1.220 s | 45.0 MiB |
| `-c 5` | **GoSpider 2026** | 2,001 | **0.297 s** | **6,733** | **0.617 s** | **36.3 MiB** |
| `-c 20` | GoSpider v1.1.6 | 2,001 | 0.321 s | 6,229 | 1.228 s | 52.0 MiB |
| `-c 20` | **GoSpider 2026** | 2,001 | **0.291 s** | **6,887** | **0.659 s** | **36.2 MiB** |

GoSpider 2026 uses **~46–49 % less CPU**, **19–31 % less peak memory** and reaches up to **+36 % more
requests/second** at `-c 5`. In the JS-discovery scenario the original completed only 3 of 22 expected
requests before exiting (its shutdown race), while GoSpider 2026 completed all of them.

Full methodology and Go micro-benchmarks: [docs/PERFORMANCE.md](docs/PERFORMANCE.md).

---

## Documentation

| Document | Contents |
|---|---|
| [docs/CLI.md](docs/CLI.md) | Complete flag reference, exit codes, workflow examples, jq/CSV recipes |
| [docs/CONFIGURATION.md](docs/CONFIGURATION.md) | Every option's semantics: scope, depth, roles, filters, HTTP, pacing, passive providers |
| [docs/OUTPUT.md](docs/OUTPUT.md) | Text/quiet/JSON/JSONL/CSV formats, field schema, legacy compatibility, deterministic mode |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Packages, concurrency model, scope defense layers, extension points |
| [docs/PERFORMANCE.md](docs/PERFORMANCE.md) | Benchmark methodology, v1 vs 2026 comparison, Go benchmarks, tuning |
| [docs/MIGRATION.md](docs/MIGRATION.md) | v1 → 2026 flag mapping, intentional behavior changes, upgrade checklist |
| [docs/TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md) | Common failures and fixes (TLS, proxy, scope, depth, WAF, output, Docker) |
| [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) | Build/test/bench workflow, adding extractors/providers/filters, release process |
| [docs/AUDIT.md](docs/AUDIT.md) | Original codebase audit and modernization roadmap |
| [REPORT.md](REPORT.md) | Final technical report: problems, improvements, tests, benchmarks, limitations |
| [CHANGELOG.md](CHANGELOG.md) | Release notes |
| [SECURITY.md](SECURITY.md) | Security guarantees, reporting, authorized-use policy |

---

## Development

```bash
make fmt-check   # gofmt
make vet         # go vet
make test        # go test ./...
make race        # go test -race ./...
make cover       # coverage summary
make bench       # Go micro-benchmarks
make build       # bin/gospider
```

All tests are hermetic: HTTP behavior is exercised against local `httptest` servers and mock providers,
with no outbound network access required.

---

## Compatibility with GoSpider v1

Every original flag name and shorthand is preserved (`-s`, `-S`, `-p`, `-o`, `-u`, `--cookie`, `-H`, `--burp`,
`--blacklist`, `--whitelist`, `--whitelist-domain`, `-t`, `-c`, `-d`, `-k`, `-K`, `-m`, `-B`, `--js`,
`--sitemap`, `--robots`, `-a`, `-w`, `-r`, `--subs`, `--debug`, `--json`, `-v`, `-q`, `--no-redirect`,
`--version`, `-l`, `-L`, `-R`), as are the legacy text prefixes (`[url]`, `[href]`, `[form]`,
`[upload-form]`, `[javascript]`, `[linkfinder]`, `[subdomains]`, `[aws-s3]`, `[robots]`, `[sitemap]`,
`[other-sources]`) and JSON keys (`input`, `source`, `type`, `output`, `status`, `length`).

Intentional changes are security fixes and bug fixes — for example TLS verification is now enabled by default,
redirects and JavaScript assets respect scope, form actions report the action URL, and all HTTP statuses are
emitted. Read [docs/MIGRATION.md](docs/MIGRATION.md) before replacing v1 in an existing pipeline.

---

## Credits & License

- Original GoSpider by [@j3ssiejjj](https://twitter.com/j3ssiejjj) and
  [@thebl4ckturtle](https://twitter.com/thebl4ckturtle), MIT licensed.
- 2026 modernization maintained at [lunalully/gospider-2026](https://github.com/lunalully/gospider-2026).
- Released under the [MIT License](LICENSE).
