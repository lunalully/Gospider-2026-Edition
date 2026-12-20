# CLI Reference

```
gospider [flags] [targets...]
```

GoSpider reads targets from any combination of:

1. `-s/--site URL` (single target),
2. `-S/--sites FILE` (one target per line; blank lines and `#` comments ignored; UTF-8 BOM allowed),
3. positional arguments,
4. **stdin** when piped (one target per line; automatically skipped when stdin is a terminal).

Targets may omit the scheme: GoSpider uses `https://` by default, `http://` for `localhost`, `.local`,
loopback/private/link-local IPs, and when the explicit port is `80` (`:443` selects `https://`).
Targets are normalized and deduplicated. Results are written to **stdout**, logs and `--stats` to **stderr**.

## Exit codes

| Code | Meaning |
|---:|---|
| `0` | Success (crawl finished, `--help`, `--version`, or output pipe closed early) |
| `1` | Runtime error (e.g. cannot open output file/folder) |
| `2` | Usage or validation error (invalid flag/target/regex/config combination) |
| `130` | Interrupted by SIGINT/SIGTERM — partial results were flushed and files closed |

A second SIGINT restores default signal handling and terminates immediately. A target that cannot be
reached is a successful run with a warning and an incremented `errors` counter.

---

## Options

### Target Configuration

| Flag | Default | Description |
|---|---|---|
| `-s, --site string` | — | Site to crawl |
| `-S, --sites string` | — | File containing sites to crawl (one per line, `#` comments allowed) |

### Crawling Behavior

| Flag | Default | Description |
|---|---|---|
| `-d, --depth int` | `1` | Maximum crawl depth. Seed = 1, each link found on a page adds 1 hop; `0` = unlimited. JS/CSS/source-map assets and URLs extracted from JS/CSS/inline script/style inherit the page depth. Redirects keep depth. |
| `-B, --base` | `false` | Disable all discovery extras (JS, CSS, source maps, robots, sitemap, well-known, passive sources) and only crawl HTML |
| `--sitemap` | `false` | Probe common sitemap paths plus robots.txt `Sitemap:` directives (sitemap indexes and `.gz` supported) |
| `--robots` | `true` | Fetch `robots.txt` and report `Allow`/`Disallow`/`Sitemap` entries; concrete paths become depth-1 crawl seeds |
| `--respect-robots` | `false` | Do not crawl paths disallowed for product token `gospider` (longest-match, Allow wins). References are still reported. The seed itself is always fetched |
| `--subs` | `false` | Include subdomains of the target's registrable domain in crawl scope (label-boundary matching) |
| `--well-known` | `false` | Probe 10 common `/.well-known/` endpoints (depth 1, verified results) |
| `-a, --other-source` | `false` | Query passive sources: Wayback CDX, Common Crawl latest index, AlienVault OTX, VirusTotal v3 (when `VT_API_KEY` is set) |
| `-w, --include-subs` | `false` | Query passive providers with subdomain wildcard (`*.registrable-domain/*`) |
| `-r, --include-other-source` | `false` | Also emit passive-source URLs as unverified `other-sources` references |
| `--other-source-limit int` | `5000` | Maximum URLs per passive provider (`0` = unlimited) |
| `--no-redirect` | `false` | Do not follow HTTP redirects; 3xx responses are still reported with `redirect` |
| `--max-redirects int` | `10` | Maximum redirects followed per chain |
| `--max-requests int` | `0` | Hard cap on accepted crawl tasks per target, including the seed (`0` = unlimited) |

### Concurrency

| Flag | Default | Description |
|---|---|---|
| `-t, --threads int` | `1` | Number of targets crawled in parallel |
| `-c, --concurrent int` | `5` | Worker pool size: maximum concurrent requests per target |
| `-k, --delay int` | `0` | Delay in seconds between request starts per target |
| `-K, --random-delay int` | `0` | Extra random delay (`0..N` seconds) added to `--delay` per request |
| `--rate-limit float` | `0` | Maximum request starts per second per target (`0` = unlimited); takes the stricter of delay and rate |
| `--queue-size int` | `256` | Bounded scheduler ready-queue watermark and task-channel capacity |

### HTTP Configuration

