# Security Policy

## Supported versions

| Version | Supported |
|---|---|
| 2.x (GoSpider 2026) | ✅ |
| 1.x (original GoSpider) | ❌ — please migrate ([docs/MIGRATION.md](docs/MIGRATION.md)) |

## Reporting a vulnerability

Please **do not** open a public issue for security problems. Report privately via
[GitHub Security Advisories](https://github.com/lunalully/gospider-2026/security/advisories/new) with:

- affected version/commit and platform,
- a minimal reproduction (local mock server or fixture, not a live third-party target),
- impact and any suggested fix.

You can expect an initial acknowledgement within a few business days. Please allow time for a fix and
release before public disclosure. Do not test against systems you do not own or lack written authorization
to test.

## Authorized use

GoSpider is an offensive security reconnaissance tool intended for **authorized** security assessments,
bug bounty programs within their published scope, CTFs, labs, and systems you own. You are responsible for
ensuring you have permission to test every target (including subdomains and external hosts) and for
complying with applicable law and program rules. The maintainers accept no liability for misuse.

## Security design guarantees

GoSpider 2026 was rewritten with safe defaults and explicit scope controls:

| Area | Guarantee |
|---|---|
| TLS | Certificate verification is **on by default** with a minimum of TLS 1.2. Skipping verification requires explicit `--insecure` and logs an INFO notice. |
| Crawl scope | Host scope uses parsed hostnames with label-boundary suffix matching (never substring/regex). External hosts are never requested unless the user explicitly passes `--subs`, `--whitelist-domain`, or `--crawl-external`. |
| External references | Out-of-scope links are reported as unverified references only (`--discover-external`, default on); `--discover-external=false` hides them. Verified vs unverified results are distinct (`verified` boolean, `type` values, text prefixes). |
| JavaScript assets | External JS/CSS is never fetched unless explicitly allowed (`--crawl-external`); fixes the v1 linkfinder scope bypass. |
| Redirects | Handled manually; every hop is reported; targets are scope/filter-checked before following; chains are bounded by `--max-redirects` and URL deduplication. |
| Credentials | Custom headers, cookies and Burp auth apply only to the crawl stack. Passive providers use a separate clean client (no target headers/cookies). Server-set cookies persist per target in an isolated jar. |
| Burp import | Only headers and cookies are imported; hop-by-hop/framing, `Accept-Encoding`, conditional validators and `Range` headers are stripped. Only GET requests are ever issued. |
| Forms | Form and upload-form actions are reference-only and never submitted automatically. No POST/PUT/DELETE requests are implemented. |
| JavaScript execution | Static string analysis only. No JS engine, no headless browser, no DOM rendering. |
| Passive providers | HTTPS defaults; Common Crawl uses the current index; VirusTotal v3 key is sent in `x-apikey` (never a URL query); pagination links are followed only when scheme, hostname and effective port match the base URL; response bodies capped at 64 MiB; pagination bounded. |
| Resource bounds | Worker pools, bounded queues, `--max-requests`, `--max-body-size` (default 10 MiB), sitemap gzip bomb limit, sitemap document/entry caps, source map source cap, context-aware timeouts, retries with backoff/`Retry-After` cap, rate limiting. |
| Input validation | Header names/values validated against `httpguts`; regex flags compiled with errors; URLs validated/canonicalized; control characters rejected; malformed HTML/JS/CSS never panics (`recover` around extraction and task processing). |
| Injection | No shell/template evaluation of target content; CSV output uses `encoding/csv`; JSON uses `encoding/json`; logs go to stderr only. |
| Secrets in logs | GoSpider does not log header/cookie values. Note that `VT_API_KEY` is read from the environment and may be visible to processes with access to your environment. |

## Operational security notes

- Output files (JSON/CSV/raw) and `-o` folders may contain credentials, internal URLs, source code references
  (source maps) or sensitive findings; protect them accordingly (default file mode 0644).
- `--insecure` and `--crawl-external` deliberately weaken guarantees; use only when authorized and necessary.
- Use a dedicated, low-privilege host/container for untrusted targets. The provided Docker image runs as
  non-root UID 10001 with no shell dependencies beyond Alpine + CA certificates.
- Keep dependencies patched; Dependabot is configured for Go modules and GitHub Actions and CI runs on every
  change.
- Rate limiting, delays and `--respect-robots` are available to keep testing polite and within program rules.
- GoSpider does not verify the safety of targets you provide; do not point it at third-party systems without
  authorization.
