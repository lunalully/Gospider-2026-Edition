package extract

import (
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/result"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

var (
	// jsStringRe matches double-quoted, single-quoted and backtick template
	// literals in one pass so results stay in document order.
	jsStringRe = regexp.MustCompile(
		`(?s)"((?:[^"\\\r\n]|\\.)*)"` + `|` +
			`'((?:[^'\\\r\n]|\\.)*)'` + `|` +
			"`((?:[^`\\\\]|\\\\.)*)`",
	)
	jsWebSocketCallRe = regexp.MustCompile(
		`\b(?:new\s+)?WebSocket\s*\(\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|` + "`((?:[^`\\\\]|\\\\.)*)`" + `)`,
	)
	jsEventSourceCallRe = regexp.MustCompile(
		`\b(?:new\s+)?EventSource\s*\(\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|` + "`((?:[^`\\\\]|\\\\.)*)`" + `)`,
	)
	jsSourceMapLineRe  = regexp.MustCompile(`(?m)//[@#]\s*sourceMappingURL\s*=\s*([^\s'"]+)`)
	jsSourceMapBlockRe = regexp.MustCompile(`/\*[@#]\s*sourceMappingURL\s*=\s*([^\s*]+)\s*\*/`)

	rootPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~%!&()*+,;=:@/-]+(?:\?[A-Za-z0-9._~%!&()*+,;=:@/?-]*)?$`)
	relPathRe  = regexp.MustCompile(`^(?:\.\.?/)*[A-Za-z0-9_~%][A-Za-z0-9._~%!&()*+,;=:@/-]*(?:\?[A-Za-z0-9._~%!&()*+,;=:@/?-]*)?$`)
	bareFileRe = regexp.MustCompile(`(?i)^[A-Za-z0-9_][A-Za-z0-9_.-]*\.(?:php\d?|phtml|asp|aspx|ashx|asmx|jsp|jspx|do|action|json|xml|js|mjs|cjs|ts|html?|txt|env|ya?ml|toml|ini|config|conf|bak|old|sql|map|wasm|wsdl|xsd|rss|atom|csv)(?:\?[A-Za-z0-9._~%!&()*+,;=:@/?-]*)?$`)
	// mimeLikeRe matches standard MIME type/subtype strings ("text/html",
	// "application/json"). It is intentionally anchored to registered top-level
	// MIME types so relative file paths like "api/items.json" are not dropped.
	mimeLikeRe    = regexp.MustCompile(`(?i)^(?:application|text|image|audio|video|font|multipart|message|model|chemical|www|x-www-form-urlencoded)[a-z0-9.+-]*/[a-z0-9.+-]+(?:\s*;.*)?$`)
	apiPathRe     = regexp.MustCompile(`(?i)(?:^|/)(?:api|rest|services?|v\d+|rpc|ajax|oauth2?|actuator|swagger|openapi)(?:/|$)`)
	graphqlPathRe = regexp.MustCompile(`(?i)(?:^|/)(?:graphi?ql)(?:/|$)`)
	letterRe      = regexp.MustCompile(`[A-Za-z]`)
	lowerLetterRe = regexp.MustCompile(`[a-z]`)
	alnumRe       = regexp.MustCompile(`[A-Za-z0-9]`)
)

// JSExtractor statically scans JavaScript, JSON and XML text for URLs, API
// endpoints, GraphQL endpoints, WebSocket/EventSource URLs and source maps.
// It never executes code.
type JSExtractor struct{}

// Name implements Extractor.
func (JSExtractor) Name() string { return "javascript" }

// Extract implements Extractor.
func (JSExtractor) Extract(ctx Context, body []byte, _ http.Header) []Reference {
	if len(body) == 0 {
		return nil
	}
	src := string(body)
	base := ctx.base()
	if base == nil {
		return nil
	}
	root := ctx.root()

	var refs []Reference
	if ctx.EnableSourceMaps {
		refs = append(refs, extractJSMapRefs(src, base)...)
	}

	// Contextual calls first so "/ws" or "/events" are classified precisely.
	wsSet := make(map[string]struct{})
	for _, raw := range collectCallArgs(src, jsWebSocketCallRe) {
		if len(raw) == 0 || len(raw) > 2048 {
			continue
		}
		content, _ := cleanLiteral(raw)
		if content == "" {
			continue
		}
		wsSet[content] = struct{}{}
		emitWebSocket(&refs, base, content)
	}
	evSet := make(map[string]struct{})
	for _, raw := range collectCallArgs(src, jsEventSourceCallRe) {
		if len(raw) == 0 || len(raw) > 2048 {
			continue
		}
		content, _ := cleanLiteral(raw)
		if content == "" {
			continue
		}
		evSet[content] = struct{}{}
		if isUnsupportedLiteral(content) {
			continue
		}
		if abs, ok := resolveRef(base, content); ok {
			if u, err := url.Parse(abs); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
				refs = append(refs, Reference{
					URL:    abs,
					Type:   result.TypeLinkFinder,
					Method: result.MethodJSEventSource,
					Role:   RoleForURL(u),
				})
			}
		}
	}

	matches := jsStringRe.FindAllStringSubmatchIndex(src, -1)
	for _, m := range matches {
		var s, e int
		switch {
		case m[2] >= 0:
			s, e = m[2], m[3]
		case m[4] >= 0:
			s, e = m[4], m[5]
		default:
			s, e = m[6], m[7]
		}
		if e-s == 0 || e-s > 2048 {
			continue
		}
		content, _ := cleanLiteral(src[s:e])
		if content == "" {
			continue
		}
		if _, ok := wsSet[content]; ok {
			continue
		}
		if _, ok := evSet[content]; ok {
			continue
		}
		classifyLiteral(&refs, content, base, root)
	}

	return markInherit(dedupeRefs(refs))
}

// markInherit flags references produced by JS/CSS analysis so the crawler
// inherits the containing page's depth for them.
func markInherit(refs []Reference) []Reference {
	for i := range refs {
		refs[i].InheritDepth = true
	}
	return refs
}

func collectCallArgs(src string, re *regexp.Regexp) []string {
	var out []string
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		for _, g := range m[1:] {
			if g != "" {
				out = append(out, g)
			}
		}
	}
	return out
}

// cleanLiteral unescapes a JS string literal, trims it, and truncates template
// literal expressions at "${" so the static prefix can be analyzed.
func cleanLiteral(raw string) (string, bool) {
	s := unescapeJSString(raw)
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	if idx := strings.Index(s, "${"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
		if s == "" {
			return "", false
		}
		return s, true
	}
	return s, false
}

func unescapeJSString(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		if i+1 >= len(s) {
			break
		}
		n := s[i+1]
		switch n {
		case 'n':
			b.WriteByte('\n')
			i++
		case 'r':
			b.WriteByte('\r')
			i++
		case 't':
			b.WriteByte('\t')
			i++
		case 'b':
			b.WriteByte('\b')
			i++
		case 'f':
			b.WriteByte('\f')
			i++
		case 'v':
			b.WriteByte('\v')
			i++
		case '0':
			b.WriteByte(0)
			i++
		case '\\', '\'', '"', '/', '`':
			b.WriteByte(n)
			i++
		case 'u':
			if i+5 < len(s) && isHexN(s[i+2:i+6], 4) {
				v, _ := strconv.ParseUint(s[i+2:i+6], 16, 32)
				switch {
				case v >= 0x20 && v < 0x80:
					b.WriteByte(byte(v))
				case v >= 0x80 && (v < 0xD800 || v > 0xDFFF):
					b.WriteRune(rune(v))
				}
				i += 5
			} else {
				b.WriteByte(n)
				i++
			}
		case 'x':
			if i+3 < len(s) && isHexN(s[i+2:i+4], 2) {
				v, _ := strconv.ParseUint(s[i+2:i+4], 16, 8)
				if v >= 0x20 && v < 0x7f {
					b.WriteByte(byte(v))
				}
				i += 3
			} else {
				b.WriteByte(n)
				i++
			}
		default:
			b.WriteByte(n)
			i++
		}
	}
	return b.String()
}

