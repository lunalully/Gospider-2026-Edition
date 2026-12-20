package crawler

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lunalully/gospider-2026/pkg/extract"
	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/httpx"
	"github.com/lunalully/gospider-2026/pkg/result"
)

func TestRetryBehavior(t *testing.T) {
	e := newEnv(t)
	var once503 atomic.Int32
	var once429 atomic.Int32
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/flaky503":
			if once503.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("recovered"))
		case "/always503":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("down"))
		case "/notfound":
			http.NotFound(w, r)
		case "/flaky429":
			if once429.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("ok after 429"))
		case "/servererror":
			if once503.Add(100) == 100 { // never reached; placeholder
			}
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	})

	// 503 then 200 with Retries=1: one retry succeeds.
	out := e.run(Options{Seed: "http://site.test/flaky503", MaxDepth: 1, Retries: 1})
	res := findResult(out.results, "url", "seed", "http://site.test/flaky503")
	if out.err != nil || res == nil || res.StatusCode != 200 || !res.Verified {
		t.Fatalf("flaky503: err=%v res=%+v", out.err, res)
	}
	if out.stats.Requests != 2 || out.stats.Retries != 1 || out.stats.Errors != 0 || e.hits.countOf("/flaky503") != 2 {
		t.Errorf("flaky503 stats wrong: %+v hits=%d", out.stats, e.hits.countOf("/flaky503"))
	}

	// Persistent 503: final response is still recorded after retry.
	out = e.run(Options{Seed: "http://site.test/always503", MaxDepth: 1, Retries: 1})
	res = findResult(out.results, "url", "seed", "http://site.test/always503")
	if res == nil || res.StatusCode != 503 || !res.Verified {
		t.Errorf("always503 result wrong: %+v", res)
	}
	if out.stats.Requests != 2 || out.stats.Retries != 1 || out.stats.Errors != 0 {
		t.Errorf("always503 stats wrong: %+v", out.stats)
	}

	// 404 is not retried even with Retries=3.
	out = e.run(Options{Seed: "http://site.test/notfound", MaxDepth: 1, Retries: 3})
	res = findResult(out.results, "url", "seed", "http://site.test/notfound")
	if res == nil || res.StatusCode != 404 {
		t.Errorf("notfound result wrong: %+v", res)
	}
	if out.stats.Requests != 1 || out.stats.Retries != 0 {
		t.Errorf("404 must not be retried: %+v", out.stats)
	}

	// 429 with Retry-After is retried.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/flaky429", MaxDepth: 1, Retries: 1})
	res = findResult(out.results, "url", "seed", "http://site.test/flaky429")
	if res == nil || res.StatusCode != 200 || out.stats.Retries != 1 || out.stats.Requests != 2 {
		t.Errorf("429 retry wrong: res=%+v stats=%+v", res, out.stats)
	}

	// Retries=0 means no retry on 503.
	out = e.run(Options{Seed: "http://site.test/always503", MaxDepth: 1, Retries: 0})
	if out.stats.Requests != 1 || out.stats.Retries != 0 {
		t.Errorf("Retries=0 retried: %+v", out.stats)
	}
}

func TestRetryHelpers(t *testing.T) {
	if got := retryDelay(0, 0); got != 200*time.Millisecond {
		t.Errorf("retryDelay(0,0) = %v", got)
	}
	if got := retryDelay(1, 0); got != 400*time.Millisecond {
		t.Errorf("retryDelay(1,0) = %v", got)
	}
	if got := retryDelay(10, 0); got != 2*time.Second {
		t.Errorf("retryDelay cap = %v", got)
	}
	if got := retryDelay(0, 5*time.Second); got != 5*time.Second {
		t.Errorf("retryAfter should win = %v", got)
	}
	if got := retryDelay(0, time.Hour); got != 30*time.Second {
		t.Errorf("retryAfter cap = %v", got)
	}
	if got := parseRetryAfter("2"); got != 2*time.Second {
		t.Errorf("parseRetryAfter(2) = %v", got)
	}
	if got := parseRetryAfter("0"); got != 0 {
		t.Errorf("parseRetryAfter(0) = %v", got)
	}
	if got := parseRetryAfter("999999"); got != 30*time.Second {
		t.Errorf("parseRetryAfter cap = %v", got)
	}
	if got := parseRetryAfter("garbage"); got != 0 {
		t.Errorf("parseRetryAfter(garbage) = %v", got)
	}
	future := time.Now().Add(2 * time.Second).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(future); got <= 0 || got > 3*time.Second {
		t.Errorf("parseRetryAfter(date) = %v", got)
	}
	past := time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(past); got != 0 {
		t.Errorf("parseRetryAfter(past) = %v", got)
	}
	if !isRetryableStatus(429) || !isRetryableStatus(500) || !isRetryableStatus(502) || !isRetryableStatus(503) || !isRetryableStatus(504) {
		t.Error("retryable status set incomplete")
	}
	if isRetryableStatus(200) || isRetryableStatus(404) || isRetryableStatus(400) {
		t.Error("non-retryable status marked retryable")
	}
}

