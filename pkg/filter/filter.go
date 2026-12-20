// Package filter implements GoSpider's scope enforcement and URL filtering.
//
// Scope rules are based on parsed hostnames with label-boundary matching, never
// on substring or unescaped regular expressions. Crawling outside the target
// scope requires an explicit configuration switch (IncludeSubdomains,
// WhitelistDomains or CrawlExternal).
package filter

import (
	"fmt"
	"mime"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

// Role describes how a candidate URL relates to the crawl. It controls default
// extension filtering, feature gating and depth inheritance.
type Role uint8

const (
	// RolePage is a navigational resource (HTML page, API endpoint, download).
	RolePage Role = iota
	// RoleJS is a JavaScript asset fetched for endpoint extraction.
	RoleJS
	// RoleCSS is a stylesheet fetched for url()/@import extraction.
	RoleCSS
	// RoleSourceMap is a source map fetched for embedded source extraction.
	RoleSourceMap
	// RoleRef is reference-only: emitted if discovered, never requested.
	RoleRef
)

// String returns a human-readable role name.
func (r Role) String() string {
	switch r {
	case RolePage:
		return "page"
	case RoleJS:
		return "js"
	case RoleCSS:
		return "css"
	case RoleSourceMap:
		return "sourcemap"
	case RoleRef:
		return "ref"
	default:
		return "unknown"
	}
}

// DefaultExcludedExtensions lists static asset extensions that are never
// crawled as pages by default (they are still reported as references).
// CSS is excluded from page crawling but CSS assets are fetched with RoleCSS.
var DefaultExcludedExtensions = []string{
	"png", "apng", "bmp", "gif", "ico", "cur", "jpg", "jpeg", "jfif", "pjp", "pjpeg",
	"svg", "tif", "tiff", "webp", "xbm", "3gp", "aac", "flac", "mpg", "mpeg", "mp3",
	"mp4", "m4a", "m4v", "m4p", "oga", "ogg", "ogv", "mov", "wav", "webm",
	"eot", "woff", "woff2", "ttf", "otf", "css",
}

// Matcher is a custom URL predicate. All registered matchers must accept a URL
// for it to pass the filter. Matchers run for references and crawl candidates
// after scheme validation, so they can implement custom allow/deny policies.
type Matcher func(u *url.URL) bool

// Config configures a Filter for a single target.
type Config struct {
	// Target scope.
	RootHost          string // seed hostname (lower-case, no port)
	RootDomain        string // registrable domain for --subs (lower-case)
	IncludeSubdomains bool   // --subs
	WhitelistDomains  []string

	// Pattern filters.
	IncludePatterns []*regexp.Regexp // --whitelist (URL must match at least one)
	ExcludePatterns []*regexp.Regexp // --blacklist (URL must match none)

	// Extension filters.
	IncludeExtensions         []string // --include-ext: if set, URLs with an extension must use one of these
	ExcludeExtensions         []string // --exclude-ext: user excludes, applied to every role
	DefaultExcludedExtensions []string // applied to RolePage only (nil => built-in list, empty non-nil => none)

	// Content-Type filters (prefix match on normalized MIME type).
	ExcludeContentTypes []string // --exclude-content-type
	IncludeContentTypes []string // --include-content-type

	// External handling.
	DiscoverExternal bool // record out-of-scope references (never requests them)
	CrawlExternal    bool // explicitly allow requesting out-of-scope hosts

	// Depth limit: 0 means unlimited. Seed depth is 1.
	MaxDepth int
}

// Filter is an immutable, concurrency-safe URL filter compiled from Config.
type Filter struct {
	rootHost          string
	rootDomain        string
	includeSubdomains bool
	whitelistDomains  []string
	include           []*regexp.Regexp
	exclude           []*regexp.Regexp
	includeExt        map[string]struct{}
	excludeExt        map[string]struct{}
	defaultExcludeExt map[string]struct{}
	excludeCT         []string
	includeCT         []string
	discoverExternal  bool
	crawlExternal     bool
	maxDepth          int
	matchers          []Matcher
}

// New compiles cfg into a Filter.
func New(cfg Config) (*Filter, error) {
	rootHost := strings.ToLower(strings.TrimSpace(cfg.RootHost))
	if rootHost == "" {
		return nil, fmt.Errorf("filter: root host is required")
	}
	rootDomain := strings.ToLower(strings.TrimSpace(cfg.RootDomain))
	if rootDomain == "" {
		rootDomain = urlutil.RegistrableDomain(rootHost)
	}
	if cfg.MaxDepth < 0 {
		return nil, fmt.Errorf("filter: max depth must be >= 0")
	}

	f := &Filter{
		rootHost:          rootHost,
		rootDomain:        rootDomain,
		includeSubdomains: cfg.IncludeSubdomains,
		include:           append([]*regexp.Regexp(nil), cfg.IncludePatterns...),
		exclude:           append([]*regexp.Regexp(nil), cfg.ExcludePatterns...),
		includeExt:        extSet(cfg.IncludeExtensions),
		excludeExt:        extSet(cfg.ExcludeExtensions),
		defaultExcludeExt: map[string]struct{}{},
		discoverExternal:  cfg.DiscoverExternal,
		crawlExternal:     cfg.CrawlExternal,
		maxDepth:          cfg.MaxDepth,
	}
	defaults := cfg.DefaultExcludedExtensions
	if defaults == nil {
		defaults = DefaultExcludedExtensions
	}
	for _, e := range defaults {
		if n := normalizeExt(e); n != "" {
			f.defaultExcludeExt[n] = struct{}{}
		}
	}
	for _, d := range cfg.WhitelistDomains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" {
			continue
		}
		f.whitelistDomains = append(f.whitelistDomains, strings.TrimSuffix(d, "."))
	}
	for _, ct := range cfg.ExcludeContentTypes {
		if ct = normalizeContentTypePattern(ct); ct != "" {
			f.excludeCT = append(f.excludeCT, ct)
		}
	}
	for _, ct := range cfg.IncludeContentTypes {
		if ct = normalizeContentTypePattern(ct); ct != "" {
			f.includeCT = append(f.includeCT, ct)
		}
	}
	return f, nil
}

