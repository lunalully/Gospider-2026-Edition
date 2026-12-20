# Configuration Reference

This document explains the exact semantics behind every GoSpider 2026 option. For the flag list with
defaults see [CLI.md](CLI.md); for output fields see [OUTPUT.md](OUTPUT.md).

GoSpider is configured entirely through CLI flags (no config file). One environment variable is recognized:

| Variable | Used by | Meaning |
|---|---|---|
| `VT_API_KEY` | `-a/--other-source` | VirusTotal API v3 key. When empty, the VirusTotal provider is omitted (logged at INFO with `-v`). |

---

## 1. Targets and normalization

- A target may be a bare host (`example.com`, `localhost:8080`, `127.0.0.1:8000`, `[::1]:8080`) or a full
  URL with path/query.
- Missing scheme handling: `https://` by default; `http://` for `localhost`, `*.localhost`, `*.local`,
  loopback/private/link-local IPs, and when the port is `:80` (`:443` selects `https://`).
- Only `http` and `https` targets are accepted. Invalid targets produce a usage error (exit code 2).
- Targets are normalized with the same rules as discovered URLs (lower-case scheme/host, default port
  removal, dot-segment resolution, fragment removal, path escaping normalization) and deduplicated while
  preserving order.
- IPv4, IPv6, `localhost` and single-label hosts are fully supported (original GoSpider v1 exited on them
  because `publicsuffix.EffectiveTLDPlusOne` fails for IPs).
- `-S/--sites` files and stdin accept one target per line, skip blank lines and lines starting with `#`, and
  tolerate a UTF-8 BOM. Stdin is read only when it is not a character device (pipe/file redirection).

---

## 2. Scope enforcement

Scope decisions use parsed hostnames and **label-boundary suffix matching**, never substring or unescaped
regular expressions. For a target seed:

| Concept | Value |
|---|---|
| Target host | `url.Hostname()` of the seed (lower-case, no port) |
| Registrable domain | `publicsuffix.EffectiveTLDPlusOne(host)`; for IPs, `localhost` and single-label hosts, the host itself |
| In crawl scope | host == target host **or** (`--subs` and host is the registrable domain or a subdomain of it) **or** host matches an entry in `--whitelist-domain` (exact or subdomain) |

Consequences:

- `example.com.attacker.net`, `evil-example.com`, `notexample.com` and `https://evil.com/?x=example.com` are
  **never** treated as in-scope (all of these bypassed v1's regex-based scope).
- `--subs` on `www.example.co.uk` scopes `example.co.uk` and all of its subdomains — not `evil-example.co.uk`.
- `--whitelist-domain other.org` adds `other.org` and `*.other.org` to the crawl scope; it does not change
  the target host used for `--subs`, passive provider queries, or the `domain` field.
- Scheme support for references: `http`, `https`, `ws`, `wss`. Only `http`/`https` URLs are ever requested.
- WebSocket references are always reference-only (never requested).

### External links: discovery vs crawling

| Option | Default | Effect |
|---|---|---|
| `--discover-external` | `true` | Out-of-scope URLs found in pages, JS, CSS, headers, etc. are emitted as **unverified references**. No request is ever made for them. `--discover-external=false` hides them entirely |
| `--crawl-external` | `false` | Explicitly allows scheduling out-of-scope `http(s)` hosts for crawling. This expands the authorized scope and logs an INFO notice |

When both are set: `--crawl-external=true --discover-external=false` crawls external candidates (producing
verified results) while suppressing unverified external references.

### Scope guarantees

The following paths/channels are all scope-checked before any request is made:

1. HTML/JS/CSS/header/source-map references (scheduler `considerRef` → `AllowCrawl`).
2. HTTP redirect `Location` targets (manual redirect handling; external redirects are reported in the
   `redirect` field but not followed unless `--crawl-external`).
3. JavaScript and CSS assets referenced by in-scope pages (v1 fetched external JS with no scope check).
4. Sitemap child documents and sitemap URL entries (fetched only if `AllowCrawl` passes).
5. `robots.txt` rules and `Sitemap:` directives.
6. `--well-known` probes (always on target origin).
7. Passive provider URLs (scheduled only when in scope; `-r` emits references when `--discover-external`).
8. The seed is the single exception: it is always fetched because the user explicitly provided it.

---

## 3. Crawl depth model

Depths are **1-based** (`seed = 1`), matching GoSpider v1:

| Event | Child depth |
|---|---|
| Navigation/reference found on an HTML page (links, areas, iframes, frames, meta refresh, forms, external resources) | `parent.depth + 1` |
| JS / CSS / source-map sub-resources linked from a page (`<script src>`, `<link rel=stylesheet>`, etc.) | `parent.depth` (inherit) |
| Anything extracted from JS, CSS, inline `<script>`/`<style>`, `style` attributes, or source maps | inherits the depth of the page/asset that contained it |
| HTTP redirect target | `parent.depth` |
| `robots.txt` entries, sitemap URL entries, passive-source URLs, `--well-known` probes | `1` (auxiliary seeds) |

`--depth 1` therefore fetches the seed page, its JS/CSS assets and endpoints extracted from them, plus
robots/sitemap/passive/well-known auxiliary seeds — the same practical behavior as GoSpider v1 — but does
**not** follow HTML navigation links (`depth 2`). `--depth 2` follows one navigation hop. `--depth 0` means
unlimited navigation depth (JS asset chains are always bounded by deduplication and `--max-requests`).

`--max-requests N` caps accepted crawl tasks per target (including the seed). References are still emitted.
Auxiliary fetches (robots.txt, sitemap documents) are not crawl tasks and do not consume the budget.

---

## 4. URL roles and feature gating

Each candidate carries a role that controls feature gating, default extension filtering, and depth:

| Role | Source | Crawled when | Default excluded extensions apply? |
|---|---|---|---|
| `page` | links, iframes, meta refresh, JS/API endpoints, robots/sitemap/passive/well-known seeds | always (subject to scope/filter/depth) | **Yes** |
| `js` | `<script src>`, `link rel=modulepreload`, preload `as=script`, JS-extracted `*.js` | `--js=true` | No |
| `css` | `link rel=stylesheet`, preload `as=style`, CSS `@import` | `--css=true` | No |
| `sourcemap` | `sourceMappingURL` comments, JS-extracted `*.map` | `--js=true` and `--sourcemaps=true` | No |
| `ref` | images/media/fonts/icons/forms/websockets/sitemap index entries/sourcemap sources/sourcemap comments under disabled features | **never** | n/a |

Default page-role excluded extensions (still reported as references, never fetched as pages):
`png apng bmp gif ico cur jpg jpeg jfif pjp pjpeg svg tif tiff webp xbm 3gp aac flac mpg mpeg mp3 mp4 m4a m4v
m4p oga ogg ogv mov wav webm eot woff woff2 ttf otf css`.

When a feature is disabled, references of that kind are still emitted (e.g. `[javascript] - URL` with
`--js=false`) but the asset is not fetched or analyzed. Inline `<script>`/`<style>` extraction is skipped
when `--js`/`--css` is off.

`--base` disables: `--js`, `--css`, `--sourcemaps`, `--robots`, `--respect-robots`, `--sitemap`,
`--well-known`, `--other-source`, `--include-other-source`, `--include-subs`. HTML link/form/resource
discovery and body grep (subdomains, AWS S3) stay active.

---

## 5. URL filtering pipeline

For every candidate URL (references and crawl candidates separately):

1. **Scheme check** — references: `http`, `https`, `ws`, `wss`; crawling: `http`, `https` only.
2. **Whitelist / blacklist regex** — matched against the canonical full URL string. `--whitelist` patterns
   are OR-ed (at least one must match); `--blacklist` patterns are OR-ed (any match rejects). Blacklist
   wins over whitelist. Both apply to references and crawling. The seed bypasses them.
3. **Extension filters** — extension = lower-cased `path.Ext(url.Path)` without the dot (query strings do
   not count). `--exclude-ext` applies to references and all crawl roles. `--include-ext` (if non-empty)
   requires URLs with an extension to use one of the listed extensions; **extensionless URLs are always
   allowed** so API routes keep working.
4. **Custom matchers** — programmatic only (`Filter.AddMatcher`), all must return true.
5. **Scope** — references require in-scope host or `--discover-external`; crawling requires in-scope host or
   `--crawl-external`.
6. **Depth** — `--depth` limit applies to crawling only; references beyond the depth limit are still emitted
   with their computed depth.
7. **Robots matcher** — when `--respect-robots` is enabled, paths disallowed for `gospider` are not crawled.
8. **Default excluded extensions** — page role only.

`--filter-length L1,L2,...` is a *response* filter applied after fetching: responses whose processed body
length (after `--max-body-size` truncation) matches a listed byte count produce no verified result and no
extraction/redirect handling (legacy v1 behavior). References from other pages are unaffected.

`--exclude-content-type` / `--include-content-type` are also *response* filters. Values are lower-cased
Content-Type prefixes matched against the normalized media type (`text/html; charset=utf-8` → `text/html`).
Include is checked first (if non-empty, at least one must match); exclude wins afterwards. Special values
`*` or `*/*` match everything. Filtered responses produce no verified result, body extraction,
subdomain/S3 findings or redirect following. HTTP redirects (3xx with `Location`) are handled before these
response filters and are therefore still reported (and optionally followed).

---

## 6. HTTP behaviour

### Transport and pooling

A single `*http.Transport` is shared by all targets (created once by the CLI), with a per-target
`http.Client` (own cookie jar, manual redirects). Defaults: `MaxIdleConns=256`, `MaxIdleConnsPerHost=64`,
`IdleConnTimeout=90s`, `TLSHandshakeTimeout=10s`, dial timeout `10s`, TCP keep-alive `30s`,
`ExpectContinueTimeout=1s`, HTTP/2 attempted (`ForceAttemptHTTP2=true`), keep-alives enabled, transparent gzip
decompression when Go sets `Accept-Encoding` itself.

> If you set `Accept-Encoding` manually via `-H`, Go will not decompress the response; body parsing then
> sees compressed bytes. Leave `Accept-Encoding` unset unless you want raw compressed data.
> `--burp` imports strip `Accept-Encoding` automatically.

### TLS

- Certificate verification is **enabled by default**. `--insecure` explicitly sets
  `InsecureSkipVerify=true` and logs an INFO notice.
- `--tls-min` accepts `1.0`, `1.1`, `1.2` (default) or `1.3`.
- SNI is derived from the URL hostname; HTTP/2 is negotiated via ALPN when available.

### Proxy and DNS

- `--proxy` supports `http://`, `https://`, `socks5://`, `socks5h://`; credentials may be embedded in the
  URL (`http://user:pass@host:port`). SOCKS5 hostnames are resolved by the proxy.
- `--dns-server` creates a Go resolver that dials the given server for all DNS lookups made by the crawl
  transport. Accepts `host`, `host:port`, `[ipv6]:port`, with an optional `udp://`/`tcp://` prefix (default
  port 53). Invalid addresses fail validation.

### Headers, cookies, Burp import, User-Agent

- Precedence (lowest → highest): defaults → `--burp` → explicit `--user-agent` → `--header` → `--cookie`.
- Defaults if absent: `Accept: */*`, User-Agent from `-u`.
- `-u web` (default) picks one random desktop preset per target; `mobi` (or `mobile`) picks a random mobile
  preset; any other string is used verbatim with original casing (v1 lower-cased custom UAs).
- `-H "Name: value"` may be repeated; later entries for the same name override earlier ones. Header names and
  values are validated (no control characters). `-H "Host: vhost"` sets `req.Host` for virtual-host testing.
- `--burp FILE` parses a raw HTTP request (`http.ReadRequest`, CRLF or LF) and imports its headers including
  `Cookie`. Stripped: `Host`, `Content-Length`, `Transfer-Encoding`, `Connection`, `Proxy-Connection`,
  `Keep-Alive`, `TE`, `Trailer`, `Upgrade`, `Accept-Encoding`, `If-None-Match`, `If-Modified-Since`,
  `If-Match`, `If-Unmodified-Since`, `If-Range`, `Range`. Only the headers/cookies are used; the request
  method/path/body in the file are ignored (GoSpider only issues GET requests).
- Server-set cookies (`Set-Cookie`) are persisted in the per-target cookie jar and sent on subsequent
  requests, including JS/CSS assets and redirect targets.
- Credential headers/cookies are only ever sent to crawl targets. Passive providers use a separate clean
  client with a random web User-Agent, `Accept: */*`, and no target headers or cookies (same proxy/TLS/DNS
  settings).

### Timeouts, retries, redirects, body limits

- **Timeout**: each attempt gets its own context timeout (`--timeout`, default 10 s; `0` → 10 s) covering
  connect, TLS, headers and body read. Total time with retries can exceed it.
- **Retries**: `--retries` (default 1; `0` disables) retries transport errors/timeouts and HTTP
  `429`, `500`, `502`, `503`, `504`. Backoff is `min(200ms × 2^(retry-1), 2s)`; if the response carries
  `Retry-After` (delay-seconds or HTTP date), that value is used, capped at 30 s. `404` and other 4xx are not
  retried. The final response (even a 503) is recorded normally. Each attempt re-checks context cancellation
  and the rate limiter.
- **Redirects**: handled manually (Go client never follows automatically). A `301/302/303/307/308` with a
  resolvable `Location` produces a verified result with `status`, `redirect` and the requested URL as
  `output`; the target is scheduled at the same depth and with the same role, method `redirect`, source =
  previous URL, as long as `--max-redirects` is not exhausted and scope/filters allow. Relative `Location`
  values are resolved and normalized; non-http(s) schemes are ignored (left in `redirect` only if valid
  http(s)). Loops terminate via URL deduplication. `--no-redirect` is equivalent to `--max-redirects 0`.
- **Body size**: at most `--max-body-size` bytes (default 10 MiB) are read; larger bodies are truncated
  silently (`length` reflects bytes read). `0` disables the cap (unbounded memory risk).
- **Content-Type**: normalized media type from the header (parameters stripped); if the header is absent the
  type is sniffed from the body (`http.DetectContentType`).

---

## 7. Pacing and concurrency

| Option | Semantics |
|---|---|
| `-t/--threads` | Number of targets crawled concurrently. Each target gets its own crawler, Filter, cookie jar and limiter; all share one transport. |
| `-c/--concurrent` | Fixed worker-pool size per target = maximum simultaneous in-flight requests for that target. |
| `-k/--delay` | Minimum spacing between request **starts** per target (first request starts immediately; every limiter slot is reserved atomically before the request). Applies to retries and auxiliary target fetches (robots, sitemap). |
| `-K/--random-delay` | Adds a random duration in `[0, N]` to each request's spacing. |
| `--rate-limit` | Maximum request starts per second per target. Effective spacing is `max(delay + random, 1/rate)`. |
| `--queue-size` | Capacity of the task channel and outcome channel (per worker ×2) and the ready-queue watermark where backpressure kicks in. |
| `--max-requests` | Per-target crawl task cap including seed (see §3). |

Auxiliary requests: `robots.txt` is fetched synchronously before the seed when `--robots` or
`--respect-robots` is active (so rules are known before scheduling). Sitemap discovery, passive providers
and inline probing run as auxiliary jobs concurrently with the crawl, also respecting the limiter, timeout
and retries for target-side fetches. The configured concurrency is the crawl worker pool size; a sitemap
probe may briefly run in parallel with crawl workers.

---

## 8. Discovery features in detail

### robots.txt (`--robots`, `--respect-robots`)

- Fetched from `scheme://host/robots.txt` (origin-based, never string-concatenated with a path).
- Parsed per RFC 9309 style: comments, BOM, case-insensitive directives, groups with consecutive
  `User-agent` lines, `Allow`/`Disallow`, global `Sitemap`, unknown directives ignored (including
  `Crawl-delay`, which is not auto-applied).
- Every `Allow`/`Disallow` entry across all groups is emitted once (deduplicated by allow+path) as a
  `robots` result with method `robots-allow` or `robots-disallow`, source = robots.txt URL, depth 1.
  Concrete rules (no `*` or `$`) have role `page`, so they are emitted as references **and** scheduled for
  crawling at depth 1. Wildcard/anchored rules are reference-only (`*` is percent-encoded as `%2A` in the
  canonical URL). `Sitemap:` directives are emitted with method `robots-sitemap` (reference-only) and fed to
  sitemap discovery when `--sitemap` is enabled.
- `--respect-robots` compiles rules for product token `gospider`: groups naming a matching token override
  `*` groups; the longest matching pattern wins and `Allow` wins ties; `*` wildcards and a trailing `$`
  anchor are supported; matching uses the URL's escaped path. Disallowed candidates are not crawled (the
  reference is still reported). The seed is always fetched.