| Flag | Default | Description |
|---|---|---|
| `-p, --proxy string` | — | Proxy URL: `http://`, `https://`, `socks5://`, `socks5h://` (URL userinfo supported) |
| `-u, --user-agent string` | `"web"` | `web` = random desktop preset, `mobi` = random mobile preset, anything else = literal UA (case preserved) |
| `-m, --timeout int` | `10` | Timeout per request attempt in seconds (`0` falls back to `10`); covers connect, headers and body read |
| `--retries int` | `1` | Retries for transport errors/timeouts, HTTP 429/500/502/503/504 with exponential backoff (200 ms base, 2 s cap) or `Retry-After` (capped at 30 s) |
| `--insecure` | `false` | Disable TLS certificate verification (verification is enabled by default) |
| `--tls-min string` | `"1.2"` | Minimum TLS version: `1.0`, `1.1`, `1.2`, `1.3` |
| `--dns-server string` | — | Custom DNS resolver (`host` or `host:port`, port 53 default; optional `udp://`/`tcp://` prefix) |
| `--max-body-size int` | `10485760` | Maximum response body bytes read/processed (10 MiB; `0` = unlimited — not recommended) |

### Authentication

| Flag | Default | Description |
|---|---|---|
| `--cookie string` | — | `Cookie` header value (e.g. `session=abc; theme=dark`); overrides Burp cookie |
| `-H, --header stringArray` | — | Request header `Name: value`; repeatable, later values override earlier ones; `Host: vhost` is honored as `req.Host` |
| `--burp string` | — | Raw Burp Suite request file; imports headers and `Cookie` header |

Precedence (lowest → highest): defaults → `--burp` → explicit `--user-agent` → `--header` → `--cookie`.
Hop-by-hop/framing headers, `Accept-Encoding`, conditional validators (`If-None-Match`, `If-Modified-Since`, …)
and `Range` are stripped from imported Burp requests so transparent gzip and normal crawling work.

### Filtering

| Flag | Default | Description |
|---|---|---|
| `--blacklist stringArray` | — | Exclude URLs matching any regex (repeatable; applied to references and crawls) |
| `--whitelist stringArray` | — | Only allow URLs matching at least one regex (repeatable; applied to references and crawls; the seed is always fetched) |
| `--whitelist-domain stringArray` | — | Additional domains allowed for crawling, including their subdomains (repeatable, comma list accepted) |
| `--exclude-ext strings` | — | Comma-separated extensions excluded from output and crawling (e.g. `pdf,zip`) |
| `--include-ext strings` | — | Only allow URLs with these extensions; extensionless URLs are always allowed |
| `--exclude-content-type strings` | — | Drop responses whose normalized Content-Type starts with any prefix (e.g. `image/,video/`); body extraction is skipped too |
| `--include-content-type strings` | — | Only process responses matching one of these Content-Type prefixes |
| `--discover-external` | `true` | Emit out-of-scope URLs as unverified references (never requests them) |
| `--crawl-external` | `false` | Explicitly allow crawling out-of-scope hosts (expands scope; emits an info log with `-v`) |
| `-L, --filter-length string` | — | Suppress responses whose body length in bytes equals any listed value (`6871,24432`); verified result and extraction are skipped |

### JavaScript Discovery

| Flag | Default | Description |
|---|---|---|
| `--js` | `true` | Fetch JavaScript/JSON/XML assets and extract URLs, API endpoints, GraphQL, WebSocket, EventSource and source-map references (including inline scripts) |
| `--css` | `true` | Fetch stylesheets and extract `url()` / `@import` references (including inline `<style>` blocks and `style` attributes) |
| `--sourcemaps` | `true` | Detect source map comments (`//# sourceMappingURL=`, `/*# ... */`) and fetch in-scope `.map` files to extract embedded `sources` (requires `--js`) |

### Output

| Flag | Default | Description |
|---|---|---|
| `-o, --output string` | — | Output folder: one append-mode file per target host named with `.`/`:` replaced by `_` (no extension) |
| `--output-file string` | — | Write all results to a single shared file, created/truncated (`-` means stdout) |
| `--format string` | `"text"` | Output format: `text`, `json` (array), `jsonl` (one object per line), `csv` |
| `--json` | `false` | Legacy alias for `--format jsonl`; cannot be combined with a different `--format` or with `--quiet` |
| `-q, --quiet` | `false` | Only print verified fetched URLs, one per line (text mode only; cannot be combined with `--json`, `--format`, or `--raw`) |
| `-l, --length` | `false` | Include `[len_N]` response body bytes in text output (JSON/CSV always include `length`) |
| `-R, --raw` | `false` | Append raw response bodies to text output (text mode only; cannot be combined with `--quiet`) |
| `--deterministic` | `false` | Buffer results and sort them before writing for reproducible output order |

