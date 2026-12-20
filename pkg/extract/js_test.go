package extract

import (
	"net/url"
	"strings"
	"testing"

	"github.com/lunalully/gospider-2026/pkg/filter"
)

func TestJSExtractorEndpoints(t *testing.T) {
	src := `
const a = "/api/v1/users";
const b = 'api/v2/items?limit=10';
const c = fetch(` + "`/v3/orders/${id}`" + `);
const d = "https://api.example.com/v1/token";
const e = "//cdn.example.com/static/chunk.js";
const f = "./relative/config.json";
const g = "../up/thing.php?x=1";
`
	ctx := allFlags(t, "https://example.com/static/js/app.js")
	refs := (JSExtractor{}).Extract(ctx, []byte(src), nil)

	// Root-relative API path.
	ref := findRef(refs, "linkfinder", "js-api", "https://example.com/api/v1/users")
	if ref == nil {
		t.Errorf("missing /api/v1/users: %+v", refs)
	} else if ref.Role != filter.RolePage || !ref.InheritDepth {
		t.Errorf("/api/v1/users role/inherit = %v/%v", ref.Role, ref.InheritDepth)
	}

	// Relative path: dual resolution (against the JS file location and site root).
	for _, want := range []string{
		"https://example.com/static/js/api/v2/items?limit=10",
		"https://example.com/api/v2/items?limit=10",
	} {
		r := findRef(refs, "linkfinder", "js-api", want)
		if r == nil {
			t.Errorf("missing dual-resolved %s", want)
		}
	}

	// Template literal with ${}: uses the static prefix.
	if findRef(refs, "linkfinder", "js-api", "https://example.com/v3/orders/") == nil {
		t.Errorf("missing template prefix /v3/orders/: %+v", refs)
	}

	// Absolute URL.
	if findRef(refs, "linkfinder", "js-url", "https://api.example.com/v1/token") == nil {
		t.Error("missing absolute URL")
	}
	// Protocol-relative URL, classified as JS asset role by extension.
	r := findRef(refs, "linkfinder", "js-url", "https://cdn.example.com/static/chunk.js")
	if r == nil {
		t.Error("missing protocol-relative URL")
	} else if r.Role != filter.RoleJS {
		t.Errorf("protocol-relative .js role = %v, want RoleJS", r.Role)
	}
	// Relative file paths resolve against both the source directory and root.
	for _, want := range []string{
		"https://example.com/static/js/relative/config.json",
		"https://example.com/relative/config.json",
		"https://example.com/static/up/thing.php?x=1", // ../up relative to /static/js/app.js
		"https://example.com/up/thing.php?x=1",
	} {
		if findRef(refs, "linkfinder", "js-path", want) == nil {
			t.Errorf("missing relative resolution %s; got %+v", want, refs)
		}
	}
	for _, r := range refs {
		if !r.InheritDepth {
			t.Errorf("JS reference %s should inherit depth", r.URL)
		}
	}
}

func TestJSExtractorGraphQL(t *testing.T) {
	src := `
const a = "https://example.com/graphql";
const b = "/api/graphql?query=x";
const c = "graphql";
const d = 'graphiql';
const e = "/v1/graphql/subscriptions";
`
	refs := (JSExtractor{}).Extract(allFlags(t, "https://example.com/static/app.js"), []byte(src), nil)
	for _, want := range []string{
		"https://example.com/graphql",
		"https://example.com/api/graphql?query=x",
		"https://example.com/static/graphql", // bare word resolved against JS dir
		"https://example.com/graphql",        // and site root (deduped with absolute /graphql)
		"https://example.com/graphiql",
		"https://example.com/static/graphiql",
		"https://example.com/v1/graphql/subscriptions",
	} {
		if findRef(refs, "graphql", "js-graphql", want) == nil {
			t.Errorf("missing graphql ref %s; got %+v", want, refs)
		}
	}
	for _, r := range refs {
		if r.Type != "graphql" {
			t.Errorf("unexpected non-graphql ref: %+v", r)
		}
	}
}

