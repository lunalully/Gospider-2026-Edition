// Package extract implements GoSpider's passive discovery extractors. It never
// executes JavaScript: HTML, CSS, JavaScript, JSON/XML, source maps and HTTP
// headers are parsed statically and turned into absolute reference URLs.
package extract

import (
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

// Kind identifies how a response body should be analyzed.
type Kind uint8

const (
	KindHTML Kind = iota
	KindJS
	KindCSS
	KindSourceMap
	KindJSONXML
	KindOther
)

// String returns a human-readable kind name.
func (k Kind) String() string {
	switch k {
	case KindHTML:
		return "html"
	case KindJS:
		return "javascript"
	case KindCSS:
		return "css"
	case KindSourceMap:
		return "sourcemap"
	case KindJSONXML:
		return "json/xml"
	case KindOther:
		return "other"
	default:
		return "unknown"
	}
}

// Reference is a discovered, unresolved-to-crawl URL with its classification.
// URL is always absolute and normalized by the extractor.
type Reference struct {
	URL    string
	Type   string
	Method string
	Role   filter.Role
	// InheritDepth marks references extracted from JavaScript, CSS or inline
	// script/style content: they inherit the containing page's crawl depth
	// instead of consuming a navigation hop.
	InheritDepth bool
}

// Context provides resolution and feature context to extractors.
type Context struct {
	SourceURL        *url.URL // URL of the document being analyzed
	BaseURL          *url.URL // effective base URL (defaults to SourceURL)
	SiteRoot         *url.URL // origin used for dual resolution of relative paths
	EnableJS         bool
	EnableCSS        bool
	EnableSourceMaps bool
}

func (c Context) base() *url.URL {
	if c.BaseURL != nil {
		return c.BaseURL
	}
	return c.SourceURL
}

func (c Context) root() *url.URL {
	if c.SiteRoot != nil {
		return c.SiteRoot
	}
	return urlutil.BaseOrigin(c.SourceURL)
}

// Extractor statically extracts references from a response body.
type Extractor interface {
	Name() string
	Extract(ctx Context, body []byte, header http.Header) []Reference
}

// Registry maps content kinds to ordered extractors. Register everything
// before concurrent use; Extract is then read-only and safe to call from
// multiple goroutines.
type Registry struct {
	byKind    map[Kind][]Extractor
	universal []Extractor
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{byKind: make(map[Kind][]Extractor)}
}

// Register appends e to the extractors for kind.
func (r *Registry) Register(kind Kind, e Extractor) {
	if e == nil {
		return
	}
	r.byKind[kind] = append(r.byKind[kind], e)
}

// RegisterUniversal appends e to the extractors invoked for every kind after
// kind-specific extractors.
func (r *Registry) RegisterUniversal(e Extractor) {
	if e != nil {
		r.universal = append(r.universal, e)
	}
}

// Extract runs all registered extractors for kind plus universal extractors.
func (r *Registry) Extract(kind Kind, ctx Context, body []byte, header http.Header) []Reference {
	var out []Reference
	if r == nil {
		return out
	}
	for _, e := range r.byKind[kind] {
		out = append(out, e.Extract(ctx, body, header)...)
	}
	for _, e := range r.universal {
		out = append(out, e.Extract(ctx, body, header)...)
	}
	return out
}

// DefaultRegistry returns the standard GoSpider extractors.
func DefaultRegistry() *Registry {
	r := NewRegistry()
	r.Register(KindHTML, HTMLExtractor{})
	js := JSExtractor{}
	r.Register(KindJS, js)
	r.Register(KindJSONXML, js)
	r.Register(KindCSS, CSSExtractor{})
	r.Register(KindSourceMap, SourceMapExtractor{})
	r.RegisterUniversal(HeaderExtractor{})
	return r
}

var genericMediaTypes = map[string]struct{}{
	"":                            {},
	"text/plain":                  {},
	"application/octet-stream":    {},
	"binary/octet-stream":         {},
	"application/x-download":      {},
	"application/force-download":  {},
	"application/unknown":         {},
	"application/octet-stream;":   {},
	"application/x-unknown":       {},
	"application/x-generic":       {},
	"application/binary":          {},
	"application/download":        {},
	"application/save-to-disk":    {},
	"application/x-octet-stream":  {},
	"application/vnd.unknown":     {},
	"content/unknown":             {},
	"unknown/unknown":             {},
	"www/unknown":                 {},
	"application/unknown-binary":  {},
	"application/unknown-content": {},
}

// DetectKind classifies a response using Content-Type first, then URL
// extension, then content sniffing. Misconfigured servers that return generic
// media types (text/plain, application/octet-stream) are classified by
// extension.
func DetectKind(contentType string, u *url.URL, body []byte) Kind {
	mt := normalizeMediaType(contentType)
	ext := ""
	if u != nil {
		ext = strings.ToLower(path.Ext(u.Path))
	}

	switch mt {
	case "text/html", "application/xhtml+xml":
		return KindHTML
	case "text/css":
		return KindCSS
	case "text/javascript", "application/javascript", "application/x-javascript",
		"application/ecmascript", "text/ecmascript", "text/javascript1.5":
		return KindJS
	case "application/json", "text/json", "application/xml", "text/xml",
		"application/rss+xml", "application/atom+xml", "application/ld+json",
		"application/x-json", "text/x-json", "application/xml-dtd":
		if ext == ".map" {
			return KindSourceMap
		}
		return KindJSONXML
	}
	if _, generic := genericMediaTypes[mt]; !generic {
		// Explicit, non-generic Content-Type we do not extract from.
		return KindOther
	}

	switch ext {
	case ".html", ".htm", ".xhtml", ".php", ".php5", ".phtml", ".asp", ".aspx",
		".jsp", ".jspx", ".cfm", ".shtml":
		return KindHTML
	case ".js", ".mjs", ".cjs":
		return KindJS
	case ".css":
		return KindCSS
	case ".map":
		return KindSourceMap
	case ".json", ".xml", ".rss", ".atom", ".wsdl", ".xsd":
		return KindJSONXML
	}

	if len(body) > 0 {
		sniff := strings.ToLower(http.DetectContentType(body))
		if i := strings.IndexByte(sniff, ';'); i >= 0 {
			sniff = strings.TrimSpace(sniff[:i])
		}
		switch sniff {
		case "text/html":
			return KindHTML
		case "text/xml", "application/xml":
			return KindJSONXML
		}
	}
	return KindOther
}

func normalizeMediaType(ct string) string {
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

// RoleForURL assigns the default asset role for a URL based on its extension.
func RoleForURL(u *url.URL) filter.Role {
	if u == nil {
		return filter.RolePage
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".js", ".mjs", ".cjs":
		return filter.RoleJS
	case ".css":
		return filter.RoleCSS
	case ".map":
		return filter.RoleSourceMap
	default:
		return filter.RolePage
	}
}

// resolveRef resolves raw against base, returning a normalized absolute URL.
func resolveRef(base *url.URL, raw string) (string, bool) {
	u, err := urlutil.Resolve(base, raw)
	if err != nil {
		return "", false
	}
	return u.String(), true
}

// dedupeRefs removes duplicate (type, method, URL) references preserving the
// first-seen order, guaranteeing deterministic extractor output.
func dedupeRefs(refs []Reference) []Reference {
	if len(refs) < 2 {
		return refs
	}
	seen := make(map[string]struct{}, len(refs))
	out := make([]Reference, 0, len(refs))
	for _, r := range refs {
		key := r.Type + "\x00" + r.Method + "\x00" + r.URL
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, r)
	}
	return out
}
