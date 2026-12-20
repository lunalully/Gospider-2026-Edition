// Package crawler implements GoSpider's crawling engine: a fixed worker pool
// fed by a single-owner scheduler with a bounded ready queue, canonical URL
// deduplication, scope enforcement, pacing, retries and manual redirects.
package crawler

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lunalully/gospider-2026/pkg/extract"
	"github.com/lunalully/gospider-2026/pkg/filter"
	"github.com/lunalully/gospider-2026/pkg/httpx"
	"github.com/lunalully/gospider-2026/pkg/logging"
	"github.com/lunalully/gospider-2026/pkg/passive"
	"github.com/lunalully/gospider-2026/pkg/result"
	"github.com/lunalully/gospider-2026/pkg/robots"
	"github.com/lunalully/gospider-2026/pkg/urlutil"
)

// Defaults applied by New when zero values are acceptable.
const (
	DefaultTimeout   = 10 * time.Second
	DefaultQueueSize = 256
	DefaultMaxBody   = 10 << 20 // 10 MiB
)

// Options configures a Crawler for one target.
type Options struct {
	// Seed is the target URL (scheme optional; see urlutil.NormalizeTarget).
	Seed string

	// Concurrency and limits.
	Workers     int   // concurrent requests (worker pool size), >= 1
	QueueSize   int   // bounded ready-queue capacity, >= 1 (default 256)
	MaxDepth    int   // 0 = unlimited; seed depth is 1; links add 1 hop
	MaxRequests int   // 0 = unlimited; hard cap on accepted crawl tasks per target
	MaxBodySize int64 // response body cap in bytes (0 = unlimited, not recommended)

	// Pacing (per target, applies to every request attempt).
	Delay       time.Duration
	RandomDelay time.Duration // extra random delay in [0, RandomDelay]
	RateLimit   float64       // max requests/second, 0 = unlimited

	// HTTP fetch behavior.
	Timeout      time.Duration // per-attempt total timeout (0 => 10s)
	Retries      int           // retries for transient errors / 429 / 5xx
	MaxRedirects int           // redirects followed manually per chain (0 = do not follow)

	// Discovery feature toggles.
	EnableJS                  bool
	EnableCSS                 bool
	EnableSourceMaps          bool
	Robots                    bool // fetch and parse robots.txt entries
	RespectRobots             bool // do not crawl paths disallowed for "gospider"
	Sitemap                   bool // probe common sitemap paths and robots Sitemap directives
	WellKnown                 bool // probe common /.well-known/ endpoints
	OtherSource               bool // query passive providers
	IncludeOtherSourceResults bool // emit passive URLs as unverified references (-r)
	OtherSourceIncludeSubs    bool // query providers with subdomain wildcard (-w)
	OtherSourceLimit          int  // per-provider URL cap (0 = unlimited)
	Providers                 []passive.Provider

	// Dependencies and hooks.
	Filter        *filter.Filter // required
	Stack         *httpx.Stack   // optional; a default stack is created and closed if nil
	PassiveClient *http.Client   // client for third-party providers (no target credentials)
	Registry      *extract.Registry
	Logger        *slog.Logger
	Now           func() time.Time
	OnResult      func(*result.Result) // called sequentially for each emitted result
	FilterLengths []int                // suppress responses whose body length matches
	Raw           bool                 // attach raw response bodies to verified results
}

// Stats is an immutable snapshot of crawler counters.
type Stats struct {
	Target       string
	Requests     int64 // HTTP attempts (including retries, robots.txt, sitemap probes)
	Tasks        int64 // processed crawl tasks
	Results      int64 // emitted results
	Errors       int64 // fetch failures (transport errors)
	Retries      int64 // retry attempts executed
	BytesRead    int64 // response body bytes read (capped)
	StatusCounts map[int]int64
	Duration     time.Duration
}

// RPS returns average HTTP attempts per second over the crawl duration.
func (s Stats) RPS() float64 {
	if s.Duration <= 0 {
		return 0
	}
	return float64(s.Requests) / s.Duration.Seconds()
}

type statsCounters struct {
	requests   atomic.Int64
	tasks      atomic.Int64
	results    atomic.Int64
	errors     atomic.Int64
	retries    atomic.Int64
	bytesRead  atomic.Int64
	durationNs atomic.Int64
	mu         sync.Mutex
	status     map[int]int64
}

func (s *statsCounters) recordStatus(code int) {
	s.mu.Lock()
	if s.status == nil {
		s.status = make(map[int]int64)
	}
	s.status[code]++
	s.mu.Unlock()
}

