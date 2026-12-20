package crawler

import (
	"compress/gzip"
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/passive"
)

func TestJSDiscoveryAssetsAndDepth(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head>
<script src="/static/app.js"></script>
<link rel="stylesheet" href="/static/style.css">
</head><body>
<a href="/page2">p2</a>
<script>fetch("/api/inline");</script>
</body></html>`))
		case "/static/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte("fetch(\"/api/v1/items\");const g=\"/graphql\";new WebSocket(\"/ws\");\n//# sourceMappingURL=app.js.map\n"))
		case "/static/app.js.map":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":3,"sources":["webpack:///./src/App.js"]}`))
		case "/static/style.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte(`@import "theme.css"; body{background:url(/img/bg.png)}`))
		case "/static/theme.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte("body{}"))
		case "/page2":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<a href="/deep">deep</a>`))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("ok"))
		}
	})

	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 1, Workers: 4,
		EnableJS: true, EnableCSS: true, EnableSourceMaps: true})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}

	// Verified results at depth 1: seed, assets and JS-discovered endpoints.
	verified := []struct {
		url, method string
		depth       int
	}{
		{"http://site.test/", "seed", 1},
		{"http://site.test/static/app.js", "script-src", 1},
		{"http://site.test/static/style.css", "link-stylesheet", 1},
		{"http://site.test/api/inline", "js-api", 1},
		{"http://site.test/api/v1/items", "js-api", 1},
		{"http://site.test/graphql", "js-graphql", 1},
		{"http://site.test/static/app.js.map", "js-sourcemap", 1},
		{"http://site.test/static/theme.css", "css-import", 1},
	}
	for _, want := range verified {
		r := findResult(out.results, "url", want.method, want.url)
		if r == nil || !r.Verified || r.Depth != want.depth || r.StatusCode != 200 {
			t.Errorf("verified result %s (%s, depth %d) wrong: %+v", want.url, want.method, want.depth, r)
		}
	}
	// References discovered from assets and inline content.
	refs := []struct {
		typ, method, url, source string
		depth                    int
	}{
		{"href", "a-href", "http://site.test/page2", "http://site.test/", 2},
		{"linkfinder", "js-api", "http://site.test/api/inline", "http://site.test/", 1},
		{"linkfinder", "js-api", "http://site.test/api/v1/items", "http://site.test/static/app.js", 1},
		{"graphql", "js-graphql", "http://site.test/graphql", "http://site.test/static/app.js", 1},
		{"websocket", "js-websocket", "ws://site.test/ws", "http://site.test/static/app.js", 1},
		{"sourcemap", "js-sourcemap", "http://site.test/static/app.js.map", "http://site.test/static/app.js", 1},
		{"sourcemap", "sourcemap-source", "http://site.test/src/App.js", "http://site.test/static/app.js.map", 1},
		{"css", "css-import", "http://site.test/static/theme.css", "http://site.test/static/style.css", 1},
		{"css", "css-url", "http://site.test/img/bg.png", "http://site.test/static/style.css", 1},
	}
	for _, want := range refs {
		r := findResult(out.results, want.typ, want.method, want.url)
		if r == nil {
			t.Errorf("missing reference %s/%s %s", want.typ, want.method, want.url)
			continue
		}
		if r.Verified || r.Source != want.source || r.Depth != want.depth {
			t.Errorf("reference %s fields wrong: %+v (want source=%s depth=%d)", want.url, r, want.source, want.depth)
		}
	}
	// Depth-2 navigation and reference-only assets must not be fetched.
	if e.hits.countOf("/page2") != 0 || e.hits.countOf("/img/bg.png") != 0 || e.hits.countOf("/ws") != 0 {
		t.Errorf("depth/role violation: page2=%d bg=%d ws=%d", e.hits.countOf("/page2"), e.hits.countOf("/img/bg.png"), e.hits.countOf("/ws"))
	}
	if out.stats.Errors != 0 {
		t.Errorf("unexpected fetch errors: %d", out.stats.Errors)
	}

	// Depth 2 fetches /page2 but not /deep.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, EnableJS: true, EnableCSS: true, EnableSourceMaps: true})
	page2 := findResult(out.results, "url", "a-href", "http://site.test/page2")
	if page2 == nil || page2.Depth != 2 || !page2.Verified {
		t.Errorf("/page2 should be fetched at depth 2: %+v", page2)
	}
	deepRef := findResult(out.results, "href", "a-href", "http://site.test/deep")
	if deepRef == nil || deepRef.Depth != 3 || deepRef.Verified {
		t.Errorf("/deep should be depth-3 reference: %+v", deepRef)
	}
	if e.hits.countOf("/deep") != 0 {
		t.Error("/deep fetched beyond depth limit")
	}
}

func TestJSAndCSSFeatureGating(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<script src="/app.js"></script><link rel="stylesheet" href="/style.css"><script>fetch("/api/inline")</script>`))
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte("fetch(\"/api/from-js\");\n//# sourceMappingURL=app.js.map\n"))
		case "/app.js.map":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":3,"sources":["/src/a.js"]}`))
		case "/style.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte("body{background:url(/img/x.png)}"))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("ok"))
		}
	})

	// JS disabled: JS asset and inline scripts are not fetched/analyzed, but the
	// script element reference is still reported. CSS keeps working.
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 1, EnableJS: false, EnableCSS: true, EnableSourceMaps: true})
	if e.hits.countOf("/app.js") != 0 || e.hits.countOf("/app.js.map") != 0 || e.hits.countOf("/api/inline") != 0 || e.hits.countOf("/api/from-js") != 0 {
		t.Errorf("JS fetched despite EnableJS=false: %v", e.hits.orderList())
	}
	if e.hits.countOf("/style.css") != 1 {
		t.Error("CSS stylesheet should still be fetched with EnableCSS=true")
	}
	jsRef := findResult(out.results, "javascript", "script-src", "http://site.test/app.js")
	if jsRef == nil || jsRef.Verified {
		t.Errorf("script reference should be unverified when JS disabled: %+v", jsRef)
	}
	if findResult(out.results, "linkfinder", "js-api", "http://site.test/api/inline") != nil ||
		findResult(out.results, "linkfinder", "js-api", "http://site.test/api/from-js") != nil ||
		findResult(out.results, "sourcemap", "js-sourcemap", "http://site.test/app.js.map") != nil {
		t.Error("JS results emitted with EnableJS=false")
	}
	if findResult(out.results, "css", "css-url", "http://site.test/img/x.png") == nil {
		t.Error("CSS extraction missing with EnableCSS=true")
	}

	// CSS disabled: stylesheet not fetched/analyzed; JS works; source maps off.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 1, EnableJS: true, EnableCSS: false, EnableSourceMaps: false})
	if e.hits.countOf("/style.css") != 0 {
		t.Error("stylesheet fetched with EnableCSS=false")
	}
	if e.hits.countOf("/app.js") != 1 || e.hits.countOf("/api/from-js") != 1 {
		t.Error("JS discovery broken with CSS disabled")
	}
	if e.hits.countOf("/app.js.map") != 0 {
		t.Error("source map fetched with EnableSourceMaps=false")
	}
	if findResult(out.results, "sourcemap", "js-sourcemap", "http://site.test/app.js.map") != nil {
		t.Error("source map reference emitted with EnableSourceMaps=false")
	}
	if findResult(out.results, "css", "css-url", "http://site.test/img/x.png") != nil {
		t.Error("CSS result emitted with EnableCSS=false")
	}
	if findResult(out.results, "linkfinder", "js-api", "http://site.test/api/from-js") == nil {
		t.Error("JS extraction missing")
	}
}

