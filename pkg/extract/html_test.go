package extract

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

func testCtx(t *testing.T, source string, js, css, maps bool) Context {
	t.Helper()
	u, err := url.Parse(source)
	if err != nil {
		t.Fatalf("parse %q: %v", source, err)
	}
	return Context{
		SourceURL:        u,
		BaseURL:          u,
		SiteRoot:         urlutil.BaseOrigin(u),
		EnableJS:         js,
		EnableCSS:        css,
		EnableSourceMaps: maps,
	}
}

func allFlags(t *testing.T, source string) Context {
	return testCtx(t, source, true, true, true)
}

func findRef(refs []Reference, typ, method, url string) *Reference {
	for i := range refs {
		if refs[i].Type == typ && refs[i].Method == method && refs[i].URL == url {
			return &refs[i]
		}
	}
	return nil
}

func countMethod(refs []Reference, method string) int {
	n := 0
	for _, r := range refs {
		if r.Method == method {
			n++
		}
	}
	return n
}

func TestHTMLExtractorLinksAndResources(t *testing.T) {
	body := `<!doctype html><html><head>
<link rel="canonical" href="/canonical">
<link rel="icon" href="/favicon.ico">
<link rel="preconnect" href="//cdn.example.net">
<link rel="stylesheet" href="/assets/site.css">
<link rel="modulepreload" href="/assets/mod.js">
<link rel="preload" href="/assets/font.css" as="style">
<link rel="preload" href="/assets/app.js" as="script">
<link rel="preload" href="/assets/data.bin" as="fetch">
<link rel="prefetch" href="/next-page">
<link rel="manifest" href="/manifest.webmanifest">
<link rel="alternate" href="/feed.xml">
<script src="/assets/app.js"></script>
</head><body>
<a href="/about.html">About</a>
<area href="/map/area">
<iframe src="/embed/frame"></iframe>
<frame src="/legacy/frame">
<img src="/img/logo.png" srcset="/img/a.png 1x, /img/b.png 2x">
<source src="/media/clip.mp4" srcset="/media/clip.webm 480w">
<video src="/media/movie.mp4" poster="/media/poster.jpg"></video>
<audio src="/media/sound.mp3"></audio>
<track src="/media/subs.vtt">
<embed src="/media/plugin.swf">
<object data="/media/object.pdf"></object>
<input type="image" src="/img/button.png">
</body></html>`
	refs := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/dir/page.html"), []byte(body), nil)

	cases := []struct {
		typ, method, url string
		role             filter.Role
	}{
		{"href", "link-canonical", "https://example.com/canonical", filter.RoleRef},
		{"href", "link-icon", "https://example.com/favicon.ico", filter.RoleRef},
		{"href", "link-preconnect", "https://cdn.example.net/", filter.RoleRef},
		{"href", "link-stylesheet", "https://example.com/assets/site.css", filter.RoleCSS},
		{"javascript", "link-modulepreload", "https://example.com/assets/mod.js", filter.RoleJS},
		{"href", "link-preload", "https://example.com/assets/font.css", filter.RoleCSS},
		{"href", "link-preload", "https://example.com/assets/app.js", filter.RoleJS},
		{"href", "link-preload", "https://example.com/assets/data.bin", filter.RoleRef},
		{"href", "link-href", "https://example.com/next-page", filter.RolePage},
		{"href", "link-manifest", "https://example.com/manifest.webmanifest", filter.RoleRef},
		{"href", "link-alternate", "https://example.com/feed.xml", filter.RoleRef},
		{"javascript", "script-src", "https://example.com/assets/app.js", filter.RoleJS},
		{"href", "a-href", "https://example.com/about.html", filter.RolePage},
		{"href", "area-href", "https://example.com/map/area", filter.RolePage},
		{"href", "iframe-src", "https://example.com/embed/frame", filter.RolePage},
		{"href", "frame-src", "https://example.com/legacy/frame", filter.RolePage},
		{"href", "img-src", "https://example.com/img/logo.png", filter.RoleRef},
		{"href", "img-srcset", "https://example.com/img/a.png", filter.RoleRef},
		{"href", "img-srcset", "https://example.com/img/b.png", filter.RoleRef},
		{"href", "source-src", "https://example.com/media/clip.mp4", filter.RoleRef},
		{"href", "source-srcset", "https://example.com/media/clip.webm", filter.RoleRef},
		{"href", "video-src", "https://example.com/media/movie.mp4", filter.RoleRef},
		{"href", "video-poster", "https://example.com/media/poster.jpg", filter.RoleRef},
		{"href", "audio-src", "https://example.com/media/sound.mp3", filter.RoleRef},
		{"href", "track-src", "https://example.com/media/subs.vtt", filter.RoleRef},
		{"href", "embed-src", "https://example.com/media/plugin.swf", filter.RoleRef},
		{"href", "object-data", "https://example.com/media/object.pdf", filter.RoleRef},
		{"href", "input-src", "https://example.com/img/button.png", filter.RoleRef},
	}
	for _, tc := range cases {
		ref := findRef(refs, tc.typ, tc.method, tc.url)
		if ref == nil {
			t.Errorf("missing reference %s/%s %s", tc.typ, tc.method, tc.url)
			continue
		}
		if ref.Role != tc.role {
			t.Errorf("%s/%s %s role = %v, want %v", tc.typ, tc.method, tc.url, ref.Role, tc.role)
		}
		if ref.InheritDepth {
			t.Errorf("HTML attribute reference %s should not inherit depth (only inline JS/CSS refs do)", ref.URL)
		}
	}
	if len(refs) != len(cases) {
		t.Errorf("reference count = %d, want %d (possible duplicates or extras)", len(refs), len(cases))
	}
}