func (s *statsCounters) snapshot(target string) Stats {
	st := Stats{
		Target:    target,
		Requests:  s.requests.Load(),
		Tasks:     s.tasks.Load(),
		Results:   s.results.Load(),
		Errors:    s.errors.Load(),
		Retries:   s.retries.Load(),
		BytesRead: s.bytesRead.Load(),
		Duration:  time.Duration(s.durationNs.Load()),
	}
	s.mu.Lock()
	if len(s.status) > 0 {
		st.StatusCounts = make(map[int]int64, len(s.status))
		for k, v := range s.status {
			st.StatusCounts[k] = v
		}
	}
	s.mu.Unlock()
	return st
}

// Crawler crawls a single target. Create one per target; it is not reusable
// after Run has been called.
type Crawler struct {
	opts          Options
	seed          *url.URL
	seedStr       string
	logger        *slog.Logger
	stack         *httpx.Stack
	ownStack      bool
	registry      *extract.Registry
	now           func() time.Time
	filterLengths map[int]struct{}
	client        *http.Client
	passiveClient *http.Client
	limiter       *limiter
	stats         statsCounters
	robotsMatcher *robots.Matcher
}

// New validates opts and prepares a Crawler.
func New(opts Options) (*Crawler, error) {
	target, err := urlutil.NormalizeTarget(opts.Seed)
	if err != nil {
		return nil, fmt.Errorf("crawler: invalid seed %q: %w", opts.Seed, err)
	}
	seed, err := url.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("crawler: parse seed: %w", err)
	}
	if opts.Filter == nil {
		return nil, fmt.Errorf("crawler: filter is required")
	}
	if opts.Workers < 1 {
		return nil, fmt.Errorf("crawler: workers must be >= 1")
	}
	if opts.QueueSize < 1 {
		return nil, fmt.Errorf("crawler: queue size must be >= 1")
	}
	if opts.MaxDepth < 0 {
		return nil, fmt.Errorf("crawler: max depth must be >= 0")
	}
	if opts.MaxRequests < 0 {
		return nil, fmt.Errorf("crawler: max requests must be >= 0")
	}
	if opts.MaxBodySize < 0 {
		return nil, fmt.Errorf("crawler: max body size must be >= 0")
	}
	if opts.Delay < 0 || opts.RandomDelay < 0 {
		return nil, fmt.Errorf("crawler: delay cannot be negative")
	}
	if opts.RateLimit < 0 {
		return nil, fmt.Errorf("crawler: rate limit must be >= 0")
	}
	if opts.Timeout < 0 {
		return nil, fmt.Errorf("crawler: timeout cannot be negative")
	}
	if opts.Timeout == 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.Retries < 0 {
		return nil, fmt.Errorf("crawler: retries must be >= 0")
	}
	if opts.MaxRedirects < 0 {
		return nil, fmt.Errorf("crawler: max redirects must be >= 0")
	}
	if opts.OtherSourceLimit < 0 {
		return nil, fmt.Errorf("crawler: other-source limit must be >= 0")
	}

	c := &Crawler{
		opts:          opts,
		seed:          seed,
		seedStr:       target,
		logger:        opts.Logger,
		registry:      opts.Registry,
		now:           opts.Now,
		filterLengths: make(map[int]struct{}, len(opts.FilterLengths)),
	}
	if c.logger == nil {
		c.logger = logging.Discard()
	}
	if c.registry == nil {
		c.registry = extract.DefaultRegistry()
	}
	if c.now == nil {
		c.now = time.Now
	}
	if opts.Stack == nil {
		stack, err := httpx.New(httpx.Options{})
		if err != nil {
			return nil, err
		}
		c.stack = stack
		c.ownStack = true
	} else {
		c.stack = opts.Stack
	}
	if opts.PassiveClient != nil {
		c.passiveClient = opts.PassiveClient
	} else {
		c.passiveClient = &http.Client{Timeout: opts.Timeout}
	}
	for _, n := range opts.FilterLengths {
		c.filterLengths[n] = struct{}{}
	}
	return c, nil
}

// Stats returns a snapshot of the crawler counters.
func (c *Crawler) Stats() Stats {
	return c.stats.snapshot(c.seedStr)
}

// Seed returns the normalized seed URL string.
func (c *Crawler) Seed() string { return c.seedStr }

func (c *Crawler) nowString() string {
	return c.now().UTC().Format(time.RFC3339)
}

// roleEnabled gates roles by feature flags. RoleRef is never crawlable.
func (c *Crawler) roleEnabled(role filter.Role) bool {
	switch role {
	case filter.RolePage:
		return true
	case filter.RoleJS:
		return c.opts.EnableJS
	case filter.RoleCSS:
		return c.opts.EnableCSS
	case filter.RoleSourceMap:
		return c.opts.EnableJS && c.opts.EnableSourceMaps
	default:
		return false
	}
}

// emit invokes OnResult (called only from the scheduler goroutine or prelude).
func (c *Crawler) emit(res *result.Result) {
	if res == nil {
		return
	}
	c.stats.results.Add(1)
	if c.opts.OnResult != nil {
		c.opts.OnResult(res)
	}
}
