# Migration Guide: GoSpider v1 → GoSpider 2026 (v2.0.0)

GoSpider 2026 preserves the original CLI surface and output conventions as far as reasonably possible, but
it is a security-focused rewrite. This document lists every compatibility guarantee and every intentional
behavior change. Read it before dropping the new binary into an existing pipeline.

## 1. Repository and installation

| v1 | 2026 |
|---|---|
| `github.com/jaeles-project/gospider` | `github.com/lunalully/gospider-2026` |
| `go install github.com/jaeles-project/gospider@latest` | `go install github.com/lunalully/gospider-2026/cmd/gospider@latest` or `make build` → `bin/gospider` |
| Go 1.16, 191-module transitive graph | Go 1.26+, 6 build modules (cobra, pflag, mousetrap, x/net, x/text) |
| Dockerfile installing upstream `@latest` | Multi-stage Dockerfile building the checked-out source; non-root user |

The binary is still named `gospider`. The Go library API changed completely: the monolithic `core` package
was replaced by `pkg/crawler`, `pkg/extract`, `pkg/filter`, `pkg/httpx`, `pkg/output`, `pkg/passive`, etc.
CLI users are unaffected; Go embedders should see [ARCHITECTURE.md](ARCHITECTURE.md).

## 2. Flags: everything from v1 still works

All original flags, shorthands and defaults are accepted:

`-s/--site`, `-S/--sites`, `-p/--proxy`, `-o/--output`, `-u/--user-agent`, `--cookie`, `-H/--header`,
`--burp`, `--blacklist`, `--whitelist`, `--whitelist-domain`, `-L/--filter-length`, `-t/--threads`,
`-c/--concurrent`, `-d/--depth`, `-k/--delay`, `-K/--random-delay`, `-m/--timeout`, `-B/--base`, `--js`,
`--sitemap`, `--robots`, `-a/--other-source`, `-w/--include-subs`, `-r/--include-other-source`, `--subs`,
`--debug`, `--json`, `-v/--verbose`, `-q/--quiet`, `--no-redirect`, `--version`, `-l/--length`, `-R/--raw`.

Subtle flag-level changes:

| Flag | Change |
|---|---|
| `--whitelist`, `--blacklist`, `--whitelist-domain` | Now repeatable (`stringArray`); a single value works exactly as before. Multiple `--whitelist` patterns are OR-ed; multiple `--blacklist` patterns reject on any match. `--whitelist-domain` also accepts comma-separated values. |
| `--subs` | Now matches the target's registrable domain and its subdomains with label boundaries (v1 used the raw hostname as an unanchored regex, so `example.com.attacker.net` matched). |
| `--base` | Disables all discovery extras: JS, CSS, source maps, robots, sitemap, well-known, passive sources, `-r`, `-w`. (v1's `-B` missed sitemap/CSS and still fetched JS via the linkfinder collector.) |
| `--json` | Legacy alias for `--format jsonl`. Cannot be combined with a different `--format` or with `--quiet` (validation error, exit 2). |
| `--quiet` | Emits only verified fetched URLs (`verified: true, type: url`), one per line, deduplicated. Cannot be combined with `--format` (non-text), `--json` or `--raw`. |
| `--raw` | Text format only; cannot be combined with `--quiet`; prints real response bytes (v1 printed URL-`QueryUnescape`d bodies that corrupted `+`/`%xx`). |
| `-u` | Custom User-Agent keeps its original case (v1 lower-cased it). `web`/`mobi` pick one random preset per target. |
| `-m 0` | Still falls back to 10 s (now per attempt). Negative values are rejected. |
| `-t 0`, `-c 0`, `-d -1`, invalid regex, malformed `-H` | Now validation errors with exit code 2 and a clear message. v1 deadlocked (`-t 0`), panicked (bad regex, `-H` without colon), or silently ignored input. |
| `-S missing.txt`, `--burp missing.txt` | Now an error (exit 2) instead of silent empty target list / ignored file. |
| `-o` folder | Still appends per-host files named with `.`→`_`; nested folders are created (`MkdirAll`), permissions are 0644/0755, and files are actually closed on exit (v1 leaked handles). |

New flags (see [CLI.md](CLI.md)): `--format`, `--output-file`, `--deterministic`, `--stats`, `--css`,
`--sourcemaps`, `--well-known`, `--respect-robots`, `--max-requests`, `--max-redirects`,
`--other-source-limit`, `--rate-limit`, `--queue-size`, `--retries`, `--insecure`, `--tls-min`,
`--dns-server`, `--max-body-size`, `--exclude-ext`, `--include-ext`, `--exclude-content-type`,
`--include-content-type`, `--discover-external`, `--crawl-external`.

## 3. Intentional behavior changes

### Security

1. **TLS certificate verification is enabled by default.** v1 hard-coded `InsecureSkipVerify: true`. For
   self-signed labs pass `--insecure` (logs an INFO notice). `--tls-min` defaults to 1.2.
2. **Scope is enforced with parsed hostnames and label boundaries.** Substring/regex bypasses are gone:
   `https://evil.com/?x=example.com`, `http://exampleXcom`, `example.com.attacker.net` are out of scope.
3. **External JavaScript/CSS assets are no longer fetched.** v1's `LinkFinderCollector` cleared URL filters
   and fetched `<script src="https://any-host/...">`. 2026 treats out-of-scope assets as reference-only
   unless `--crawl-external` is passed.
4. **Redirects are scope-checked and tracked manually.** v1's HTTP client followed up to 10 redirects to
   arbitrary external hosts (colly only checked empty `AllowedDomains`), and `--no-redirect` had inverted
   substring logic. 2026 reports every 3xx hop as a verified result with `redirect` and follows it only if
   the resolved target passes `AllowCrawl` and `--max-redirects` is not exhausted. `--no-redirect` disables
   following entirely (3xx still reported).
5. **Credentials/cookies are sent only to crawl targets**, never to passive providers. Custom headers and
   cookies are also present on JS/CSS/redirect/sitemap requests (v1's cloned linkfinder collector silently
   dropped them).
6. **Forms are never submitted automatically**, and form references are reference-only (role `ref`).
7. **VirusTotal API key moved from the URL query string to the `x-apikey` header**; pagination links are
   pinned to the same scheme/host/effective port so the key cannot leak to foreign hosts. Wayback/Common
   Crawl are queried over HTTPS.
8. **Response bodies are capped** (`--max-body-size`, default 10 MiB), gzip sitemap decompression is
   bounded, third-party responses are capped at 64 MiB, regexes use Go RE2 (linear time).

### Crawling semantics

9. **Depth model preserved, clarified.** Seed = 1. Links found on a page add 1 hop. JS/CSS/source-map
   sub-resources inherit page depth, and URLs extracted from JS/CSS/inline script/style inherit depth — so
   `-d 1` fetches the seed, its JS/CSS and JS-discovered endpoints, exactly like v1, while HTML links are
   depth 2 (not fetched at `-d 1`). Robots/sitemap/passive/well-known entries are depth-1 auxiliary seeds.
   Redirects keep depth. Meta refresh / `Refresh` header targets are navigation hops (+1). New: depth is
   reported in every result (`depth` field) and shown in JSON/CSV.
10. **The seed is always fetched.** URL filters (`--whitelist`, `--blacklist`, extensions, depth, robots
    matcher) apply to discovered candidates; the user-supplied seed is requested once even if it would not
    match them. (v1 rejected the seed when `--whitelist` didn't match it.)
11. **All HTTP statuses are emitted for verified responses**, including 404/429/5xx. v1 suppressed 404, 429,
    codes <100 and >=500. Use `--format jsonl | jq 'select(.status != 404)'` or filters if you want the old
    silence. Network/transport failures still produce no result (logged warning for the seed, debug otherwise).
12. **`--robots` parses robots.txt properly.** v1's regex matched every `*llow: ` line anywhere. 2026 parses
    groups, emits `Allow`/`Disallow`/`Sitemap` entries, schedules concrete rules (including Disallow — this
    is a recon tool), percent-encodes `*` (`%2A`) in canonical wildcard reference URLs, and never visits
    wildcard patterns. New `--respect-robots` enables polite matching for token `gospider`.
13. **Sitemaps** resolve the newest names, support sitemap indexes recursively, gzip (`.gz`), relative
    `<loc>` values, respect scope, and are bounded (20 documents / 10,000 entries). Sitemap documents
    themselves are not emitted as crawled URLs.
14. **Passive sources**: Common Crawl uses the latest index via `collinfo.json` (v1 hard-coded
    `CC-MAIN-2019-51`); OTX pagination is bounded and stops on empty pages; default per-provider limit 5,000
    (`--other-source-limit 0` restores unlimited); provider failures are logged at INFO instead of silently
    dropped; VirusTotal uses API v3 (v2 is deprecated); invalid/unsupported provider URLs are skipped.
15. **`--filter-length`** still suppresses the verified result and skips extraction/redirect handling for
    exact body byte lengths (measured after `--max-body-size` truncation).
16. **Content-Type detection** is normalized (media type without parameters), sniffed only when the header
    is absent.
17. **Retries** are new: default 1 retry for transient errors and 429/500/502/503/504 with backoff /
    `Retry-After` (cap 30 s). Use `--retries 0` for v1-like single-attempt behavior.
18. **`-c` is a true worker pool bound** (max concurrent requests per target). Auxiliary sitemap probes may
    run alongside the pool, paced by the same limiter.

### Extraction and findings

19. **HTML extraction** is broader: frames, `srcset`, media/resources, icons, manifests, `Link`/`Refresh`
    headers, meta refresh, `<base href>`, inline `<script>` (JS/JSON/importmap types), inline `<style>` and
    `style` attributes. Static resources and icons are reported as unverified references but never fetched.
    Default page-role extension exclusions still prevent crawling images/media/fonts/CSS as pages.
20. **Forms**: `[form]` references now carry the resolved **action URL**; v1 emitted the page URL (bug).
    Upload forms use the action URL, or the page URL when the form has no action. References are never
    requested.
21. **JavaScript/JSON/XML discovery**: endpoints are emitted as **absolute, normalized references** with
    dual resolution for relative paths (against the asset URL and site origin). Types/methods are explicit
    (`linkfinder` with `js-url`/`js-api`/`js-path`/`js-eventsource`/`js-sourcemap`; new types `graphql`,
    `websocket`, `sourcemap`, `css`). Inline scripts are analyzed. Inline JSON `application/ld+json` and
    template script types are skipped. JS is never executed.
22. **Source maps**: `sourceMappingURL` comments in JS/CSS are reported; in-scope `.map` files are fetched
    and `sources` are emitted as `sourcemap` / `sourcemap-source` references.
23. **Subdomain grep** now validates labels and enforces a `.domain` suffix boundary; lookalike prefixes
    are rejected. Text output still prints the legacy two lines (`http://` and `https://`) per subdomain.
24. **`--other-source` / `-r`** keep v1 semantics: without `-r` passive URLs are crawled silently; with `-r`
    they are also emitted as `other-sources` references. References honor `--discover-external`.

### Output

25. **JSON keeps the six legacy keys** (`input`, `source`, `type`, `output`, `status`, `length`) and adds
    `method`, `verified`, `content_type`, `redirect`, `depth`, `domain`, `timestamp`, `error`. CSV uses the
    same names. See [OUTPUT.md](OUTPUT.md).
26. **Semantic fixes in legacy keys**:
    - `source` for verified URL results is now the referring URL (or the seed URL for the seed) instead of
      the literal string `"body"`.
    - `length` is response body **bytes** (v1 JSON stored a newline count while text `-l` printed bytes).
    - `[href]` references use `"type": "href"` (v1 JSON mislabeled them `"form"`).
    - `robots`, `sitemap`, `other-sources` findings use their own `type` values (v1 JSON used `"type":"url"`
      with `source:"robots"|"sitemap"|"other-sources"`).
    - `--json` output is still one JSON object per line (JSON Lines); new fields are additive.
27. **Text prefixes are preserved** (`[url] - [code-N] - URL`, `[href]`, `[form]`, `[upload-form]`,
    `[javascript]`, `[linkfinder] - [from: SOURCE] - URL`, `[subdomains]`, `[aws-s3]`, `[robots]`,
    `[sitemap]`, `[other-sources]`). New labels: `[css]`, `[graphql]`, `[websocket]`, `[sourcemap]`.
    `[redirect: URL]` is inserted before the URL for 3xx verified results. `[linkfinder]` lines are
    deduplicated per resolved URL (v1 printed raw pattern matches and rebuilt variants separately).
28. **Quiet mode is strictly verified URLs** (deduplicated, one per line). v1 quiet had blank-line bugs from
    linkfinder output and printed `[aws-s3]` prefixed lines.
29. **New sinks**: `--output-file PATH` (single truncated file) and existing `-o FOLDER` (per-host append
    files); JSON/CSV/JSONL are written identically to every sink; JSON array format is streamed.
30. **Logging**: default level WARN on stderr (errors/warnings only); `-v` = INFO, `--debug` = DEBUG. stdout
    is reserved for results. `--version` prints `gospider v2.0.0` (examples moved to `--help`).

## 4. Removed / replaced dependencies

| v1 dependency | 2026 replacement |
|---|---|
| `gocolly/colly/v2` (+ goquery, cascadia, antchfx, chardet, …) | `pkg/crawler` on `net/http` + `golang.org/x/net/html` tokenizer |
| `json-iterator/go` | stdlib `encoding/json` (HTML escaping disabled) |
| `sirupsen/logrus`, `x-cray/logrus-prefixed-formatter` | stdlib `log/slog` text handler |
| `oxffaa/gopher-parse-sitemap` | `pkg/sitemap` (`encoding/xml` + `compress/gzip`) |
| `mitchellh/go-homedir` | `os.UserHomeDir` |
| `spf13/cobra v1.1.3` | `spf13/cobra v1.10.2` + `pflag v1.1.0` (kept) |
| `golang.org/x/net` 2021 snapshot | `golang.org/x/net v0.65.0` (kept) |

## 5. Quick upgrade checklist

1. Replace binary; run `gospider --help` and `gospider --version`.
2. If you relied on self-signed/internal TLS targets, add `--insecure` (or install the CA in the system trust
   store).
3. If you relied on external JS being fetched, pass `--crawl-external` explicitly (and review scope).
4. Update jq/parsers that read `.source == "body"` or expected `type=="url"` for robots/sitemap/other-sources;
   see OUTPUT.md field tables.
5. Update scripts that relied on 404/5xx being hidden or on `--quiet --json` / `--quiet --raw` combos.
6. If you need v1's single-attempt HTTP behavior, add `--retries 0`.
7. Replace upstream Docker build instructions with the repository Dockerfile (multi-stage, non-root).
8. Run a parallel crawl against a known authorized target and diff outputs (`--deterministic` recommended).
