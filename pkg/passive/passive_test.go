package passive

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testClient() *http.Client { return &http.Client{Timeout: 5 * time.Second} }

func TestWayback(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cdx/search/cdx" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `[["original","timestamp"],["http://example.com/a","2020"],["http://example.com/b","2021"],["http://example.com/c","2022"]]`)
	}))
	defer srv.Close()

	p := Wayback{BaseURL: srv.URL}
	urls, err := p.Fetch(context.Background(), testClient(), "example.com", true, 0)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(urls) != 3 || urls[0] != "http://example.com/a" || urls[2] != "http://example.com/c" {
		t.Errorf("urls = %v", urls)
	}
	for _, want := range []string{"url=%2A.example.com%2F%2A", "output=json", "collapse=urlkey", "fl=original%2Ctimestamp"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q missing %q", gotQuery, want)
		}
	}
	// Limit is enforced client-side and passed to the API.
	urls, err = p.Fetch(context.Background(), testClient(), "example.com", false, 1)
	if err != nil {
		t.Fatalf("Fetch limit: %v", err)
	}
	if len(urls) != 1 {
		t.Errorf("limit not applied: %v", urls)
	}
	if !strings.Contains(gotQuery, "limit=1") || !strings.Contains(gotQuery, "url=example.com%2F%2A") {
		t.Errorf("limit query wrong: %q", gotQuery)
	}
	if p.Name() != "wayback" {
		t.Errorf("Name = %q", p.Name())
	}
}

func TestWaybackErrors(t *testing.T) {
	// Empty body means no captures.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/empty"):
			_, _ = io.WriteString(w, "  ")
		case strings.HasPrefix(r.URL.Path, "/badjson"):
			_, _ = io.WriteString(w, "<html>error</html>")
		case strings.HasPrefix(r.URL.Path, "/fail"):
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	// Route via a custom transport that prefixes BaseURL paths.
	client := &http.Client{Transport: rewriteTransport{prefix: srv.URL}}
	if urls, err := (Wayback{BaseURL: "http://wayback.test/empty"}).Fetch(context.Background(), client, "example.com", false, 0); err != nil || len(urls) != 0 {
		t.Errorf("empty body: urls=%v err=%v", urls, err)
	}
	if _, err := (Wayback{BaseURL: "http://wayback.test/badjson"}).Fetch(context.Background(), client, "example.com", false, 0); err == nil {
		t.Error("bad JSON should error")
	}
	if _, err := (Wayback{BaseURL: "http://wayback.test/fail"}).Fetch(context.Background(), client, "example.com", false, 0); err == nil {
		t.Error("HTTP 500 should error")
	}
}

// rewriteTransport rewrites requests for host wayback.test/<path> to the test
// server while keeping the provider's logical BaseURL path.
type rewriteTransport struct{ prefix string }

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = "http"
	clone.URL.Host = strings.TrimPrefix(rt.prefix, "http://")
	return http.DefaultTransport.RoundTrip(clone)
}

