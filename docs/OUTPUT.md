# Output Formats & Schema

GoSpider 2026 emits findings to **stdout** (logs always go to **stderr**). Results may additionally be
tee'd to per-target files under `-o/--output FOLDER` and/or to one shared `--output-file PATH`.

## 1. Formats

| Format | Flag | Shape | Streaming? | Notes |
|---|---|---|---|---|
| Text | default, or `--format text` | One legacy-style line per finding | yes | Human/grep friendly; see §2 |
| Quiet | `-q/--quiet` (text only) | One verified URL per line | yes | Only results with `verified: true` and `type: url`; deduplicated automatically |
| JSON array | `--format json` | `[\n{...},\n{...}\n]` | yes | Each object compact on its own line; empty output is `[]`; always valid after Close |
| JSON Lines | `--format jsonl` or legacy `--json` | One object per line | yes | Best for pipelines and large crawls |
| CSV | `--format csv` | Header row + one record per result | yes | Header is emitted even with zero results; RFC 4180 quoting via `encoding/csv` |

`--json` is a legacy alias for `--format jsonl` (v1 already printed one JSON object per line). `--quiet`
cannot be combined with `--json`, a non-text `--format`, or `--raw`; `--raw` is text-only.

Each destination (stdout, `--output-file`, every `-o` host file) owns an independent formatter instance, so
JSON arrays are individually valid and CSV files each start with a header.

### Deterministic output (`--deterministic`)

By default results are written as soon as they are discovered, so order depends on network timing. With
`--deterministic`, results are buffered in memory and sorted on close by:

`input`, `output`, `type`, `method`, `source`, `depth`, `status`, `redirect`, `content_type`, `length`,
`timestamp`.

Sorting makes the result order reproducible across runs with identical findings. `timestamp` values still
record real discovery time (the final tiebreaker), so byte-identical files are expected only when
timestamps match; strip the field when diffing (`jq 'del(.timestamp)'`). Deterministic mode trades memory
for ordering — avoid it on very large crawls if RAM is constrained.

---

## 2. Text format (legacy compatible)

Verified HTTP responses (`type: url`):

```
[url] - [code-200] - https://example.com/admin
[url] - [code-200] - [len_1234] - https://example.com/admin          # with -l/--length
[url] - [code-301] - [redirect: https://example.com/new] - https://example.com/old
[url] - [code-302] - [len_5] - [redirect: https://example.com/new] - https://example.com/old
```

Reference and finding lines (all **unverified**; never include a status code):

| Type | Text line | Notes |
|---|---|---|
| `href` | `[href] - URL` | Links, resources, Link header, meta refresh |
| `form` | `[form] - URL` | Resolved form action URL |
| `upload-form` | `[upload-form] - URL` | Resolved form action URL (or page URL if no action) |
| `javascript` | `[javascript] - URL` | `<script src>` etc. |
| `css` | `[css] - URL` | URL extracted from CSS `url()` / `@import` |
| `linkfinder` | `[linkfinder] - [from: SOURCE] - URL` | `SOURCE` is the JS/inline document URL |
| `graphql` | `[graphql] - URL` | GraphQL endpoint reference |
| `websocket` | `[websocket] - wss://...` | WebSocket endpoint reference |
| `sourcemap` | `[sourcemap] - URL` | Source map reference or embedded source |
| `subdomain` | `[subdomains] - http://HOST` and `[subdomains] - https://HOST` (two lines) | Legacy two-line rendering |
| `aws` | `[aws-s3] - VALUE` | S3 bucket reference |
| `robots` | `[robots] - URL` | Allow/Disallow/Sitemap entry |
| `sitemap` | `[sitemap] - URL` | Sitemap URL / index entry |
| `other-sources` | `[other-sources] - URL` | Passive provider reference (`-r`) |

`--raw` appends a raw response block after verified responses (real decoded body bytes, not URL-unescaped):

```
[Raw] - 
<!doctype html>...
```