func TestRobotsIntegration(t *testing.T) {
	e := newEnv(t)
	robotsBody := "User-agent: *\n" +
		"Disallow: /secret\n" +
		"Allow: /public\n" +
		"Disallow: /wild/*.php\n" +
		"Disallow:\n" +
		"Sitemap: http://site.test/sitemap.xml\n"
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(robotsBody))
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<a href="/secret">s</a><a href="/public">p</a><a href="/other">o</a><a href="/wild/x.php">w</a>`))
		case "/secret", "/public", "/other", "/wild/x.php":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("page"))
		default:
			http.NotFound(w, r)
		}
	})

	// Run A: robots discovery on, respect off.
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 1, Robots: true})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	if e.hits.countOf("/robots.txt") != 1 {
		t.Errorf("robots.txt hits = %d", e.hits.countOf("/robots.txt"))
	}
	// Robots entries are verified seeds at depth 1.
	for _, want := range []struct{ method, url string }{
		{"robots-disallow", "http://site.test/secret"},
		{"robots-allow", "http://site.test/public"},
	} {
		r := findResult(out.results, "robots", want.method, want.url)
		if r == nil || r.Verified || r.Depth != 1 || r.Source != "http://site.test/robots.txt" {
			t.Errorf("robots reference %s wrong: %+v", want.url, r)
		}
		if !hasVerified(out.results, want.url) {
			t.Errorf("robots entry %s was not crawled at depth 1", want.url)
		}
	}
	// Wildcard rules are reported but never requested.
	wild := findResult(out.results, "robots", "robots-disallow", "http://site.test/wild/%2A.php")
	if wild == nil || wild.Verified {
		t.Errorf("wildcard robots rule wrong: %+v", wild)
	}
	if e.hits.countOf("/wild/x.php") != 0 {
		t.Error("wildcard disallow path was requested")
	}
	// Sitemap directive reported but not fetched when --sitemap is off.
	if findResult(out.results, "robots", "robots-sitemap", "http://site.test/sitemap.xml") == nil {
		t.Error("robots Sitemap directive not reported")
	}
	if e.hits.countOf("/sitemap.xml") != 0 {
		t.Error("sitemap fetched despite Sitemap=false")
	}
	// /other is depth 2 via href; MaxDepth=1 does not fetch it.
	if e.hits.countOf("/other") != 0 || e.hits.countOf("/secret") != 1 || e.hits.countOf("/public") != 1 {
		t.Errorf("hits wrong: secret=%d public=%d other=%d", e.hits.countOf("/secret"), e.hits.countOf("/public"), e.hits.countOf("/other"))
	}

	// Run B: robots discovery + RespectRobots: disallowed paths are not crawled.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Robots: true, RespectRobots: true})
	if e.hits.countOf("/secret") != 0 {
		t.Error("RespectRobots crawled disallowed /secret")
	}
	if e.hits.countOf("/public") != 1 || e.hits.countOf("/other") != 1 {
		t.Errorf("RespectRobots blocked allowed pages: public=%d other=%d", e.hits.countOf("/public"), e.hits.countOf("/other"))
	}
	if hasVerified(out.results, "http://site.test/secret") {
		t.Error("disallowed /secret emitted as verified URL")
	}
	if findResult(out.results, "robots", "robots-disallow", "http://site.test/secret") == nil {
		t.Error("robots rule reference should still be emitted under RespectRobots")
	}

	// Run C: robots disabled entirely.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 1, Robots: false})
	if e.hits.countOf("/robots.txt") != 0 {
		t.Error("robots.txt fetched with Robots=false")
	}
	if len(resultsByType(out.results, "robots")) != 0 {
		t.Error("robots results emitted with Robots=false")
	}

	// Run D: RespectRobots without emitting robots rules still fetches robots.txt
	// to build the matcher and blocks disallowed links.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Robots: false, RespectRobots: true})
	if e.hits.countOf("/robots.txt") != 1 {
		t.Errorf("robots.txt should be fetched for RespectRobots, hits=%d", e.hits.countOf("/robots.txt"))
	}
	if len(resultsByType(out.results, "robots")) != 0 {
		t.Error("robots references emitted with Robots=false")
	}
	if e.hits.countOf("/secret") != 0 || e.hits.countOf("/public") != 1 || e.hits.countOf("/other") != 1 {
		t.Errorf("RespectRobots(matcher only) hits: secret=%d public=%d other=%d", e.hits.countOf("/secret"), e.hits.countOf("/public"), e.hits.countOf("/other"))
	}
}

func TestSitemapIntegration(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nSitemap: http://site.test/from-robots-sitemap.xml\n"))
		case "/sitemap.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<sitemap><loc>http://site.test/child-sitemap.xml</loc></sitemap>
<sitemap><loc>http://external.test/ext-sitemap.xml</loc></sitemap>
</sitemapindex>`))
		case "/child-sitemap.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<url><loc>http://site.test/from-child</loc></url>