func TestCommonCrawl(t *testing.T) {
	var indexPath string
	var indexQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/collinfo.json":
			_, _ = io.WriteString(w, `[{"id":"CC-MAIN-2023-50"},{"id":"CC-MAIN-2025-30"},{"id":"CC-MAIN-2024-10"}]`)
		case strings.HasPrefix(r.URL.Path, "/CC-MAIN-2025-30-index"):
			indexPath = r.URL.Path
			indexQuery = r.URL.RawQuery
			_, _ = io.WriteString(w, `{"url":"https://example.com/a","timestamp":"2025"}
not json line
{"url":"https://example.com/b","timestamp":"2025"}
{"url":"https://example.com/a","timestamp":"2025"}
{"url":"https://example.com/c","timestamp":"2025"}`)
		case r.URL.Path == "/nodata/collinfo.json":
			// handled below
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	urls, err := CommonCrawl{BaseURL: srv.URL}.Fetch(context.Background(), testClient(), "example.com", false, 0)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if indexPath != "/CC-MAIN-2025-30-index" {
		t.Errorf("index path = %q (latest index not selected)", indexPath)
	}
	if !strings.Contains(indexQuery, "url=example.com%2F%2A") {
		t.Errorf("index query = %q", indexQuery)
	}
	want := []string{"https://example.com/a", "https://example.com/b", "https://example.com/c"}
	if len(urls) != len(want) {
		t.Fatalf("urls = %v, want %v", urls, want)
	}
	for i := range want {
		if urls[i] != want[i] {
			t.Errorf("urls[%d] = %q, want %q", i, urls[i], want[i])
		}
	}
	// Limit stops reading early.
	urls, err = CommonCrawl{BaseURL: srv.URL}.Fetch(context.Background(), testClient(), "example.com", true, 1)
	if err != nil || len(urls) != 1 {
		t.Errorf("limit: urls=%v err=%v", urls, err)
	}
	if !strings.Contains(indexQuery, "url=%2A.example.com%2F%2A") {
		t.Errorf("include-subs wildcard missing: %q", indexQuery)
	}
	if (CommonCrawl{}).Name() != "commoncrawl" {
		t.Error("Name mismatch")
	}
}

func TestCommonCrawlEdgeCases(t *testing.T) {
	var collinfoRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/collinfo.json":
			collinfoRequests.Add(1)
			_, _ = io.WriteString(w, `[{"id":"CC-MAIN-2025-01"}]`)
		case "/CC-MAIN-2025-01-index":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "No Captures found for: example.com/*")
		case "/empty/collinfo.json":
			_, _ = io.WriteString(w, `[]`)
		case "/bad/collinfo.json":
			_, _ = io.WriteString(w, `not-json`)
		case "/err/collinfo.json":
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer srv.Close()

	// 404 on the index means "no captures", not an error.
	urls, err := CommonCrawl{BaseURL: srv.URL}.Fetch(context.Background(), testClient(), "example.com", false, 0)
	if err != nil || len(urls) != 0 {
		t.Errorf("404 no captures: urls=%v err=%v", urls, err)
	}
	// Empty collinfo list.
	client := &http.Client{Transport: rewriteTransport{prefix: srv.URL}}
	if _, err := LatestCommonCrawlIndex(context.Background(), client, "http://cc.test/empty"); err == nil {
		t.Error("empty collinfo should error")
	}
	if _, err := LatestCommonCrawlIndex(context.Background(), client, "http://cc.test/bad"); err == nil {
		t.Error("invalid collinfo JSON should error")
	}
	if _, err := LatestCommonCrawlIndex(context.Background(), client, "http://cc.test/err"); err == nil {
		t.Error("403 collinfo should error")
	}
}

func TestOTX(t *testing.T) {
	var pages atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/indicators/hostname/example.com/url_list") {
			http.NotFound(w, r)
			return
		}
		page := r.URL.Query().Get("page")
		pages.Add(1)
		switch page {
		case "0":
			_, _ = io.WriteString(w, `{"has_next":true,"url_list":[{"url":"http://example.com/a"},{"url":"http://example.com/b"}]}`)
		case "1":
			_, _ = io.WriteString(w, `{"has_next":true,"url_list":[{"url":"http://example.com/c"},{"url":"http://example.com/a"}]}`)
		case "2":
			_, _ = io.WriteString(w, `{"has_next":false,"url_list":[{"url":"http://example.com/d"}]}`)
		default:
			_, _ = io.WriteString(w, `{"has_next":false,"url_list":[]}`)
		}
	}))
	defer srv.Close()

	urls, err := OTX{BaseURL: srv.URL}.Fetch(context.Background(), testClient(), "example.com", false, 0)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := []string{"http://example.com/a", "http://example.com/b", "http://example.com/c", "http://example.com/d"}
	if len(urls) != len(want) {
		t.Fatalf("urls = %v, want %v", urls, want)
	}
	for i := range want {
		if urls[i] != want[i] {
			t.Errorf("urls[%d] = %q, want %q", i, urls[i], want[i])
		}
	}
	// Limit stops pagination early.
	pages.Store(0)
	urls, err = OTX{BaseURL: srv.URL}.Fetch(context.Background(), testClient(), "example.com", false, 3)
	if err != nil || len(urls) != 3 || pages.Load() != 2 {
		t.Errorf("limit: urls=%v err=%v pages=%d", urls, err, pages.Load())
	}
	// Special characters in domain are path-escaped.
	reqPath := make(chan string, 1)
	esc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqPath <- r.URL.EscapedPath()
		_, _ = io.WriteString(w, `{"has_next":false,"url_list":[]}`)
	}))
	defer esc.Close()
	_, _ = OTX{BaseURL: esc.URL}.Fetch(context.Background(), testClient(), "weird domain/../x", false, 0)
	if got := <-reqPath; !strings.Contains(got, "weird%20domain%2F..%2Fx") && !strings.Contains(got, "weird%20domain") {
		t.Errorf("domain not escaped in path: %q", got)
	}
	if (OTX{}).Name() != "otx" {
		t.Error("Name mismatch")
	}
}

func TestOTXStopsOnEmptyPageAndErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Query().Get("page") {
		case "0":
			_, _ = io.WriteString(w, `{"has_next":true,"url_list":[{"url":"http://example.com/a"}]}`)
		default:
			// Broken server keeps has_next=true with empty pages: must stop.
			_, _ = io.WriteString(w, `{"has_next":true,"url_list":[]}`)
		}
	}))
	defer srv.Close()
	urls, err := OTX{BaseURL: srv.URL}.Fetch(context.Background(), testClient(), "example.com", false, 0)
	if err != nil || len(urls) != 1 {
		t.Errorf("urls=%v err=%v", urls, err)
	}
	if calls.Load() != 2 {
		t.Errorf("expected loop to stop after empty page (2 calls), got %d", calls.Load())
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/err"):
			w.WriteHeader(http.StatusTooManyRequests)
		case strings.HasPrefix(r.URL.Path, "/bad"):
			_, _ = io.WriteString(w, `{invalid`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer bad.Close()
	client := &http.Client{Transport: rewriteTransport{prefix: bad.URL}}
	if _, err := (OTX{BaseURL: "http://otx.test/err"}).Fetch(context.Background(), client, "example.com", false, 0); err == nil {
		t.Error("429 should error")
	}
	if _, err := (OTX{BaseURL: "http://otx.test/bad"}).Fetch(context.Background(), client, "example.com", false, 0); err == nil {
		t.Error("invalid JSON should error")
	}
	if urls, err := (OTX{BaseURL: "http://otx.test/missing"}).Fetch(context.Background(), client, "example.com", false, 0); err != nil || len(urls) != 0 {
		t.Errorf("404 should be treated as empty: urls=%v err=%v", urls, err)
	}
}

func TestVirusTotal(t *testing.T) {
	if _, err := (VirusTotal{}).Fetch(context.Background(), testClient(), "example.com", false, 0); !errors.Is(err, ErrNoAPIKey) {
		t.Errorf("missing API key should return ErrNoAPIKey, got %v", err)
	}

	var evilCalled atomic.Bool
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilCalled.Store(true)
		w.WriteHeader(500)
	}))
	defer evil.Close()

	var srv *httptest.Server
	var sawKey atomic.Bool
	var page2Called atomic.Bool
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-apikey") != "secret-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		sawKey.Store(true)
		switch r.URL.Path {
		case "/api/v3/domains/example.com/urls":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "abc", "attributes": map[string]any{"url": "https://example.com/a"}},
					{"id": base64.RawURLEncoding.EncodeToString([]byte("https://example.com/from-id")), "attributes": map[string]any{}},
					{"id": "zzz", "attributes": map[string]any{}},
				},
				"links": map[string]any{"next": srv.URL + "/page2"},
			})
		case "/page2":
			page2Called.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "x", "attributes": map[string]any{"url": "https://example.com/b"}},
				},
				// Pagination pointing to a foreign host must never be followed
				// (the API key header must not leak).
				"links": map[string]any{"next": evil.URL + "/steal"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := VirusTotal{BaseURL: srv.URL, APIKey: "secret-key"}
	urls, err := p.Fetch(context.Background(), testClient(), "example.com", false, 0)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !sawKey.Load() {
		t.Error("x-apikey header not sent")
	}
	want := []string{"https://example.com/a", "https://example.com/from-id", "https://example.com/b"}
	if len(urls) != len(want) {
		t.Fatalf("urls = %v, want %v", urls, want)
	}
	for i := range want {
		if urls[i] != want[i] {
			t.Errorf("urls[%d] = %q, want %q", i, urls[i], want[i])
		}
	}
	if !page2Called.Load() {
		t.Error("same-host pagination was not followed")
	}
	if evilCalled.Load() {
		t.Error("foreign-host pagination link was followed (API key leak risk)")
	}
	if p.Name() != "virustotal" {
		t.Errorf("Name = %q", p.Name())
	}
	// Limit is enforced across pages.
	urls, err = p.Fetch(context.Background(), testClient(), "example.com", false, 1)
	if err != nil || len(urls) != 1 {
		t.Errorf("limit: urls=%v err=%v", urls, err)
	}
}