### Debugging

| Flag | Default | Description |
|---|---|---|
| `--debug` | `false` | Debug logging on stderr (implies verbose; level `DEBUG`) |
| `-v, --verbose` | `false` | Info logging on stderr (level `INFO`); default level is `WARN` |
| `--stats` | `false` | Print per-target crawl counters to stderr at the end (`requests`, `tasks`, `results`, `errors`, `retries`, `bytes`, `duration`, `rps`) |
| `--version` | `false` | Print `gospider v2.0.0` (with commit/date when built with ldflags) and exit |
| `-h, --help` | — | Show grouped help and examples |

---

## Common workflows (authorized targets only)

### 1. Engagement setup & reconnaissance

```bash
# One authorized root domain, conservative rate, subdomains in scope
gospider -s https://target.example/ --subs -c 5 -k 1 --rate-limit 5 -d 3 \
         --format jsonl --stats -o out/
```

### 2. Subdomain → URL → scanner pipeline

```bash
# stdin targets; quiet prints verified URLs only; logs stay on stderr
subfinder -d target.example -silent \
  | gospider -q --base -d 2 -c 10 -t 4 \
  | sort -u > urls.txt

httpx -l urls.txt -silent -status-code -title
nuclei -l urls.txt -silent
```

### 3. JavaScript / SPA reconnaissance

```bash
# Static analysis only: never executes JavaScript
gospider -s https://app.target.example/ --js --css --sourcemaps -d 2 -c 8 \
         --format jsonl --deterministic -o out/

# GraphQL, WebSocket and API references
gospider -s https://app.target.example/ --js -d 2 --json 2>/dev/null \
  | jq -r 'select(.type=="graphql" or .type=="websocket" or .method=="js-api") | .output' \
  | sort -u
```

### 4. Authenticated testing with Burp

```bash
# Export a raw request (including Cookie/Authorization) from Burp Suite
gospider -s https://app.target.example/ --burp req.txt --subs -d 3 -c 5 \
         --format jsonl -o out/
```

### 5. Scope-strict bug bounty workflow

```bash
# Only api.target.example paths; report external links but never request them
gospider -s https://api.target.example/ --whitelist-domain cdn.target.example \
         --blacklist '/(logout|signout)' --exclude-ext pdf,zip -d 2 -o out/
```

### 6. Historical URLs from passive sources

```bash
VT_API_KEY=... gospider -s target.example/ -a -w -r -d 2 --other-source-limit 2000 \
         --format jsonl > historical.jsonl
jq -r 'select(.type=="other-sources") | .output' historical.jsonl | sort -u
```

### 7. Deterministic diffs between runs

```bash
gospider -s https://target.example/ -B -d 2 --format jsonl --deterministic > run1.jsonl
# ... later ...
gospider -s https://target.example/ -B -d 2 --format jsonl --deterministic > run2.jsonl
diff <(jq -S 'del(.timestamp)' run1.jsonl) <(jq -S 'del(.timestamp)' run2.jsonl)
```

### 8. Local lab / self-signed TLS / proxy

```bash
gospider -s https://127.0.0.1:8443/ --insecure --proxy http://127.0.0.1:8080 -B -q -d 3 -c 10
```

### 9. jq / CSV recipes

```bash
# Verified endpoints with status, newest crawl metadata included
gospider -s https://target.example/ --json | jq -r 'select(.verified) | "\(.status)\t\(.content_type)\t\(.output)"'

# JSON array to CSV without jq (native CSV output)
gospider -s https://target.example/ --format csv > results.csv

# Count findings per type
gospider -s https://target.example/ --format jsonl | jq -s 'group_by(.type) | map({type: .[0].type, n: length})'

# Only 2xx/3xx verified URLs
gospider -s https://target.example/ --format jsonl | jq -r 'select(.verified and .status >= 200 and .status < 400) | .output'
```

For every option's exact semantics see [CONFIGURATION.md](CONFIGURATION.md); for output fields and
format details see [OUTPUT.md](OUTPUT.md).