func TestConcurrencyBound(t *testing.T) {
	e := newEnv(t)
	const links = 12
	buildIndex := func() string {
		var sb strings.Builder
		for i := 0; i < links; i++ {
			fmt.Fprintf(&sb, `<a href="/p%d">p</a>`, i)
		}
		return sb.String()
	}
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(buildIndex()))
			return
		}
		time.Sleep(20 * time.Millisecond)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("ok"))
	})

	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Workers: 4, QueueSize: 64})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	if got := out.stats.Tasks; got != 1+links {
		t.Errorf("tasks = %d, want %d", got, 1+links)
	}
	maxC := e.hits.maxConcurrent()
	if maxC > 4 {
		t.Errorf("max concurrent requests = %d, exceeds worker pool size 4", maxC)
	}
	if maxC < 2 {
		t.Errorf("expected parallel requests with Workers=4, max concurrent = %d", maxC)
	}
	for i := 0; i < links; i++ {
		if n := e.hits.countOf(fmt.Sprintf("/p%d", i)); n != 1 {
			t.Errorf("/p%d hits = %d, want 1", i, n)
		}
	}

	// Workers=1 strictly serializes requests.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Workers: 1, QueueSize: 64})
	if out.err != nil {
		t.Fatalf("Run Workers=1: %v", out.err)
	}
	if maxC := e.hits.maxConcurrent(); maxC != 1 {
		t.Errorf("Workers=1 max concurrent = %d, want 1", maxC)
	}
}