func TestVirusTotalErrorsAndHelpers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/unauth"):
			w.WriteHeader(http.StatusUnauthorized)
		case strings.HasPrefix(r.URL.Path, "/bad"):
			_, _ = io.WriteString(w, `{bad`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	client := &http.Client{Transport: rewriteTransport{prefix: srv.URL}}
	if _, err := (VirusTotal{BaseURL: "http://vt.test/unauth", APIKey: "k"}).Fetch(context.Background(), client, "example.com", false, 0); err == nil {
		t.Error("401 should error")
	}
	if _, err := (VirusTotal{BaseURL: "http://vt.test/bad", APIKey: "k"}).Fetch(context.Background(), client, "example.com", false, 0); err == nil {
		t.Error("bad JSON should error")
	}
	if _, err := (VirusTotal{BaseURL: "http://vt.test/missing", APIKey: "k"}).Fetch(context.Background(), client, "example.com", false, 0); err == nil {
		t.Error("404 should error")
	}

	raw := base64.RawURLEncoding.EncodeToString([]byte("https://example.com/x"))
	if got := DecodeVirusTotalURLID(raw); got != "https://example.com/x" {
		t.Errorf("DecodeVirusTotalURLID = %q", got)
	}
	if got := DecodeVirusTotalURLID("not-base64!!!"); got != "" {
		t.Errorf("invalid base64 should decode to empty, got %q", got)
	}
	nonURL := base64.StdEncoding.EncodeToString([]byte("just some text"))
	if got := DecodeVirusTotalURLID(nonURL); got != "" {
		t.Errorf("non-URL id should decode to empty, got %q", got)
	}
	base, _ := url.Parse("https://www.virustotal.com")
	if got := sanitizeNextLink(base, "http://evil.example/x"); got != "" {
		t.Errorf("foreign host next link should be dropped, got %q", got)
	}
	if got := sanitizeNextLink(base, "https://www.virustotal.com:8443/x"); got != "" {
		t.Errorf("different port next link should be dropped, got %q", got)
	}
	if got := sanitizeNextLink(base, "http://www.virustotal.com/x"); got != "" {
		t.Errorf("scheme downgrade next link should be dropped, got %q", got)
	}
	if got := sanitizeNextLink(base, "https://www.virustotal.com/x"); got != "https://www.virustotal.com/x" {
		t.Errorf("same-origin next link should pass, got %q", got)
	}
	if got := sanitizeNextLink(base, "ftp://www.virustotal.com/x"); got != "" {
		t.Errorf("non-http next link should be dropped, got %q", got)
	}
	if got := sanitizeNextLink(base, "/api/v3/domains/x/urls?cursor=abc"); !strings.HasPrefix(got, "https://www.virustotal.com/api/") {
		t.Errorf("relative next link should resolve against base, got %q", got)
	}
}