<url><loc>/from-child-relative</loc></url>
</urlset>`))
		case "/from-robots-sitemap.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<urlset><url><loc>http://site.test/from-robots</loc></url></urlset>`))
		case "/sitemap.xml.gz":
			w.Header().Set("Content-Type", "application/gzip")
			zw := gzip.NewWriter(w)
			_, _ = zw.Write([]byte(`<urlset><url><loc>http://site.test/from-gzip</loc></url></urlset>`))
			_ = zw.Close()
		case "/sitemap_news.xml", "/sitemap", "/sitemap_index.xml", "/sitemap-index.xml", "/sitemapindex.xml",
			"/sitemap-news.xml", "/post-sitemap.xml", "/page-sitemap.xml", "/portfolio-sitemap.xml",
			"/home_slider-sitemap.xml", "/category-sitemap.xml", "/author-sitemap.xml", "/sitemap_index.xml.gz":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>not a sitemap</html>"))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("ok"))
		}
	})
	// External sitemap host: mapped but must never be contacted.
	e.server("external.test", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<urlset><url><loc>http://external.test/should-not-be-crawled</loc></url></urlset>`))
	})

	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 1, Workers: 4, Robots: true, Sitemap: true})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	wantSitemapRefs := []struct{ method, url, source string }{
		{"sitemap-index", "http://site.test/child-sitemap.xml", "http://site.test/sitemap.xml"},
		{"sitemap-index", "http://external.test/ext-sitemap.xml", "http://site.test/sitemap.xml"},
		{"sitemap", "http://site.test/from-child", "http://site.test/child-sitemap.xml"},
		{"sitemap", "http://site.test/from-child-relative", "http://site.test/child-sitemap.xml"},
		{"sitemap", "http://site.test/from-robots", "http://site.test/from-robots-sitemap.xml"},
		{"sitemap", "http://site.test/from-gzip", "http://site.test/sitemap.xml.gz"},
	}
	for _, want := range wantSitemapRefs {
		r := findResult(out.results, "sitemap", want.method, want.url)
		if r == nil {
			t.Errorf("missing sitemap reference %s/%s", want.method, want.url)
			continue
		}
		if r.Verified || r.Source != want.source || r.Depth != 1 {
			t.Errorf("sitemap ref %s fields wrong: %+v", want.url, r)
		}
	}
	// In-scope entries are scheduled at depth 1 (like v1 c.Visit) and verified.
	for _, url := range []string{"http://site.test/from-child", "http://site.test/from-child-relative", "http://site.test/from-robots", "http://site.test/from-gzip"} {
		r := findResult(out.results, "url", "sitemap", url)
		if r == nil || !r.Verified || r.Depth != 1 || r.StatusCode != 200 {
			t.Errorf("sitemap entry %s not crawled/verified: %+v", url, r)
		}
	}
	// Sitemap documents themselves are fetched internally, not as crawl tasks.
	for _, url := range []string{"http://site.test/sitemap.xml", "http://site.test/child-sitemap.xml", "http://site.test/from-robots-sitemap.xml"} {
		if hasVerified(out.results, url) {
			t.Errorf("sitemap document %s should not be emitted as a verified crawl task", url)
		}
	}
	// External sitemap must never be fetched (strict scope).
	if e.hits.countOf("/ext-sitemap.xml") != 0 || e.hits.countOf("/should-not-be-crawled") != 0 {
		t.Error("external sitemap was fetched (scope violation)")
	}
	if findResult(out.results, "robots", "robots-sitemap", "http://site.test/from-robots-sitemap.xml") == nil {
		t.Error("robots Sitemap directive reference missing")
	}

	// Sitemap disabled: no probes at all.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 1, Robots: false, Sitemap: false})
	if e.hits.countOf("/sitemap.xml") != 0 || e.hits.countOf("/sitemap_index.xml") != 0 {
		t.Error("sitemap probes ran with Sitemap=false")
	}
	if len(resultsByType(out.results, "sitemap")) != 0 {
		t.Error("sitemap results emitted with Sitemap=false")
	}
}