func TestHTMLExtractorForms(t *testing.T) {
	body := `<html><body>
<form action="/submit" method="post"><input name="q"></form>
<form action="upload.php" enctype="multipart/form-data"><input type="file" name="f"></form>
<form><input name="noaction"></form>
<form><input type="file"></form>
<input type="file" name="orphan">
</body></html>`
	refs := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/dir/page.html"), []byte(body), nil)

	// Regression: GoSpider v1 emitted the page URL for forms instead of the action.
	if findRef(refs, "form", "form-action", "https://example.com/submit") == nil {
		t.Error("form action /submit not emitted correctly")
	}
	if findRef(refs, "form", "form-action", "https://example.com/dir/upload.php") == nil {
		t.Error("relative form action upload.php not resolved")
	}
	if findRef(refs, "upload-form", "form-upload", "https://example.com/dir/upload.php") == nil {
		t.Error("upload form must use its action URL")
	}
	// Form without action but with file input falls back to the page URL.
	if findRef(refs, "upload-form", "form-upload", "https://example.com/dir/page.html") == nil {
		t.Error("upload form without action should fall back to page URL")
	}
	// Orphan file input outside a form.
	if findRef(refs, "upload-form", "file-input", "https://example.com/dir/page.html") == nil {
		t.Error("orphan file input not emitted")
	}
	if findRef(refs, "form", "form-action", "https://example.com/dir/page.html") != nil {
		t.Error("form without action or file input should not be emitted")
	}
	for _, r := range refs {
		if r.Role != filter.RoleRef {
			t.Errorf("form references must be reference-only (never auto-submitted), got role %v for %s", r.Role, r.URL)
		}
	}
}

func TestHTMLExtractorMetaRefresh(t *testing.T) {
	body := `<html><head>
<meta http-equiv="refresh" content="0; url=/next">
<meta http-equiv="Refresh" content="5;URL='/quoted'">
<meta http-equiv="refresh" content="3; /lenient">
<meta http-equiv="refresh" content="0;url=https://other.example/x">
<meta http-equiv="refresh" content="5">
<meta http-equiv="refresh" content="0; url=">
</head></html>`
	refs := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/a/b.html"), []byte(body), nil)
	for _, want := range []string{
		"https://example.com/next",
		"https://example.com/quoted",
		"https://example.com/lenient",
		"https://other.example/x",
	} {
		ref := findRef(refs, "href", "meta-refresh", want)
		if ref == nil {
			t.Errorf("missing meta refresh target %s", want)
			continue
		}
		if ref.Role != filter.RolePage {
			t.Errorf("meta refresh role = %v, want page", ref.Role)
		}
	}
	if got := countMethod(refs, "meta-refresh"); got != 4 {
		t.Errorf("meta-refresh refs = %d, want 4", got)
	}
}