type stubProvider struct {
	name string
	urls []string
	err  error
	seen *atomic.Int32
}

func (s stubProvider) Name() string { return s.name }
func (s stubProvider) Fetch(ctx context.Context, _ *http.Client, _ string, _ bool, _ int) ([]string, error) {
	if s.seen != nil {
		s.seen.Add(1)
	}
	if s.err != nil {
		return nil, s.err
	}
	return s.urls, nil
}

func TestFetchAll(t *testing.T) {
	var calls atomic.Int32
	boomErr := fmt.Errorf("boom")
	providers := []Provider{
		stubProvider{name: "one", urls: []string{"https://example.com/a", "https://example.com/shared"}, seen: &calls},
		stubProvider{name: "two", urls: []string{"https://example.com/shared", "https://example.com/b"}},
		stubProvider{name: "broken", err: boomErr},
		stubProvider{name: "nokey", err: fmt.Errorf("wrap: %w", ErrNoAPIKey)},
	}
	res := FetchAll(context.Background(), nil, "example.com", false, 0, providers)
	if calls.Load() != 1 {
		t.Error("provider was not called")
	}
	want := []string{"https://example.com/a", "https://example.com/shared", "https://example.com/b"}
	if len(res.URLs) != len(want) {
		t.Fatalf("URLs = %v, want %v", res.URLs, want)
	}
	for i := range want {
		if res.URLs[i] != want[i] {
			t.Errorf("URLs[%d] = %q, want %q", i, res.URLs[i], want[i])
		}
	}
	if res.Sources["https://example.com/shared"] != "one" {
		t.Errorf("source attribution = %q, want one", res.Sources["https://example.com/shared"])
	}
	if res.Sources["https://example.com/b"] != "two" {
		t.Errorf("source attribution = %q, want two", res.Sources["https://example.com/b"])
	}
	if len(res.Errors) != 1 || res.Errors[0].Provider != "broken" || res.Errors[0].Error() != "broken: boom" {
		t.Errorf("errors = %v (ErrNoAPIKey must be omitted)", res.Errors)
	}
	if !errors.Is(res.Errors[0], boomErr) {
		t.Error("ProviderError should unwrap to the underlying error")
	}
	// Empty inputs.
	if got := FetchAll(context.Background(), nil, "", false, 0, providers); len(got.URLs) != 0 || len(got.Errors) != 0 {
		t.Errorf("empty domain should be no-op: %+v", got)
	}
	if got := FetchAll(context.Background(), nil, "example.com", false, 0, nil); len(got.URLs) != 0 {
		t.Errorf("no providers should be no-op: %+v", got)
	}
	// Nil provider entries are skipped.
	res = FetchAll(context.Background(), nil, "example.com", false, 0, []Provider{nil, stubProvider{name: "x", urls: []string{"https://example.com/x"}}})
	if len(res.URLs) != 1 {
		t.Errorf("nil provider handling: %+v", res)
	}
}

func TestDefaultProviders(t *testing.T) {
	list := DefaultProviders("")
	if len(list) != 3 {
		t.Fatalf("without key: %d providers, want 3", len(list))
	}
	names := []string{list[0].Name(), list[1].Name(), list[2].Name()}
	want := []string{"wayback", "commoncrawl", "otx"}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("provider %d = %q, want %q", i, names[i], want[i])
		}
	}
	list = DefaultProviders("key")
	if len(list) != 4 || list[3].Name() != "virustotal" {
		t.Errorf("with key: %+v", list)
	}
}

func TestContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Wayback{BaseURL: srv.URL}.Fetch(ctx, testClient(), "example.com", false, 0)
	if err == nil {
		t.Error("expected context error")
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("cancellation took too long: %v", time.Since(start))
	}
}