func isHexN(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < n; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func isUnsupportedLiteral(content string) bool {
	lower := strings.ToLower(content)
	for _, p := range []string{
		"data:", "javascript:", "mailto:", "tel:", "blob:", "about:", "file:",
		"ftp:", "sms:", "callto:", "chrome:", "chrome-extension:", "moz-extension:",
		"vscode:", "intent:", "market:", "whatsapp:", "tg:",
	} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return strings.HasPrefix(content, "#")
}

func emitWebSocket(refs *[]Reference, base *url.URL, s string) {
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "javascript:") ||
		strings.HasPrefix(lower, "blob:") || strings.HasPrefix(lower, "about:") ||
		strings.HasPrefix(lower, "#") {
		return
	}
	u, err := urlutil.Resolve(base, s)
	if err != nil {
		return
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
		// already WebSocket
	default:
		return
	}
	normalized, err := urlutil.Normalize(u.String())
	if err != nil {
		return
	}
	*refs = append(*refs, Reference{
		URL:    normalized.String(),
		Type:   result.TypeWebSocket,
		Method: result.MethodJSWebSocket,
		Role:   filter.RoleRef,
	})
}

func classifyLiteral(refs *[]Reference, content string, base, root *url.URL) {
	if len(content) < 2 || len(content) > 2048 {
		return
	}
	if strings.ContainsAny(content, " \t\r\n\"'`<>\\|^[]{}") {
		return
	}
	lower := strings.ToLower(content)
	if isUnsupportedLiteral(content) {
		return
	}

	if strings.HasPrefix(content, "//") {
		if len(content) < 4 {
			return
		}
		u, err := urlutil.Resolve(base, content)
		if err != nil {
			return
		}
		emitAbsolute(refs, u)
		return
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "ws://") || strings.HasPrefix(lower, "wss://") {
		u, err := urlutil.Resolve(base, content)
		if err != nil {
			return
		}
		emitAbsolute(refs, u)
		return
	}
	if strings.Contains(content, "://") || strings.Contains(content, "//") {
		return
	}

	if strings.HasPrefix(content, "/") {
		if len(content) < 2 || strings.HasPrefix(content, "/*") {
			return
		}
		if !rootPathRe.MatchString(content) || !alnumRe.MatchString(content) {
			return
		}
		if len(content) == 2 && letterRe.MatchString(content[1:]) {
			return // "/g", "/i" regex flags
		}
		origin := urlutil.BaseOrigin(base)
		u, err := urlutil.Resolve(origin, content)
		if err != nil {
			return
		}
		appendPathRef(refs, u)
		return
	}

	isGraphQLWord := lower == "graphql" || lower == "graphiql"
	hasSlash := strings.Contains(content, "/")
	if isGraphQLWord {
		if hasSlash || strings.ContainsAny(content, "?#") {
			return
		}
	} else if hasSlash {
		if !relPathRe.MatchString(content) || mimeLikeRe.MatchString(content) {
			return
		}
	} else if !bareFileRe.MatchString(content) {
		return
	}
	if !letterRe.MatchString(content) {
		return
	}
	if !isGraphQLWord {
		// Reduce false positives from things like "GET/POST", "a/b" or
		// constant tables: relative candidates need length and a lower-case char.
		if len(content) < 4 || !lowerLetterRe.MatchString(content) {
			return
		}
	}

	seen := make(map[string]struct{}, 2)
	if u, err := urlutil.Resolve(base, content); err == nil {
		key := u.String()
		seen[key] = struct{}{}
		appendRelativeRef(refs, u)
	}
	if u, err := resolveAgainstRoot(root, content); err == nil {
		if _, dup := seen[u.String()]; !dup {
			appendRelativeRef(refs, u)
		}
	}
}

