package crawler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/result"
)

func TestBasicCrawlDepthDedupeAndStatuses(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<a href="/a">a</a><a href="/a">dup</a><a href="/b#frag">b</a><a href="/missing">m</a><a href="/a#section">a-frag</a>`))
		case "/a":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<a href="/c">c</a><a href="/a">self</a>`))
		case "/b":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<a href="/c">c</a>`))
		case "/missing":
			http.NotFound(w, r)
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("ok"))
		}
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Workers: 4})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	// Seed (depth 1) + direct links (depth 2); /c (depth 3) is not fetched.
	for _, want := range []string{"http://site.test/", "http://site.test/a", "http://site.test/b", "http://site.test/missing"} {
		if !hasVerified(out.results, want) {
			t.Errorf("missing verified result for %s; got %v", want, verifiedOutputs(out.results))
		}
	}
	if hasVerified(out.results, "http://site.test/c") {
		t.Error("depth-3 URL /c must not be fetched with MaxDepth=2")
	}
	if e.hits.countOf("/c") != 0 || e.hits.countOf("/missing") != 1 {
		t.Errorf("unexpected hits: /c=%d /missing=%d", e.hits.countOf("/c"), e.hits.countOf("/missing"))
	}
	// Dedupe: /a, /b fetched exactly once despite duplicates/fragments.
	if e.hits.countOf("/a") != 1 || e.hits.countOf("/b") != 1 || e.hits.countOf("/") != 1 {
		t.Errorf("dedupe failed: /=%d /a=%d /b=%d", e.hits.countOf("/"), e.hits.countOf("/a"), e.hits.countOf("/b"))
	}

	// Verified URL result fields and all statuses emitted (404 included).
	seedRes := findResult(out.results, "url", "seed", "http://site.test/")
	if seedRes == nil || !seedRes.Verified || seedRes.StatusCode != 200 || seedRes.Depth != 1 ||
		seedRes.ContentType != "text/html" || seedRes.Domain != "site.test" || seedRes.Input != "http://site.test/" ||
		seedRes.Timestamp == "" || seedRes.Length == 0 {
		t.Errorf("seed result fields wrong: %+v", seedRes)
	}
	missing := findResult(out.results, "url", "a-href", "http://site.test/missing")
	if missing == nil || missing.StatusCode != 404 || !missing.Verified || missing.Depth != 2 {
		t.Errorf("404 result should still be emitted as verified URL: %+v", missing)
	}

	// Reference results: unverified, deduped, depth 3 for links on depth-2 pages.
	aRef := findResult(out.results, "href", "a-href", "http://site.test/a")
	if aRef == nil || aRef.Verified || aRef.Depth != 2 || aRef.StatusCode != 0 || aRef.Source != "http://site.test/" {
		t.Errorf("href reference wrong: %+v", aRef)
	}
	if got := countTypeMethod(out.results, "href", "a-href", "http://site.test/a"); got != 1 {
		t.Errorf("href /a emitted %d times, want 1 (dedupe)", got)
	}
	cRef := findResult(out.results, "href", "a-href", "http://site.test/c")
	if cRef == nil || cRef.Depth != 3 {
		t.Errorf("depth-3 reference /c should be emitted with depth 3: %+v", cRef)
	}
	if got := countTypeMethod(out.results, "href", "a-href", "http://site.test/c"); got != 1 {
		t.Errorf("/c reference should be deduped across /a and /b: %d", got)
	}

	// Stats.
	st := out.stats
	if st.Requests != 4 || st.Tasks != 4 || st.Errors != 0 {
		t.Errorf("stats requests/tasks/errors = %d/%d/%d, want 4/4/0", st.Requests, st.Tasks, st.Errors)
	}
	if st.StatusCounts[200] != 3 || st.StatusCounts[404] != 1 {
		t.Errorf("status counts = %v", st.StatusCounts)
	}
	if st.Results != int64(len(out.results)) {
		t.Errorf("stats.Results = %d, emitted %d", st.Results, len(out.results))
	}
	if st.Duration <= 0 || st.RPS() <= 0 || st.BytesRead == 0 {
		t.Errorf("stats timing/bytes wrong: %+v rps=%v", st, st.RPS())
	}
	if st.Target != "http://site.test/" {
		t.Errorf("stats.Target = %q", st.Target)
	}
}

func countTypeMethod(rs []*result.Result, typ, method, output string) int {
	n := 0
	for _, r := range rs {
		if r.Type == typ && r.Method == method && r.Output == output {
			n++
		}
	}
	return n
}

func TestMaxDepthZeroUnlimitedChain(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		path := r.URL.Path
		if path == "/" {
			_, _ = w.Write([]byte(`<a href="/p1">1</a>`))
			return
		}
		// /p1 -> /p2 -> ... -> /p5
		n := int(path[len(path)-1] - '0')
		if n < 5 {
			_, _ = w.Write([]byte(`<a href="/p` + string(rune('0'+n+1)) + `">next</a>`))
			return
		}
		_, _ = w.Write([]byte("end"))
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 0, Workers: 3})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	for i := 0; i < 5; i++ {
		u := "http://site.test/p" + string(rune('1'+i))
		if !hasVerified(out.results, u) {
			t.Errorf("missing %s with unlimited depth", u)
		}
	}
}

func TestScopeExternalLinksAndSubdomains(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<a href="http://external.test/x">ext</a>
<a href="http://sub.site.test/y">sub</a>
<a href="http://evil-site.test/z">badevil</a>
<a href="http://site.test.attacker.test/w">badlookalike</a>`))
	})
	e.server("external.test", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("external")) })
	e.server("sub.site.test", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("sub")) })

	// Default: external references emitted, never fetched.
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	if e.hits.countOf("/x") != 0 || e.hits.countOf("/y") != 0 || e.hits.countOf("/z") != 0 || e.hits.countOf("/w") != 0 {
		t.Errorf("out-of-scope hosts were requested! hits=%d/%d/%d/%d", e.hits.countOf("/x"), e.hits.countOf("/y"), e.hits.countOf("/z"), e.hits.countOf("/w"))
	}
	if findResult(out.results, "href", "a-href", "http://external.test/x") == nil {
		t.Error("external reference should be emitted by default (discover-external)")
	}
	if findResult(out.results, "href", "a-href", "http://sub.site.test/y") == nil {
		t.Error("out-of-scope subdomain reference should be emitted as reference")
	}
	if out.stats.Errors != 0 {
		t.Errorf("unexpected fetch errors (scope leak attempts?): %d", out.stats.Errors)
	}

	// External discovery disabled: only in-scope references.
	noExt := makeFilter(t, "http://site.test/", 2, func(c *filter.Config) { c.DiscoverExternal = false })
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Filter: noExt})
	if findResult(out.results, "href", "a-href", "http://external.test/x") != nil ||
		findResult(out.results, "href", "a-href", "http://sub.site.test/y") != nil {
		t.Errorf("external references emitted with discover-external=false: %+v", out.results)
	}
	if e.hits.countOf("/x") != 0 || e.hits.countOf("/y") != 0 {
		t.Error("out-of-scope hosts were requested")
	}

	// --subs: the registrable domain's subdomains are crawled, lookalikes are not.
	subs := makeFilter(t, "http://site.test/", 2, func(c *filter.Config) { c.IncludeSubdomains = true })
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Filter: subs})
	if !hasVerified(out.results, "http://sub.site.test/y") {
		t.Errorf("subdomain not crawled with --subs; hits=%d results=%v", e.hits.countOf("/y"), verifiedOutputs(out.results))
	}
	if e.hits.countOf("/x") != 0 || e.hits.countOf("/z") != 0 || e.hits.countOf("/w") != 0 {
		t.Error("lookalike/external host fetched with --subs")
	}
}

