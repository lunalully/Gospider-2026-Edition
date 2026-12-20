package extract

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/result"
)

var (
	linkRelRe = regexp.MustCompile(`(?i)\brel\s*=\s*"?([^";,]+)"?`)
	linkAsRe  = regexp.MustCompile(`(?i)\bas\s*=\s*"?([^";,]+)"?`)
)

// HeaderExtractor discovers URLs from Link and Refresh HTTP response headers.
// It is registered as a universal extractor, so it runs for every response.
type HeaderExtractor struct{}

// Name implements Extractor.
func (HeaderExtractor) Name() string { return "headers" }

// Extract implements Extractor.
func (HeaderExtractor) Extract(ctx Context, _ []byte, header http.Header) []Reference {
	if len(header) == 0 || ctx.SourceURL == nil {
		return nil
	}
	var refs []Reference

	for _, value := range header.Values("Link") {
		for _, entry := range parseLinkHeader(value) {
			if entry.raw == "" {
				continue
			}
			rel := strings.ToLower(strings.Join(strings.Fields(entry.rel), " "))
			as := strings.ToLower(strings.TrimSpace(entry.as))
			role := linkHeaderRole(rel, as)
			abs, ok := resolveRef(ctx.base(), entry.raw)
			if !ok {
				continue
			}
			refs = append(refs, Reference{
				URL:    abs,
				Type:   result.TypeHref,
				Method: result.MethodLinkHeader,
				Role:   role,
			})
		}
	}

	for _, value := range header.Values("Refresh") {
		if raw, ok := ParseRefreshValue(value); ok {
			if abs, ok := resolveRef(ctx.base(), raw); ok {
				refs = append(refs, Reference{
					URL:    abs,
					Type:   result.TypeHref,
					Method: result.MethodRefreshHeader,
					Role:   filter.RolePage,
				})
			}
		}
	}

	return dedupeRefs(refs)
}

type linkEntry struct {
	raw string
	rel string
	as  string
}

// parseLinkHeader parses RFC 8288 Link header values:
//
//	<https://example.com/a>; rel=preload; as=script, </b>; rel="stylesheet"
func parseLinkHeader(value string) []linkEntry {
	var out []linkEntry
	i := 0
	n := len(value)
	for i < n {
		for i < n && (value[i] == ' ' || value[i] == '\t' || value[i] == ',') {
			i++
		}
		if i >= n {
			break
		}
		if value[i] != '<' {
			// Skip malformed entry up to the next comma.
			for i < n && value[i] != ',' {
				i++
			}
			continue
		}
		start := i + 1
		end := strings.IndexByte(value[start:], '>')
		if end < 0 {
			break
		}
		urlEnd := start + end
		entry := linkEntry{raw: strings.TrimSpace(value[start:urlEnd])}
		i = urlEnd + 1
		// Read parameters until an unquoted comma.
		paramStart := i
		inQuotes := false
		for i < n {
			c := value[i]
			if c == '"' {
				inQuotes = !inQuotes
			} else if c == ',' && !inQuotes {
				break
			}
			i++
		}
		params := value[paramStart:i]
		if i < n && value[i] == ',' {
			i++
		}
		if m := linkRelRe.FindStringSubmatch(params); m != nil {
			entry.rel = strings.TrimSpace(m[1])
		}
		if m := linkAsRe.FindStringSubmatch(params); m != nil {
			entry.as = strings.ToLower(strings.TrimSpace(m[1]))
		}
		out = append(out, entry)
	}
	return out
}

func linkHeaderRole(rel, as string) filter.Role {
	has := func(token string) bool {
		for _, f := range strings.Fields(rel) {
			if f == token {
				return true
			}
		}
		return false
	}
	switch {
	case has("stylesheet"):
		return filter.RoleCSS
	case has("modulepreload"):
		return filter.RoleJS
	case has("preload"):
		switch as {
		case "script", "worker":
			return filter.RoleJS
		case "style":
			return filter.RoleCSS
		case "document":
			return filter.RolePage
		default:
			return filter.RoleRef
		}
	case has("prefetch"), has("next"), has("prerender"):
		return filter.RolePage
	default:
		return filter.RoleRef
	}
}

// ParseRefreshValue parses the value of a Refresh header or meta refresh
// content attribute ("5; url=/next", "0;URL='/x'", "3; /x"). It returns the
// target URL string and true when one is present.
func ParseRefreshValue(content string) (string, bool) {
	c := strings.TrimSpace(content)
	if c == "" {
		return "", false
	}
	rest := ""
	if i := strings.IndexByte(c, ';'); i >= 0 {
		rest = strings.TrimSpace(c[i+1:])
	} else {
		// No delay separator: only accept a direct URL (lenient parsing).
		rest = c
	}
	if rest == "" {
		return "", false
	}
	lower := strings.ToLower(rest)
	if idx := strings.Index(lower, "url"); idx >= 0 && idx <= 2 {
		after := rest[idx+3:]
		trimmed := strings.TrimLeft(after, " \t")
		if strings.HasPrefix(trimmed, "=") {
			val := strings.TrimSpace(trimmed[1:])
			val = trimMatchingQuotes(val)
			if val == "" {
				return "", false
			}
			return val, true
		}
	}
	// Lenient form: "0; /next" or "0; https://example.com".
	if strings.HasPrefix(rest, "/") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return trimMatchingQuotes(rest), true
	}
	return "", false
}

func trimMatchingQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return strings.TrimSpace(s[1 : len(s)-1])
		}
	}
	return s
}