- 404/errors/parse failures are logged at DEBUG and ignored.

### Sitemaps (`--sitemap`)

Probe list (14): `/sitemap.xml`, `/sitemap_news.xml`, `/sitemap_index.xml`, `/sitemap-index.xml`,
`/sitemapindex.xml`, `/sitemap-news.xml`, `/post-sitemap.xml`, `/page-sitemap.xml`, `/portfolio-sitemap.xml`,
`/home_slider-sitemap.xml`, `/category-sitemap.xml`, `/author-sitemap.xml`, `/sitemap.xml.gz`,
`/sitemap_index.xml.gz` — plus any `Sitemap:` directives from robots.txt.

- `<urlset>` entries are emitted as `sitemap` references (method `sitemap`, source = sitemap document URL,
  depth 1, role `page`) and scheduled like v1's direct `Visit`.
- `<sitemapindex>` children are emitted as `sitemap` references (method `sitemap-index`, reference-only) and
  fetched recursively when allowed by the filter/scope.
- Gzip-compressed sitemaps (`.gz` bytes, regardless of `Content-Encoding`) are decompressed with a size limit
  (`--max-body-size`, or 64 MiB if unlimited) to prevent gzip bombs.
- Bounded: at most 20 successfully parsed sitemap documents and 10,000 URL entries per target.
- Every sitemap document fetch goes through `AllowCrawl` scope/filter checks (external sitemap URLs are
  reported as references but never fetched unless `--crawl-external`).