func TestExternalJavaScriptAndCSSNotFetchedByDefault(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head>
<script src="http://external.test/evil.js"></script>
<link rel="stylesheet" href="http://external.test/x.css">
<script src="/local.js"></script>
</head></html>`))
	})
	e.server("external.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = w.Write([]byte(`fetch("/api/from-external")`))
	})

	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, EnableJS: true, EnableCSS: true})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	if e.hits.countOf("/evil.js") != 0 || e.hits.countOf("/x.css") != 0 {
		t.Errorf("external JS/CSS was fetched (GoSpider v1 regression): hits=%d/%d", e.hits.countOf("/evil.js"), e.hits.countOf("/x.css"))
	}
	if findResult(out.results, "linkfinder", "js-path", "http://external.test/api/from-external") != nil {
		t.Error("endpoints extracted from external JS that should never have been fetched")
	}
	jsRef := findResult(out.results, "javascript", "script-src", "http://external.test/evil.js")
	if jsRef == nil || jsRef.Verified {
		t.Errorf("external script reference should be emitted as unverified: %+v", jsRef)
	}
	if findResult(out.results, "href", "link-stylesheet", "http://external.test/x.css") == nil {
		t.Error("external stylesheet reference should be emitted as unverified")
	}
	// Local JS is fetched in scope.
	if !hasVerified(out.results, "http://site.test/local.js") {
		t.Errorf("in-scope JS was not fetched: %v", verifiedOutputs(out.results))
	}

	// Explicit --crawl-external opts in to fetching external assets.
	ext := makeFilter(t, "http://site.test/", 2, func(c *filter.Config) { c.CrawlExternal = true })
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, EnableJS: true, EnableCSS: true, Filter: ext})
	if e.hits.countOf("/evil.js") != 1 {
		t.Errorf("crawl-external should fetch external JS, hits=%d", e.hits.countOf("/evil.js"))
	}
	if findResult(out.results, "linkfinder", "js-api", "http://external.test/api/from-external") == nil {
		t.Errorf("JS extracted from explicitly crawled external JS missing: %+v", verifiedOutputs(out.results))
	}
}

func TestRedirectChainDepthAndLimits(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/r1":
			redirect(w, r, http.StatusFound, "/r2")
		case "/r2":
			redirect(w, r, http.StatusMovedPermanently, "http://site.test/final")
		case "/final":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<a href="/after-final">next</a>`))
		default:
			_, _ = w.Write([]byte("ok"))
		}
	})

	out := e.run(Options{Seed: "http://site.test/r1", MaxDepth: 1, MaxRedirects: 10})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	r1 := findResult(out.results, "url", "seed", "http://site.test/r1")
	if r1 == nil || r1.StatusCode != 302 || r1.Redirect != "http://site.test/r2" || r1.Depth != 1 {
		t.Errorf("r1 result wrong: %+v", r1)
	}
	r2 := findResult(out.results, "url", "redirect", "http://site.test/r2")
	if r2 == nil || r2.StatusCode != 301 || r2.Redirect != "http://site.test/final" || r2.Source != "http://site.test/r1" || r2.Depth != 1 {
		t.Errorf("r2 result wrong: %+v", r2)
	}
	final := findResult(out.results, "url", "redirect", "http://site.test/final")
	if final == nil || final.StatusCode != 200 || final.Depth != 1 || final.Source != "http://site.test/r2" {
		t.Errorf("final result wrong: %+v", final)
	}
	// Link on the final page is depth 2 (> MaxDepth=1): reference emitted, not fetched.
	ref := findResult(out.results, "href", "a-href", "http://site.test/after-final")
	if ref == nil || ref.Depth != 2 {
		t.Errorf("redirect depth not preserved: after-final ref = %+v", ref)
	}
	if e.hits.countOf("/after-final") != 0 {
		t.Error("link after redirect fetched despite depth limit")
	}

	// --no-redirect (MaxRedirects=0): report the 3xx, do not follow.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/r1", MaxDepth: 1, MaxRedirects: 0})
	r1 = findResult(out.results, "url", "seed", "http://site.test/r1")
	if r1 == nil || r1.StatusCode != 302 || r1.Redirect != "http://site.test/r2" {
		t.Errorf("no-redirect r1 result wrong: %+v", r1)
	}
	if e.hits.countOf("/r2") != 0 || e.hits.countOf("/final") != 0 {
		t.Errorf("redirects followed despite MaxRedirects=0: %d/%d", e.hits.countOf("/r2"), e.hits.countOf("/final"))
	}

	// MaxRedirects=1 follows one hop only.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/r1", MaxDepth: 1, MaxRedirects: 1})
	if !hasVerified(out.results, "http://site.test/r2") || hasVerified(out.results, "http://site.test/final") {
		t.Errorf("MaxRedirects=1 behavior wrong: %v", verifiedOutputs(out.results))
	}
	if e.hits.countOf("/final") != 0 {
		t.Error("MaxRedirects=1 followed second hop")
	}
}

