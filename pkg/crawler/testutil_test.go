package crawler

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/httpx"
	"github.com/lunalully/gospider-2026/pkg/logging"
	"github.com/lunalully/gospider-2026/pkg/result"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

// hitRecorder wraps test handlers to count requests, record timing and track
// peak in-flight concurrency.
type hitRecorder struct {
	mu          sync.Mutex
	count       map[string]int
	order       []string
	times       map[string][]time.Time
	allTimes    []time.Time
	inflight    int
	maxInflight int
}

func newHits() *hitRecorder {
	return &hitRecorder{count: map[string]int{}, times: map[string][]time.Time{}}
}

func (h *hitRecorder) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.count[r.URL.Path]++
		h.order = append(h.order, r.URL.Path)
		now := time.Now()
		h.times[r.URL.Path] = append(h.times[r.URL.Path], now)
		h.allTimes = append(h.allTimes, now)
		h.inflight++
		if h.inflight > h.maxInflight {
			h.maxInflight = h.inflight
		}
		h.mu.Unlock()
		defer func() {
			h.mu.Lock()
			h.inflight--
			h.mu.Unlock()
		}()
		next(w, r)
	}
}

func (h *hitRecorder) countOf(path string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count[path]
}

func (h *hitRecorder) total() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	total := 0
	for _, n := range h.count {
		total += n
	}
	return total
}

func (h *hitRecorder) maxConcurrent() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.maxInflight
}

func (h *hitRecorder) reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count = map[string]int{}
	h.order = nil
	h.times = map[string][]time.Time{}
	h.allTimes = nil
	h.maxInflight = 0
}

func (h *hitRecorder) allTimesList() []time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]time.Time(nil), h.allTimes...)
}

func (h *hitRecorder) orderList() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.order...)
}

func (h *hitRecorder) timesFor(path string) []time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]time.Time(nil), h.times[path]...)
}

// env wires a mapped HTTP stack to local httptest servers so tests can use
// arbitrary hostnames (site.test, sub.site.test, external.test) offline.
type env struct {
	t     *testing.T
	stack *httpx.Stack
	hits  *hitRecorder
	mu    sync.RWMutex
	hosts map[string]string // hostname -> actual dial address
}

func newMappedStack(t *testing.T, insecure bool) *httpx.Stack {
	t.Helper()
	stack, err := httpx.New(httpx.Options{Insecure: insecure})
	if err != nil {
		t.Fatalf("httpx.New: %v", err)
	}
	t.Cleanup(stack.Close)
	return stack
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, hits: newHits(), hosts: map[string]string{}}
	e.stack = newMappedStack(t, false)
	e.attachDial(e.stack)
	return e
}

// attachDial installs the host-mapping dialer on stack.
func (e *env) attachDial(stack *httpx.Stack) {
	baseDialer := &net.Dialer{Timeout: 5 * time.Second}
	stack.Transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		e.mu.RLock()
		target, ok := e.hosts[strings.ToLower(host)]
		e.mu.RUnlock()
		if ok {
			return baseDialer.DialContext(ctx, network, target)
		}
		if strings.HasSuffix(host, ".test") || strings.HasSuffix(host, ".invalid") {
			return nil, &net.DNSError{Err: "unmapped test host", Name: host, IsNotFound: true}
		}
		return baseDialer.DialContext(ctx, network, addr)
	}
}

// stackWith creates an additional Stack with the same host mapping (used for
// custom headers, TLS modes or insecure verification).
func (e *env) stackWith(opts httpx.Options) *httpx.Stack {
	e.t.Helper()
	stack, err := httpx.New(opts)
	if err != nil {
		e.t.Fatalf("httpx.New: %v", err)
	}
	e.t.Cleanup(stack.Close)
	e.attachDial(stack)
	return stack
}

// server starts an httptest server wrapped by the hit recorder. When host is
// non-empty, requests for that hostname are dialed to this server.
func (e *env) server(host string, handler http.HandlerFunc) *httptest.Server {
	e.t.Helper()
	srv := httptest.NewServer(e.hits.wrap(handler))
	e.t.Cleanup(srv.Close)
	if host != "" {
		u, err := url.Parse(srv.URL)
		if err != nil {
			e.t.Fatalf("parse server url: %v", err)
		}
		e.mu.Lock()
		e.hosts[strings.ToLower(host)] = u.Host
		e.mu.Unlock()
	}
	return srv
}

func (e *env) mapHost(host, serverURL string) {
	e.t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		e.t.Fatalf("parse server url: %v", err)
	}
	e.mu.Lock()
	e.hosts[strings.ToLower(host)] = u.Host
	e.mu.Unlock()
}

// makeFilter builds a scope filter for seed with optional overrides.
func makeFilter(t *testing.T, seed string, maxDepth int, mutate func(*filter.Config)) *filter.Filter {
	t.Helper()
	u, err := url.Parse(seed)
	if err != nil {
		t.Fatalf("parse seed: %v", err)
	}
	cfg := filter.Config{
		RootHost:         u.Hostname(),
		RootDomain:       urlutil.RegistrableDomain(u.Hostname()),
		DiscoverExternal: true,
		MaxDepth:         maxDepth,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	f, err := filter.New(cfg)
	if err != nil {
		t.Fatalf("filter.New: %v", err)
	}
	return f
}

type runOut struct {
	results []*result.Result
	stats   Stats
	err     error
	logs    string
}

func (e *env) run(opts Options) runOut {
	return e.runCtx(context.Background(), opts)
}

func (e *env) runCtx(ctx context.Context, opts Options) runOut {
	e.t.Helper()
	if opts.Workers == 0 {
		opts.Workers = 4
	}
	if opts.QueueSize == 0 {
		opts.QueueSize = 64
	}
	if opts.Filter == nil {
		opts.Filter = makeFilter(e.t, opts.Seed, opts.MaxDepth, nil)
	}
	if opts.Stack == nil {
		opts.Stack = e.stack
	}
	var logBuf bytes.Buffer
	logger := logging.New(&logBuf, slog.LevelDebug)
	opts.Logger = logger
	var results []*result.Result
	opts.OnResult = func(r *result.Result) {
		results = append(results, r)
	}
	c, err := New(opts)
	if err != nil {
		return runOut{err: err, logs: logBuf.String()}
	}
	runErr := c.Run(ctx)
	return runOut{results: results, stats: c.Stats(), err: runErr, logs: logBuf.String()}
}

func findResult(rs []*result.Result, typ, method, output string) *result.Result {
	for _, r := range rs {
		if r.Type == typ && r.Method == method && r.Output == output {
			return r
		}
	}
	return nil
}

func resultsByType(rs []*result.Result, typ string) []*result.Result {
	var out []*result.Result
	for _, r := range rs {
		if r.Type == typ {
			out = append(out, r)
		}
	}
	return out
}

func verifiedOutputs(rs []*result.Result) []string {
	var out []string
	for _, r := range rs {
		if r.IsVerifiedURL() {
			out = append(out, r.Output)
		}
	}
	return out
}

func hasVerified(rs []*result.Result, output string) bool {
	for _, r := range rs {
		if r.IsVerifiedURL() && r.Output == output {
			return true
		}
	}
	return false
}

func countResults(rs []*result.Result, typ string) int {
	n := 0
	for _, r := range rs {
		if r.Type == typ {
			n++
		}
	}
	return n
}

// redirect is a small helper for building redirect handlers.
func redirect(w http.ResponseWriter, r *http.Request, code int, location string) {
	w.Header().Set("Location", location)
	w.WriteHeader(code)
}