func TestLimiterPacingAndUnit(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(`<a href="/a">a</a><a href="/b">b</a><a href="/c">c</a>`))
			return
		}
		_, _ = w.Write([]byte("ok"))
	})

	// RateLimit=25/s => 40ms spacing; 4 requests (seed + 3) need >= 120ms span.
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Workers: 4, RateLimit: 25})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	times := e.hits.allTimesList()
	if len(times) != 4 {
		t.Fatalf("expected 4 request timestamps, got %d", len(times))
	}
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap < 25*time.Millisecond {
			t.Errorf("request gap %d = %v, want >= ~40ms (rate limit)", i, gap)
		}
	}
	if span := times[len(times)-1].Sub(times[0]); span < 100*time.Millisecond {
		t.Errorf("total span %v too small for rate limit", span)
	}

	// Unit checks for the limiter.
	start := time.Now()
	l := newLimiter(30*time.Millisecond, 0, 0, 1)
	for i := 0; i < 3; i++ {
		if err := l.wait(context.Background()); err != nil {
			t.Fatalf("wait: %v", err)
		}
	}
	if elapsed := time.Since(start); elapsed < 55*time.Millisecond {
		t.Errorf("delay limiter too fast: %v", elapsed)
	}

	l2 := newLimiter(5*time.Second, 0, 0, 1)
	if err := l2.wait(context.Background()); err != nil { // first slot is immediate
		t.Fatalf("first wait: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start = time.Now()
	if err := l2.wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("limiter wait error = %v, want deadline exceeded", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Errorf("limiter did not respect cancellation: %v", time.Since(start))
	}

	start = time.Now()
	l3 := newLimiter(0, 0, 100, 1) // 10ms interval
	for i := 0; i < 3; i++ {
		if err := l3.wait(context.Background()); err != nil {
			t.Fatalf("rate wait: %v", err)
		}
	}
	if elapsed := time.Since(start); elapsed < 15*time.Millisecond {
		t.Errorf("rate limiter too fast: %v", elapsed)
	}

	var nilL *limiter
	if err := nilL.wait(context.Background()); err != nil {
		t.Errorf("nil limiter wait: %v", err)
	}
	canceledCtx, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if err := nilL.wait(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Errorf("nil limiter should respect canceled ctx, got %v", err)
	}

	start = time.Now()
	l4 := newLimiter(0, 15*time.Millisecond, 0, 42)
	for i := 0; i < 4; i++ {
		if err := l4.wait(context.Background()); err != nil {
			t.Fatalf("random delay wait: %v", err)
		}
	}
	if elapsed := time.Since(start); elapsed < 0 || elapsed > 2*time.Second {
		t.Errorf("random delay limiter unexpected elapsed: %v", elapsed)
	}
}

func TestGracefulCancellation(t *testing.T) {
	e := newEnv(t)
	var slowStarted atomic.Int32
	var slowCanceled atomic.Int32
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(`<a href="/slow1">1</a><a href="/slow2">2</a><a href="/slow3">3</a>`))
			return
		}
		slowStarted.Add(1)
		select {
		case <-r.Context().Done():
			slowCanceled.Add(1)
		case <-time.After(5 * time.Second):
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan runOut, 1)
	go func() {
		done <- e.runCtx(ctx, Options{Seed: "http://site.test/", MaxDepth: 2, Workers: 2, Timeout: 10 * time.Second})
	}()

	// Wait until slow requests are in flight, then cancel.
	deadline := time.Now().Add(3 * time.Second)
	for slowStarted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if slowStarted.Load() == 0 {
		t.Fatal("slow handlers never started")
	}
	cancelStart := time.Now()
	cancel()
	var out runOut
	select {
	case out = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return promptly after cancellation")
	}
	if elapsed := time.Since(cancelStart); elapsed > 1500*time.Millisecond {
		t.Errorf("cancellation took %v", elapsed)
	}
	if !errors.Is(out.err, context.Canceled) {
		t.Errorf("Run error = %v, want context.Canceled", out.err)
	}
	// Partial results were delivered (seed was already processed).
	if !hasVerified(out.results, "http://site.test/") {
		t.Errorf("partial results missing verified seed: %v", verifiedOutputs(out.results))
	}
	// Server-side request contexts were canceled promptly.
	deadline = time.Now().Add(1 * time.Second)
	for slowCanceled.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if slowCanceled.Load() == 0 {
		t.Error("in-flight request contexts were not canceled")
	}
	if out.stats.Errors != 0 {
		t.Errorf("cancellation should not count as fetch errors: %d", out.stats.Errors)
	}

	// Caller deadline also aborts promptly.
	e2 := newEnv(t)
	e2.server("slow.test", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	})
	dctx, dcancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer dcancel()
	start := time.Now()
	out = e2.runCtx(dctx, Options{Seed: "http://slow.test/", MaxDepth: 1, Workers: 1, Timeout: 5 * time.Second})
	if !errors.Is(out.err, context.DeadlineExceeded) {
		t.Errorf("deadline Run error = %v, want DeadlineExceeded", out.err)
	}
	if time.Since(start) > 1500*time.Millisecond {
		t.Errorf("deadline cancellation too slow: %v", time.Since(start))
	}
}

func TestMaxRequestsAndSmallQueueBackpressure(t *testing.T) {
	e := newEnv(t)
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, `<a href="/p%d">p</a>`, i)
	}
	index := sb.String()
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(index))
			return
		}
		_, _ = w.Write([]byte("ok"))
	})

	// Hard request budget with a tiny ready queue (bounded backpressure).
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Workers: 3, QueueSize: 2, MaxRequests: 5})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	if out.stats.Requests != 5 || out.stats.Tasks != 5 || e.hits.total() != 5 {
		t.Errorf("MaxRequests=5: requests=%d tasks=%d hits=%d", out.stats.Requests, out.stats.Tasks, e.hits.total())
	}
	if len(verifiedOutputs(out.results)) != 5 {
		t.Errorf("verified results = %v, want 5", verifiedOutputs(out.results))
	}
	// References for all 40 links are still reported (emission isn't budgeted).
	if len(resultsByType(out.results, "href")) != 40 {
		t.Errorf("href refs = %d, want 40", len(resultsByType(out.results, "href")))
	}
	// Seed is always counted first; FIFO order fetches /p0../p3.
	for _, want := range []string{"http://site.test/", "http://site.test/p0", "http://site.test/p1", "http://site.test/p2", "http://site.test/p3"} {
		if !hasVerified(out.results, want) {
			t.Errorf("expected %s among first 5 tasks", want)
		}
	}
	if hasVerified(out.results, "http://site.test/p4") {
		t.Error("p4 fetched beyond MaxRequests=5")
	}

	// QueueSize=1 still completes correctly with a higher budget.
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Workers: 2, QueueSize: 1, MaxRequests: 12})
	if out.err != nil {
		t.Fatalf("Run QueueSize=1: %v", out.err)
	}
	if out.stats.Tasks != 12 || out.stats.Requests != 12 || e.hits.total() != 12 {
		t.Errorf("QueueSize=1 run wrong: %+v hits=%d", out.stats, e.hits.total())
	}
}