func TestWellKnownIntegration(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>home</html>"))
		case "/.well-known/security.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("Contact: mailto:security@site.test\n"))
		default:
			http.NotFound(w, r)
		}
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 1, WellKnown: true})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	sec := findResult(out.results, "url", "well-known", "http://site.test/.well-known/security.txt")
	if sec == nil || !sec.Verified || sec.StatusCode != 200 || sec.Depth != 1 {
		t.Errorf("well-known security.txt result wrong: %+v", sec)
	}
	// All other probes still produce verified results (with 404 status).
	miss := findResult(out.results, "url", "well-known", "http://site.test/.well-known/change-password")
	if miss == nil || miss.StatusCode != 404 || !miss.Verified {
		t.Errorf("well-known 404 probe result wrong: %+v", miss)
	}
	if got := out.stats.Requests; got != 1+int64(len(wellKnownPaths)) {
		t.Errorf("well-known requests = %d, want %d", got, 1+len(wellKnownPaths))
	}

	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 1, WellKnown: false})
	if e.hits.total() != 1 {
		t.Errorf("well-known probes ran by default: hits=%d", e.hits.total())
	}
	if len(resultsByType(out.results, "url")) != 1 {
		t.Errorf("expected only seed verified, got %d", len(resultsByType(out.results, "url")))
	}
}