`--quiet` prints **only** verified responses (bare output URL per line), deduplicated. Unverified
references are intentionally excluded so downstream scanners receive confirmed live URLs.

---

## 3. Result schema (JSON / JSON Lines / CSV)

The same `result.Result` struct feeds JSON, JSONL and CSV. Field order in JSON/CSV:

| Field | Type | Present | Meaning |
|---|---|---|---|
| `input` | string | always | Normalized seed/target URL the finding belongs to (legacy key) |
| `source` | string | always | Where the finding came from: seed URL for the seed, referring URL for redirects and crawled references, document/asset URL where a reference was found, sitemap document URL for sitemap entries, robots.txt URL for robots entries, `other-sources` for passive references (legacy key; v1 used the literal `"body"` for verified results) |
| `type` | string | always | Finding kind — see §4 (legacy key) |
| `output` | string | always | Discovered URL or value (legacy key; this is the "discovered URL" field) |
| `status` | int | always | HTTP status code for verified results, `0` otherwise (legacy key) |
| `length` | int | always | Response body **bytes** read (capped by `--max-body-size`) for verified results, `0` otherwise (legacy key; v1 JSON counted newlines instead) |
| `method` | string | always | Precise discovery method — see §4 |
| `verified` | bool | always | `true` only for results backed by an actual HTTP response (`type: url`) |
| `content_type` | string | omitted when empty | Normalized MIME type of the verified response (`text/html`, `application/json`, …) |
| `redirect` | string | omitted when empty | Normalized absolute `Location` target for 3xx verified results |
| `depth` | int | always | Crawl depth (seed = 1; see [CONFIGURATION.md](CONFIGURATION.md) §3) |
| `domain` | string | always | Associated domain: registrable domain of the URL host (IP/localhost as-is) for URL findings; the subdomain itself for `subdomain`; bucket host's domain for `aws` |
| `timestamp` | string | always | RFC3339 UTC time the result was created |
| `error` | string | omitted when empty | Reserved for error notes (currently unused) |

CSV columns are exactly the same names in the same order (14 columns):
`input,source,type,output,status,length,method,verified,content_type,redirect,depth,domain,timestamp,error`.

Example JSON Lines objects:

```json
{"input":"https://target.example/","source":"https://target.example/","type":"url","output":"https://target.example/","status":200,"length":1043,"method":"seed","verified":true,"content_type":"text/html","depth":1,"domain":"target.example","timestamp":"2026-12-20T19:00:00Z"}
{"input":"https://target.example/","source":"https://target.example/static/app.js","type":"linkfinder","output":"https://target.example/api/v1/users","status":0,"length":0,"method":"js-api","verified":false,"depth":1,"domain":"target.example","timestamp":"2026-12-20T19:00:00Z"}
{"input":"https://target.example/","source":"https://target.example/","type":"href","output":"https://target.example/next","status":0,"length":0,"method":"a-href","verified":false,"depth":2,"domain":"target.example","timestamp":"2026-12-20T19:00:00Z"}
{"input":"https://target.example/","source":"https://target.example/","type":"url","output":"https://target.example/next","status":301,"length":0,"method":"a-href","verified":true,"content_type":"text/html","redirect":"https://target.example/en/next","depth":2,"domain":"target.example","timestamp":"2026-12-20T19:00:00Z"}
```

Raw response bodies are **never** serialized into JSON/CSV/JSONL (`RawBody` has `json:"-"`).

---

## 4. Types and methods

### Types

| Type | Verified? | Description |
|---|---|---|
| `url` | yes | Verified HTTP response (every fetched page, asset, endpoint, redirect hop, probe, passive seed, sitemap URL) |
| `href` | no | Reference discovered in an HTML attribute or `Link`/`Refresh` header |
| `form` | no | Form action URL |
| `upload-form` | no | File-upload form action (or page URL) |
| `javascript` | no | JavaScript asset reference |
| `css` | no | URL extracted from CSS (`url()`, `@import`) |
| `linkfinder` | no | URL/path/endpoint extracted from JS, JSON, XML, or inline scripts |
| `graphql` | no | GraphQL endpoint reference |
| `websocket` | no | `ws://`/`wss://` endpoint reference (never requested) |
| `sourcemap` | no | Source map reference or embedded source path |
| `subdomain` | no | Subdomain found in a response body |
| `aws` | no | AWS S3 reference found in a response body |
| `robots` | no | Entry from robots.txt (`Allow`, `Disallow`, `Sitemap`) |
| `sitemap` | no | URL entry or nested index from a sitemap document |
| `other-sources` | no | URL from a passive provider (only emitted with `-r`) |