func TestJSExtractorWebSocketAndEventSource(t *testing.T) {
	src := `
const ws1 = new WebSocket("wss://example.com/socket");
const ws2 = new WebSocket("/ws");
const ws3 = new WebSocket('ws://example.com/raw');
let es = new EventSource("/events");
let es2 = new EventSource('https://stream.example.com/sse');
`
	refs := (JSExtractor{}).Extract(allFlags(t, "https://example.com/app/page.html"), []byte(src), nil)
	for _, want := range []string{
		"wss://example.com/socket",
		"ws://example.com/raw",
		"wss://example.com/ws", // https page -> wss scheme
	} {
		r := findRef(refs, "websocket", "js-websocket", want)
		if r == nil {
			t.Errorf("missing websocket ref %s; got %+v", want, refs)
		} else if r.Role != filter.RoleRef {
			t.Errorf("websocket role = %v, want RoleRef", r.Role)
		}
	}
	if findRef(refs, "linkfinder", "js-eventsource", "https://example.com/events") == nil {
		t.Errorf("missing eventsource ref /events; got %+v", refs)
	}
	if findRef(refs, "linkfinder", "js-eventsource", "https://stream.example.com/sse") == nil {
		t.Error("missing absolute eventsource ref")
	}
	// "/ws" must not leak as a generic linkfinder reference.
	if findRef(refs, "linkfinder", "js-path", "https://example.com/ws") != nil {
		t.Error("/ws was classified twice (websocket and linkfinder)")
	}

	// http page yields ws:// (not wss://).
	refsHTTP := (JSExtractor{}).Extract(allFlags(t, "http://example.com/app/"), []byte(`new WebSocket("/ws")`), nil)
	if findRef(refsHTTP, "websocket", "js-websocket", "ws://example.com/ws") == nil {
		t.Errorf("http page websocket should use ws://: %+v", refsHTTP)
	}
}

func TestJSExtractorSourceMaps(t *testing.T) {
	src := "console.log(1);\n//# sourceMappingURL=app.js.map\nfunction x(){}\n/*# sourceMappingURL=../maps/app.js.map */\n//# sourceMappingURL=data:application/json;base64,AAAA\n"
	refs := (JSExtractor{}).Extract(allFlags(t, "https://example.com/static/js/app.js"), []byte(src), nil)
	if findRef(refs, "sourcemap", "js-sourcemap", "https://example.com/static/js/app.js.map") == nil {
		t.Errorf("missing line source map ref: %+v", refs)
	}
	if findRef(refs, "sourcemap", "js-sourcemap", "https://example.com/static/maps/app.js.map") == nil {
		t.Errorf("missing block source map ref: %+v", refs)
	}
	if got := countMethod(refs, "js-sourcemap"); got != 2 {
		t.Errorf("source map refs = %d, want 2 (data: must be skipped)", got)
	}
	for _, r := range refs {
		if r.Type == "sourcemap" && r.Role != filter.RoleSourceMap {
			t.Errorf("source map role = %v", r.Role)
		}
	}

	// Disabled via context flag.
	off := testCtx(t, "https://example.com/static/js/app.js", true, true, false)
	if got := (JSExtractor{}).Extract(off, []byte(src), nil); len(got) != 0 {
		t.Errorf("source maps disabled should produce no refs, got %+v", got)
	}
}

func TestJSExtractorEscapes(t *testing.T) {
	src := `var a = "\u002fapi\u002fusers";
var b = "\/api\/v1\/escaped";
var c = "\x2fapi\x2fhex";
var d = "https://example.com/search?a=1\u0026b=2";
var e = ` + "`https://example.com/tpl`" + `;
`
	refs := (JSExtractor{}).Extract(allFlags(t, "https://example.com/app.js"), []byte(src), nil)
	for _, want := range []struct{ typ, method, url string }{
		{"linkfinder", "js-api", "https://example.com/api/users"},
		{"linkfinder", "js-api", "https://example.com/api/v1/escaped"},
		{"linkfinder", "js-api", "https://example.com/api/hex"},
		{"linkfinder", "js-url", "https://example.com/search?a=1&b=2"},
		{"linkfinder", "js-url", "https://example.com/tpl"},
	} {
		if findRef(refs, want.typ, want.method, want.url) == nil {
			t.Errorf("missing escaped discovery %s; got %+v", want.url, refs)
		}
	}
}