- Sitemap documents themselves are fetched internally and are not emitted as verified crawl results.

### Well-known probes (`--well-known`)

Probes 10 endpoints at depth 1 (verified results, method `well-known`): `/.well-known/security.txt`,
`/.well-known/change-password`, `/.well-known/openid-configuration`, `/.well-known/assetlinks.json`,
`/.well-known/apple-app-site-association`, `/.well-known/webfinger`, `/.well-known/nodeinfo`,
`/.well-known/host-meta`, `/.well-known/mta-sts.txt`, `/.well-known/gpc.json`. Nonexistent endpoints yield
verified 404 results; use `--format jsonl`/CSV and filter on `status`.

### HTML extraction

Single-pass tokenizer (`golang.org/x/net/html`), no DOM allocation, tolerant of malformed/truncated markup.
The first `<base href>` sets the document base URL for all relative references.

| Element / attribute | Type | Method | Role |
|---|---|---|---|
| `a[href]`, `area[href]` | `href` | `a-href`, `area-href` | page |
| `iframe[src]`, `frame[src]` | `href` | `iframe-src`, `frame-src` | page |
| `meta[http-equiv=refresh][content]` | `href` | `meta-refresh` | page |
| `link[rel~=stylesheet][href]` | `href` | `link-stylesheet` | css |
| `link[rel~=modulepreload][href]` | `javascript` | `link-modulepreload` | js |
| `link[rel~=preload][href]` | `href` | `link-preload` | js/css/page/ref by `as` (`script`/`worker`→js, `style`→css, `document`→page, else ref) |
| `link[rel~=prefetch]`, `rel~=amphtml` | `href` | `link-href` | page |
| `link[rel~=icon/shortcut/apple-touch-icon/mask-icon]` | `href` | `link-icon` | ref |
| `link[rel~=manifest]` | `href` | `link-manifest` | ref |
| `link[rel~=canonical]` | `href` | `link-canonical` | ref |
| `link[rel~=alternate]` | `href` | `link-alternate` | ref |
| `link[rel~=preconnect/dns-prefetch]` | `href` | `link-preconnect` | ref |
| other `link[href]` | `href` | `link-href` | ref |
| `script[src]` | `javascript` | `script-src` | js |
| `img[src]`, `img[srcset]` | `href` | `img-src`, `img-srcset` | ref |
| `source[src]`, `source[srcset]` | `href` | `source-src`, `source-srcset` | ref |
| `video[src]`, `video[poster]` | `href` | `video-src`, `video-poster` | ref |
| `audio[src]`, `track[src]`, `embed[src]`, `object[data]` | `href` | `audio-src`, `track-src`, `embed-src`, `object-data` | ref |
| `input[type=image][src]` | `href` | `input-src` | ref |
| `form[action]` | `form` | `form-action` | ref |
| `input[type=file]` inside a form | `upload-form` | `form-upload` | ref |
| `input[type=file]` outside a form | `upload-form` | `file-input` (output = page URL) | ref |

