package extract

import (
	"bytes"
	"io"
	"net/http"
	"strings"

	"golang.org/x/net/html"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/result"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

// HTMLExtractor tokenizes HTML (tolerating malformed markup) and discovers
// links, form actions, upload forms, frames, meta refresh targets, resource
// references, inline script endpoints and inline style URLs. It never builds
// a DOM and never executes scripts.
type HTMLExtractor struct{}

// Name implements Extractor.
func (HTMLExtractor) Name() string { return "html" }

type rawHTMLRef struct {
	raw    string
	typ    string
	method string
	role   filter.Role
}

type formState struct {
	active    bool
	action    string
	hasAction bool
	hasFile   bool
}

// Extract implements Extractor.
func (HTMLExtractor) Extract(ctx Context, body []byte, _ http.Header) []Reference {
	if len(body) == 0 || ctx.SourceURL == nil {
		return nil
	}
	pageURL := ctx.SourceURL.String()
	z := html.NewTokenizer(bytes.NewReader(body))

	var (
		rawRefs       []rawHTMLRef
		inlineScripts []string
		styleTexts    []string
		baseRaw       string
		baseSet       bool
		form          formState
		inScript      bool
		scriptHasSrc  bool
		scriptType    string
		scriptBuf     strings.Builder
		inStyle       bool
		styleBuf      strings.Builder
	)

	add := func(raw, typ, method string, role filter.Role) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		rawRefs = append(rawRefs, rawHTMLRef{raw: raw, typ: typ, method: method, role: role})
	}

	flushForm := func() {
		if !form.active {
			return
		}
		action := strings.TrimSpace(form.action)
		if form.hasAction {
			add(action, result.TypeForm, result.MethodFormAction, filter.RoleRef)
		}
		if form.hasFile {
			target := action
			if !form.hasAction || target == "" {
				target = pageURL
			}
			add(target, result.TypeUploadForm, result.MethodFormUpload, filter.RoleRef)
		}
		form = formState{}
	}

	finishScript := func() {
		if !inScript {
			return
		}
		if !scriptHasSrc {
			if k := inlineScriptKind(scriptType); k != "" {
				inlineScripts = append(inlineScripts, scriptBuf.String())
			}
		}
		inScript = false
		scriptHasSrc = false
		scriptType = ""
		scriptBuf.Reset()
	}

	finishStyle := func() {
		if !inStyle {
			return
		}
		styleTexts = append(styleTexts, styleBuf.String())
		inStyle = false
		styleBuf.Reset()
	}

loop:
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				// Malformed input: return whatever was extracted so far.
				break loop
			}
			break loop
		case html.TextToken:
			if inScript {
				scriptBuf.Write(z.Raw())
			} else if inStyle {
				styleBuf.Write(z.Raw())
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			tagBytes, hasAttr := z.TagName()
			tag := strings.ToLower(string(tagBytes))
			attrs := make(map[string]string, 4)
			if hasAttr {
				for {
					k, v, more := z.TagAttr()
					ks := string(k)
					if _, exists := attrs[ks]; !exists {
						attrs[ks] = string(v)
					}
					if !more {
						break
					}
				}
			}
			if s := strings.TrimSpace(attrs["style"]); s != "" {
				styleTexts = append(styleTexts, s)
			}

			switch tag {
			case "base":
				if !baseSet {
					if href := strings.TrimSpace(attrs["href"]); href != "" {
						baseRaw = href
						baseSet = true
					}
				}
			case "a":
				add(attrs["href"], result.TypeHref, result.MethodHref, filter.RolePage)
			case "area":
				add(attrs["href"], result.TypeHref, result.MethodAreaHref, filter.RolePage)
			case "link":
				href := strings.TrimSpace(attrs["href"])
				if href != "" {
					typ, method, role := classifyLinkRel(attrs["rel"])
					if method == result.MethodLinkPreload {
						switch strings.ToLower(strings.TrimSpace(attrs["as"])) {
						case "script", "worker":
							role = filter.RoleJS
						case "style":
							role = filter.RoleCSS
						case "document":
							role = filter.RolePage
						default:
							role = filter.RoleRef
						}
					}
					add(href, typ, method, role)
				}
			case "script":
				src := strings.TrimSpace(attrs["src"])
				if src != "" {
					add(src, result.TypeJavaScript, result.MethodScriptSrc, filter.RoleJS)
				} else if tt == html.StartTagToken {
					inScript = true
					scriptHasSrc = false
					scriptType = attrs["type"]
					scriptBuf.Reset()
				}
			case "style":
				if tt == html.StartTagToken {
					inStyle = true
					styleBuf.Reset()
				}
			case "form":
				if form.active {
					flushForm()
				}
				action, ok := attrs["action"]
				action = strings.TrimSpace(action)
				form = formState{active: true, action: action, hasAction: ok && action != "", hasFile: false}
			case "input":
				switch strings.ToLower(strings.TrimSpace(attrs["type"])) {
				case "file":
					if form.active {
						form.hasFile = true
					} else {
						add(pageURL, result.TypeUploadForm, result.MethodFileInput, filter.RoleRef)
					}
				case "image":
					if src := attrs["src"]; src != "" {
						add(src, result.TypeHref, result.MethodInputSrc, filter.RoleRef)
					}
				}
			case "img":
				add(attrs["src"], result.TypeHref, result.MethodImgSrc, filter.RoleRef)
				for _, u := range parseSrcset(attrs["srcset"]) {
					add(u, result.TypeHref, result.MethodImgSrcset, filter.RoleRef)
				}
			case "source":
				add(attrs["src"], result.TypeHref, result.MethodSourceSrc, filter.RoleRef)
				for _, u := range parseSrcset(attrs["srcset"]) {
					add(u, result.TypeHref, result.MethodSourceSrcset, filter.RoleRef)
				}
			case "iframe":
				add(attrs["src"], result.TypeHref, result.MethodIframeSrc, filter.RolePage)
			case "frame":
				add(attrs["src"], result.TypeHref, result.MethodFrameSrc, filter.RolePage)
			case "video":
				add(attrs["src"], result.TypeHref, result.MethodVideoSrc, filter.RoleRef)
				add(attrs["poster"], result.TypeHref, result.MethodVideoPoster, filter.RoleRef)
			case "audio":
				add(attrs["src"], result.TypeHref, result.MethodAudioSrc, filter.RoleRef)
			case "track":
				add(attrs["src"], result.TypeHref, result.MethodTrackSrc, filter.RoleRef)
			case "embed":
				add(attrs["src"], result.TypeHref, result.MethodEmbedSrc, filter.RoleRef)
			case "object":
				add(attrs["data"], result.TypeHref, result.MethodObjectData, filter.RoleRef)
			case "meta":
				if strings.EqualFold(strings.TrimSpace(attrs["http-equiv"]), "refresh") {
					if target, ok := ParseRefreshValue(attrs["content"]); ok {
						add(target, result.TypeHref, result.MethodMetaRefresh, filter.RolePage)
					}
				}
			}
		case html.EndTagToken:
			tagBytes, _ := z.TagName()
			switch strings.ToLower(string(tagBytes)) {
			case "script":
				finishScript()
			case "style":
				finishStyle()
			case "form":
				flushForm()
			}
		}
	}
	finishScript()
	finishStyle()
	if form.active {
		flushForm()
	}

	// Resolve effective base URL (first <base href> wins).
	base := ctx.base()
	if baseRaw != "" {
		if b, err := urlutil.Resolve(ctx.SourceURL, baseRaw); err == nil {
			base = b
		}
	}

	var refs []Reference
	for _, rr := range rawRefs {
		if rr.raw == "" || strings.HasPrefix(rr.raw, "#") {
			continue
		}
		abs, ok := resolveRef(base, rr.raw)
		if !ok {
			continue
		}
		refs = append(refs, Reference{URL: abs, Type: rr.typ, Method: rr.method, Role: rr.role})
	}

	inlineCtx := ctx
	inlineCtx.BaseURL = base
	if ctx.EnableJS && len(inlineScripts) > 0 {
		js := JSExtractor{}
		for _, script := range inlineScripts {
			if strings.TrimSpace(script) == "" {
				continue
			}
			refs = append(refs, js.Extract(inlineCtx, []byte(script), nil)...)
		}
	}
	if ctx.EnableCSS && len(styleTexts) > 0 {
		for _, css := range styleTexts {
			if strings.TrimSpace(css) == "" {
				continue
			}
			refs = append(refs, extractCSS(css, inlineCtx)...)
		}
	}

	// Preserve document-attribute order ahead of inline-script/style findings
	// while deduplicating identical (type, method, URL) references.
	return dedupeRefs(refs)
}

