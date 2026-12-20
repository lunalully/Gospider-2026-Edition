package extract

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/result"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

const maxSourceMapSources = 5000

var schemePrefixRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://(/?)(.*)$`)

// SourceMapExtractor parses version 3 source maps and emits the embedded
// "sources" paths as unverified references.
type SourceMapExtractor struct{}

// Name implements Extractor.
func (SourceMapExtractor) Name() string { return "sourcemap" }

type sourceMapDoc struct {
	Version    int      `json:"version"`
	SourceRoot string   `json:"sourceRoot"`
	Sources    []string `json:"sources"`
}

// Extract implements Extractor.
func (SourceMapExtractor) Extract(ctx Context, body []byte, _ http.Header) []Reference {
	if len(body) == 0 {
		return nil
	}
	var doc sourceMapDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil
	}
	if len(doc.Sources) == 0 {
		return nil
	}
	base := ctx.base()
	if base == nil {
		return nil
	}
	var refs []Reference
	for i, src := range doc.Sources {
		if i >= maxSourceMapSources {
			break
		}
		cleaned := CleanSourceMapSource(doc.SourceRoot, src)
		if cleaned == "" {
			continue
		}
		abs, ok := sourceMapSourceURL(base, cleaned)
		if !ok {
			continue
		}
		refs = append(refs, Reference{
			URL:    abs,
			Type:   result.TypeSourceMap,
			Method: result.MethodSourceMapSource,
			Role:   filter.RoleRef,
		})
	}
	return dedupeRefs(refs)
}

// CleanSourceMapSource normalizes a source map "sources" entry: sourceRoot is
// prepended when present, bundler schemes (webpack://, etc.) are converted to
// a clean absolute path, and dot segments are resolved.
func CleanSourceMapSource(sourceRoot, src string) string {
	s := strings.TrimSpace(src)
	if s == "" {
		return ""
	}
	root := strings.TrimSpace(sourceRoot)
	if root != "" && !schemePrefixRe.MatchString(s) && !strings.HasPrefix(s, "/") {
		s = strings.TrimSuffix(root, "/") + "/" + strings.TrimPrefix(s, "/")
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return s
	}
	if m := schemePrefixRe.FindStringSubmatch(s); m != nil {
		rest := m[2]
		if m[1] == "" {
			// Non-empty authority (e.g. webpack://app/./src/x.js): drop it.
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				rest = rest[i+1:]
			} else {
				rest = ""
			}
		}
		s = "/" + strings.TrimLeft(rest, "/")
	}
	if strings.HasPrefix(s, "~") {
		// webpack loader prefixes such as ~@scope/pkg/file.js are kept as paths.
		s = "/" + strings.TrimLeft(s, "~/")
	}
	if strings.Contains(s, "\x00") {
		return ""
	}
	cleaned := path.Clean("/" + strings.TrimLeft(s, "/"))
	if strings.HasSuffix(s, "/") && cleaned != "/" {
		cleaned += "/"
	}
	if cleaned == "/" {
		return ""
	}
	return cleaned
}

func sourceMapSourceURL(base *url.URL, cleaned string) (string, bool) {
	lower := strings.ToLower(cleaned)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := urlutil.Normalize(cleaned)
		if err != nil {
			return "", false
		}
		return u.String(), true
	}
	origin := urlutil.BaseOrigin(base)
	if origin == nil {
		return "", false
	}
	ref, err := url.Parse(cleaned)
	if err != nil {
		return "", false
	}
	out := origin.ResolveReference(ref)
	u, err := urlutil.Normalize(out.String())
	if err != nil {
		return "", false
	}
	return u.String(), true
}