- **Forms are never submitted.** Form action references use the resolved action URL (or the page URL for a
  file-upload form without an action); v1 reported the page URL instead of the action.
- `srcset` parsing skips `data:` candidates and descriptors (`1x`, `640w`).
- Values like `#fragment`, `javascript:`, `mailto:`, `tel:`, `data:`, `blob:`, empty strings and malformed
  URLs are ignored. Tabs/newlines inside URLs are stripped.
- Inline `<script>` without `src`: analyzed when `--js` is enabled. Script types treated as JavaScript: empty,
  `module`, `text/javascript`, `application/javascript`, `application/x-javascript`, `text/ecmascript`,
  `application/ecmascript`, `text/jsx`, `text/babel`, `application/jsx`. JSON-like script types
  `application/json`, `text/json`, `importmap`, `speculationrules` are string-scanned for URLs.
  `application/ld+json`, `text/template` and other non-JS types are ignored.
- Inline CSS: `<style>` blocks and every `style` attribute are passed to the CSS extractor when `--css` is on.
- Duplicate `(type, method, URL)` references in one document are reduced to the first occurrence, preserving
  document order (attribute references first, then inline JS, then inline CSS).

### JavaScript / JSON / XML extraction (`--js`)

Static string analysis only — **JavaScript is never executed** and there is no browser automation.

