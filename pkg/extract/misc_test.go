package extract

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/result"
)

func TestCSSExtractor(t *testing.T) {
	css := `
@import url("theme.css");
@import 'other/print.css' print;
@import url(/abs/import.css);
body { background: url(/img/bg.png); }
.a { background-image: url('../img/rel.png'); }
.b { src: url("font.woff2") format("woff2"); }
.c { mask: url(#mask-id); filter: url(data:image/svg+xml;base64,AAA); }
.d { color: var(--x); background: url(var(--dynamic)); }
.e { content: url("has space.png"); }
/*# sourceMappingURL=style.css.map */
`
	refs := (CSSExtractor{}).Extract(allFlags(t, "https://example.com/static/css/style.css"), []byte(css), nil)
	imports := []string{
		"https://example.com/static/css/theme.css",
		"https://example.com/static/css/other/print.css",
		"https://example.com/abs/import.css",
	}
	for _, u := range imports {
		r := findRef(refs, "css", "css-import", u)
		if r == nil {
			t.Errorf("missing @import %s; got %+v", u, refs)
		} else if r.Role != filter.RoleCSS {
			t.Errorf("@import role = %v, want RoleCSS", r.Role)
		}
		if findRef(refs, "css", "css-url", u) != nil {
			t.Errorf("@import %s duplicated as css-url", u)
		}
	}
	for _, u := range []string{
		"https://example.com/img/bg.png",
		"https://example.com/static/img/rel.png",
		"https://example.com/static/css/font.woff2",
	} {
		r := findRef(refs, "css", "css-url", u)
		if r == nil {
			t.Errorf("missing css url %s; got %+v", u, refs)
		} else if r.Role != filter.RoleRef {
			t.Errorf("css url role = %v, want RoleRef", r.Role)
		}
	}
	if findRef(refs, "sourcemap", "css-sourcemap", "https://example.com/static/css/style.css.map") == nil {
		t.Errorf("missing css source map ref: %+v", refs)
	}
	// Skipped: #mask, data:, var(), and URLs containing spaces.
	for _, r := range refs {
		if r.Type != "css" {
			continue
		}
		if r.URL == "https://example.com/static/css/#mask-id" ||
			r.URL == "https://example.com/static/css/has%20space.png" ||
			strings.Contains(r.URL, "var(") || strings.Contains(r.URL, "data:") {
			t.Errorf("unexpected css ref %s", r.URL)
		}
	}
	if got := countMethod(refs, "css-url"); got != 3 {
		t.Errorf("css-url count = %d, want 3: %+v", got, refs)
	}
}

func TestCSSExtractorSourceMapsDisabled(t *testing.T) {
	ctx := testCtx(t, "https://example.com/style.css", true, true, false)
	refs := (CSSExtractor{}).Extract(ctx, []byte("a{background:url(/x.png)} /*# sourceMappingURL=a.css.map */"), nil)
	if countMethod(refs, "css-sourcemap") != 0 {
		t.Errorf("source maps disabled but got refs: %+v", refs)
	}
}

func TestCSSExtractorMalformed(t *testing.T) {
	for _, in := range []string{"", "url(", "url('unterminated", "@import", "}}}", "\x00\x01"} {
		_ = (CSSExtractor{}).Extract(allFlags(t, "https://example.com/a.css"), []byte(in), nil)
	}
}

func TestCleanSourceMapSource(t *testing.T) {
	cases := []struct {
		root, src, want string
	}{
		{"", "webpack:///./src/App.js", "/src/App.js"},
		{"", "webpack://app/./src/index.js", "/src/index.js"},
		{"", "webpack:///src/components/../App.jsx", "/src/App.jsx"},
		{"", "https://cdn.example.com/src/a.ts", "https://cdn.example.com/src/a.ts"},
		{"src/", "utils/helper.js", "/src/utils/helper.js"},
		{"", "../shared/a.js", "/shared/a.js"},
		{"", "~/node_modules/pkg/index.js", "/node_modules/pkg/index.js"},
		{"", "src/normal.js", "/src/normal.js"},
		{"", "", ""},
		{"", "webpack:///", ""},
	}
	for _, tc := range cases {
		if got := CleanSourceMapSource(tc.root, tc.src); got != tc.want {
			t.Errorf("CleanSourceMapSource(%q, %q) = %q, want %q", tc.root, tc.src, got, tc.want)
		}
	}
}

