# Troubleshooting

Useful first steps for any issue:

```bash
gospider --version
gospider -s https://target.example/ -B -q --debug --stats     # verbose logs + counters on stderr
gospider -s https://target.example/ -B --jsonl --debug 2>debug.log >/dev/null   # isolate logs
```

Logs always go to **stderr**; results go to **stdout**. Default log level is WARN (`-v` = INFO, `--debug` =
DEBUG). Exit codes: `0` success, `1` runtime error, `2` usage/validation error, `130` interrupted.

---

## Target / connectivity

**"request failed" warning and no results for the seed**
- DNS failure: check the hostname resolves; remember bare targets default to `https://` (except localhost /
  private IPs / `.local`, which default to `http://`). Use `http://` explicitly if needed.
- TLS failure: certificate verification is on by default. For self-signed lab servers use `--insecure`
  (explicit, logs INFO) or install the CA. Legacy servers may need `--tls-min 1.0` or `1.1`.
- Connection refused: check host/port and whether a proxy is required (`-p`).
- With `--retries 1` a failing host is attempted twice (log shows the final error; `--stats` shows
  `requests=2 errors=1 retries=1`). Use `--retries 0` to fail fast.

**Targets without scheme / IP / localhost fail in old scripts**
- GoSpider 2026 supports bare hosts, IPv4, IPv6 (`[::1]:8080`), `localhost` and single-label hosts. The
  original v1 exited on IPs/localhost because eTLD+1 lookup fails there.

**Custom DNS / split-horizon**
- `--dns-server 10.0.0.53` (or `host:5353`, `[::1]:53`) makes the crawl transport use Go's resolver pointed at
  that server. Validation errors (bad port) are reported at startup.

**Proxy**
- Supported schemes: `http://`, `https://`, `socks5://`, `socks5h://` (userinfo supported). SOCKS5 hostnames
  are resolved proxy-side.
- Invalid schemes (`ftp://`) or malformed URLs are usage errors (exit 2).
- The proxy is used for target traffic **and** passive provider queries (passive stack shares proxy/TLS/DNS
  settings).

**Why are no external redirects followed?**
- By design. 3xx results include the resolved `redirect` URL; the target is only requested if it passes
  scope (`--subs`, `--whitelist-domain`) or you pass `--crawl-external`. `--max-redirects 0` / `--no-redirect`
  disables following entirely.

---

## Scope and discovery

**"Why wasn't https://other.example/page fetched even though it appeared in output?"**
- Out-of-scope URLs are emitted as **unverified references** only (default `--discover-external=true`).
  Crawling another host requires explicit opt-in: `--crawl-external` (any host), `--subs` (target's
  registrable domain and subdomains), or `--whitelist-domain other.example` (that domain + subdomains).
- `--discover-external=false` hides external references altogether.

**"Why is my whitelist blocking the seed?"**
- It doesn't. The seed is always fetched once; `--whitelist`/`--blacklist`/extension/depth filters apply to
  discovered URLs.

**Depth confusion**
- Seed is depth `1`. HTML links/references are `depth+1`. JS/CSS/source-map assets and anything extracted
  from JS/CSS/inline script/style inherit the page depth. Redirects keep depth. Robots/sitemap/passive/
  well-known entries are depth-1 seeds.
- `-d 1` = seed only for navigation, but still fetches its JS/CSS assets and endpoints extracted from them
  (v1 behavior). Use `-d 2` to follow one navigation hop, `-d 0` for unlimited.
- `--max-requests N` caps crawl tasks (including seed); references are still printed. Reduce N if a crawl is
  unbounded.

**`--base` disabled something I wanted**
- `-B` disables JS, CSS, source maps, robots, sitemap, well-known, passive sources, `-r`, `-w`. Use
  granular flags instead (`--robots=false --sitemap=false --other-source` off by default, etc.).

**robots.txt is not being obeyed**
- `--robots` only *discovers* entries (including Disallow paths) — it does not enforce them. Pass
  `--respect-robots` to avoid crawling paths disallowed for product token `gospider`. The seed itself is
  still fetched. `Crawl-delay` is parsed-but-ignored; use `-k`/`--rate-limit`.

**Sitemap probing is slow or noisy**
- 14 probe paths are tried per target plus robots Sitemap directives, internally and without emitting
  verified results for the documents. At strict `--rate-limit`/`-k` settings this can take time. Disable with
  `--sitemap=false` (default).
- Sitemap documents on external hosts are never fetched unless `--crawl-external`.

**Well-known probes produce 404 results**
- `--well-known` probes 10 endpoints and emits verified results including 404s. Filter with
  `--format jsonl | jq 'select(.status != 404)'` or omit the flag.

**JavaScript endpoints not discovered**
- Ensure `--js` is on (default true) and the JS is reachable in scope (external scripts are reference-only).
- Inline scripts are analyzed only for JS-ish types and JSON types (`application/json`, `importmap`,
  `speculationrules`); `application/ld+json` and template types are intentionally skipped.