func TestHTMLExtractorSkipsUnsupported(t *testing.T) {
	body := `<a href="javascript:alert(1)">x</a>
<a href="mailto:a@example.com">m</a>
<a href="tel:+123">t</a>
<a href="data:text/html,hi">d</a>
<a href="#top">frag</a>
<a href="">empty</a>
<a href="   ">space</a>
<img src="data:image/png;base64,AAAA">
<a href="/valid%zz">bad-escape</a>
<a href="/ok">ok</a>`
	refs := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/"), []byte(body), nil)
	if len(refs) != 1 || refs[0].URL != "https://example.com/ok" {
		t.Errorf("expected only /ok reference, got %+v", refs)
	}
}

func TestHTMLExtractorBaseHref(t *testing.T) {
	body := `<html><head>
<base href="https://cdn.example.com/assets/">
<base href="https://ignored.example.com/">
</head><body><a href="doc.html">doc</a><img src="/abs.png"></body></html>`
	refs := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/dir/page.html"), []byte(body), nil)
	if findRef(refs, "href", "a-href", "https://cdn.example.com/assets/doc.html") == nil {
		t.Errorf("first <base href> not applied: %+v", refs)
	}
	if findRef(refs, "href", "img-src", "https://cdn.example.com/abs.png") == nil {
		t.Errorf("absolute path should resolve against base origin: %+v", refs)
	}
}

func TestHTMLExtractorInlineJSAndCSS(t *testing.T) {
	body := `<html><head>
<style>.hero { background: url("/img/hero.png"); } @import "theme.css";</style>
<script>fetch("/api/v1/users"); new WebSocket("/ws");</script>
<script type="application/json">{"endpoint": "/api/v2/config"}</script>
<script type="text/template"><a href="/not-a-real-link">x</a></script>
</head><body>
<div style="background-image: url('/img/inline.png')">hi</div>
<script src="/external.js"></script>
</body></html>`

	refs := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/app/"), []byte(body), nil)
	checks := []struct {
		typ, method, url string
		inherit          bool
	}{
		{"css", "css-url", "https://example.com/img/hero.png", true},
		{"css", "css-import", "https://example.com/app/theme.css", true},
		{"linkfinder", "js-api", "https://example.com/api/v1/users", true},
		{"websocket", "js-websocket", "wss://example.com/ws", true},
		{"linkfinder", "js-api", "https://example.com/api/v2/config", true},
		{"css", "css-url", "https://example.com/img/inline.png", true},
		{"javascript", "script-src", "https://example.com/external.js", false},
	}
	for _, c := range checks {
		ref := findRef(refs, c.typ, c.method, c.url)
		if ref == nil {
			t.Errorf("missing %s/%s %s", c.typ, c.method, c.url)
			continue
		}
		if ref.InheritDepth != c.inherit {
			t.Errorf("%s inheritDepth = %v, want %v", c.url, ref.InheritDepth, c.inherit)
		}
	}
	if findRef(refs, "href", "a-href", "https://example.com/not-a-real-link") != nil {
		t.Error("text/template script content must not be parsed")
	}

	// Disabling JS/CSS skips inline extraction but keeps element references.
	noJS := testCtx(t, "https://example.com/app/", false, false, false)
	refsOff := (HTMLExtractor{}).Extract(noJS, []byte(body), nil)
	if findRef(refsOff, "linkfinder", "js-api", "https://example.com/api/v1/users") != nil {
		t.Error("inline JS must be ignored when EnableJS=false")
	}
	if findRef(refsOff, "css", "css-url", "https://example.com/img/hero.png") != nil {
		t.Error("inline CSS must be ignored when EnableCSS=false")
	}
	if findRef(refsOff, "javascript", "script-src", "https://example.com/external.js") == nil {
		t.Error("external script reference should still be emitted when JS is disabled")
	}
}