func TestSourceMapExtractor(t *testing.T) {
	body := `{
  "version": 3,
  "file": "app.js",
  "sourceRoot": "",
  "sources": ["webpack:///./src/App.js", "webpack:///./src/App.js", "https://cdn.example.com/lib.ts"],
  "sourcesContent": ["..."]
}`
	refs := (SourceMapExtractor{}).Extract(allFlags(t, "https://example.com/static/app.js.map"), []byte(body), nil)
	if len(refs) != 2 {
		t.Fatalf("expected 2 deduped source refs, got %d: %+v", len(refs), refs)
	}
	for _, want := range []string{"https://example.com/src/App.js", "https://cdn.example.com/lib.ts"} {
		r := findRef(refs, "sourcemap", "sourcemap-source", want)
		if r == nil {
			t.Errorf("missing source map source %s; got %+v", want, refs)
		} else if r.Role != filter.RoleRef {
			t.Errorf("sourcemap source role = %v, want RoleRef", r.Role)
		}
	}
	// Invalid JSON / missing sources.
	if got := (SourceMapExtractor{}).Extract(allFlags(t, "https://example.com/a.map"), []byte("{not json"), nil); got != nil {
		t.Errorf("invalid source map should return nil, got %+v", got)
	}
	if got := (SourceMapExtractor{}).Extract(allFlags(t, "https://example.com/a.map"), []byte(`{"version":3}`), nil); got != nil {
		t.Errorf("empty sources should return nil, got %+v", got)
	}
}

func TestHeaderExtractor(t *testing.T) {
	h := make(http.Header)
	h.Add("Link", `<https://example.com/style.css>; rel=preload; as=style, </app.js>; rel=modulepreload`)
	h.Add("Link", `</api/next>; rel="prefetch", <//cdn.example.net>; rel=preconnect, </x>; rel=canonical`)
	h.Set("Refresh", "0; url=/refreshed")
	ctx := testCtx(t, "https://example.com/dir/page.html", true, true, true)
	refs := (HeaderExtractor{}).Extract(ctx, nil, h)

	checks := []struct {
		url  string
		role filter.Role
	}{
		{"https://example.com/style.css", filter.RoleCSS},
		{"https://example.com/app.js", filter.RoleJS},
		{"https://example.com/api/next", filter.RolePage},
		{"https://cdn.example.net/", filter.RoleRef},
		{"https://example.com/x", filter.RoleRef},
		{"https://example.com/refreshed", filter.RolePage},
	}
	for _, c := range checks {
		found := false
		for _, r := range refs {
			if r.URL == c.url && r.Role == c.role && r.Type == "href" {
				found = true
				if c.url == "https://example.com/refreshed" && r.Method != "refresh-header" {
					t.Errorf("refresh method = %q", r.Method)
				}
				if c.url != "https://example.com/refreshed" && r.Method != "link-header" {
					t.Errorf("link header method = %q", r.Method)
				}
			}
		}
		if !found {
			t.Errorf("missing header ref %s role %v; got %+v", c.url, c.role, refs)
		}
	}
	if got := (HeaderExtractor{}).Extract(ctx, nil, nil); got != nil {
		t.Errorf("nil headers should return nil, got %+v", got)
	}
	// Malformed Link values must not panic.
	bad := make(http.Header)
	bad.Add("Link", "garbage, <unterminated")
	_ = (HeaderExtractor{}).Extract(ctx, nil, bad)
}