- JS extraction is static (no execution). Dynamically constructed URLs (string concatenation, runtime
  routing) cannot be resolved; template literals use the static prefix before `${`.
- Large bodies may be truncated by `--max-body-size`; raise it if needed. Source maps require `--sourcemaps`.
- Non-UTF-16/UTF-8 script encodings are not decoded (bodies are treated as bytes/UTF-8).

**Forms are not being submitted / why is `[form]` URL different from v1?**
- Forms are reference-only by design (only GET requests are ever issued). The reported URL is the resolved
  form action (v1 reported the page URL).

---

## HTTP / WAF / rate limiting

**403/429/503 responses or WAF blocks**
- Slow down: `-k 1 --rate-limit 5`, lower `-c`, add `-K` jitter. Default `--retries 1` retries 429 and 5xx
  honoring `Retry-After` (capped at 30 s); use `--retries 0` to avoid retry traffic on sensitive targets.
- Provide realistic headers/cookies or a Burp request: `--burp req.txt`, `-H`, `--cookie`, `-u web|mobi`.
- 429/503 final responses are still emitted with their status (v1 hid them).

**Custom `-H "Accept-Encoding: gzip"` breaks extraction**
- When you set `Accept-Encoding` manually, Go does not transparently decompress; leave it unset (transparent
  gzip is automatic). Burp imports strip `Accept-Encoding`, conditional validators and hop-by-hop headers.

**Host header / virtual host testing**
- `-H "Host: vhost.internal"` is mapped to `req.Host` (Go ignores `Header["Host"]` otherwise). Cookies set
  by the server are stored per URL host in the per-target jar.

**A request hangs**
- `--timeout` is per attempt (default 10 s) covering dial/TLS/headers/body read. `--timeout 0` falls back to
  10 s. Persistent hangs usually indicate a proxy or DNS problem; test with `--debug`.

**Response body truncated / missing links**
- `--max-body-size` defaults to 10 MiB. Truncated responses report `length` equal to the cap. Set `0` for
  unlimited (memory risk) or a larger value.

---

## Passive sources (`-a`)

- `VT_API_KEY` unset → VirusTotal is omitted with an INFO log (`-v`). Other providers still run.
- Provider queries are slow or fail: failures are logged at INFO (`-v`), never counted as crawl errors, and
  other providers still contribute. Tune `--other-source-limit`, `--timeout` (passive client uses
  `max(timeout, 30s)` per request).
- GoSpider waits for auxiliary passive/sitemap jobs to finish before exiting; use `--other-source-limit` to
  bound runtime.
- Without `-r`, passive URLs are crawled silently (verified results appear); with `-r` they are also emitted
  as `other-sources` references. Use `-w` to query with the subdomain wildcard (`*.registrable-domain`).
- Passive URLs outside scope are not crawled. Add `--subs`/`--whitelist-domain` to widen scope explicitly.

---

## Output

**`-q/--quiet` prints nothing or errors with `--json`**
- Quiet prints only **verified** fetched URLs, one per line, deduplicated. It cannot be combined with
  `--json`, non-text `--format`, or `--raw` (exit 2).
- To get all discovered references in a pipeline: `--format jsonl | jq -r '.output'` or `--json`.

**Output order changes between runs**
- Results stream as discovered. Use `--deterministic` to buffer and sort (strip `timestamp` when diffing:
  `jq 'del(.timestamp)'`). Deterministic mode uses memory proportional to result count.

**Files**
- `-o FOLDER` creates missing parents, appends to per-host files (`sub.example.com` → `sub_example_com`),
  and closes them on completion or Ctrl-C. Re-running appends — delete the folder if you want a clean run.
- `--output-file PATH` truncates at startup; `-` means stdout.
- Running as Docker user 10001 needs a writable mounted directory.

**Broken pipe (`| head`)**
- GoSpider treats a closed stdout pipe as success (exit 0), cancels remaining work and drains cleanly. If
  the shell reports 141 (SIGPIPE) for very early termination, that is the OS default for stdout writes.

**Empty output for an unreachable target**
- Exit code is still 0; look at stderr (`WARN request failed ...`) and `--stats` (`errors=1`). Use
  `--format jsonl`/`--stats` to distinguish "no findings" from "could not connect".

---

## Building, testing, Docker

- Build requires Go 1.26+ (`go.mod`). `make build` produces a static binary; `make test`, `make race`,
  `make bench`.
- `gofmt` check: `make fmt-check` (CI fails on unformatted files).
- gzip/go module cache issues in restricted sandboxes: set `TMPDIR`, `GOCACHE`, `GOMODCACHE` to writable
  locations on a filesystem with free space.
- Docker: multi-stage build from local source; runtime is Alpine with CA certificates, non-root user
  `gospider` (UID 10001). Results go to stdout; mount a volume for `-o`.
- If CI fails only on a specific Go version, check `go.mod` (`go 1.26.0`) and `golang.org/x/net` version
  requirements.