func emitAbsolute(refs *[]Reference, u *url.URL) {
	if u.Scheme == "ws" || u.Scheme == "wss" {
		*refs = append(*refs, Reference{
			URL:    u.String(),
			Type:   result.TypeWebSocket,
			Method: result.MethodJSWebSocket,
			Role:   filter.RoleRef,
		})
		return
	}
	if graphqlPathRe.MatchString(u.Path) {
		*refs = append(*refs, Reference{
			URL:    u.String(),
			Type:   result.TypeGraphQL,
			Method: result.MethodJSGraphQL,
			Role:   RoleForURL(u),
		})
		return
	}
	*refs = append(*refs, Reference{
		URL:    u.String(),
		Type:   result.TypeLinkFinder,
		Method: result.MethodJSURL,
		Role:   RoleForURL(u),
	})
}

func appendPathRef(refs *[]Reference, u *url.URL) {
	refs2 := *refs
	*refs = append(refs2, pathReference(u))
}

func appendRelativeRef(refs *[]Reference, u *url.URL) {
	*refs = append(*refs, pathReference(u))
}

func pathReference(u *url.URL) Reference {
	ref := Reference{URL: u.String(), Role: RoleForURL(u), Type: result.TypeLinkFinder}
	switch {
	case graphqlPathRe.MatchString(u.Path):
		ref.Type = result.TypeGraphQL
		ref.Method = result.MethodJSGraphQL
	case apiPathRe.MatchString(u.Path):
		ref.Method = result.MethodJSAPI
	default:
		ref.Method = result.MethodJSPath
	}
	return ref
}

func resolveAgainstRoot(root *url.URL, rel string) (*url.URL, error) {
	if root == nil || root.Host == "" {
		return nil, urlutil.ErrInvalidURL
	}
	ru, err := url.Parse(rel)
	if err != nil {
		return nil, err
	}
	ep := ru.EscapedPath()
	if ep == "" {
		ep = "/"
	}
	cleaned := path.Clean("/" + ep)
	if strings.HasSuffix(ep, "/") && cleaned != "/" {
		cleaned += "/"
	}
	raw := root.Scheme + "://" + root.Host + cleaned
	if ru.RawQuery != "" {
		raw += "?" + ru.RawQuery
	}
	return urlutil.Normalize(raw)
}

func extractJSMapRefs(src string, base *url.URL) []Reference {
	var refs []Reference
	add := func(raw string) {
		raw = strings.Trim(strings.TrimSpace(raw), `"'`)
		if raw == "" || strings.HasPrefix(strings.ToLower(raw), "data:") {
			return
		}
		if abs, ok := resolveRef(base, raw); ok {
			refs = append(refs, Reference{
				URL:    abs,
				Type:   result.TypeSourceMap,
				Method: result.MethodJSSourceMap,
				Role:   filter.RoleSourceMap,
			})
		}
	}
	for _, m := range jsSourceMapLineRe.FindAllStringSubmatch(src, -1) {
		add(m[1])
	}
	for _, m := range jsSourceMapBlockRe.FindAllStringSubmatch(src, -1) {
		add(m[1])
	}
	return refs
}