func TestExtractSubdomains(t *testing.T) {
	src := []byte(`Visit https://API.example.com/v1, http://a.b.example.com:8080/x and example.com.
Ignore evil-example.com and badexample.com and example.com.evil.com.
Again api.example.com and sub.example.com.`)
	got := ExtractSubdomains(src, "example.com")
	want := []string{"api.example.com", "a.b.example.com", "sub.example.com"}
	if len(got) != len(want) {
		t.Fatalf("ExtractSubdomains = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("index %d = %q, want %q", i, got[i], want[i])
		}
	}
	if got := ExtractSubdomains(src, ""); got != nil {
		t.Errorf("empty domain should return nil, got %v", got)
	}
	if got := ExtractSubdomains([]byte("no hosts here"), "example.com"); len(got) != 0 {
		t.Errorf("expected none, got %v", got)
	}
}

func TestExtractAWSS3(t *testing.T) {
	src := []byte(`<a href="https://My-Bucket.s3.amazonaws.com/key/file.txt">x</a>
<img src="https://bucket2.s3-us-west-2.amazonaws.com/a.png">
<link href="https://bucket3.s3-website.eu-west-1.amazonaws.com/">
<code>s3.amazonaws.com/path/bucket/object s3://raw-bucket/foo</code>
<a href="https://evil-bucket.s3.amazonaws.com.evil.com/x">evil</a>`)
	got := ExtractAWSS3(src)
	want := map[string]bool{
		"my-bucket.s3.amazonaws.com":                 true,
		"bucket2.s3-us-west-2.amazonaws.com":         true,
		"bucket3.s3-website.eu-west-1.amazonaws.com": true,
		"s3.amazonaws.com/path/bucket/object":        true,
	}
	found := map[string]bool{}
	for _, g := range got {
		found[g] = true
		if g == "evil-bucket.s3.amazonaws.com" {
			t.Errorf("prefix match inside longer hostname must be rejected: %v", got)
		}
	}
	for w := range want {
		if !found[w] {
			t.Errorf("missing AWS S3 match %q in %v", w, got)
		}
	}
	if !found["s3://raw-bucket"] {
		t.Errorf("missing s3:// bucket in %v", got)
	}
}

func TestDetectKind(t *testing.T) {
	mustU := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		return u
	}
	cases := []struct {
		ct   string
		u    *url.URL
		body string
		want Kind
	}{
		{"text/html; charset=utf-8", mustU("https://x/a"), "", KindHTML},
		{"application/xhtml+xml", mustU("https://x/a"), "", KindHTML},
		{"text/css", mustU("https://x/a"), "", KindCSS},
		{"application/javascript", mustU("https://x/a"), "", KindJS},
		{"text/javascript; charset=utf-8", mustU("https://x/a"), "", KindJS},
		{"application/json", mustU("https://x/a"), "", KindJSONXML},
		{"application/json", mustU("https://x/app.js.map"), "", KindSourceMap},
		{"application/xml", mustU("https://x/a"), "", KindJSONXML},
		{"application/ld+json", mustU("https://x/a"), "", KindJSONXML},
		{"image/png", mustU("https://x/a.png"), "...", KindOther},
		{"application/pdf", mustU("https://x/a.html"), "...", KindOther},
		{"application/octet-stream", mustU("https://x/index.php"), "", KindHTML},
		{"text/plain", mustU("https://x/app.js"), "", KindJS},
		{"application/octet-stream", mustU("https://x/data.json"), "", KindJSONXML},
		{"", mustU("https://x/style.CSS"), "", KindCSS},
		{"", mustU("https://x/chunk.mjs"), "", KindJS},
		{"", mustU("https://x/app.js.map"), "", KindSourceMap},
		{"", mustU("https://x/page"), "<!DOCTYPE html><html><body>hi</body></html>", KindHTML},
		{"", mustU("https://x/doc"), "<?xml version=\"1.0\"?><urlset></urlset>", KindJSONXML},
		{"", mustU("https://x/blob"), "\x00\x01\x02\x03 binary", KindOther},
		{"", nil, "<html></html>", KindHTML},
	}
	for i, tc := range cases {
		if got := DetectKind(tc.ct, tc.u, []byte(tc.body)); got != tc.want {
			t.Errorf("case %d (%q, %v): DetectKind = %v, want %v", i, tc.ct, tc.u, got, tc.want)
		}
	}
}