type testProvider struct {
	name string
	urls []string
	err  error

	mu          *sync.Mutex
	gotDomain   *string
	gotSubs     *bool
	gotLimit    *int
	clientCheck func(*http.Client) error
	errCheck    *error
}

func (p testProvider) Name() string { return p.name }
func (p testProvider) Fetch(ctx context.Context, client *http.Client, domain string, includeSubs bool, limit int) ([]string, error) {
	if p.mu != nil {
		p.mu.Lock()
		if p.gotDomain != nil {
			*p.gotDomain = domain
		}
		if p.gotSubs != nil {
			*p.gotSubs = includeSubs
		}
		if p.gotLimit != nil {
			*p.gotLimit = limit
		}
		p.mu.Unlock()
	}
	if p.clientCheck != nil {
		if err := p.clientCheck(client); err != nil {
			return nil, err
		}
	}
	if p.err != nil {
		return nil, p.err
	}
	return p.urls, nil
}

func TestOtherSourceIntegration(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>ok</html>"))
	})
	e.server("external.test", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ext")) })
	// Map www.site.test to the same server for query-domain tests.
	e.mapHost("www.site.test", strings.TrimSuffix(serverURLOf(e, "site.test"), "/"))

	fake := testProvider{name: "fake", urls: []string{
		"http://site.test/from-passive",
		"http://external.test/ext-page",
		"::bad-url",
		"ftp://site.test/ignored",
	}}
	inScopeFilter := makeFilter(t, "http://site.test/", 1, nil)

	// Without -r: passive URLs are crawled silently (GoSpider v1 behavior), no
	// other-sources reference lines; external hosts are never requested.
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 1, OtherSource: true, Providers: []passive.Provider{fake},
		PassiveClient: e.stack.Client(), Filter: inScopeFilter})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	verify := findResult(out.results, "url", "fake", "http://site.test/from-passive")
	if verify == nil || !verify.Verified || verify.Source != "other-sources" || verify.Depth != 1 {
		t.Errorf("passive URL not crawled/verified: %+v", verify)
	}
	if len(resultsByType(out.results, "other-sources")) != 0 {
		t.Error("other-sources references emitted without -r")
	}
	if e.hits.countOf("/ext-page") != 0 {
		t.Error("external passive URL was requested")
	}
	if e.hits.countOf("/from-passive") != 1 {
		t.Errorf("in-scope passive URL hits = %d", e.hits.countOf("/from-passive"))
	}
	if out.stats.Errors != 0 {
		t.Errorf("invalid passive URLs should be skipped without fetch errors: %d", out.stats.Errors)
	}

	// With -r: references emitted for in-scope and (discover-external) external.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 1, OtherSource: true, IncludeOtherSourceResults: true,
		Providers: []passive.Provider{fake}, PassiveClient: e.stack.Client(), Filter: inScopeFilter})
	for _, url := range []string{"http://site.test/from-passive", "http://external.test/ext-page"} {
		ref := findResult(out.results, "other-sources", "fake", url)
		if ref == nil || ref.Verified || ref.Source != "other-sources" || ref.Depth != 1 || ref.Domain == "" {
			t.Errorf("other-sources reference %s wrong: %+v", url, ref)
		}
	}
	if e.hits.countOf("/ext-page") != 0 || !hasVerified(out.results, "http://site.test/from-passive") {
		t.Error("passive reference/crawl behavior wrong")
	}

	// discover-external=false hides external passive references.
	noExt := makeFilter(t, "http://site.test/", 1, func(c *filter.Config) { c.DiscoverExternal = false })
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 1, OtherSource: true, IncludeOtherSourceResults: true,
		Providers: []passive.Provider{fake}, PassiveClient: e.stack.Client(), Filter: noExt})
	if findResult(out.results, "other-sources", "fake", "http://external.test/ext-page") != nil {
		t.Error("external passive reference emitted with discover-external=false")
	}
	if findResult(out.results, "other-sources", "fake", "http://site.test/from-passive") == nil {
		t.Error("in-scope passive reference missing")
	}

	// Provider errors are non-fatal and logged; query domain/wildcard mapping.
	e.hits.reset()
	var mu sync.Mutex
	var gotDomain string
	var gotSubs bool
	var gotLimit int
	rec := testProvider{name: "rec", urls: []string{"http://www.site.test/from-rec"}, mu: &mu, gotDomain: &gotDomain, gotSubs: &gotSubs, gotLimit: &gotLimit}
	failing := testProvider{name: "fakefail", err: context.DeadlineExceeded}
	out = e.run(Options{Seed: "http://www.site.test/", MaxDepth: 1, OtherSource: true, OtherSourceIncludeSubs: true, OtherSourceLimit: 42,
		Providers: []passive.Provider{failing, rec}, PassiveClient: e.stack.Client(),
		Filter: makeFilter(t, "http://www.site.test/", 1, nil)})
	if out.err != nil {
		t.Fatalf("provider failure must not fail Run: %v", out.err)
	}
	if gotDomain != "site.test" || !gotSubs || gotLimit != 42 {
		t.Errorf("passive query params wrong: domain=%q subs=%v limit=%d", gotDomain, gotSubs, gotLimit)
	}
	if !strings.Contains(out.logs, "passive provider failed") || !strings.Contains(out.logs, "fakefail") {
		t.Errorf("provider failure not logged at info: %s", out.logs)
	}
	if !hasVerified(out.results, "http://www.site.test/from-rec") {
		t.Errorf("healthy provider result missing: %v", verifiedOutputs(out.results))
	}
	if out.stats.Errors != 0 {
		t.Errorf("provider error counted as fetch error: %d", out.stats.Errors)
	}

	// Without include-subs the provider query uses the seed hostname.
	mu.Lock()
	gotDomain, gotSubs = "", false
	mu.Unlock()
	_ = e.run(Options{Seed: "http://www.site.test/", MaxDepth: 1, OtherSource: true, OtherSourceIncludeSubs: false,
		Providers: []passive.Provider{rec}, PassiveClient: e.stack.Client(),
		Filter: makeFilter(t, "http://www.site.test/", 1, nil)})
	mu.Lock()
	if gotDomain != "www.site.test" || gotSubs {
		t.Errorf("non-subs passive query wrong: domain=%q subs=%v", gotDomain, gotSubs)
	}
	mu.Unlock()
}