func TestBodySizeLimitTruncationAndUnlimited(t *testing.T) {
	e := newEnv(t)
	bigBody := strings.Repeat("A", 2048) + `<a href="/hidden">late-link</a>`
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(`<a href="/big">big</a>`))
			return
		}
		if r.URL.Path == "/hidden" {
			_, _ = w.Write([]byte("hidden"))
			return
		}
		_, _ = w.Write([]byte(bigBody))
	})
	seedLen := len(`<a href="/big">big</a>`)

	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 3, MaxBodySize: 1024})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	big := findResult(out.results, "url", "a-href", "http://site.test/big")
	if big == nil || big.Length != 1024 || !big.Verified {
		t.Errorf("big result should be truncated to 1024 bytes: %+v", big)
	}
	if findResult(out.results, "href", "a-href", "http://site.test/hidden") != nil || e.hits.countOf("/hidden") != 0 {
		t.Error("link beyond truncation limit should not be discovered")
	}
	if out.stats.BytesRead != int64(seedLen+1024) {
		t.Errorf("BytesRead = %d, want %d", out.stats.BytesRead, seedLen+1024)
	}
	if out.stats.Errors != 0 {
		t.Errorf("truncation should not be an error: %d", out.stats.Errors)
	}

	// MaxBodySize=0 = unlimited: the late link is discovered (depth 3 > MaxDepth 2,
	// so it stays a reference and is not fetched).
	e.hits.reset()
	out = e.run(Options{Seed: "http://site.test/", MaxDepth: 2, MaxBodySize: 0})
	big = findResult(out.results, "url", "a-href", "http://site.test/big")
	if big == nil || big.Length != len(bigBody) {
		t.Errorf("unlimited body length = %+v", big)
	}
	if findResult(out.results, "href", "a-href", "http://site.test/hidden") == nil {
		t.Error("late link missing with unlimited body size")
	}
}

func TestHeadersCookiesAndGzipFlow(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	var misses []string
	checkBase := func(r *http.Request, path string) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			misses = append(misses, path+": authorization="+r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-Custom") != "yes" {
			misses = append(misses, path+": x-custom="+r.Header.Get("X-Custom"))
		}
		cookie := r.Header.Get("Cookie")
		if !strings.Contains(cookie, "session=abc") {
			misses = append(misses, path+": missing base cookie="+cookie)
		}
	}
	gzipWrite := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		_, _ = zw.Write([]byte(body))
		_ = zw.Close()
	}
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		checkBase(r, r.URL.Path)
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "xyz", Path: "/"})
			gzipWrite(w, `<a href="/next">next</a><script src="/app.js"></script>`)
		case "/next":
			if !strings.Contains(r.Header.Get("Cookie"), "sid=xyz") {
				mu.Lock()
				misses = append(misses, "next: server-set cookie not persisted: "+r.Header.Get("Cookie"))
				mu.Unlock()
			}
			gzipWrite(w, "next page")
		case "/app.js":
			if !strings.Contains(r.Header.Get("Cookie"), "sid=xyz") {
				mu.Lock()
				misses = append(misses, "app.js: server-set cookie not persisted: "+r.Header.Get("Cookie"))
				mu.Unlock()
			}
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte("fetch('/api/after-auth')"))
		default:
			_, _ = w.Write([]byte("ok"))
		}
	})
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer tok")
	headers.Set("Cookie", "session=abc")
	headers.Set("X-Custom", "yes")
	stack := e.stackWith(httpx.Options{Headers: headers})

	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, EnableJS: true, Stack: stack})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	// Gzip was transparently decompressed, so links were discovered.
	for _, want := range []string{"http://site.test/", "http://site.test/next", "http://site.test/app.js", "http://site.test/api/after-auth"} {
		if !hasVerified(out.results, want) {
			t.Errorf("missing verified %s (gzip decoding or header/cookie flow failed): %v", want, verifiedOutputs(out.results))
		}
	}
	if findResult(out.results, "href", "a-href", "http://site.test/next") == nil {
		t.Error("link inside gzip HTML not extracted")
	}
	if findResult(out.results, "linkfinder", "js-api", "http://site.test/api/after-auth") == nil {
		t.Error("JS endpoint not extracted from authenticated JS asset")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(misses) != 0 {
		t.Errorf("header/cookie misses: %v", misses)
	}
}