func TestRedirectLoopTerminates(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/loop1" {
			redirect(w, r, 302, "/loop2")
			return
		}
		redirect(w, r, 302, "/loop1")
	})
	done := make(chan runOut, 1)
	go func() { done <- e.run(Options{Seed: "http://site.test/loop1", MaxDepth: 1, MaxRedirects: 10}) }()
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("Run: %v", out.err)
		}
		if e.hits.countOf("/loop1") != 1 || e.hits.countOf("/loop2") != 1 {
			t.Errorf("redirect loop hits: %d/%d", e.hits.countOf("/loop1"), e.hits.countOf("/loop2"))
		}
		if !hasVerified(out.results, "http://site.test/loop2") {
			t.Errorf("loop results missing: %v", verifiedOutputs(out.results))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("redirect loop did not terminate")
	}
}

func TestRedirectExternalScope(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		redirect(w, r, http.StatusFound, "http://external.test/landing")
	})
	e.server("external.test", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("landed")) })

	// Default: redirect target is reported but not followed.
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, MaxRedirects: 10})
	res := findResult(out.results, "url", "seed", "http://site.test/")
	if res == nil || res.StatusCode != 302 || res.Redirect != "http://external.test/landing" {
		t.Errorf("external redirect result wrong: %+v", res)
	}
	if e.hits.countOf("/landing") != 0 {
		t.Error("external redirect was followed without --crawl-external (GoSpider v1 scope leak)")
	}

	// Explicit crawl-external follows it.
	ext := makeFilter(t, "http://site.test/", 2, func(c *filter.Config) { c.CrawlExternal = true })
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, MaxRedirects: 10, Filter: ext})
	if !hasVerified(out.results, "http://external.test/landing") {
		t.Errorf("external redirect not followed with crawl-external: %v (hits=%d)", verifiedOutputs(out.results), e.hits.countOf("/landing"))
	}
	landing := findResult(out.results, "url", "redirect", "http://external.test/landing")
	if landing == nil || landing.Depth != 1 || landing.Domain != "external.test" {
		t.Errorf("redirect landing fields wrong: %+v", landing)
	}

	// --subs does not allow redirects to unrelated domains.
	e.hits.reset()
	subs := makeFilter(t, "http://site.test/", 2, func(c *filter.Config) { c.IncludeSubdomains = true })
	_ = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, MaxRedirects: 10, Filter: subs})
	if e.hits.countOf("/landing") != 0 {
		t.Error("--subs followed an unrelated external redirect")
	}
}