// AddMatcher registers a custom matcher. It must be called before the Filter is
// shared between goroutines.
func (f *Filter) AddMatcher(m Matcher) {
	if m != nil {
		f.matchers = append(f.matchers, m)
	}
}

// InCrawlScope reports whether host is inside the authorized crawl scope.
func (f *Filter) InCrawlScope(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return false
	}
	if host == f.rootHost {
		return true
	}
	if f.includeSubdomains && urlutil.HostMatchesDomain(host, f.rootDomain) {
		return true
	}
	for _, d := range f.whitelistDomains {
		if urlutil.HostMatchesDomain(host, d) {
			return true
		}
	}
	return false
}

// TargetDomain returns the registrable domain of the target.
func (f *Filter) TargetDomain() string { return f.rootDomain }

// TargetHost returns the seed hostname.
func (f *Filter) TargetHost() string { return f.rootHost }

// AllowReference reports whether a discovered URL may be emitted as an
// unverified reference. Out-of-scope URLs are dropped unless DiscoverExternal
// is enabled. Default static-asset extensions do not hide references.
func (f *Filter) AllowReference(u *url.URL) bool {
	if u == nil || !isSupportedScheme(u.Scheme) {
		return false
	}
	if !f.patternsAllow(u) {
		return false
	}
	if !f.extensionsAllow(u, false) {
		return false
	}
	if !f.matchersAllow(u) {
		return false
	}
	if f.InCrawlScope(u.Hostname()) {
		return true
	}
	return f.discoverExternal
}