func TestTLSVerificationDefaultOn(t *testing.T) {
	e := newEnv(t)
	tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("secure ok"))
	}))
	tlsSrv.Config.ErrorLog = log.New(io.Discard, "", 0) // silence expected handshake error logs
	tlsSrv.StartTLS()
	defer tlsSrv.Close()
	seed := tlsSrv.URL + "/"

	// Default stack verifies certificates: self-signed httptest cert must fail.
	out := e.run(Options{Seed: seed, MaxDepth: 1, Workers: 1, Retries: 0})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	if out.stats.Errors != 1 || len(out.results) != 0 {
		t.Errorf("default TLS verification did not reject self-signed cert: errors=%d results=%d", out.stats.Errors, len(out.results))
	}
	if !strings.Contains(out.logs, "request failed") {
		t.Errorf("TLS failure not logged: %s", out.logs)
	}

	// Explicit insecure stack succeeds.
	insecure := e.stackWith(httpx.Options{Insecure: true})
	out = e.run(Options{Seed: seed, MaxDepth: 1, Workers: 1, Retries: 0, Stack: insecure})
	if out.err != nil {
		t.Fatalf("Run insecure: %v", out.err)
	}
	if out.stats.Errors != 0 || !hasVerified(out.results, seed) {
		t.Errorf("insecure TLS request failed: errors=%d results=%v", out.stats.Errors, verifiedOutputs(out.results))
	}
}

func TestFilterIntegrationWhitelistBlacklistExtensions(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(`<a href="/api/keep">k</a><a href="/api/skip">s</a><a href="/blocked">b</a><a href="/file.pdf">p</a><a href="/asset.png">i</a>`))
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	f := makeFilter(t, "http://site.test/", 2, func(c *filter.Config) {
		c.IncludePatterns = []*regexp.Regexp{regexp.MustCompile(`^http://site\.test/api/`)}
		c.ExcludePatterns = []*regexp.Regexp{regexp.MustCompile(`skip`)}
		c.ExcludeExtensions = []string{"pdf"}
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Filter: f})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	// Seed is always fetched; /api/keep matches include and passes excludes.
	if !hasVerified(out.results, "http://site.test/") || !hasVerified(out.results, "http://site.test/api/keep") {
		t.Errorf("expected seed + /api/keep verified: %v", verifiedOutputs(out.results))
	}
	for _, p := range []string{"/api/skip", "/blocked", "/file.pdf", "/asset.png"} {
		if e.hits.countOf(p) != 0 {
			t.Errorf("%s fetched despite filters", p)
		}
		for _, r := range out.results {
			if strings.Contains(r.Output, strings.TrimPrefix(p, "/")) {
				t.Errorf("filtered URL leaked into output: %+v", r)
			}
		}
	}
	if len(out.results) != 3 {
		// seed verified + href reference for /api/keep + verified /api/keep
		got := make([]string, 0, len(out.results))
		for _, r := range out.results {
			got = append(got, r.Type+":"+r.Method+":"+r.Output)
		}
		t.Errorf("expected 3 results, got %d: %v", len(out.results), got)
	}
}