func TestRedirectWithoutLocationIsNotFollowed(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("no location here"))
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	res := findResult(out.results, "url", "seed", "http://site.test/")
	if res == nil || res.StatusCode != 302 || res.Redirect != "" {
		t.Errorf("302 without Location result wrong: %+v", res)
	}
	if e.hits.total() != 1 || out.stats.Errors != 0 {
		t.Errorf("unexpected extra requests: hits=%d errors=%d", e.hits.total(), out.stats.Errors)
	}
}

func TestGrepSubdomainsAndS3(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<html><body>
contact api.site.test and a.b.site.test, example.com, evil-site.test, badesite.test
assets at https://my-bucket.s3.amazonaws.com/path and https://my-bucket.s3.amazonaws.com/other
<a href="/second">next</a></body></html>`))
		case "/second":
			_, _ = w.Write([]byte(`<html>api.site.test again my-bucket.s3.amazonaws.com</html>`))
		}
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	sub := findResult(out.results, "subdomain", "grep-subdomain", "api.site.test")
	if sub == nil || sub.Verified || sub.Depth != 1 || sub.Domain != "api.site.test" || sub.Source != "http://site.test/" {
		t.Errorf("subdomain finding wrong: %+v", sub)
	}
	if findResult(out.results, "subdomain", "grep-subdomain", "a.b.site.test") == nil {
		t.Error("missing nested subdomain finding")
	}
	for _, bad := range []string{"evil-site.test", "badesite.test", "example.com", "site.test"} {
		if findResult(out.results, "subdomain", "grep-subdomain", bad) != nil {
			t.Errorf("false-positive subdomain finding %q", bad)
		}
	}
	// Deduplicated across pages.
	if got := countTypeMethod(out.results, "subdomain", "grep-subdomain", "api.site.test"); got != 1 {
		t.Errorf("subdomain finding emitted %d times, want 1", got)
	}
	aws := findResult(out.results, "aws", "grep-aws-s3", "my-bucket.s3.amazonaws.com")
	if aws == nil || aws.Verified || aws.Domain == "" || aws.Source != "http://site.test/" {
		t.Errorf("aws finding wrong: %+v", aws)
	}
	if got := countTypeMethod(out.results, "aws", "grep-aws-s3", "my-bucket.s3.amazonaws.com"); got != 1 {
		t.Errorf("aws finding emitted %d times, want 1", got)
	}
	// Discovered subdomains are never requested automatically.
	if e.hits.countOf("/") != 1 || e.hits.total() != 2 || out.stats.Errors != 0 {
		t.Errorf("grep findings must not trigger requests: total hits=%d errors=%d", e.hits.total(), out.stats.Errors)
	}
}

func TestFormsAreNotRequestedAndUseActionURL(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<form action="/submit" method="post"><input type="file" name="f"></form>`))
			return
		}
		t.Errorf("form action %s was requested (forms must be reference-only)", r.URL.Path)
		_, _ = w.Write([]byte("mutated"))
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	form := findResult(out.results, "form", "form-action", "http://site.test/submit")
	if form == nil || form.Verified || form.Depth != 2 {
		t.Errorf("form result wrong: %+v", form)
	}
	up := findResult(out.results, "upload-form", "form-upload", "http://site.test/submit")
	if up == nil || up.Verified {
		t.Errorf("upload-form result wrong: %+v", up)
	}
	if e.hits.countOf("/submit") != 0 {
		t.Error("form action must never be auto-submitted")
	}
}

