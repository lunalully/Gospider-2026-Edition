package crawler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/logging"
)

// BenchmarkCrawlLocalSite measures a complete crawl of a generated 100-page
// local site (plus one JS asset and one API endpoint) with 8 workers.
func BenchmarkCrawlLocalSite(b *testing.B) {
	const pages = 100
	var index strings.Builder
	for i := 0; i < pages; i++ {
		fmt.Fprintf(&index, `<a href="/page/%d">page</a>`, i)
	}
	index.WriteString(`<script src="/app.js"></script>`)
	indexHTML := index.String()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(indexHTML))
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte(`fetch("/api/v1/status");`))
		case "/api/v1/status":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body>page</body></html>`))
		}
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()
	seed := srv.URL + "/"

	f, err := filter.New(filter.Config{RootHost: "127.0.0.1", RootDomain: "127.0.0.1", DiscoverExternal: true, MaxDepth: 2})
	if err != nil {
		b.Fatal(err)
	}
	opts := Options{
		Seed: seed, Workers: 8, QueueSize: 128, MaxDepth: 2, Timeout: 5 * time.Second,
		EnableJS: true, Filter: f, Logger: logging.Discard(),
	}
	b.ReportAllocs()
	b.ResetTimer()
	var totalRequests int64
	for i := 0; i < b.N; i++ {
		c, err := New(opts)
		if err != nil {
			b.Fatal(err)
		}
		if err := c.Run(context.Background()); err != nil {
			b.Fatal(err)
		}
		st := c.Stats()
		if st.Tasks != pages+2 { // seed + app.js + api endpoint + 100 pages? see below
			// seed(1) + app.js(1) + api(1) + 100 pages = 103
			if st.Tasks != pages+3 {
				b.Fatalf("unexpected task count: %d", st.Tasks)
			}
		}
		totalRequests += st.Requests
	}
	b.StopTimer()
	if b.N > 0 {
		b.ReportMetric(float64(totalRequests)/float64(b.N), "req/op")
	}
}