func serverURLOf(e *env, host string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return "http://" + e.hosts[host]
}

func TestMetaRefreshIntegration(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<meta http-equiv="refresh" content="0; url=/next"><a href="/x">x</a>`))
		case "/next":
			_, _ = w.Write([]byte(`<a href="/deep">deep</a>`))
		default:
			_, _ = w.Write([]byte("ok"))
		}
	})

	// MaxDepth 1: meta refresh is a navigation hop (depth 2), not fetched.
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 1})
	ref := findResult(out.results, "href", "meta-refresh", "http://site.test/next")
	if ref == nil || ref.Verified || ref.Depth != 2 {
		t.Errorf("meta refresh reference wrong: %+v", ref)
	}
	if e.hits.countOf("/next") != 0 {
		t.Error("meta refresh target fetched at MaxDepth=1")
	}

	// MaxDepth 2: followed and /deep is a depth-3 reference only.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2})
	next := findResult(out.results, "url", "meta-refresh", "http://site.test/next")
	if next == nil || !next.Verified || next.Depth != 2 {
		t.Errorf("meta refresh target not crawled: %+v", next)
	}
	deep := findResult(out.results, "href", "a-href", "http://site.test/deep")
	if deep == nil || deep.Depth != 3 {
		t.Errorf("/deep reference wrong: %+v", deep)
	}
}

func TestExternalResourcesAndInlineStyles(t *testing.T) {
	e := newEnv(t)
	body := `<html><head>
<link rel="icon" href="/favicon.ico">
<link rel="preconnect" href="//cdn.site.test">
<style>.x{background:url(/img/style.png)}</style>
</head><body>
<img src="/img/logo.png" srcset="/img/a.png 1x, /img/b.png 2x">
<iframe src="/embed"></iframe>
<div style="background:url('/img/inline.png')"></div>
<video src="/v.mp4" poster="/p.jpg"></video>
</body></html>`
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(body))
			return
		}
		if r.URL.Path == "/embed" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("embedded"))
			return
		}
		http.NotFound(w, r)
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 1, EnableCSS: true})
	if out.err != nil {
		t.Fatalf("Run: %v", errString(out.err))
	}
	want := []struct{ typ, method, url string }{
		{"href", "link-icon", "http://site.test/favicon.ico"},
		{"href", "link-preconnect", "http://cdn.site.test/"},
		{"css", "css-url", "http://site.test/img/style.png"},
		{"href", "img-src", "http://site.test/img/logo.png"},
		{"href", "img-srcset", "http://site.test/img/a.png"},
		{"href", "img-srcset", "http://site.test/img/b.png"},
		{"href", "iframe-src", "http://site.test/embed"},
		{"css", "css-url", "http://site.test/img/inline.png"},
		{"href", "video-src", "http://site.test/v.mp4"},
		{"href", "video-poster", "http://site.test/p.jpg"},
	}
	for _, w := range want {
		r := findResult(out.results, w.typ, w.method, w.url)
		if r == nil || r.Verified {
			t.Errorf("missing/verified reference %s/%s %s: %+v", w.typ, w.method, w.url, r)
		}
	}
	// Reference-only assets are never requested; iframe (depth 2) not yet.
	for _, p := range []string{"/favicon.ico", "/img/logo.png", "/img/a.png", "/img/b.png", "/img/style.png", "/img/inline.png", "/v.mp4", "/p.jpg", "/embed"} {
		if e.hits.countOf(p) != 0 {
			t.Errorf("asset %s was fetched", p)
		}
	}
	// At MaxDepth 2 the iframe is fetched, images remain reference-only.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, EnableCSS: true})
	embed := findResult(out.results, "url", "iframe-src", "http://site.test/embed")
	if embed == nil || !embed.Verified || embed.Depth != 2 {
		t.Errorf("iframe not crawled at depth 2: %+v", embed)
	}
	if e.hits.countOf("/img/logo.png") != 0 || e.hits.countOf("/favicon.ico") != 0 {
		t.Error("reference-only image assets were fetched at depth 2")
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