// AllowCrawl reports whether a candidate may be requested. External hosts
// require CrawlExternal; depth limits apply; default static-asset exclusions
// apply to page roles; only http/https URLs are crawlable.
func (f *Filter) AllowCrawl(u *url.URL, depth int, role Role) bool {
	if u == nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if role == RoleRef {
		return false
	}
	if f.maxDepth > 0 && depth > f.maxDepth {
		return false
	}
	host := u.Hostname()
	if !f.InCrawlScope(host) && !f.crawlExternal {
		return false
	}
	if !f.patternsAllow(u) {
		return false
	}
	if !f.extensionsAllow(u, true) {
		return false
	}
	if role == RolePage {
		if ext := urlExt(u); ext != "" {
			if _, bad := f.defaultExcludeExt[ext]; bad {
				return false
			}
		}
	}
	if !f.matchersAllow(u) {
		return false
	}
	return true
}

// AllowContentType reports whether a response with the given Content-Type may
// be recorded and analyzed.
func (f *Filter) AllowContentType(contentType string) bool {
	ct := normalizeContentType(contentType)
	if len(f.includeCT) > 0 {
		ok := false
		for _, p := range f.includeCT {
			if contentTypeMatches(p, ct) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	for _, p := range f.excludeCT {
		if contentTypeMatches(p, ct) {
			return false
		}
	}
	return true
}

func (f *Filter) patternsAllow(u *url.URL) bool {
	s := u.String()
	if len(f.include) > 0 {
		matched := false
		for _, re := range f.include {
			if re.MatchString(s) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	for _, re := range f.exclude {
		if re.MatchString(s) {
			return false
		}
	}
	return true
}

func (f *Filter) extensionsAllow(u *url.URL, _ bool) bool {
	ext := urlExt(u)
	if ext != "" {
		if len(f.includeExt) > 0 {
			if _, ok := f.includeExt[ext]; !ok {
				return false
			}
		}
		// User-specified excludes apply to references and crawl candidates alike.
		if _, bad := f.excludeExt[ext]; bad {
			return false
		}
	}
	return true
}

func (f *Filter) matchersAllow(u *url.URL) bool {
	for _, m := range f.matchers {
		if !m(u) {
			return false
		}
	}
	return true
}

// Unused but kept for symmetry with Config.ExcludeExtensions on references:
// user-level exclude extensions only block crawling; users who want to hide
// references from output use --blacklist (regex). This is documented in
// docs/CONFIGURATION.md.

func urlExt(u *url.URL) string {
	if u == nil {
		return ""
	}
	p := u.Path
	if p == "" {
		return ""
	}
	return normalizeExt(path.Ext(p))
}

func normalizeExt(e string) string {
	e = strings.ToLower(strings.TrimSpace(e))
	e = strings.TrimPrefix(e, ".")
	return e
}

// extSet returns a map of lower-case extensions without leading dots.
func extSet(list []string) map[string]struct{} {
	m := make(map[string]struct{}, len(list))
	for _, raw := range list {
		for _, part := range strings.Split(raw, ",") {
			if n := normalizeExt(part); n != "" {
				m[n] = struct{}{}
			}
		}
	}
	return m
}

func isSupportedScheme(s string) bool {
	switch strings.ToLower(s) {
	case "http", "https", "ws", "wss":
		return true
	}
	return false
}

func normalizeContentTypePattern(ct string) string {
	return strings.ToLower(strings.TrimSpace(ct))
}

// normalizeContentType returns the lower-case media type without parameters.
func normalizeContentType(ct string) string {
	ct = strings.TrimSpace(ct)
	if ct == "" {
		return ""
	}
	if mt, _, err := mime.ParseMediaType(ct); err == nil {
		return strings.ToLower(mt)
	}
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return strings.ToLower(strings.TrimSpace(ct))
}

func contentTypeMatches(pattern, ct string) bool {
	if pattern == "" {
		return false
	}
	if pattern == "*" || pattern == "*/*" {
		return true
	}
	return strings.HasPrefix(ct, pattern)
}