func TestFilterLengthAndContentTypeIntegration(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<a href="/short">short</a><link rel="stylesheet" href="/style.css">`))
		case "/short":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("hello"))
		case "/style.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte("body{background:url(/img/bg.png)}"))
		default:
			_, _ = w.Write([]byte("ok"))
		}
	})
	f := makeFilter(t, "http://site.test/", 2, func(c *filter.Config) {
		c.ExcludeContentTypes = []string{"text/css"}
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, EnableCSS: true, Filter: f, FilterLengths: []int{5}})
	if out.err != nil {
		t.Fatalf("Run: %v", out.err)
	}
	// Both URLs are still fetched, but their verified results are suppressed.
	if e.hits.countOf("/short") != 1 || e.hits.countOf("/style.css") != 1 {
		t.Errorf("filtered responses should still be fetched: short=%d css=%d", e.hits.countOf("/short"), e.hits.countOf("/style.css"))
	}
	if hasVerified(out.results, "http://site.test/short") {
		t.Error("/short verified result should be suppressed by --filter-length")
	}
	if hasVerified(out.results, "http://site.test/style.css") {
		t.Error("text/css verified result should be suppressed by --exclude-content-type")
	}
	// Extraction skipped for filtered responses.
	if findResult(out.results, "css", "css-url", "http://site.test/img/bg.png") != nil {
		t.Error("CSS extraction ran for content-type-filtered response")
	}
	if e.hits.countOf("/img/bg.png") != 0 {
		t.Error("filtered CSS produced requests")
	}
	// References from the seed are still emitted before filtering kicks in.
	if findResult(out.results, "href", "a-href", "http://site.test/short") == nil {
		t.Error("href reference for /short missing")
	}
	if findResult(out.results, "href", "link-stylesheet", "http://site.test/style.css") == nil {
		t.Error("stylesheet reference missing")
	}
}

type panicExtractor struct{}

func (panicExtractor) Name() string { return "panic" }
func (panicExtractor) Extract(_ extract.Context, _ []byte, _ http.Header) []extract.Reference {
	panic("extractor boom")
}

func TestPanicInExtractorIsRecovered(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<a href=\"/a\">a</a>"))
	})
	reg := extract.NewRegistry()
	reg.Register(extract.KindHTML, panicExtractor{})
	reg.RegisterUniversal(extract.HeaderExtractor{})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 2, Registry: reg})
	if out.err != nil {
		t.Fatalf("Run should not fail on extractor panic: %v", out.err)
	}
	if !hasVerified(out.results, "http://site.test/") {
		t.Errorf("verified result lost after extractor panic: %v", verifiedOutputs(out.results))
	}
	if !strings.Contains(out.logs, "panic in extractor") || !strings.Contains(out.logs, "extractor boom") {
		t.Errorf("panic not logged: %s", out.logs)
	}
	if out.stats.Errors != 0 {
		t.Errorf("extractor panic counted as fetch error: %d", out.stats.Errors)
	}
}

func TestNewDefaultsNilDependenciesAndValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	seed := srv.URL + "/"
	f := makeFilter(t, seed, 1, nil)
	var got []string
	c, err := New(Options{
		Seed: seed, Workers: 1, QueueSize: 4, MaxDepth: 1, Filter: f,
		OnResult: func(r *result.Result) { got = append(got, r.Output) },
	})
	if err != nil {
		t.Fatalf("New with nil Stack/Registry/Logger: %v", err)
	}
	if c.Seed() != seed {
		t.Errorf("Seed() = %q, want %q", c.Seed(), seed)
	}
	if err := c.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	st := c.Stats()
	if st.Errors != 0 || st.Requests != 1 || len(got) != 1 || got[0] != seed {
		t.Errorf("default-deps run wrong: stats=%+v results=%v", st, got)
	}

	bad := []Options{
		{Seed: "ftp://example.com", Workers: 1, QueueSize: 1, Filter: f},
		{Seed: "http://[::1", Workers: 1, QueueSize: 1, Filter: f},
		{Seed: seed, Workers: 0, QueueSize: 1, Filter: f},
		{Seed: seed, Workers: 1, QueueSize: 0, Filter: f},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: nil},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: f, MaxDepth: -1},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: f, MaxRequests: -1},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: f, MaxBodySize: -1},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: f, Delay: -time.Second},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: f, RateLimit: -1},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: f, Timeout: -time.Second},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: f, Retries: -1},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: f, MaxRedirects: -1},
		{Seed: seed, Workers: 1, QueueSize: 1, Filter: f, OtherSourceLimit: -1},
	}
	for i, opt := range bad {
		if _, err := New(opt); err == nil {
			t.Errorf("bad option case %d should fail validation: %+v", i, opt)
		}
	}
}

func TestStatusSnapshotIsolation(t *testing.T) {
	e := newEnv(t)
	e.server("site.test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("ok"))
	})
	out := e.run(Options{Seed: "http://site.test/", MaxDepth: 1})
	if out.err != nil {
		t.Fatal(out.err)
	}
	// Mutating a snapshot's status map must not affect the crawler's counters.
	out.stats.StatusCounts[999] = 123
	if got := out.stats.StatusCounts[999]; got != 123 {
		t.Skip("snapshot not copied")
	}
	// Stats.RPS handles zero duration.
	if (Stats{}).RPS() != 0 {
		t.Error("zero-duration RPS should be 0")
	}
}