- Scans double-quoted, single-quoted and backtick literals in document order. Unescapes `\uXXXX`, `\xXX`,
  `\/`, `\n`, etc. Template literals are truncated at `${` so their static prefix is analyzed
  (`/api/users/${id}` → `/api/users/`).
- Absolute URLs (`http://`, `https://`, `ws://`, `wss://`), protocol-relative URLs (`//host/...`),
  root-relative paths (`/api/v1/users`), relative paths (`api/v2/items`, `./config.json`, `../up/x.php`) and
  bare filenames with known extensions (`login.php`, `config.json`, `app.js`).
- **Dual resolution for relative values**: each relative value produces candidates resolved against the
  source document URL (directory-relative) and against the site origin (root-relative), both filtered by
  scope.
- Classification:
  - target type `graphql`, method `js-graphql`: path segment `graphql`/`graphiql` (absolute, root-relative,
    relative, or bare words `graphql`/`graphiql`).
  - type `websocket`, method `js-websocket`: `ws://`/`wss://` literals and `new WebSocket("...")` arguments.
    Relative WebSocket arguments are resolved against the page and converted `http→ws`, `https→wss`.
  - type `linkfinder`, method `js-eventsource`: `new EventSource("...")`.
  - type `linkfinder`, method `js-url` (absolute/protocol-relative), `js-api` (path contains an API segment:
    `api`, `rest`, `service(s)`, `vN`, `rpc`, `ajax`, `oauth2`, `actuator`, `swagger`, `openapi`), or
    `js-path` (other paths).
  - type `sourcemap`, method `js-sourcemap`: `//# sourceMappingURL=...` and `/*# sourceMappingURL=... */`
    comments (skipped when `--sourcemaps` is off; `data:` URLs skipped).
- Roles for JS-extracted URLs follow their extension: `.js/.mjs/.cjs` → js, `.css` → css, `.map` → sourcemap,
  otherwise page. All JS/JSON/XML-extracted references inherit depth from their containing page.
- Noise reduction: literals longer than 2048 bytes, unsupported schemes
  (`data:`, `javascript:`, `mailto:`, `tel:`, `blob:`, `about:`, `file:`, `ftp:`, `chrome:`, …), MIME types
  (`text/html`, `application/json`, …), fragments, whitespace-containing strings, all-uppercase relative
  tokens (`GET/POST`), and very short relative tokens are skipped.
- JSON and XML bodies (including JSON API responses) are scanned with the same string extractor when `--js`
  is enabled.

### CSS extraction (`--css`)

- `@import url(...)`, `@import "..."`, `@import '...'` → type `css`, method `css-import`, role `css`.
- `url(...)` (quoted or unquoted) → type `css`, method `css-url`, role `ref`.
- Skips `data:`, `blob:`, `#fragment`, `javascript:`, `about:`, `var(...)`, values containing `(){}` / `$` /
  backslash / whitespace, and `none`.
- `/*# sourceMappingURL=... */` → type `sourcemap`, method `css-sourcemap`, role `sourcemap` when source maps
  are enabled.
- Relative URLs resolve against the stylesheet URL (or the document base URL for inline CSS). `@import`
  URLs are not duplicated as `css-url`.

### Source maps (`--sourcemaps` with `--js`)

In-scope `.map` files (or JSON responses whose URL ends in `.map`) are parsed as version 3 source maps:
`sources` (with `sourceRoot` prepended when present) are emitted as type `sourcemap`, method
`sourcemap-source`, role `ref`. Bundler schemes are cleaned: `webpack:///./src/App.js` →
`https://host/src/App.js`; `webpack://app/./src/x.js` drops the authority segment; `~` loader prefixes are
stripped; `https://...` sources are kept. At most 5,000 sources per map. Source map files are fetched at
the page depth (inherited) and limited by `--max-body-size`.