func inlineScriptKind(typ string) string {
	t := strings.ToLower(strings.TrimSpace(typ))
	if i := strings.IndexByte(t, ';'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	switch t {
	case "", "module", "text/javascript", "application/javascript",
		"application/x-javascript", "text/ecmascript", "application/ecmascript",
		"text/jsx", "text/babel", "application/jsx":
		return "js"
	case "application/json", "text/json", "importmap", "speculationrules":
		return "json"
	default:
		return ""
	}
}

func classifyLinkRel(rel string) (typ, method string, role filter.Role) {
	fields := strings.Fields(strings.ToLower(rel))
	has := func(t string) bool {
		for _, f := range fields {
			if f == t {
				return true
			}
		}
		return false
	}
	switch {
	case has("stylesheet"):
		return result.TypeHref, result.MethodLinkStylesheet, filter.RoleCSS
	case has("modulepreload"):
		return result.TypeJavaScript, result.MethodLinkModulePreload, filter.RoleJS
	case has("preload"):
		return result.TypeHref, result.MethodLinkPreload, filter.RoleRef
	case has("icon"), has("shortcut"), has("apple-touch-icon"),
		has("apple-touch-icon-precomposed"), has("mask-icon"):
		return result.TypeHref, result.MethodLinkIcon, filter.RoleRef
	case has("manifest"):
		return result.TypeHref, result.MethodLinkManifest, filter.RoleRef
	case has("canonical"):
		return result.TypeHref, result.MethodLinkCanonical, filter.RoleRef
	case has("alternate"):
		return result.TypeHref, result.MethodLinkAlternate, filter.RoleRef
	case has("dns-prefetch"), has("preconnect"):
		return result.TypeHref, result.MethodLinkPreconnect, filter.RoleRef
	case has("prefetch"), has("amphtml"):
		return result.TypeHref, result.MethodLinkHref, filter.RolePage
	default:
		return result.TypeHref, result.MethodLinkHref, filter.RoleRef
	}
}

// parseSrcset extracts candidate URLs from an HTML srcset attribute, skipping
// data: URLs and descriptors ("2x", "640w").
func parseSrcset(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	i, n := 0, len(s)
	isSpace := func(c byte) bool {
		return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
	}
	for i < n {
		for i < n && (isSpace(s[i]) || s[i] == ',') {
			i++
		}
		if i >= n {
			break
		}
		start := i
		if strings.HasPrefix(strings.ToLower(s[i:]), "data:") {
			for i < n && !isSpace(s[i]) {
				i++
			}
		} else {
			for i < n && !isSpace(s[i]) && s[i] != ',' {
				i++
			}
		}
		u := s[start:i]
		if u != "" && !strings.HasPrefix(strings.ToLower(u), "data:") {
			out = append(out, u)
		}
		for i < n && s[i] != ',' {
			if s[i] == '(' {
				for i < n && s[i] != ')' {
					i++
				}
			}
			i++
		}
		if i < n && s[i] == ',' {
			i++
		}
	}
	return out
}