func TestRoleForURL(t *testing.T) {
	cases := map[string]filter.Role{
		"https://x/app.js":     filter.RoleJS,
		"https://x/app.mjs":    filter.RoleJS,
		"https://x/app.cjs":    filter.RoleJS,
		"https://x/style.css":  filter.RoleCSS,
		"https://x/app.js.map": filter.RoleSourceMap,
		"https://x/page":       filter.RolePage,
		"https://x/data.json":  filter.RolePage,
	}
	for raw, want := range cases {
		u, _ := url.Parse(raw)
		if got := RoleForURL(u); got != want {
			t.Errorf("RoleForURL(%s) = %v, want %v", raw, got, want)
		}
	}
	if RoleForURL(nil) != filter.RolePage {
		t.Error("RoleForURL(nil) should be RolePage")
	}
}

type stubExtractor struct {
	name string
	refs []Reference
}

func (s stubExtractor) Name() string { return s.name }
func (s stubExtractor) Extract(_ Context, _ []byte, _ http.Header) []Reference {
	return s.refs
}

func TestRegistryCustomExtractors(t *testing.T) {
	reg := DefaultRegistry()
	ctx := testCtx(t, "https://example.com/page.html", true, true, true)

	// Default HTML extractor + universal HeaderExtractor both run.
	header := make(http.Header)
	header.Set("Link", `</from-header>; rel=prefetch`)
	refs := reg.Extract(KindHTML, ctx, []byte(`<a href="/from-body">x</a>`), header)
	if findRef(refs, "href", "a-href", "https://example.com/from-body") == nil {
		t.Errorf("HTML extractor did not run: %+v", refs)
	}
	if findRef(refs, "href", "link-header", "https://example.com/from-header") == nil {
		t.Errorf("universal header extractor did not run: %+v", refs)
	}

	// Custom extractor registration for one kind and universally.
	reg.Register(KindJS, stubExtractor{name: "custom-js", refs: []Reference{{
		URL: "https://example.com/custom-js", Type: result.TypeLinkFinder, Method: result.MethodJSAPI, Role: filter.RolePage,
	}}})
	reg.RegisterUniversal(stubExtractor{name: "custom-universal", refs: []Reference{{
		URL: "https://example.com/custom-universal", Type: result.TypeHref, Method: result.MethodLinkHeader, Role: filter.RoleRef,
	}}})
	jsRefs := reg.Extract(KindJS, ctx, []byte(`const x = "/ignored";`), nil)
	if findRef(jsRefs, "linkfinder", "js-api", "https://example.com/custom-js") == nil {
		t.Errorf("custom JS extractor output missing: %+v", jsRefs)
	}
	if findRef(jsRefs, "href", "link-header", "https://example.com/custom-universal") == nil {
		t.Errorf("custom universal extractor output missing: %+v", jsRefs)
	}
	// Custom JS-only extractor must not run for CSS.
	cssRefs := reg.Extract(KindCSS, ctx, []byte("a{background:url(/x.png)}"), nil)
	if findRef(cssRefs, "linkfinder", "js-api", "https://example.com/custom-js") != nil {
		t.Error("JS-only extractor ran for CSS kind")
	}
	if (*Registry)(nil).Extract(KindHTML, ctx, nil, nil) != nil {
		t.Error("nil registry should return nil refs")
	}
	reg.RegisterUniversal(nil)
	reg.Register(KindHTML, nil)
}

func BenchmarkExtractSubdomains(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&sb, "visit https://host%d.example.com/path and http://other%d.example.com/x ", i, i)
	}
	src := []byte(sb.String())
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if subs := ExtractSubdomains(src, "example.com"); len(subs) != 4000 {
			b.Fatalf("unexpected subdomain count: %d", len(subs))
		}
	}
}