func TestJSExtractorFalsePositives(t *testing.T) {
	// None of these strings should become references.
	src := `const a = "text/html";
const b = "application/json; charset=utf-8";
const c = "mailto:user@example.com";
const d = "javascript:void(0)";
const e = "data:image/png;base64,AAAA";
const f = "webpack:///./src/App.js";
const g = "chrome-extension://abc/x.js";
const h = "#section";
const i = "hello world";
const j = "2024/01/02";
const k = "/g";
const l = "GET/POST";
const m = "a/b";
const n = "user.name@example.com";
const o = "https://";
const p = "//";
const q = "blob:https://example.com/uuid";
const r = "file:///etc/passwd";
`
	refs := (JSExtractor{}).Extract(allFlags(t, "https://example.com/app.js"), []byte(src), nil)
	if len(refs) != 0 {
		t.Errorf("expected no references from false-positive corpus, got %+v", refs)
	}
}

func TestJSExtractorDedupeOrderAndLargeLiterals(t *testing.T) {
	huge := strings.Repeat("a", 3000)
	src := `const a = "/api/first"; const b = "/api/first"; const c = "/api/second"; const d = "` + huge + `/ignored";`
	refs := (JSExtractor{}).Extract(allFlags(t, "https://example.com/app.js"), []byte(src), nil)
	if len(refs) != 2 {
		t.Fatalf("expected 2 deduped refs, got %d: %+v", len(refs), refs)
	}
	if refs[0].URL != "https://example.com/api/first" || refs[1].URL != "https://example.com/api/second" {
		t.Errorf("unexpected order: %+v", refs)
	}
}

func TestJSExtractorJSONAndXMLInput(t *testing.T) {
	jsonBody := `{"next":"/api/v2/next","docs":"https://example.com/docs/index.html","related":["api/items.json"]}`
	refs := (JSExtractor{}).Extract(allFlags(t, "https://example.com/api/root.json"), []byte(jsonBody), nil)
	if findRef(refs, "linkfinder", "js-api", "https://example.com/api/v2/next") == nil {
		t.Errorf("JSON endpoint not extracted: %+v", refs)
	}
	if findRef(refs, "linkfinder", "js-url", "https://example.com/docs/index.html") == nil {
		t.Error("JSON absolute URL not extracted")
	}
	// Relative JSON value resolves against the JSON file's directory and the root.
	if findRef(refs, "linkfinder", "js-api", "https://example.com/api/api/items.json") == nil ||
		findRef(refs, "linkfinder", "js-api", "https://example.com/api/items.json") == nil {
		t.Errorf("relative JSON path dual resolution missing: %+v", refs)
	}

	xmlBody := `<rss><link href="/api/rss.xml"/><guid>https://example.com/post/1</guid></rss>`
	refsXML := (JSExtractor{}).Extract(allFlags(t, "https://example.com/feed.xml"), []byte(xmlBody), nil)
	if findRef(refsXML, "linkfinder", "js-api", "https://example.com/api/rss.xml") == nil {
		t.Errorf("XML path not extracted: %+v", refsXML)
	}
}

func TestJSExtractorMalformed(t *testing.T) {
	// Unterminated strings / escapes must not panic.
	inputs := []string{`"unterminated`, `'unterminated`, "`unterminated", `\`, `\u12`, `\xZZ`, `""`, `''`, "``", "const x = \x00\x01\x02;"}
	for _, in := range inputs {
		_ = (JSExtractor{}).Extract(allFlags(t, "https://example.com/app.js"), []byte(in), nil)
	}
	if got := (JSExtractor{}).Extract(allFlags(t, "https://example.com/app.js"), nil, nil); got != nil {
		t.Errorf("nil body should return nil, got %v", got)
	}
}

func BenchmarkJSExtractor(b *testing.B) {
	// A realistic-ish minified bundle (~30 KB) with many strings.
	var sb strings.Builder
	for i := 0; i < 300; i++ {
		sb.WriteString(`function f` + string(rune('a'+i%26)) + `(){return fetch("/api/v1/resource/` + strings.Repeat("x", 8) + `",{method:"GET"})&&"text/html"!=="application/json"};;`)
	}
	src := []byte(sb.String())
	srcU, _ := url.Parse("https://example.com/static/app.js")
	rootU, _ := url.Parse("https://example.com/")
	ctx := Context{
		SourceURL:        srcU,
		BaseURL:          srcU,
		SiteRoot:         rootU,
		EnableSourceMaps: true,
	}
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if refs := (JSExtractor{}).Extract(ctx, src, nil); len(refs) == 0 {
			b.Fatal("no refs")
		}
	}
}