func TestHTMLExtractorSrcsetDataURLs(t *testing.T) {
	body := `<img srcset="data:image/png;base64,AAAA 1x, /small.png 1x, /large.png 2x">`
	refs := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/"), []byte(body), nil)
	if len(refs) != 2 {
		t.Fatalf("expected 2 srcset refs, got %+v", refs)
	}
	if findRef(refs, "href", "img-srcset", "https://example.com/small.png") == nil ||
		findRef(refs, "href", "img-srcset", "https://example.com/large.png") == nil {
		t.Errorf("unexpected srcset refs: %+v", refs)
	}
}

func TestHTMLExtractorMalformedAndGarbage(t *testing.T) {
	// Unclosed tags and unclosed script must still yield discoveries without panic.
	malformed := `<html><body><a href="/ok">x<div><span><script>fetch("/api/x")
`
	refs := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/"), []byte(malformed), nil)
	if findRef(refs, "href", "a-href", "https://example.com/ok") == nil {
		t.Error("link in malformed HTML not extracted")
	}
	if findRef(refs, "linkfinder", "js-api", "https://example.com/api/x") == nil {
		t.Errorf("unclosed inline script not processed: %+v", refs)
	}

	// Binary garbage must not panic.
	garbage := make([]byte, 4096)
	for i := range garbage {
		garbage[i] = byte(i * 7)
	}
	_ = (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/"), garbage, nil)
	if got := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/"), nil, nil); got != nil {
		t.Errorf("empty body should return nil, got %v", got)
	}
}

func TestHTMLExtractorDedupeAndOrder(t *testing.T) {
	body := `<a href="/a">1</a><a href="/a">2</a><a href="/b">3</a><img src="/a"><a href="/a">4</a>`
	refs := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/"), []byte(body), nil)
	if len(refs) != 3 {
		t.Fatalf("expected 3 refs (a-href /a, a-href /b, img-src /a), got %+v", refs)
	}
	if refs[0].URL != "https://example.com/a" || refs[0].Method != "a-href" ||
		refs[1].URL != "https://example.com/b" ||
		refs[2].URL != "https://example.com/a" || refs[2].Method != "img-src" {
		t.Errorf("unexpected order/dedupe: %+v", refs)
	}
	// Determinism across repeated runs.
	for i := 0; i < 5; i++ {
		again := (HTMLExtractor{}).Extract(allFlags(t, "https://example.com/"), []byte(body), nil)
		if len(again) != len(refs) {
			t.Fatalf("non-deterministic length")
		}
		for j := range again {
			if again[j] != refs[j] {
				t.Fatalf("non-deterministic output at %d: %+v vs %+v", j, again[j], refs[j])
			}
		}
	}
}

func TestParseRefreshValue(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"0; url=/next", "/next", true},
		{"5;URL='/quoted'", "/quoted", true},
		{`0;url="https://x.example/a"`, "https://x.example/a", true},
		{"3; /lenient", "/lenient", true},
		{"5", "", false},
		{"0; url=", "", false},
		{"", "", false},
		{"0; url=  ", "", false},
	}
	for _, tc := range cases {
		got, ok := ParseRefreshValue(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseRefreshValue(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func BenchmarkHTMLExtractor(b *testing.B) {
	var sb strings.Builder
	sb.WriteString(`<!doctype html><html><head><base href="https://example.com/app/"><link rel="stylesheet" href="/s.css"><script src="/app.js"></script></head><body>`)
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&sb, `<a href="/page/%d?x=%d">link</a><img src="/img/%d.png" srcset="/img/%d-2x.png 2x">`, i, i, i, i)
	}
	sb.WriteString(`<form action="/submit"><input type="file" name="f"></form><script>fetch("/api/v1/users");</script></body></html>`)
	body := []byte(sb.String())
	ctx := Context{
		SourceURL: mustTestURL(b, "https://example.com/app/index.html"),
		BaseURL:   mustTestURL(b, "https://example.com/app/index.html"),
		SiteRoot:  mustTestURL(b, "https://example.com/"),
		EnableJS:  true, EnableCSS: true, EnableSourceMaps: true,
	}
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if refs := (HTMLExtractor{}).Extract(ctx, body, nil); len(refs) < 100 {
			b.Fatalf("expected >100 refs, got %d", len(refs))
		}
	}
}

func mustTestURL(tb testing.TB, raw string) *url.URL {
	tb.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		tb.Fatalf("parse %q: %v", raw, err)
	}
	return u
}