### Methods

| Category | Method values |
|---|---|
| Engine seeds | `seed`, `redirect`, `well-known` |
| Robots / sitemap | `robots-allow`, `robots-disallow`, `robots-sitemap`, `sitemap`, `sitemap-index` |
| Passive providers | `wayback`, `commoncrawl`, `otx`, `virustotal` |
| HTML attributes | `a-href`, `area-href`, `link-href`, `link-stylesheet`, `link-icon`, `link-manifest`, `link-canonical`, `link-alternate`, `link-preload`, `link-modulepreload`, `link-preconnect`, `script-src`, `iframe-src`, `frame-src`, `img-src`, `img-srcset`, `source-src`, `source-srcset`, `video-src`, `video-poster`, `audio-src`, `track-src`, `embed-src`, `object-data`, `input-src`, `form-action`, `form-upload`, `file-input`, `meta-refresh` |
| HTTP headers | `link-header`, `refresh-header` |
| JavaScript / JSON / XML | `js-url` (absolute/protocol-relative), `js-api` (API-segment path), `js-path` (other path), `js-graphql`, `js-websocket`, `js-eventsource`, `js-sourcemap`, `sourcemap-source` |
| CSS | `css-url`, `css-import`, `css-sourcemap` |
| Body grep | `grep-subdomain`, `grep-aws-s3` |

For verified `url` results, `method` is the method that caused the URL to be scheduled (e.g. the seed's
`method` is `seed`; a page reached through a link has `method: a-href`; a JS endpoint has `method: js-api`; a
redirect hop has `method: redirect`).

---

## 5. Files and sinks

### Legacy `-o/--output FOLDER`

- The folder (and missing parents) is created with mode `0755`.
- Each target gets a file named after the **seed hostname** with `.` and `:` replaced by `_`
  (`sub.example.com` → `sub_example_com`, `127.0.0.1` → `127_0_0_1`, `[::1]` → `__1`). No extension is
  added, matching v1.
- Files are opened in **append** mode (`0644`), so repeated runs add to the same host file. Multiple targets
  sharing a hostname share one file.
- Content uses the selected format (text, JSON array, JSONL, CSV), identical to what stdout receives at the
  time each result is written. Every stream has its own formatter state.
- Files are flushed and closed on normal completion, cancellation, and after errors.

### `--output-file PATH`

- A single shared file for all targets, created/truncated at startup (`0644`), written in addition to stdout.
- `-` means stdout (no extra file).
- Can be combined with `-o` and with stdout; each destination receives the same result sequence.

### Errors and pipes

- If writing to stdout fails (e.g. broken pipe), the crawl is canceled and remaining results are drained and
  discarded; GoSpider closes files cleanly.
- Output write failures to files are reported as runtime errors (exit code 1).

---

## 6. Integration recipes

- **httpx / nuclei**: `gospider -q --base` (verified URLs only) or
  `gospider --format jsonl | jq -r 'select(.verified) | .output'` (adds metadata filtering).
- **katana-style consumers**: `--json` (JSONL) with `type`, `source`, `method`, `depth`.
- **Spreadsheet / csvkit**: `--format csv`, then `csvcut -c output,status,content_type,method`.
- **Diffing**: `--deterministic --format jsonl` and remove `timestamp` before comparing.
- **Only reachable endpoints**: `jq 'select(.verified)'`; **excluding status noise**:
  `jq 'select(.verified and .status != 404)'`.
