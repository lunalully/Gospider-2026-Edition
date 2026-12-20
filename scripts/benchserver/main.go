// Command benchserver is a deterministic local HTTP fixture used to compare
// the performance of GoSpider releases. It serves:
//
//	/            HTML index linking to every /page/N (no scripts)
//	/page/N      HTML pages with a few internal links
//	/spa/        HTML page loading /static/app.js
//	/static/app.js  JavaScript with fetch() calls to every /api/item/N
//	/api/item/N  small JSON responses
//	/__stats     JSON {"requests": N} counter (not counted itself)
//	/__reset     resets the request counter
//
// Run it locally and point gospider at http://lvh.me:PORT/ (lvh.me resolves to
// 127.0.0.1, which lets the original GoSpider v1 resolve an eTLD+1 domain).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18090", "listen address")
	pages := flag.Int("pages", 500, "number of /page/N documents")
	endpoints := flag.Int("endpoints", 20, "number of API endpoints referenced by app.js")
	flag.Parse()
	if *pages < 1 || *endpoints < 1 {
		log.Fatal("pages and endpoints must be >= 1")
	}

	var requests atomic.Int64

	pageBodies := make([][]byte, *pages)
	for i := 0; i < *pages; i++ {
		var sb strings.Builder
		fmt.Fprintf(&sb, "<!doctype html><html><head><title>Page %d</title></head><body><h1>Page %d</h1><p>%s</p>",
			i, i, strings.Repeat("content ", 20))
		for j := 0; j < 5; j++ {
			fmt.Fprintf(&sb, `<a href="/page/%d">related</a>`, (i+j+1)%*pages)
		}
		sb.WriteString("</body></html>")
		pageBodies[i] = []byte(sb.String())
	}

	var index strings.Builder
	index.WriteString("<!doctype html><html><head><title>Index</title></head><body><ul>")
	for i := 0; i < *pages; i++ {
		fmt.Fprintf(&index, `<li><a href="/page/%d">page %d</a></li>`, i, i)
	}
	index.WriteString("</ul></body></html>")
	indexBody := []byte(index.String())

	spaBody := []byte(`<!doctype html><html><head><title>SPA</title></head><body><div id="app"></div><script src="/static/app.js"></script></body></html>`)

	var js strings.Builder
	for i := 0; i < *endpoints; i++ {
		fmt.Fprintf(&js, `fetch("/api/item/%d");`, i)
	}
	js.WriteString("\n")
	appJS := []byte(js.String())
	apiBody := []byte(`{"ok":true}`)

	srv := &http.Server{
		Addr:              *addr,
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/__stats":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]int64{"requests": requests.Load()})
				return
			case "/__reset":
				requests.Store(0)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			requests.Add(1)
			switch {
			case r.URL.Path == "/":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write(indexBody)
			case r.URL.Path == "/spa/" || r.URL.Path == "/spa":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write(spaBody)
			case r.URL.Path == "/static/app.js":
				w.Header().Set("Content-Type", "application/javascript")
				_, _ = w.Write(appJS)
			case strings.HasPrefix(r.URL.Path, "/page/"):
				id, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/page/"))
				if err != nil || id < 0 || id >= *pages {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write(pageBodies[id])
			case strings.HasPrefix(r.URL.Path, "/api/item/"):
				id, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/api/item/"))
				if err != nil || id < 0 || id >= *endpoints {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(apiBody)
			default:
				http.NotFound(w, r)
			}
		}),
	}
	fmt.Fprintf(os.Stdout, "benchserver listening on http://%s (pages=%d endpoints=%d)\n", *addr, *pages, *endpoints)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
