package filter

import (
	"net/url"
	"regexp"
	"testing"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u
}

func newTestFilter(t *testing.T, mutate func(*Config)) *Filter {
	t.Helper()
	cfg := Config{
		RootHost:         "example.com",
		RootDomain:       "example.com",
		DiscoverExternal: true,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	f, err := New(cfg)
	if err != nil {
		t.Fatalf("filter.New: %v", err)
	}
	return f
}

func TestNewValidation(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Error("expected error for empty root host")
	}
	if _, err := New(Config{RootHost: "example.com", MaxDepth: -1}); err == nil {
		t.Error("expected error for negative max depth")
	}
	f, err := New(Config{RootHost: "WWW.Example.COM"})
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if f.TargetHost() != "www.example.com" || f.TargetDomain() != "example.com" {
		t.Errorf("target host/domain = %q/%q", f.TargetHost(), f.TargetDomain())
	}
}

func TestScopeStrictByDefault(t *testing.T) {
	f := newTestFilter(t, nil)
	cases := []struct {
		host string
		want bool
	}{
		{"example.com", true},
		{"EXAMPLE.COM", true},
		{"www.example.com", false},
		{"evil-example.com", false},
		{"example.com.evil.com", false},
		{"notexample.com", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := f.InCrawlScope(tc.host); got != tc.want {
			t.Errorf("InCrawlScope(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
	// The infamous GoSpider v1 regex bypasses must all be rejected.
	for _, raw := range []string{
		"https://evil.com/?next=example.com",
		"http://exampleXcom/",
		"https://example.com.attacker.net/path",
		"https://notexample.com/example.com",
	} {
		u := mustURL(t, raw)
		if f.AllowCrawl(u, 1, RolePage) {
			t.Errorf("expected scope reject for %s", raw)
		}
	}
	u := mustURL(t, "https://example.com/admin")
	if !f.AllowCrawl(u, 1, RolePage) {
		t.Error("in-scope URL should be crawlable")
	}
}

func TestScopeSubdomains(t *testing.T) {
	f := newTestFilter(t, func(c *Config) { c.IncludeSubdomains = true })
	allowed := []string{"example.com", "www.example.com", "a.b.example.com"}
	denied := []string{"evil-example.com", "example.com.attacker.net", "notexample.com", "example.org"}
	for _, h := range allowed {
		if !f.InCrawlScope(h) {
			t.Errorf("expected %q in scope with --subs", h)
		}
	}
	for _, h := range denied {
		if f.InCrawlScope(h) {
			t.Errorf("expected %q out of scope with --subs", h)
		}
	}
}

func TestScopeWhitelistDomains(t *testing.T) {
	f := newTestFilter(t, func(c *Config) { c.WhitelistDomains = []string{"other.org", "cdn.example.net"} })
	for _, h := range []string{"example.com", "other.org", "api.other.org", "cdn.example.net"} {
		if !f.InCrawlScope(h) {
			t.Errorf("expected %q allowed", h)
		}
	}
	for _, h := range []string{"notother.org", "other.org.evil.com"} {
		if f.InCrawlScope(h) {
			t.Errorf("expected %q denied", h)
		}
	}
}

func TestExternalDiscoveryVsCrawl(t *testing.T) {
	u := mustURL(t, "https://external.test/page")
	// discover external on, crawl external off (defaults)
	f := newTestFilter(t, nil)
	if !f.AllowReference(u) {
		t.Error("default should allow external reference emission")
	}
	if f.AllowCrawl(u, 1, RolePage) {
		t.Error("default must not crawl external host")
	}
	// discovery disabled, crawl disabled
	f = newTestFilter(t, func(c *Config) { c.DiscoverExternal = false })
	if f.AllowReference(u) {
		t.Error("discover-external=false must hide external references")
	}
	if f.AllowCrawl(u, 1, RolePage) {
		t.Error("must not crawl external host")
	}
	// crawl explicitly enabled
	f = newTestFilter(t, func(c *Config) { c.CrawlExternal = true })
	if !f.AllowCrawl(u, 1, RolePage) {
		t.Error("crawl-external=true should allow crawling external host")
	}
	if !f.AllowReference(u) {
		t.Error("external reference still allowed with discover-external default")
	}
	// crawl enabled but discovery disabled: crawl yes, reference no
	f = newTestFilter(t, func(c *Config) { c.CrawlExternal = true; c.DiscoverExternal = false })
	if f.AllowReference(u) {
		t.Error("discover-external=false should hide reference")
	}
	if !f.AllowCrawl(u, 1, RolePage) {
		t.Error("crawl-external=true should still crawl")
	}
}

func TestSchemesAndRoles(t *testing.T) {
	f := newTestFilter(t, nil)
	ws := mustURL(t, "wss://example.com/socket")
	if !f.AllowReference(ws) {
		t.Error("websocket reference should be allowed")
	}
	if f.AllowCrawl(ws, 1, RoleRef) {
		t.Error("websocket must never be crawled")
	}
	if f.AllowCrawl(ws, 1, RolePage) {
		t.Error("non-http scheme must never be crawled")
	}
	mailto := mustURL(t, "mailto:a@example.com")
	if f.AllowReference(mailto) {
		t.Error("mailto must not pass AllowReference")
	}
	page := mustURL(t, "https://example.com/page")
	if f.AllowCrawl(page, 1, RoleRef) {
		t.Error("RoleRef must never be crawled")
	}
}

func TestDepthLimit(t *testing.T) {
	u := mustURL(t, "https://example.com/a")
	f := newTestFilter(t, func(c *Config) { c.MaxDepth = 2 })
	if !f.AllowCrawl(u, 1, RolePage) || !f.AllowCrawl(u, 2, RolePage) {
		t.Error("depths <= MaxDepth should be allowed")
	}
	if f.AllowCrawl(u, 3, RolePage) {
		t.Error("depth > MaxDepth must be rejected")
	}
	unlimited := newTestFilter(t, func(c *Config) { c.MaxDepth = 0 })
	if !unlimited.AllowCrawl(u, 999, RolePage) {
		t.Error("MaxDepth 0 means unlimited")
	}
}

func TestExtensionFiltering(t *testing.T) {
	f := newTestFilter(t, nil)
	// Default static exclusions apply to page crawling but not to asset roles.
	png := mustURL(t, "https://example.com/logo.png")
	css := mustURL(t, "https://example.com/style.css")
	if f.AllowCrawl(png, 1, RolePage) {
		t.Error("default excludes should block png page crawl")
	}
	if f.AllowCrawl(css, 1, RolePage) {
		t.Error("default excludes should block css page crawl")
	}
	if !f.AllowCrawl(css, 1, RoleCSS) {
		t.Error("css asset role must bypass default page exclusions")
	}
	if !f.AllowReference(png) {
		t.Error("references to static assets must still be reported")
	}
	// User exclusions apply to references and all crawl roles.
	f = newTestFilter(t, func(c *Config) { c.ExcludeExtensions = []string{"pdf", ".zip"} })
	pdf := mustURL(t, "https://example.com/file.pdf")
	zip := mustURL(t, "https://example.com/a.zip")
	if f.AllowReference(pdf) || f.AllowCrawl(pdf, 1, RolePage) {
		t.Error("--exclude-ext pdf must block references and crawling")
	}
	if f.AllowReference(zip) {
		t.Error("--exclude-ext .zip should normalize leading dot")
	}
	// Include extensions: extensionless URLs always pass.
	f = newTestFilter(t, func(c *Config) { c.IncludeExtensions = []string{"json", "js"} })
	jsonURL := mustURL(t, "https://example.com/api/data.json")
	htmlURL := mustURL(t, "https://example.com/index.html")
	extless := mustURL(t, "https://example.com/api/users")
	trailing := mustURL(t, "https://example.com/api/")
	if !f.AllowReference(jsonURL) || !f.AllowCrawl(jsonURL, 1, RolePage) {
		t.Error("included extension should pass")
	}
	if f.AllowReference(htmlURL) || f.AllowCrawl(htmlURL, 1, RolePage) {
		t.Error("non-included extension should be rejected")
	}
	if !f.AllowCrawl(extless, 1, RolePage) || !f.AllowCrawl(trailing, 1, RolePage) {
		t.Error("extensionless URLs must remain allowed with --include-ext")
	}
	// Query strings must not confuse extension detection.
	q := mustURL(t, "https://example.com/image?file=logo.png")
	if !f.AllowCrawl(q, 1, RolePage) {
		t.Error("extension in query string must not count")
	}
	// Override default excluded list with an explicit empty slice.
	f = newTestFilter(t, func(c *Config) { c.DefaultExcludedExtensions = []string{} })
	if !f.AllowCrawl(png, 1, RolePage) {
		t.Error("explicit empty defaults should allow png page crawl")
	}
}

func TestPatternFilters(t *testing.T) {
	f := newTestFilter(t, func(c *Config) {
		c.IncludePatterns = []*regexp.Regexp{regexp.MustCompile(`^https://example\.com/api/`)}
		c.ExcludePatterns = []*regexp.Regexp{regexp.MustCompile(`logout`)}
	})
	api := mustURL(t, "https://example.com/api/users")
	other := mustURL(t, "https://example.com/other")
	logout := mustURL(t, "https://example.com/api/logout")
	if !f.AllowReference(api) || !f.AllowCrawl(api, 1, RolePage) {
		t.Error("whitelist-matching URL should pass")
	}
	if f.AllowReference(other) || f.AllowCrawl(other, 1, RolePage) {
		t.Error("non-whitelisted URL should fail both")
	}
	if f.AllowReference(logout) || f.AllowCrawl(logout, 1, RolePage) {
		t.Error("blacklist must win over whitelist")
	}
	// Multiple include patterns are OR-ed.
	f = newTestFilter(t, func(c *Config) {
		c.IncludePatterns = []*regexp.Regexp{regexp.MustCompile(`/a/`), regexp.MustCompile(`/b/`)}
	})
	if !f.AllowReference(mustURL(t, "https://example.com/b/x")) {
		t.Error("second include pattern should match (OR)")
	}
}

func TestContentTypeFilter(t *testing.T) {
	f := newTestFilter(t, func(c *Config) {
		c.IncludeContentTypes = []string{"text/html", "application/json"}
		c.ExcludeContentTypes = []string{"application/json"}
	})
	if !f.AllowContentType("text/html; charset=utf-8") {
		t.Error("text/html with charset should pass")
	}
	if f.AllowContentType("text/css") {
		t.Error("text/css not in include list should be rejected")
	}
	if f.AllowContentType("application/json") {
		t.Error("exclude should win over include")
	}
	// Exclude-only filter.
	f = newTestFilter(t, func(c *Config) { c.ExcludeContentTypes = []string{"image/"} })
	if f.AllowContentType("image/png") {
		t.Error("image/png should be excluded by prefix")
	}
	if !f.AllowContentType("text/html") {
		t.Error("unlisted type should pass when no include list")
	}
	if !f.AllowContentType("") {
		t.Error("empty content type should pass unless excluded")
	}
}

func TestCustomMatcher(t *testing.T) {
	f := newTestFilter(t, nil)
	denied := 0
	f.AddMatcher(func(u *url.URL) bool {
		if u.Path == "/private" {
			denied++
			return false
		}
		return true
	})
	if f.AllowReference(mustURL(t, "https://example.com/private")) || f.AllowCrawl(mustURL(t, "https://example.com/private"), 1, RolePage) {
		t.Error("custom matcher deny should reject reference and crawl")
	}
	if !f.AllowReference(mustURL(t, "https://example.com/public")) {
		t.Error("custom matcher allow should pass")
	}
	if denied == 0 {
		t.Error("custom matcher was not invoked")
	}
}

func TestIPv6AndLocalScope(t *testing.T) {
	f, err := New(Config{RootHost: "::1", RootDomain: "::1", DiscoverExternal: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !f.AllowCrawl(mustURL(t, "http://[::1]:8080/x"), 1, RolePage) {
		t.Error("IPv6 loopback target should be in scope")
	}
	if f.AllowCrawl(mustURL(t, "http://[::2]:8080/x"), 1, RolePage) {
		t.Error("different IPv6 host should be out of scope")
	}
	f, _ = New(Config{RootHost: "127.0.0.1", RootDomain: "127.0.0.1"})
	if !f.AllowCrawl(mustURL(t, "http://127.0.0.1:9000/"), 1, RolePage) {
		t.Error("IP target should be crawlable (regression: v1 could not crawl IPs)")
	}
}

func TestRoleString(t *testing.T) {
	want := map[Role]string{RolePage: "page", RoleJS: "js", RoleCSS: "css", RoleSourceMap: "sourcemap", RoleRef: "ref", Role(99): "unknown"}
	for r, s := range want {
		if r.String() != s {
			t.Errorf("Role(%d).String() = %q, want %q", r, r.String(), s)
		}
	}
}

func BenchmarkAllowCrawl(b *testing.B) {
	f, _ := New(Config{RootHost: "example.com", RootDomain: "example.com", DiscoverExternal: true, MaxDepth: 5})
	u, _ := url.Parse("https://example.com/api/v1/users/42?active=true")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !f.AllowCrawl(u, 3, RolePage) {
			b.Fatal("unexpected deny")
		}
	}
}
