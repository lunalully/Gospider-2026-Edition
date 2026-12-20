package extract

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/result"
)

var (
	cssImportRe = regexp.MustCompile(`(?i)@import\s+(?:url\(\s*(?:"([^"]*)"|'([^']*)'|([^)'"\s]+))\s*\)|"([^"]*)"|'([^']*)')`)
	cssURLRe    = regexp.MustCompile(`(?i)url\(\s*(?:"([^"]*)"|'([^']*)'|([^)'"\s]+))\s*\)`)
	cssMapRe    = regexp.MustCompile(`(?s)/\*[#@]\s*sourceMappingURL\s*=\s*([^\s*]+)\s*\*/`)
)

// CSSExtractor extracts url()/@import references and source map comments from
// stylesheets.
type CSSExtractor struct{}

// Name implements Extractor.
func (CSSExtractor) Name() string { return "css" }

// Extract implements Extractor.
func (CSSExtractor) Extract(ctx Context, body []byte, _ http.Header) []Reference {
	return extractCSS(string(body), ctx)
}

func extractCSS(css string, ctx Context) []Reference {
	base := ctx.base()
	if base == nil {
		return nil
	}
	var refs []Reference

	imported := make(map[string]struct{})
	for _, m := range cssImportRe.FindAllStringSubmatch(css, -1) {
		raw := firstNonEmpty(m[1:]...)
		if !usableCSSURL(raw) {
			continue
		}
		imported[strings.TrimSpace(raw)] = struct{}{}
		if abs, ok := resolveRef(base, raw); ok {
			refs = append(refs, Reference{
				URL:    abs,
				Type:   result.TypeCSS,
				Method: result.MethodCSSImport,
				Role:   filter.RoleCSS,
			})
		}
	}

	for _, m := range cssURLRe.FindAllStringSubmatch(css, -1) {
		raw := firstNonEmpty(m[1:]...)
		if !usableCSSURL(raw) {
			continue
		}
		if _, dup := imported[strings.TrimSpace(raw)]; dup {
			continue
		}
		if abs, ok := resolveRef(base, raw); ok {
			refs = append(refs, Reference{
				URL:    abs,
				Type:   result.TypeCSS,
				Method: result.MethodCSSURL,
				Role:   filter.RoleRef,
			})
		}
	}

	if ctx.EnableSourceMaps {
		for _, m := range cssMapRe.FindAllStringSubmatch(css, -1) {
			raw := strings.Trim(strings.TrimSpace(m[1]), `"'`)
			if raw == "" || strings.HasPrefix(strings.ToLower(raw), "data:") {
				continue
			}
			if abs, ok := resolveRef(base, raw); ok {
				refs = append(refs, Reference{
					URL:    abs,
					Type:   result.TypeSourceMap,
					Method: result.MethodCSSSourceMap,
					Role:   filter.RoleSourceMap,
				})
			}
		}
	}

	return markInherit(dedupeRefs(refs))
}

func usableCSSURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "blob:") ||
		strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "about:") ||
		strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") ||
		strings.HasPrefix(lower, "#") {
		return false
	}
	// Skip CSS custom properties / templates / interpolations.
	if strings.ContainsAny(s, "(){}$\\ \t\r\n") {
		return false
	}
	if lower == "none" {
		return false
	}
	return true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