### HTTP header extraction

Runs for every response body kind (universal extractor):

- `Link` header entries `<url>; rel=...; as=...` → type `href`, method `link-header`. Roles:
  `rel=stylesheet` → css; `rel=modulepreload` → js; `rel=preload` `as=script|worker` → js, `as=style` → css,
  `as=document` → page, else ref; `rel=prefetch|next|prerender` → page; everything else → ref.
- `Refresh` header (`0; url=/next`) → type `href`, method `refresh-header`, role page (navigation depth).

### Body grep

Run on HTML, JS, JSON/XML, CSS, source map and `text/*` responses (not binary responses):

- **Subdomains**: dotted hostname tokens matched with label validation and a strict `.domain` suffix check;
  the apex/target domain itself, lookalikes (`evil-example.com`), and joined labels are rejected. Emitted as
  type `subdomain`, method `grep-subdomain`, output = bare lower-case hostname, domain = the hostname,
  source = response URL, depth = response depth. Findings are never crawled automatically.
- **AWS S3**: virtual-hosted (`bucket.s3.amazonaws.com`, `bucket.s3.us-east-1.amazonaws.com`,
  `bucket.s3-us-west-2.amazonaws.com`, `bucket.s3.dualstack...`, `bucket.s3-website-eu-west-1...`,
  `bucket.s3-website.eu-west-1...`, optional `:port`), path-style (`s3[.region].amazonaws.com/bucket/key`),
  and `s3://bucket` references, lower-cased, rejected when followed by hostname characters (so
  `bucket.s3.amazonaws.com.evil.com` does not match). Type `aws`, method `grep-aws-s3`. Both finding kinds are
  globally deduplicated per target.

---

## 9. Passive providers (`-a/--other-source`)

| Provider | Method | Endpoint / behaviour |
|---|---|---|
| Wayback Machine | `wayback` | `https://web.archive.org/cdx/search/cdx?url=[*.]domain/*&output=json&collapse=urlkey&fl=original,timestamp[&limit=N]`; header row and empty bodies handled; limit passed to API and enforced client-side |
| Common Crawl | `commoncrawl` | Resolves the newest index ID from `https://index.commoncrawl.org/collinfo.json` (lexicographically greatest ID, e.g. `CC-MAIN-2025-30`) instead of v1's hard-coded `CC-MAIN-2019-51`; streams NDJSON from `<index>-index?url=...&output=json&fl=url,timestamp`; `404` = no captures |
| AlienVault OTX | `otx` | `https://otx.alienvault.com/api/v1/indicators/hostname/<escaped>/url_list?limit=50&page=N`; paginates `has_next`, stops on `has_next=false`, empty page, 200 pages max, or limit |
| VirusTotal v3 | `virustotal` | `https://www.virustotal.com/api/v3/domains/<domain>/urls?limit=40`; API key in `x-apikey` header (never in the URL); pagination follows `links.next` only when scheme, hostname and effective port match the base URL; `id` base64 fallback; 100 pages max. Omitted entirely when `VT_API_KEY` is empty |

- **Query domain**: seed hostname normally; with `-w/--include-subs` the registrable domain is queried with the
  provider wildcard (`*.domain/*`).
- **Limit**: `--other-source-limit` per provider (default 5,000; `0` = unlimited).
- **Client isolation**: providers use a dedicated client (`passiveStack`) with the same proxy/TLS/DNS settings
  but a clean random web User-Agent and **no target headers or cookies**; timeout is
  `max(--timeout, 30 s)` per request; each response body is capped at 64 MiB.
- **Results**: provider URLs are merged in provider registration order then provider order, deduplicated;
  each URL keeps its provider attribution as `method`. Without `-r` they are crawled silently (v1 behavior);
  with `-r` they are additionally emitted as `other-sources` references (source `other-sources`, depth 1).
  Provider failures are non-fatal, logged at INFO, and never counted as crawl errors. Invalid/unsupported
  URLs are skipped at DEBUG.
- Auxiliary passive jobs count toward crawl completion: GoSpider waits for them (or context cancellation)
  before exiting, so slow providers can extend runtime; use `--other-source-limit` and `--timeout` to bound it.