func TestSeedFailureAndCancellation(t *testing.T) {
	e := newEnv(t)
	// Unmapped host: dial fails. Retries=2 => 3 attempts, 1 error, nil Run error.
	out := e.run(Options{Seed: "http://unmapped.test/", MaxDepth: 1, Retries: 2})
	if out.err != nil {
		t.Fatalf("fetch failure should not fail Run: %v", out.err)
	}
	if out.stats.Errors != 1 || out.stats.Requests != 3 || out.stats.Retries != 2 || len(out.results) != 0 {
		t.Errorf("seed failure stats wrong: %+v results=%d", out.stats, len(out.results))
	}
	if !strings.Contains(out.logs, "request failed") {
		t.Errorf("seed failure should be logged as warning: %s", out.logs)
	}

	// Pre-canceled context: Run returns context.Canceled and makes no requests.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out = e.runCtx(ctx, Options{Seed: "http://site.test/", MaxDepth: 1})
	if !errors.Is(out.err, context.Canceled) {
		t.Errorf("Run err = %v, want context.Canceled", out.err)
	}
	if e.hits.total() != 0 {
		t.Errorf("requests made after cancellation: %d", e.hits.total())
	}
}

func TestCrawlErrorWhenMaxDepthNegative(t *testing.T) {
	_, err := New(Options{Seed: "http://site.test/", Workers: 1, QueueSize: 1, MaxDepth: -1, Filter: makeFilter(t, "http://site.test/", 1, nil)})
	if err == nil {
		t.Error("expected validation error for negative depth")
	}
}
